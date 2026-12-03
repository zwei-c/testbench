package rdp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"testbench/internal/crypto"
	"testbench/internal/ssh"
	"testbench/internal/store"
)

// ErrUnsupportedPlatform is returned when embedded RDP is requested on non-Windows OSes.
var ErrUnsupportedPlatform = errors.New("embedded RDP is only supported on Windows desktop")

// EmbedBounds describes the Dockview panel's viewport geometry in CSS pixels relative
// to the web viewport, used to position the native Windows RDP overlay.
type EmbedBounds struct {
	X              float64 `json:"x"`
	Y              float64 `json:"y"`
	Width          float64 `json:"width"`
	Height         float64 `json:"height"`
	ViewportWidth  float64 `json:"viewport_width"`
	ViewportHeight float64 `json:"viewport_height"`
	Visible        bool    `json:"visible"`
}

// EmbedOpenRequest opens or reconnects an embedded RDP panel inside the desktop workspace.
type EmbedOpenRequest struct {
	PanelID           string      `json:"panel_id"`
	HostID            string      `json:"host_id"`
	PromptCredentials bool        `json:"prompt_credentials"`
	Bounds            EmbedBounds `json:"bounds"`
}

// EmbedSessionInfo represents an active or closed embedded RDP Dockview panel session.
type EmbedSessionInfo struct {
	PanelID        string `json:"panel_id"`
	HostID         string `json:"host_id"`
	HostName       string `json:"host_name"`
	TargetAddr     string `json:"target_addr"`
	LocalAddr      string `json:"local_addr"`
	State          string `json:"state"`
	Error          string `json:"error,omitempty"`
	DisconnectCode int    `json:"disconnect_code,omitempty"`
	Tunneled       bool   `json:"tunneled"`
	JumpCount      int    `json:"jump_count"`
	StartedAt      string `json:"started_at"`
}

// EmbedStatusEvent is broadcast via SSE when an embedded RDP panel changes state.
type EmbedStatusEvent struct {
	PanelID        string `json:"panel_id"`
	HostID         string `json:"host_id"`
	State          string `json:"state"`
	Error          string `json:"error,omitempty"`
	DisconnectCode int    `json:"disconnect_code,omitempty"`
}

// EmbedViewParams passes resolved host credentials, display options, and callbacks to EmbedBackend.
type EmbedViewParams struct {
	PanelID           string
	ConnectHost       string
	ConnectPort       int
	Username          string
	Domain            string
	Password          string
	PromptCredentials bool
	Options           store.RDPOptions
	Bounds            EmbedBounds
	OnEvent           func(state, errMsg string, discCode int)
}

// EmbedBackend abstracts platform-specific embedded RDP active view rendering.
type EmbedBackend interface {
	Supported() bool
	OpenView(params EmbedViewParams) error
	UpdateBounds(panelID string, bounds EmbedBounds) error
	SetOccluded(occluded bool)
	CloseView(panelID string)
	CloseAll()
}

type embedSession struct {
	info       EmbedSessionInfo
	forwarder  *LocalForwarder
	jumpHandle *ssh.TargetHandle
	closed     bool
	openErr    string
}

// EmbedManager coordinates embedded mstscax.dll panels with SSH jump forwarding and live SSE status updates.
type EmbedManager struct {
	store   *store.Store
	cipher  *crypto.Cipher
	sshMgr  *ssh.ConnectionManager
	logger  *slog.Logger
	backend EmbedBackend

	panelMuMap sync.Mutex
	panelLocks map[string]*sync.Mutex

	mu        sync.Mutex
	sessions  map[string]*embedSession
	subs      map[uint64]chan EmbedStatusEvent
	nextSubID uint64
}

// NewEmbedManager constructs an EmbedManager using the native platform backend.
func NewEmbedManager(
	st *store.Store,
	cipher *crypto.Cipher,
	sshMgr *ssh.ConnectionManager,
	logger *slog.Logger,
) *EmbedManager {
	return NewEmbedManagerWithBackend(st, cipher, sshMgr, logger, newPlatformEmbedBackend(logger))
}

// NewEmbedManagerWithBackend constructs an EmbedManager with a custom backend (intended for testing).
func NewEmbedManagerWithBackend(
	st *store.Store,
	cipher *crypto.Cipher,
	sshMgr *ssh.ConnectionManager,
	logger *slog.Logger,
	backend EmbedBackend,
) *EmbedManager {
	return &EmbedManager{
		store:      st,
		cipher:     cipher,
		sshMgr:     sshMgr,
		logger:     logger,
		backend:    backend,
		panelLocks: make(map[string]*sync.Mutex),
		sessions:   make(map[string]*embedSession),
		subs:       make(map[uint64]chan EmbedStatusEvent),
	}
}

