package popout

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"testbench/internal/rdp"
	"testbench/internal/store"
)

// ErrUnsupportedPlatform is returned when native popout windows are requested on non-Windows OSes.
var ErrUnsupportedPlatform = errors.New("native popout is only supported on Windows desktop")

// Kind identifies the session type hosted inside a native popout window.
type Kind string

const (
	KindSSH  Kind = "ssh"
	KindXRDP Kind = "xrdp"
)

// OpenRequest describes a request to open or focus a native popout window, or attach a tab to an existing SSH popout window.
type OpenRequest struct {
	Kind        Kind   `json:"kind"`
	WindowID    string `json:"window_id,omitempty"`
	PanelID     string `json:"panel_id"`
	HostID      string `json:"host_id"`
	HostName    string `json:"host_name"`
	HostAddress string `json:"host_address"`
	SessionID   string `json:"session_id,omitempty"`
	Title       string `json:"title,omitempty"`
	Origin      string `json:"origin,omitempty"`
	X           *int   `json:"x,omitempty"`
	Y           *int   `json:"y,omitempty"`
}

// CursorTargetKind identifies what lies beneath the OS cursor when a dragged tab is released.
type CursorTargetKind string

const (
	CursorTargetOutside CursorTargetKind = "outside"
	CursorTargetMain    CursorTargetKind = "main"
	CursorTargetPopout  CursorTargetKind = "popout"
)

// CursorTarget describes the OS hit-test result at the mouse cursor.
type CursorTarget struct {
	Kind     CursorTargetKind
	WindowID string
	X        int
	Y        int
	Canceled bool
}

// DropAtCursorResult describes the outcome of dropping a dragged session tab at the cursor.
type DropAtCursorResult struct {
	Action string      `json:"action"`
	Info   *PopoutInfo `json:"info,omitempty"`
}

// PopoutInfo describes a session panel hosted inside an active native popout window.
type PopoutInfo struct {
	PanelID     string `json:"panel_id"`
	WindowID    string `json:"window_id"`
	Kind        Kind   `json:"kind"`
	HostID      string `json:"host_id"`
	HostName    string `json:"host_name"`
	HostAddress string `json:"host_address"`
	SessionID   string `json:"session_id,omitempty"`
	Title       string `json:"title"`
	Origin      string `json:"origin,omitempty"`
	StartedAt   string `json:"started_at"`
}

