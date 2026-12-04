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
	focused  []string
	closed   []string
	closeAll int
	onClosed map[string]func()
	onOpened map[string]func(uintptr)
}

func newFakePopoutBackend() *fakePopoutBackend {
	return &fakePopoutBackend{
		opened:   make(map[string]OpenRequest),
		urls:     make(map[string]string),
		cfgs:     make(map[string]RuntimeInjectConfig),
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
	onClosed func(),
) error {
	f.mu.Lock()
	f.opened[req.PanelID] = req
	f.urls[req.PanelID] = popoutURL
	f.cfgs[req.PanelID] = runtimeCfg
	f.onClosed[req.PanelID] = onClosed
	f.onOpened[req.PanelID] = onOpened
	f.mu.Unlock()
	if onOpened != nil {
		onOpened(0xCAFE)
	}
	return nil
}

func (f *fakePopoutBackend) Focus(panelID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.opened[panelID]; !ok {
		return store.ErrNotFound
	}
	f.focused = append(f.focused, panelID)
	return nil
}

func (f *fakePopoutBackend) Close(panelID string) {
	f.mu.Lock()
	delete(f.opened, panelID)
	cb := f.onClosed[panelID]
	delete(f.onClosed, panelID)
	f.closed = append(f.closed, panelID)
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