func (m *EmbedManager) panelLock(panelID string) *sync.Mutex {
	m.panelMuMap.Lock()
	defer m.panelMuMap.Unlock()
	mu, ok := m.panelLocks[panelID]
	if !ok {
		mu = &sync.Mutex{}
		m.panelLocks[panelID] = mu
	}
	return mu
}

// Open dials any required SSH jump tunnel and embeds a native RDP session inside the requested Dockview panel.
func (m *EmbedManager) Open(ctx context.Context, req EmbedOpenRequest) (EmbedSessionInfo, error) {
	if req.PanelID == "" {
		return EmbedSessionInfo{}, fmt.Errorf("%w: panel_id is required", store.ErrInvalid)
	}
	if m.backend == nil || !m.backend.Supported() {
		return EmbedSessionInfo{}, ErrUnsupportedPlatform
	}

	chain, err := m.store.GetHostChain(ctx, req.HostID)
	if err != nil {
		return EmbedSessionInfo{}, err
	}
	if len(chain) == 0 {
		return EmbedSessionInfo{}, fmt.Errorf("empty host chain for %s", req.HostID)
	}
	target := chain[len(chain)-1]
	if target.Protocol != store.ProtocolRDP {
		return EmbedSessionInfo{}, fmt.Errorf("%w: host %s uses %s protocol, not RDP", store.ErrInvalid, target.Name, target.Protocol)
	}

	var rdpOpts store.RDPOptions
	if target.RDPOptions != nil {
		rdpOpts = *target.RDPOptions
	}

	useStoredCred := !req.PromptCredentials && target.CredentialID != ""
	var plainPassword string
	if useStoredCred {
		if target.Username == "" {
			return EmbedSessionInfo{}, fmt.Errorf("%w: RDP host %s requires username when credential is bound", store.ErrInvalid, target.Name)
		}
		cs, err := m.store.GetCredentialSecret(ctx, target.CredentialID)
		if err != nil {
			return EmbedSessionInfo{}, err
		}
		if cs.AuthType != store.AuthPassword {
			return EmbedSessionInfo{}, fmt.Errorf("%w: RDP credential %q must be password type", store.ErrInvalid, cs.Name)
		}
		if len(cs.SecretEncrypted) == 0 {
			return EmbedSessionInfo{}, fmt.Errorf("%w: RDP credential %q password is empty", store.ErrInvalid, cs.Name)
		}
		dec, err := m.cipher.Decrypt(cs.SecretEncrypted)
		if err != nil {
			return EmbedSessionInfo{}, fmt.Errorf("decrypt RDP password: %w", err)
		}
		plainPassword = string(dec)
	}

	// Replace any previous embedded instance bound to the same Dockview panel.
	_ = m.closeInternal(req.PanelID, false)

	targetAddr := net.JoinHostPort(target.Address, strconv.Itoa(target.Port))
	jumpHops := chain[:len(chain)-1]

	var (
		jumpHandle *ssh.TargetHandle
		forwarder  *LocalForwarder
	)
	sess := &embedSession{}
	rollback := func() {
		if forwarder != nil {
			_ = forwarder.Close()
		}
		if jumpHandle != nil {
			jumpHandle.Release()
		}
	}

	connectHost := target.Address
	connectPort := target.Port
	localAddr := ""

	if len(jumpHops) > 0 {
		jumpHandle, err = m.sshMgr.AcquireChain(ctx, jumpHops, func(discErr error) {
			if m.logger != nil {
				m.logger.Warn("embedded rdp jump connection lost", "panel_id", req.PanelID, "host", target.Name, "err", discErr)
			}
			if m.handleSessionEvent(sess, "error", fmt.Sprintf("SSH 跳板連線中斷: %v", discErr), 0) {
				if m.backend != nil && m.backend.Supported() {
					m.backend.CloseView(req.PanelID)
				}
			}
		})
		if err != nil {
			return EmbedSessionInfo{}, fmt.Errorf("dial RDP jump chain: %w", err)
		}

		dialTimeout := time.Duration(target.TimeoutSec) * time.Second
		if dialTimeout <= 0 {
			dialTimeout = 10 * time.Second
		}
		forwarder, err = NewLocalForwarder(
			targetAddr,
			func(dialCtx context.Context, network, addr string) (net.Conn, error) {
				return jumpHandle.Client.DialContext(dialCtx, network, addr)
			},
			dialTimeout,
			nil,
			m.logger,
		)
		if err != nil {
			rollback()
			return EmbedSessionInfo{}, fmt.Errorf("start RDP local forwarder: %w", err)
		}

		connectHost = forwarder.LocalHost()
		connectPort = forwarder.LocalPort()
		localAddr = forwarder.LocalAddr()
	}

	if err := ctx.Err(); err != nil {
		rollback()
		return EmbedSessionInfo{}, err
	}

	info := EmbedSessionInfo{
		PanelID:    req.PanelID,
		HostID:     target.ID,
		HostName:   target.Name,
		TargetAddr: targetAddr,
		LocalAddr:  localAddr,
		State:      "connecting",
		Tunneled:   forwarder != nil,
		JumpCount:  len(jumpHops),
		StartedAt:  time.Now().UTC().Format(time.RFC3339),
	}

	pmu := m.panelLock(req.PanelID)
	pmu.Lock()

	m.mu.Lock()
	if sess.closed {
		errMsg := sess.openErr
		m.mu.Unlock()
		pmu.Unlock()
		rollback()
		if errMsg != "" {
			return EmbedSessionInfo{}, errors.New(errMsg)
		}
		return EmbedSessionInfo{}, context.Canceled
	}
	sess.info = info
	sess.forwarder = forwarder
	sess.jumpHandle = jumpHandle

	var (
		displaced    bool
		displacedFwd *LocalForwarder
		displacedJH  *ssh.TargetHandle
	)
	if prev, ok := m.sessions[req.PanelID]; ok && prev != sess {
		displaced = true
		prev.closed = true
		displacedFwd = prev.forwarder
		displacedJH = prev.jumpHandle
		prev.forwarder = nil
		prev.jumpHandle = nil
	}
	m.sessions[req.PanelID] = sess
	m.mu.Unlock()

	if displaced {
		if m.backend != nil && m.backend.Supported() {
			m.backend.CloseView(req.PanelID)
		}
		if displacedFwd != nil {
			_ = displacedFwd.Close()
		}
		if displacedJH != nil {
			displacedJH.Release()
		}
	}

	err = m.backend.OpenView(EmbedViewParams{
		PanelID:           req.PanelID,
		ConnectHost:       connectHost,
		ConnectPort:       connectPort,
		Username:          target.Username,
		Domain:            rdpOpts.Domain,
		Password:          plainPassword,
		PromptCredentials: !useStoredCred,
		Options:           rdpOpts,
		Bounds:            req.Bounds,
		OnEvent: func(state, errMsg string, discCode int) {
			m.handleSessionEvent(sess, state, errMsg, discCode)
		},
	})
	if err != nil {
		m.mu.Lock()
		if cur, ok := m.sessions[req.PanelID]; ok && cur == sess {
			delete(m.sessions, req.PanelID)
		}
		sess.closed = true
		sess.forwarder = nil
		sess.jumpHandle = nil
		m.mu.Unlock()
		pmu.Unlock()
		rollback()
		return EmbedSessionInfo{}, err
	}

	m.mu.Lock()
	closedDuringOpen := sess.closed || m.sessions[req.PanelID] != sess
	if closedDuringOpen {
		if cur, ok := m.sessions[req.PanelID]; ok && cur == sess {
			delete(m.sessions, req.PanelID)
		}
		sess.forwarder = nil
		sess.jumpHandle = nil
	}
	m.mu.Unlock()
	if closedDuringOpen {
		if m.backend != nil && m.backend.Supported() {
			m.backend.CloseView(req.PanelID)
		}
		pmu.Unlock()
		rollback()
		return EmbedSessionInfo{}, context.Canceled
	}

	pmu.Unlock()

	m.broadcast(EmbedStatusEvent{
		PanelID: info.PanelID,
		HostID:  info.HostID,
		State:   info.State,
	})
	return info, nil
}

