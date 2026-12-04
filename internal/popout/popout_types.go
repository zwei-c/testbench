package popout

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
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

// OpenRequest describes a request to open or focus a native popout window.
type OpenRequest struct {
	Kind        Kind   `json:"kind"`
	PanelID     string `json:"panel_id"`
	HostID      string `json:"host_id"`
	HostName    string `json:"host_name"`
	HostAddress string `json:"host_address"`
	SessionID   string `json:"session_id,omitempty"`
	Title       string `json:"title,omitempty"`
}

// PopoutInfo describes an active native popout window.
type PopoutInfo struct {
	PanelID     string `json:"panel_id"`
	Kind        Kind   `json:"kind"`
	HostID      string `json:"host_id"`
	HostName    string `json:"host_name"`
	HostAddress string `json:"host_address"`
	SessionID   string `json:"session_id,omitempty"`
	Title       string `json:"title"`
	StartedAt   string `json:"started_at"`
}

// PopoutEvent is broadcast via SSE when a native popout window opens or closes.
type PopoutEvent struct {
	Type      string `json:"type"`
	PanelID   string `json:"panel_id"`
	Kind      Kind   `json:"kind"`
	HostID    string `json:"host_id"`
	SessionID string `json:"session_id,omitempty"`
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
	Open(req OpenRequest, popoutURL string, runtimeCfg RuntimeInjectConfig, onOpened func(hwnd uintptr), onClosed func()) error
	Focus(panelID string) error
	Close(panelID string)
	CloseAll()
}

type popoutSession struct {
	info PopoutInfo
}

// Manager coordinates native popout windows, xRDP HWND attachment, and SSE lifecycle events.
type Manager struct {
	backend     Backend
	embedRdpMgr *rdp.EmbedManager
	runtimeCfg  RuntimeInjectConfig
	logger      *slog.Logger

	mu        sync.Mutex
	sessions  map[string]*popoutSession
	subs      map[uint64]chan PopoutEvent
	nextSubID uint64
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
		sessions:    make(map[string]*popoutSession),
		subs:        make(map[uint64]chan PopoutEvent),
	}
}

// Open creates a native popout window for the requested session, or focuses it if already open.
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

	if req.Title == "" {
		hostLabel := req.HostName
		if hostLabel == "" {
			hostLabel = req.HostAddress
		}
		if hostLabel == "" {
			hostLabel = req.HostID
		}
		req.Title = fmt.Sprintf("%s — Testbench", hostLabel)
	}

	m.mu.Lock()
	if existing, ok := m.sessions[req.PanelID]; ok {
		info := existing.info
		m.mu.Unlock()
		_ = m.backend.Focus(req.PanelID)
		return info, nil
	}

	info := PopoutInfo{
		PanelID:     req.PanelID,
		Kind:        req.Kind,
		HostID:      req.HostID,
		HostName:    req.HostName,
		HostAddress: req.HostAddress,
		SessionID:   req.SessionID,
		Title:       req.Title,
		StartedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	sess := &popoutSession{info: info}
	m.sessions[req.PanelID] = sess
	m.mu.Unlock()

	popoutURL := buildPopoutURL(m.runtimeCfg.APIBaseURL, req)

	onOpened := func(hwnd uintptr) {
		if req.Kind == KindXRDP && m.embedRdpMgr != nil && hwnd != 0 {
			if err := m.embedRdpMgr.SetWindowModeWithHWND(req.PanelID, rdp.WindowModeWebPopout, hwnd); err != nil {
				m.logger.Warn("attach xrdp to popout hwnd failed", "panel_id", req.PanelID, "err", err)
			}
		}
	}

	onClosed := func() {
		m.mu.Lock()
		cur, ok := m.sessions[req.PanelID]
		if ok && cur == sess {
			delete(m.sessions, req.PanelID)
		} else {
			ok = false
		}
		m.mu.Unlock()

		if ok {
			m.broadcast(PopoutEvent{
				Type:      "closed",
				PanelID:   req.PanelID,
				Kind:      req.Kind,
				HostID:    req.HostID,
				SessionID: req.SessionID,
			})
		}
	}

	if err := m.backend.Open(req, popoutURL, m.runtimeCfg, onOpened, onClosed); err != nil {
		m.mu.Lock()
		if cur, ok := m.sessions[req.PanelID]; ok && cur == sess {
			delete(m.sessions, req.PanelID)
		}
		m.mu.Unlock()
		return PopoutInfo{}, err
	}

	m.broadcast(PopoutEvent{
		Type:      "opened",
		PanelID:   req.PanelID,
		Kind:      req.Kind,
		HostID:    req.HostID,
		SessionID: req.SessionID,
	})
	return info, nil
}

// Focus brings an open native popout window to the foreground.
func (m *Manager) Focus(panelID string) error {
	if m.backend == nil || !m.backend.Supported() {
		return ErrUnsupportedPlatform
	}
	m.mu.Lock()
	_, ok := m.sessions[panelID]
	m.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	return m.backend.Focus(panelID)
}

// Close closes an open native popout window.
func (m *Manager) Close(panelID string) error {
	if m.backend == nil || !m.backend.Supported() {
		return ErrUnsupportedPlatform
	}
	m.mu.Lock()
	_, ok := m.sessions[panelID]
	m.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	m.backend.Close(panelID)
	return nil
}

// CloseAll closes all open native popout windows.
func (m *Manager) CloseAll() {
	if m.backend != nil && m.backend.Supported() {
		m.backend.CloseAll()
	}
	m.mu.Lock()
	clear(m.sessions)
	m.mu.Unlock()
}

// CloseHost closes all open native popout windows associated with hostID.
func (m *Manager) CloseHost(hostID string) {
	if hostID == "" || m.backend == nil || !m.backend.Supported() {
		return
	}
	m.mu.Lock()
	var panelIDs []string
	for panelID, sess := range m.sessions {
		if sess.info.HostID == hostID {
			panelIDs = append(panelIDs, panelID)
		}
	}
	m.mu.Unlock()

	for _, panelID := range panelIDs {
		_ = m.Close(panelID)
	}
}

// List returns metadata for all currently open native popout windows.
func (m *Manager) List() []PopoutInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]PopoutInfo, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, s.info)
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
	q.Set("panelId", req.PanelID)
	q.Set("hostId", req.HostID)
	q.Set("hostName", req.HostName)
	q.Set("hostAddress", req.HostAddress)
	if req.SessionID != "" {
		q.Set("sessionId", req.SessionID)
	}
	return base + "/?" + q.Encode()
}
