package popout

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"testing"

	"testbench/internal/store"
)

type fakePopoutBackend struct {
	mu       sync.Mutex
	opened   map[string]OpenRequest
	urls     map[string]string
	cfgs     map[string]RuntimeInjectConfig
	titles   map[string][]string
	focused  []string
	closed   []string
	closeAll int
	cursor   CursorTarget
	cursorEr error
	onCloseRequested map[string]func()
	onClosed map[string]func()
	onOpened map[string]func(uintptr)
}

func newFakePopoutBackend() *fakePopoutBackend {
	return &fakePopoutBackend{
		opened:   make(map[string]OpenRequest),
		urls:     make(map[string]string),
		cfgs:     make(map[string]RuntimeInjectConfig),
		titles:   make(map[string][]string),
		onCloseRequested: make(map[string]func()),
		onClosed: make(map[string]func()),
		onOpened: make(map[string]func(uintptr)),
	}
}

func (f *fakePopoutBackend) Supported() bool { return true }

func (f *fakePopoutBackend) Open(
	req OpenRequest,
	popoutURL string,
	runtimeCfg RuntimeInjectConfig,
	onOpened func(hwnd uintptr),
	onCloseRequested func(),
	onClosed func(),
) error {
	windowID := req.WindowID
	if windowID == "" {
		windowID = req.PanelID
	}
	f.mu.Lock()
	f.opened[windowID] = req
	f.urls[windowID] = popoutURL
	f.cfgs[windowID] = runtimeCfg
	f.onCloseRequested[windowID] = onCloseRequested
	f.onClosed[windowID] = onClosed
	f.onOpened[windowID] = onOpened
	f.mu.Unlock()
	if onOpened != nil {
		onOpened(0xCAFE)
	}
	return nil
}

func (f *fakePopoutBackend) Focus(windowID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.opened[windowID]; !ok {
		return store.ErrNotFound
	}
	f.focused = append(f.focused, windowID)
	return nil
}

func (f *fakePopoutBackend) SetTitle(windowID, title string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.titles[windowID] = append(f.titles[windowID], title)
}

func (f *fakePopoutBackend) InspectCursor() (CursorTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cursor, f.cursorEr
}