// UpdateBounds updates the native overlay window coordinates for an embedded panel.
func (m *EmbedManager) UpdateBounds(panelID string, bounds EmbedBounds) error {
	if m.backend == nil || !m.backend.Supported() {
		return ErrUnsupportedPlatform
	}
	m.mu.Lock()
	_, ok := m.sessions[panelID]
	m.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	return m.backend.UpdateBounds(panelID, bounds)
}

// SetOccluded temporarily hides/restores all native RDP overlays when web modals/menus cover them.
func (m *EmbedManager) SetOccluded(occluded bool) {
	if m.backend != nil && m.backend.Supported() {
		m.backend.SetOccluded(occluded)
	}
}

// Close terminates the embedded RDP view and releases its SSH tunnel for panelID.
func (m *EmbedManager) Close(panelID string) error {
	return m.closeInternal(panelID, true)
}

func (m *EmbedManager) closeInternal(panelID string, broadcastDisconnect bool) error {
	m.mu.Lock()
	sess, ok := m.sessions[panelID]
	var (
		hostID string
		fwd    *LocalForwarder
		jh     *ssh.TargetHandle
	)
	if ok {
		delete(m.sessions, panelID)
		sess.closed = true
		hostID = sess.info.HostID
		fwd = sess.forwarder
		jh = sess.jumpHandle
		sess.forwarder = nil
		sess.jumpHandle = nil
	}
	m.mu.Unlock()

	if m.backend != nil && m.backend.Supported() {
		m.backend.CloseView(panelID)
	}
	if fwd != nil {
		_ = fwd.Close()
	}
	if jh != nil {
		jh.Release()
	}
	if !ok {
		return store.ErrNotFound
	}
	if broadcastDisconnect {
		m.broadcast(EmbedStatusEvent{
			PanelID: panelID,
			HostID:  hostID,
			State:   "disconnected",
		})
	}
	return nil
}