// PopoutEvent is broadcast via SSE when a native popout window or tab opens, updates, focuses, or closes.
type PopoutEvent struct {
	Type        string `json:"type"`
	PanelID     string `json:"panel_id"`
	WindowID    string `json:"window_id,omitempty"`
	Kind        Kind   `json:"kind"`
	HostID      string `json:"host_id"`
	HostName    string `json:"host_name,omitempty"`
	HostAddress string `json:"host_address,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	Title       string `json:"title,omitempty"`
	Origin      string `json:"origin,omitempty"`
	StartedAt   string `json:"started_at,omitempty"`
	Dispose     bool   `json:"dispose,omitempty"`
}

// RuntimeInjectConfig carries loopback API credentials and runtime metadata injected into popout WebView2.
type RuntimeInjectConfig struct {
	APIBaseURL string
	Token      string
	DataDir    string
	IsPortable bool
	Version    string
	WebViewDir string
}

// Backend abstracts platform-specific native popout window creation and lifecycle.
type Backend interface {
	Supported() bool
	Open(req OpenRequest, popoutURL string, runtimeCfg RuntimeInjectConfig, onOpened func(hwnd uintptr), onCloseRequested func(), onClosed func()) error
	Focus(windowID string) error
	SetTitle(windowID string, title string)
	InspectCursor() (CursorTarget, error)
	Close(windowID string)
	CloseAll()
}

type popoutWindowEntry struct {
	windowID string
	kind     Kind
	panels   []*popoutSession
}

type popoutSession struct {
	info           PopoutInfo
	window         *popoutWindowEntry
	pendingDispose bool
}

// Manager coordinates native popout windows, multi-tab SSH grouping, xRDP HWND attachment, and SSE lifecycle events.
type Manager struct {
	backend     Backend
	embedRdpMgr *rdp.EmbedManager
	runtimeCfg  RuntimeInjectConfig
	logger      *slog.Logger

	mu            sync.Mutex
	windows       map[string]*popoutWindowEntry
	windowOrder   []string
	panels        map[string]*popoutSession
	nextWindowSeq uint64
	subs          map[uint64]chan PopoutEvent
	nextSubID     uint64
}

// NewManager constructs a Manager using the native platform backend.
func NewManager(embedRdpMgr *rdp.EmbedManager, runtimeCfg RuntimeInjectConfig, logger *slog.Logger) *Manager {
	return NewManagerWithBackend(newPlatformBackend(embedRdpMgr, logger), embedRdpMgr, runtimeCfg, logger)
}

// NewManagerWithBackend constructs a Manager with a custom backend (intended for testing).
func NewManagerWithBackend(backend Backend, embedRdpMgr *rdp.EmbedManager, runtimeCfg RuntimeInjectConfig, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		backend:     backend,
		embedRdpMgr: embedRdpMgr,
		runtimeCfg:  runtimeCfg,
		logger:      logger,
		windows:     make(map[string]*popoutWindowEntry),
		panels:      make(map[string]*popoutSession),
		subs:        make(map[uint64]chan PopoutEvent),
	}
}

func hostDisplayLabel(hostName, hostAddress, hostID string) string {
	if hostName != "" {
		return hostName
	}
	if hostAddress != "" {
		return hostAddress
	}
	return hostID
}

func formatSSHWindowTitle(panels []*popoutSession) string {
	if len(panels) == 0 {
		return "SSH — Testbench"
	}
	first := panels[0].info
	if len(panels) == 1 {
		if first.Title != "" {
			return first.Title
		}
		return fmt.Sprintf("%s — SSH — Testbench", hostDisplayLabel(first.HostName, first.HostAddress, first.HostID))
	}
	return fmt.Sprintf("%s (+%d) — SSH — Testbench", hostDisplayLabel(first.HostName, first.HostAddress, first.HostID), len(panels)-1)
}

func makeEvent(evType string, info PopoutInfo, dispose bool) PopoutEvent {
	return PopoutEvent{
		Type:        evType,
		PanelID:     info.PanelID,
		WindowID:    info.WindowID,
		Kind:        info.Kind,
		HostID:      info.HostID,
		HostName:    info.HostName,
		HostAddress: info.HostAddress,
		SessionID:   info.SessionID,
		Title:       info.Title,
		Origin:      info.Origin,
		StartedAt:   info.StartedAt,
		Dispose:     dispose,
	}
}

// Open creates a native popout window for the requested session, attaches a tab to an existing SSH popout window, or focuses it if already open.
func (m *Manager) Open(_ context.Context, req OpenRequest) (PopoutInfo, error) {
	if m.backend == nil || !m.backend.Supported() {
		return PopoutInfo{}, ErrUnsupportedPlatform
	}
	if req.Kind != KindSSH && req.Kind != KindXRDP {
		return PopoutInfo{}, fmt.Errorf("%w: invalid popout kind %q", store.ErrInvalid, req.Kind)
	}
	if req.PanelID == "" {
		return PopoutInfo{}, fmt.Errorf("%w: panel_id is required", store.ErrInvalid)
	}
	if req.HostID == "" {
		return PopoutInfo{}, fmt.Errorf("%w: host_id is required", store.ErrInvalid)
	}
	if req.Kind == KindSSH && req.SessionID == "" {
		return PopoutInfo{}, fmt.Errorf("%w: session_id is required for ssh popout", store.ErrInvalid)
	}
	if req.Origin == "" {
		req.Origin = "main"
	} else if req.Origin != "main" && req.Origin != "popout" {
		return PopoutInfo{}, fmt.Errorf("%w: invalid popout origin %q", store.ErrInvalid, req.Origin)
	}
	if req.Kind == KindXRDP && req.WindowID != "" && req.WindowID != req.PanelID {
		return PopoutInfo{}, fmt.Errorf("%w: xrdp popout cannot specify a different window_id", store.ErrInvalid)
	}

	if req.Title == "" {
		hostLabel := hostDisplayLabel(req.HostName, req.HostAddress, req.HostID)
		req.Title = fmt.Sprintf("%s — Testbench", hostLabel)
	}

	m.mu.Lock()
	if existing, ok := m.panels[req.PanelID]; ok {
		info := existing.info
		m.mu.Unlock()
		_ = m.backend.Focus(info.WindowID)
		m.broadcast(PopoutEvent{
			Type:      "focused",
			PanelID:   info.PanelID,
			WindowID:  info.WindowID,
			Kind:      info.Kind,
			HostID:    info.HostID,
			SessionID: info.SessionID,
		})
		return info, nil
	}

	// Attach tab into an existing SSH popout window.
	if req.Kind == KindSSH && req.WindowID != "" {
		win, ok := m.windows[req.WindowID]
		if !ok {
			m.mu.Unlock()
			return PopoutInfo{}, fmt.Errorf("%w: popout window %q not found", store.ErrNotFound, req.WindowID)
		}
		if win.kind != KindSSH {
			m.mu.Unlock()
			return PopoutInfo{}, fmt.Errorf("%w: cannot attach tab to non-ssh popout window", store.ErrInvalid)
		}

		info := PopoutInfo{
			PanelID:     req.PanelID,
			WindowID:    win.windowID,
			Kind:        req.Kind,
			HostID:      req.HostID,
			HostName:    req.HostName,
			HostAddress: req.HostAddress,
			SessionID:   req.SessionID,
			Title:       req.Title,
			Origin:      req.Origin,
			StartedAt:   time.Now().UTC().Format(time.RFC3339),
		}
		sess := &popoutSession{info: info, window: win}
		win.panels = append(win.panels, sess)
		m.panels[req.PanelID] = sess
		newTitle := formatSSHWindowTitle(win.panels)
		m.mu.Unlock()

		m.backend.SetTitle(win.windowID, newTitle)
		if req.Origin != "popout" {
			_ = m.backend.Focus(win.windowID)
		}
		m.broadcast(makeEvent("opened", info, false))
		return info, nil
	}

	windowID := req.PanelID
	if req.Kind == KindSSH {
		if _, exists := m.windows[windowID]; exists {
			m.nextWindowSeq++
			windowID = fmt.Sprintf("%s-w%d", req.PanelID, m.nextWindowSeq)
		}
	}
	req.WindowID = windowID

	info := PopoutInfo{
		PanelID:     req.PanelID,
		WindowID:    windowID,
		Kind:        req.Kind,
		HostID:      req.HostID,
		HostName:    req.HostName,
		HostAddress: req.HostAddress,
		SessionID:   req.SessionID,
		Title:       req.Title,
		Origin:      req.Origin,
		StartedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	win := &popoutWindowEntry{
		windowID: windowID,
		kind:     req.Kind,
	}
	sess := &popoutSession{info: info, window: win}
	win.panels = []*popoutSession{sess}
	m.windows[windowID] = win
	m.windowOrder = append(m.windowOrder, windowID)
	m.panels[req.PanelID] = sess
	m.mu.Unlock()

	popoutURL := buildPopoutURL(m.runtimeCfg.APIBaseURL, req)

	onOpened := func(hwnd uintptr) {
		if req.Kind == KindXRDP && m.embedRdpMgr != nil && hwnd != 0 {
			if err := m.embedRdpMgr.SetWindowModeWithHWND(req.PanelID, rdp.WindowModeWebPopout, hwnd); err != nil {
				m.logger.Warn("attach xrdp to popout hwnd failed", "panel_id", req.PanelID, "err", err)
			}
		}
	}

	var onCloseRequested func()
	if req.Kind == KindSSH {
		onCloseRequested = func() {
			m.broadcast(PopoutEvent{
				Type:     "close_requested",
				WindowID: windowID,
				Kind:     req.Kind,
			})
		}
	}

	onClosed := func() {
		m.mu.Lock()
		cur, ok := m.windows[windowID]
		var remaining []*popoutSession
		if ok && cur == win {
			delete(m.windows, windowID)
			if idx := slices.Index(m.windowOrder, windowID); idx >= 0 {
				m.windowOrder = slices.Delete(m.windowOrder, idx, idx+1)
			}
			remaining = append([]*popoutSession(nil), win.panels...)
			for _, p := range remaining {
				if m.panels[p.info.PanelID] == p {
					delete(m.panels, p.info.PanelID)
				}
			}
			win.panels = nil
		}
		m.mu.Unlock()

		for _, p := range remaining {
			m.broadcast(makeEvent("closed", p.info, p.pendingDispose))
		}
	}

	if err := m.backend.Open(req, popoutURL, m.runtimeCfg, onOpened, onCloseRequested, onClosed); err != nil {
		m.mu.Lock()
		if cur, ok := m.windows[windowID]; ok && cur == win {
			delete(m.windows, windowID)
			if idx := slices.Index(m.windowOrder, windowID); idx >= 0 {
				m.windowOrder = slices.Delete(m.windowOrder, idx, idx+1)
			}
			win.panels = nil
		}
		if m.panels[req.PanelID] == sess {
			delete(m.panels, req.PanelID)
		}
		m.mu.Unlock()
		return PopoutInfo{}, err
	}

	m.broadcast(makeEvent("opened", info, false))
	return info, nil
}

// InspectCursor inspects the OS cursor target relative to Testbench windows.
func (m *Manager) InspectCursor() (CursorTarget, error) {
	if m.backend == nil || !m.backend.Supported() {
		return CursorTarget{}, ErrUnsupportedPlatform
	}
	return m.backend.InspectCursor()
}

// DropAtCursor inspects the OS cursor target after a tab drag ends outside Dockview,
// either ignoring drops over the main window/Escape, attaching into an SSH popout window under the cursor,
// or opening a new native popout window at the cursor coordinates.
func (m *Manager) DropAtCursor(ctx context.Context, req OpenRequest) (DropAtCursorResult, error) {
	if m.backend == nil || !m.backend.Supported() {
		return DropAtCursorResult{}, ErrUnsupportedPlatform
	}
	target, err := m.backend.InspectCursor()
	if err != nil {
		return DropAtCursorResult{}, err
	}
	if target.Canceled || target.Kind == CursorTargetMain {
		return DropAtCursorResult{Action: "none"}, nil
	}

	if target.Kind == CursorTargetPopout && req.Kind == KindSSH && target.WindowID != "" {
		m.mu.Lock()
		win, ok := m.windows[target.WindowID]
		isSSHWin := ok && win != nil && win.kind == KindSSH
		m.mu.Unlock()
		if isSSHWin {
			req.WindowID = target.WindowID
			info, err := m.Open(ctx, req)
			if err != nil {
				return DropAtCursorResult{}, err
			}
			return DropAtCursorResult{
				Action: "attached",
				Info:   &info,
			}, nil
		}
	}

	req.WindowID = ""
	x := target.X - 180
	y := target.Y - 24
	req.X = &x
	req.Y = &y
	info, err := m.Open(ctx, req)
	if err != nil {
		return DropAtCursorResult{}, err
	}
	return DropAtCursorResult{
		Action: "opened",
		Info:   &info,
	}, nil
}

// Focus brings the native popout window hosting panelID to the foreground.
func (m *Manager) Focus(panelID string) error {
	if m.backend == nil || !m.backend.Supported() {
		return ErrUnsupportedPlatform
	}
	m.mu.Lock()
	sess, ok := m.panels[panelID]
	var info PopoutInfo
	if ok {
		info = sess.info
	}
	m.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	if err := m.backend.Focus(info.WindowID); err != nil {
		return err
	}
	m.broadcast(PopoutEvent{
		Type:      "focused",
		PanelID:   info.PanelID,
		WindowID:  info.WindowID,
		Kind:      info.Kind,
		HostID:    info.HostID,
		SessionID: info.SessionID,
	})
	return nil
}

// UpdateSession updates the SSH session ID associated with a popped-out panel (e.g. after reconnect inside popout).
func (m *Manager) UpdateSession(panelID, sessionID string) (PopoutInfo, error) {
	if sessionID == "" {
		return PopoutInfo{}, fmt.Errorf("%w: session_id is required", store.ErrInvalid)
	}
	m.mu.Lock()
	sess, ok := m.panels[panelID]
	if !ok {
		m.mu.Unlock()
		return PopoutInfo{}, store.ErrNotFound
	}
	if sess.info.Kind != KindSSH {
		m.mu.Unlock()
		return PopoutInfo{}, fmt.Errorf("%w: cannot update session_id for non-ssh popout", store.ErrInvalid)
	}
	sess.info.SessionID = sessionID
	info := sess.info
	m.mu.Unlock()

	m.broadcast(makeEvent("updated", info, false))
	return info, nil
}

// Close detaches a popped-out panel from its popout window without disposing it in the main workspace.
func (m *Manager) Close(panelID string) error {
	return m.ClosePanel(panelID, false)
}

// ClosePanel closes a single popped-out panel. If it is the last panel in its window, the native window is closed;
// otherwise the tab is removed from the window and the remaining window title is updated.
func (m *Manager) ClosePanel(panelID string, dispose bool) error {
	if m.backend == nil || !m.backend.Supported() {
		return ErrUnsupportedPlatform
	}
	m.mu.Lock()
	sess, ok := m.panels[panelID]
	if !ok {
		m.mu.Unlock()
		return store.ErrNotFound
	}
	win := sess.window
	if len(win.panels) <= 1 {
		sess.pendingDispose = dispose
		windowID := win.windowID
		m.mu.Unlock()
		m.backend.Close(windowID)
		return nil
	}

	delete(m.panels, panelID)
	if idx := slices.Index(win.panels, sess); idx >= 0 {
		win.panels = slices.Delete(win.panels, idx, idx+1)
	}
	info := sess.info
	windowID := win.windowID
	newTitle := formatSSHWindowTitle(win.panels)
	m.mu.Unlock()

	m.backend.SetTitle(windowID, newTitle)
	m.broadcast(makeEvent("closed", info, dispose))
	return nil
}

// CloseWindow closes an entire native popout window and emits closed events for all panels inside it.
func (m *Manager) CloseWindow(windowID string, dispose bool) error {
	if m.backend == nil || !m.backend.Supported() {
		return ErrUnsupportedPlatform
	}
	m.mu.Lock()
	win, ok := m.windows[windowID]
	if !ok {
		m.mu.Unlock()
		return store.ErrNotFound
	}
	for _, p := range win.panels {
		p.pendingDispose = dispose
	}
	m.mu.Unlock()

	m.backend.Close(windowID)
	return nil
}

// CloseAll closes all open native popout windows.
func (m *Manager) CloseAll() {
	if m.backend != nil && m.backend.Supported() {
		m.backend.CloseAll()
	}
	m.mu.Lock()
	clear(m.windows)
	clear(m.panels)
	m.windowOrder = nil
	m.mu.Unlock()
}

// CloseHost closes all popped-out panels associated with hostID (with dispose=true).
// Windows containing only hostID panels are closed natively; mixed-host SSH windows keep other hosts' tabs open.
func (m *Manager) CloseHost(hostID string) {
	if hostID == "" || m.backend == nil || !m.backend.Supported() {
		return
	}

	type windowTitleUpdate struct {
		windowID string
		title    string
	}
	var closeWindowIDs []string
	var titleUpdates []windowTitleUpdate
	var closedEvents []PopoutEvent

	m.mu.Lock()
	for _, windowID := range m.windowOrder {
		win := m.windows[windowID]
		if win == nil {
			continue
		}
		var matched []*popoutSession
		var kept []*popoutSession
		for _, p := range win.panels {
			if p.info.HostID == hostID {
				matched = append(matched, p)
			} else {
				kept = append(kept, p)
			}
		}
		if len(matched) == 0 {
			continue
		}
		if len(kept) == 0 {
			for _, p := range matched {
				p.pendingDispose = true
			}
			closeWindowIDs = append(closeWindowIDs, windowID)
			continue
		}
		// Keep window open for unaffected hosts; remove only matched panels.
		win.panels = kept
		for _, p := range matched {
			if m.panels[p.info.PanelID] == p {
				delete(m.panels, p.info.PanelID)
			}
			closedEvents = append(closedEvents, makeEvent("closed", p.info, true))
		}
		if win.kind == KindSSH {
			titleUpdates = append(titleUpdates, windowTitleUpdate{
				windowID: windowID,
				title:    formatSSHWindowTitle(win.panels),
			})
		}
	}
	m.mu.Unlock()

	for _, upd := range titleUpdates {
		m.backend.SetTitle(upd.windowID, upd.title)
	}
	for _, ev := range closedEvents {
		m.broadcast(ev)
	}
	for _, windowID := range closeWindowIDs {
		m.backend.Close(windowID)
	}
}

// Get returns metadata for a popped-out panel if present.
func (m *Manager) Get(panelID string) (PopoutInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.panels[panelID]
	if !ok {
		return PopoutInfo{}, false
	}
	return sess.info, true
}

// ListByWindow returns metadata for all panels hosted inside windowID.
func (m *Manager) ListByWindow(windowID string) []PopoutInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	win := m.windows[windowID]
	if win == nil {
		return nil
	}
	out := make([]PopoutInfo, 0, len(win.panels))
	for _, s := range win.panels {
		out = append(out, s.info)
	}
	return out
}

// List returns metadata for all currently open popped-out panels in deterministic window and tab order.
func (m *Manager) List() []PopoutInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]PopoutInfo, 0, len(m.panels))
	for _, windowID := range m.windowOrder {
		win := m.windows[windowID]
		if win == nil {
			continue
		}
		for _, s := range win.panels {
			out = append(out, s.info)
		}
	}
	return out
}

// Subscribe returns a buffered channel of popout lifecycle events and an unsubscribe function.
func (m *Manager) Subscribe() (<-chan PopoutEvent, func()) {
	ch := make(chan PopoutEvent, 32)
	m.mu.Lock()
	id := m.nextSubID
	m.nextSubID++
	m.subs[id] = ch
	m.mu.Unlock()

	return ch, func() {
		m.mu.Lock()
		if existing, ok := m.subs[id]; ok {
			delete(m.subs, id)
			close(existing)
		}
		m.mu.Unlock()
	}
}

func (m *Manager) broadcast(ev PopoutEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ch := range m.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func buildPopoutURL(apiBaseURL string, req OpenRequest) string {
	base := strings.TrimRight(apiBaseURL, "/")
	q := url.Values{}
	q.Set("popout", "1")
	q.Set("kind", string(req.Kind))
	windowID := req.WindowID
	if windowID == "" {
		windowID = req.PanelID
	}
	q.Set("windowId", windowID)
	q.Set("panelId", req.PanelID)
	q.Set("hostId", req.HostID)
	q.Set("hostName", req.HostName)
	q.Set("hostAddress", req.HostAddress)
	if req.SessionID != "" {
		q.Set("sessionId", req.SessionID)
	}
	return base + "/?" + q.Encode()
}