func (f *fakePopoutBackend) Close(windowID string) {
	f.mu.Lock()
	delete(f.opened, windowID)
	cb := f.onClosed[windowID]
	delete(f.onClosed, windowID)
	f.closed = append(f.closed, windowID)
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (f *fakePopoutBackend) CloseAll() {
	f.mu.Lock()
	cbs := make([]func(), 0, len(f.onClosed))
	for id, cb := range f.onClosed {
		cbs = append(cbs, cb)
		delete(f.onClosed, id)
	}
	clear(f.opened)
	f.closeAll++
	f.mu.Unlock()
	for _, cb := range cbs {
		if cb != nil {
			cb()
		}
	}
}

func TestManagerLifecycleAndValidation(t *testing.T) {
	ctx := context.Background()
	backend := newFakePopoutBackend()
	cfg := RuntimeInjectConfig{
		APIBaseURL: "http://127.0.0.1:45678",
		Token:      "super-secret-token",
		DataDir:    `C:\Testbench`,
		IsPortable: true,
		Version:    "0.3.0",
	}
	mgr := NewManagerWithBackend(backend, nil, cfg, slog.New(slog.DiscardHandler))
	defer mgr.CloseAll()

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	// Validation errors.
	if _, err := mgr.Open(ctx, OpenRequest{Kind: "vnc", PanelID: "p1", HostID: "h1"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for invalid kind, got %v", err)
	}
	if _, err := mgr.Open(ctx, OpenRequest{Kind: KindSSH, PanelID: "p1", HostID: "h1"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for missing session_id on ssh, got %v", err)
	}

	// Open SSH popout.
	info, err := mgr.Open(ctx, OpenRequest{
		Kind:        KindSSH,
		PanelID:     "ssh-panel-1",
		HostID:      "host-1",
		HostName:    "prod-bastion",
		HostAddress: "10.0.0.5",
		SessionID:   "ses-123",
	})
	if err != nil {
		t.Fatalf("Open ssh popout: %v", err)
	}
	if info.Title != "prod-bastion — Testbench" {
		t.Fatalf("unexpected default title: %q", info.Title)
	}

	ev := <-evCh
	if ev.Type != "opened" || ev.PanelID != "ssh-panel-1" || ev.Kind != KindSSH {
		t.Fatalf("unexpected opened event: %+v", ev)
	}

	// Verify URL does NOT leak token and has proper query params.
	backend.mu.Lock()
	gotURL := backend.urls["ssh-panel-1"]
	backend.mu.Unlock()
	if strings.Contains(gotURL, cfg.Token) {
		t.Fatalf("popout URL must never contain token: %s", gotURL)
	}
	parsed, err := url.Parse(gotURL)
	if err != nil {
		t.Fatalf("parse popout URL: %v", err)
	}
	if parsed.Query().Get("popout") != "1" || parsed.Query().Get("sessionId") != "ses-123" {
		t.Fatalf("unexpected popout URL query: %s", gotURL)
	}

	// Duplicate Open focuses existing window instead of creating a second one.
	info2, err := mgr.Open(ctx, OpenRequest{
		Kind:        KindSSH,
		PanelID:     "ssh-panel-1",
		HostID:      "host-1",
		HostName:    "prod-bastion",
		HostAddress: "10.0.0.5",
		SessionID:   "ses-123",
	})
	if err != nil {
		t.Fatalf("duplicate Open: %v", err)
	}
	if info2.PanelID != info.PanelID {
		t.Fatalf("expected same info, got %+v", info2)
	}
	backend.mu.Lock()
	focused := append([]string(nil), backend.focused...)
	backend.mu.Unlock()
	if len(focused) != 1 || focused[0] != "ssh-panel-1" {
		t.Fatalf("expected Focus on duplicate Open, got %v", focused)
	}
	ev = <-evCh
	if ev.Type != "focused" || ev.PanelID != "ssh-panel-1" {
		t.Fatalf("unexpected focused event: %+v", ev)
	}

	if len(mgr.List()) != 1 {
		t.Fatalf("expected 1 open popout, got %d", len(mgr.List()))
	}

	// Close emits closed event and removes from List.
	if err := mgr.Close("ssh-panel-1"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	ev = <-evCh
	if ev.Type != "closed" || ev.PanelID != "ssh-panel-1" {
		t.Fatalf("unexpected closed event: %+v", ev)
	}
	if len(mgr.List()) != 0 {
		t.Fatalf("expected 0 open popouts after Close, got %d", len(mgr.List()))
	}
}

func TestManagerCloseHost(t *testing.T) {
	ctx := context.Background()
	backend := newFakePopoutBackend()
	mgr := NewManagerWithBackend(backend, nil, RuntimeInjectConfig{
		APIBaseURL: "http://127.0.0.1:45678",
		Token:      "tok",
	}, slog.New(slog.DiscardHandler))
	defer mgr.CloseAll()

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	for _, req := range []OpenRequest{
		{Kind: KindSSH, PanelID: "p-h1-a", HostID: "host-1", SessionID: "s1"},
		{Kind: KindXRDP, PanelID: "p-h1-b", HostID: "host-1"},
		{Kind: KindSSH, PanelID: "p-h2-a", HostID: "host-2", SessionID: "s2"},
	} {
		if _, err := mgr.Open(ctx, req); err != nil {
			t.Fatalf("Open %s: %v", req.PanelID, err)
		}
		<-evCh // consume opened
	}

	// Empty hostID is a no-op.
	mgr.CloseHost("")
	if len(mgr.List()) != 3 {
		t.Fatalf("expected 3 open popouts after empty CloseHost, got %d", len(mgr.List()))
	}

	// Closing host-1 closes both p-h1-a and p-h1-b, leaving p-h2-a open.
	mgr.CloseHost("host-1")
	closedIDs := map[string]bool{}
	for i := 0; i < 2; i++ {
		ev := <-evCh
		if ev.Type != "closed" || ev.HostID != "host-1" {
			t.Fatalf("unexpected event after CloseHost: %+v", ev)
		}
		closedIDs[ev.PanelID] = true
	}
	if !closedIDs["p-h1-a"] || !closedIDs["p-h1-b"] {
		t.Fatalf("expected p-h1-a and p-h1-b closed, got %v", closedIDs)
	}

	rem := mgr.List()
	if len(rem) != 1 || rem[0].PanelID != "p-h2-a" {
		t.Fatalf("expected only p-h2-a remaining, got %+v", rem)
	}
}

func TestManagerMultiTabSSHPopoutLifecycle(t *testing.T) {
	ctx := context.Background()
	backend := newFakePopoutBackend()
	mgr := NewManagerWithBackend(backend, nil, RuntimeInjectConfig{
		APIBaseURL: "http://127.0.0.1:45678",
		Token:      "tok",
	}, slog.New(slog.DiscardHandler))
	defer mgr.CloseAll()

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	// 1. Open first SSH panel into a new window.
	p1, err := mgr.Open(ctx, OpenRequest{
		Kind:        KindSSH,
		PanelID:     "p1",
		HostID:      "h1",
		HostName:    "alpha",
		HostAddress: "10.0.0.1",
		SessionID:   "ses-1",
	})
	if err != nil {
		t.Fatalf("open p1: %v", err)
	}
	if p1.WindowID != "p1" || p1.Origin != "main" {
		t.Fatalf("unexpected p1 info: %+v", p1)
	}
	ev := <-evCh
	if ev.Type != "opened" || ev.WindowID != "p1" || ev.PanelID != "p1" {
		t.Fatalf("unexpected event for p1: %+v", ev)
	}

	// 2. Attach second SSH tab created from inside popout (origin=popout should not steal focus).
	p2, err := mgr.Open(ctx, OpenRequest{
		Kind:        KindSSH,
		WindowID:    "p1",
		PanelID:     "p2",
		HostID:      "h2",
		HostName:    "beta",
		HostAddress: "10.0.0.2",
		SessionID:   "ses-2",
		Origin:      "popout",
	})
	if err != nil {
		t.Fatalf("attach p2: %v", err)
	}
	if p2.WindowID != "p1" || p2.Origin != "popout" {
		t.Fatalf("unexpected p2 info: %+v", p2)
	}
	ev = <-evCh
	if ev.Type != "opened" || ev.WindowID != "p1" || ev.PanelID != "p2" || ev.Origin != "popout" {
		t.Fatalf("unexpected event for p2: %+v", ev)
	}

	backend.mu.Lock()
	titles := append([]string(nil), backend.titles["p1"]...)
	focusedCount := len(backend.focused)
	backend.mu.Unlock()
	if focusedCount != 0 {
		t.Fatalf("expected origin=popout attach not to focus window, got %d focuses", focusedCount)
	}
	if len(titles) == 0 || titles[len(titles)-1] != "alpha (+1) — SSH — Testbench" {
		t.Fatalf("unexpected window title after attaching p2: %v", titles)
	}

	// 3. Attaching to missing window or xRDP window returns errors.
	if _, err := mgr.Open(ctx, OpenRequest{
		Kind: KindSSH, WindowID: "missing", PanelID: "px", HostID: "h1", SessionID: "s",
	}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing window, got %v", err)
	}
	if _, err := mgr.Open(ctx, OpenRequest{
		Kind: KindXRDP, PanelID: "rdp-1", HostID: "hr",
	}); err != nil {
		t.Fatalf("open rdp-1: %v", err)
	}
	<-evCh
	if _, err := mgr.Open(ctx, OpenRequest{
		Kind: KindSSH, WindowID: "rdp-1", PanelID: "px", HostID: "h1", SessionID: "s",
	}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("expected ErrInvalid attaching SSH to xRDP window, got %v", err)
	}

	// 4. UpdateSession updates session_id and emits "updated".
	updated, err := mgr.UpdateSession("p2", "ses-2b")
	if err != nil || updated.SessionID != "ses-2b" {
		t.Fatalf("UpdateSession: info=%+v err=%v", updated, err)
	}
	ev = <-evCh
	if ev.Type != "updated" || ev.PanelID != "p2" || ev.SessionID != "ses-2b" {
		t.Fatalf("unexpected updated event: %+v", ev)
	}

	// 5. Focus emits "focused".
	if err := mgr.Focus("p2"); err != nil {
		t.Fatalf("Focus p2: %v", err)
	}
	ev = <-evCh
	if ev.Type != "focused" || ev.PanelID != "p2" || ev.WindowID != "p1" {
		t.Fatalf("unexpected focused event: %+v", ev)
	}

	// 6. ClosePanel(p1, dispose=false) keeps window open with p2 remaining and avoids window ID collision if p1 pops out again.
	if err := mgr.ClosePanel("p1", false); err != nil {
		t.Fatalf("ClosePanel p1: %v", err)
	}
	ev = <-evCh
	if ev.Type != "closed" || ev.PanelID != "p1" || ev.Dispose {
		t.Fatalf("unexpected closed event for p1: %+v", ev)
	}
	rem := mgr.List()
	foundP2 := false
	for _, r := range rem {
		if r.PanelID == "p2" {
			foundP2 = true
		}
	}
	if !foundP2 {
		t.Fatalf("expected p2 to remain in popout list: %+v", rem)
	}

	// Re-pop p1 into a new window while window "p1" still hosts p2 -> must allocate unique WindowID.
	p1Re, err := mgr.Open(ctx, OpenRequest{
		Kind: KindSSH, PanelID: "p1", HostID: "h1", HostName: "alpha", SessionID: "ses-1b",
	})
	if err != nil {
		t.Fatalf("re-open p1: %v", err)
	}
	if p1Re.WindowID == "p1" || p1Re.WindowID == "" {
		t.Fatalf("expected fresh non-colliding WindowID for re-popped p1, got %+v", p1Re)
	}
	<-evCh

	// 7. ClosePanel(p2, dispose=true) closes window "p1" natively with Dispose=true.
	if err := mgr.ClosePanel("p2", true); err != nil {
		t.Fatalf("ClosePanel p2 dispose: %v", err)
	}
	ev = <-evCh
	if ev.Type != "closed" || ev.PanelID != "p2" || !ev.Dispose {
		t.Fatalf("unexpected dispose event for p2: %+v", ev)
	}

	// 8. CloseWindow(p1Re.WindowID, false) closes window and emits dispose=false.
	if err := mgr.CloseWindow(p1Re.WindowID, false); err != nil {
		t.Fatalf("CloseWindow: %v", err)
	}
	ev = <-evCh
	if ev.Type != "closed" || ev.PanelID != "p1" || ev.Dispose {
		t.Fatalf("unexpected CloseWindow event: %+v", ev)
	}
}

func TestManagerCloseHostMixedSSHWindow(t *testing.T) {
	ctx := context.Background()
	backend := newFakePopoutBackend()
	mgr := NewManagerWithBackend(backend, nil, RuntimeInjectConfig{
		APIBaseURL: "http://127.0.0.1:45678",
		Token:      "tok",
	}, slog.New(slog.DiscardHandler))
	defer mgr.CloseAll()

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	if _, err := mgr.Open(ctx, OpenRequest{
		Kind: KindSSH, PanelID: "p-h1", HostID: "host-1", HostName: "h1", SessionID: "s1",
	}); err != nil {
		t.Fatalf("open p-h1: %v", err)
	}
	<-evCh
	if _, err := mgr.Open(ctx, OpenRequest{
		Kind: KindSSH, WindowID: "p-h1", PanelID: "p-h2", HostID: "host-2", HostName: "h2", SessionID: "s2",
	}); err != nil {
		t.Fatalf("attach p-h2: %v", err)
	}
	<-evCh

	mgr.CloseHost("host-1")
	ev := <-evCh
	if ev.Type != "closed" || ev.PanelID != "p-h1" || !ev.Dispose {
		t.Fatalf("expected p-h1 closed with dispose=true, got %+v", ev)
	}

	rem := mgr.List()
	if len(rem) != 1 || rem[0].PanelID != "p-h2" {
		t.Fatalf("expected p-h2 to stay open in window, got %+v", rem)
	}
}

func TestManagerDropAtCursor(t *testing.T) {
	ctx := context.Background()
	backend := newFakePopoutBackend()
	mgr := NewManagerWithBackend(backend, nil, RuntimeInjectConfig{
		APIBaseURL: "http://127.0.0.1:45678",
		Token:      "tok",
	}, slog.New(slog.DiscardHandler))
	defer mgr.CloseAll()

	baseReq := OpenRequest{
		Kind:        KindSSH,
		PanelID:     "drag-p1",
		HostID:      "h1",
		HostName:    "node-1",
		HostAddress: "10.0.0.1",
		SessionID:   "ses-1",
	}

	// 1. Main window / canceled drop is a no-op.
	backend.mu.Lock()
	backend.cursor = CursorTarget{Kind: CursorTargetMain, X: 200, Y: 200}
	backend.mu.Unlock()
	res, err := mgr.DropAtCursor(ctx, baseReq)
	if err != nil || res.Action != "none" || res.Info != nil {
		t.Fatalf("expected action=none for main window drop, got %+v err=%v", res, err)
	}

	backend.mu.Lock()
	backend.cursor = CursorTarget{Kind: CursorTargetOutside, Canceled: true, X: 1400, Y: 300}
	backend.mu.Unlock()
	res, err = mgr.DropAtCursor(ctx, baseReq)
	if err != nil || res.Action != "none" {
		t.Fatalf("expected action=none when canceled, got %+v err=%v", res, err)
	}

	// 2. Drop outside opens a new popout window positioned near cursor.
	backend.mu.Lock()
	backend.cursor = CursorTarget{Kind: CursorTargetOutside, X: 1500, Y: 300}
	backend.mu.Unlock()
	res, err = mgr.DropAtCursor(ctx, baseReq)
	if err != nil || res.Action != "opened" || res.Info == nil || res.Info.WindowID != "drag-p1" {
		t.Fatalf("expected opened popout, got %+v err=%v", res, err)
	}
	backend.mu.Lock()
	openedReq := backend.opened["drag-p1"]
	backend.mu.Unlock()
	if openedReq.X == nil || *openedReq.X != 1320 || openedReq.Y == nil || *openedReq.Y != 276 {
		t.Fatalf("expected cursor-relative window coordinates (1320, 276), got (%v, %v)", openedReq.X, openedReq.Y)
	}

	// 3. Drop another SSH tab onto the open SSH popout window -> attaches.
	backend.mu.Lock()
	backend.cursor = CursorTarget{Kind: CursorTargetPopout, WindowID: "drag-p1", X: 1600, Y: 400}
	backend.mu.Unlock()
	res, err = mgr.DropAtCursor(ctx, OpenRequest{
		Kind:        KindSSH,
		PanelID:     "drag-p2",
		HostID:      "h2",
		HostName:    "node-2",
		HostAddress: "10.0.0.2",
		SessionID:   "ses-2",
	})
	if err != nil || res.Action != "attached" || res.Info == nil || res.Info.WindowID != "drag-p1" {
		t.Fatalf("expected attached to drag-p1, got %+v err=%v", res, err)
	}

	// 4. Drop an xRDP tab over an SSH popout window -> opens its own new window.
	res, err = mgr.DropAtCursor(ctx, OpenRequest{
		Kind:        KindXRDP,
		PanelID:     "drag-rdp",
		HostID:      "h-rdp",
		HostName:    "ubuntu-xrdp",
		HostAddress: "10.0.0.9",
	})
	if err != nil || res.Action != "opened" || res.Info == nil || res.Info.WindowID != "drag-rdp" {
		t.Fatalf("expected xRDP drop over SSH popout to open new window, got %+v err=%v", res, err)
	}
}

func TestManagerCloseRequestedAndQueryHelpers(t *testing.T) {
	ctx := context.Background()
	backend := newFakePopoutBackend()
	mgr := NewManagerWithBackend(backend, nil, RuntimeInjectConfig{
		APIBaseURL: "http://127.0.0.1:45678",
		Token:      "tok",
	}, slog.New(slog.DiscardHandler))
	defer mgr.CloseAll()

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	if _, err := mgr.Open(ctx, OpenRequest{
		Kind: KindSSH, PanelID: "p1", HostID: "h1", HostName: "a", SessionID: "s1",
	}); err != nil {
		t.Fatalf("open p1: %v", err)
	}
	<-evCh
	if _, err := mgr.Open(ctx, OpenRequest{
		Kind: KindSSH, WindowID: "p1", PanelID: "p2", HostID: "h2", HostName: "b", SessionID: "s2",
	}); err != nil {
		t.Fatalf("attach p2: %v", err)
	}
	<-evCh

	info, ok := mgr.Get("p2")
	if !ok || info.SessionID != "s2" || info.WindowID != "p1" {
		t.Fatalf("Get(p2) = %+v ok=%v", info, ok)
	}
	tabs := mgr.ListByWindow("p1")
	if len(tabs) != 2 {
		t.Fatalf("expected 2 tabs in window p1, got %d", len(tabs))
	}

	backend.mu.Lock()
	cb := backend.onCloseRequested["p1"]
	backend.mu.Unlock()
	if cb == nil {
		t.Fatal("expected non-nil onCloseRequested callback for SSH window")
	}
	cb()
	ev := <-evCh
	if ev.Type != "close_requested" || ev.WindowID != "p1" || ev.Kind != KindSSH {
		t.Fatalf("expected close_requested SSE event, got %+v", ev)
	}
}