// CloseHostSessions closes all embedded RDP sessions associated with hostID.
func (m *EmbedManager) CloseHostSessions(hostID string) {
	m.mu.Lock()
	var panelIDs []string
	for id, s := range m.sessions {
		if s.info.HostID == hostID {
			panelIDs = append(panelIDs, id)
		}
	}
	m.mu.Unlock()

	for _, id := range panelIDs {
		_ = m.Close(id)
	}
}

// CloseAll closes all embedded RDP views and SSH tunnels on application shutdown.
func (m *EmbedManager) CloseAll() {
	type closedResources struct {
		panelID string
		hostID  string
		fwd     *LocalForwarder
		jh      *ssh.TargetHandle
	}
	m.mu.Lock()
	list := make([]closedResources, 0, len(m.sessions))
	for _, s := range m.sessions {
		s.closed = true
		list = append(list, closedResources{
			panelID: s.info.PanelID,
			hostID:  s.info.HostID,
			fwd:     s.forwarder,
			jh:      s.jumpHandle,
		})
		s.forwarder = nil
		s.jumpHandle = nil
	}
	clear(m.sessions)
	m.mu.Unlock()

	if m.backend != nil && m.backend.Supported() {
		m.backend.CloseAll()
	}
	for _, item := range list {
		if item.fwd != nil {
			_ = item.fwd.Close()
		}
		if item.jh != nil {
			item.jh.Release()
		}
		m.broadcast(EmbedStatusEvent{
			PanelID: item.panelID,
			HostID:  item.hostID,
			State:   "disconnected",
		})
	}
}

// ListSessions returns snapshots of known embedded RDP panel sessions.
func (m *EmbedManager) ListSessions() []EmbedSessionInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]EmbedSessionInfo, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, s.info)
	}
	return out
}

// Subscribe listens for live embedded RDP panel state changes.
func (m *EmbedManager) Subscribe() (<-chan EmbedStatusEvent, func()) {
	ch := make(chan EmbedStatusEvent, 32)
	m.mu.Lock()
	m.nextSubID++
	id := m.nextSubID
	m.subs[id] = ch
	m.mu.Unlock()

	return ch, func() {
		m.mu.Lock()
		if cur, ok := m.subs[id]; ok {
			delete(m.subs, id)
			close(cur)
		}
		m.mu.Unlock()
	}
}

func (m *EmbedManager) handleSessionEvent(sess *embedSession, state, errMsg string, discCode int) bool {
	if sess == nil {
		return false
	}
	var (
		ev        EmbedStatusEvent
		shouldPub bool
		fwd       *LocalForwarder
		jh        *ssh.TargetHandle
	)

	m.mu.Lock()
	if !sess.closed {
		panelID := sess.info.PanelID
		if panelID == "" {
			if state == "disconnected" || state == "error" {
				sess.closed = true
				sess.openErr = errMsg
			}
		} else if cur, ok := m.sessions[panelID]; ok && cur == sess {
			sess.info.State = state
			sess.info.Error = errMsg
			sess.info.DisconnectCode = discCode
			ev = EmbedStatusEvent{
				PanelID:        panelID,
				HostID:         sess.info.HostID,
				State:          state,
				Error:          errMsg,
				DisconnectCode: discCode,
			}
			shouldPub = true
			if state == "disconnected" || state == "error" {
				fwd = sess.forwarder
				jh = sess.jumpHandle
				sess.forwarder = nil
				sess.jumpHandle = nil
			}
		}
	}
	m.mu.Unlock()

	if fwd != nil {
		_ = fwd.Close()
	}
	if jh != nil {
		jh.Release()
	}
	if shouldPub {
		m.broadcast(ev)
	}
	return shouldPub
}

func (m *EmbedManager) broadcast(ev EmbedStatusEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ch := range m.subs {
		select {
		case ch <- ev:
		default:
			// Drop stale consumer message rather than blocking Win32/STA event delivery.
		}
	}
}
