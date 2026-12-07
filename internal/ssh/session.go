package ssh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"

	"testbench/internal/store"
)

// WSFrame represents a queued outbound WebSocket frame.
type WSFrame struct {
	Binary bool
	Data   []byte
}

// WSSubscriber receives live terminal output and status frames for an attached WebSocket.
type WSSubscriber struct {
	Send      chan WSFrame
	closeOnce sync.Once
	closed    chan struct{}
}

// NewWSSubscriber creates a subscriber with a bounded outbound queue.
func NewWSSubscriber() *WSSubscriber {
	return &WSSubscriber{
		Send:   make(chan WSFrame, 1024),
		closed: make(chan struct{}),
	}
}

// Done returns a channel closed when the subscriber has been evicted or closed.
func (w *WSSubscriber) Done() <-chan struct{} {
	return w.closed
}

// Close signals the subscriber writer loop to exit.
func (w *WSSubscriber) Close() {
	w.closeOnce.Do(func() {
		close(w.closed)
	})
}

func (w *WSSubscriber) trySend(frame WSFrame) bool {
	select {
	case <-w.closed:
		return false
	default:
	}
	select {
	case w.Send <- frame:
		return true
	case <-w.closed:
		return false
	default:
		// Drop/evict stalled WebSocket subscriber rather than blocking PTY I/O.
		w.Close()
		return false
	}
}

// SessionInfo is returned when creating a new interactive terminal session.
type SessionInfo struct {
	SessionID    string `json:"session_id"`
	HostID       string `json:"host_id"`
	Status       string `json:"status"`
	RemoteBanner string `json:"remote_banner"`
}

// DisconnectReason classifies why an SSH TerminalSession terminated.
type DisconnectReason string

const (
	ReasonCleanExit        DisconnectReason = "clean_exit"
	ReasonUserClosed       DisconnectReason = "user_closed"
	ReasonHostDeleted      DisconnectReason = "host_deleted"
	ReasonServerShutdown   DisconnectReason = "server_shutdown"
	ReasonDetachedExpired  DisconnectReason = "detached_expired"
	ReasonKeepaliveTimeout DisconnectReason = "keepalive_timeout"
	ReasonRemoteTerminated DisconnectReason = "remote_terminated"
	ReasonTransportClosed  DisconnectReason = "transport_closed"
)

// IsRetryableDisconnectReason reports whether an automatic reconnect is safe for reason.
func IsRetryableDisconnectReason(reason DisconnectReason) bool {
	switch reason {
	case ReasonKeepaliveTimeout, ReasonRemoteTerminated, ReasonTransportClosed:
		return true
	default:
		return false
	}
}

// ClassifyDialErrorCode returns a structured non-retryable error code for auth/2FA failures,
// or an empty string for transient transport/dial failures that can be retried automatically.
func ClassifyDialErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrAuthChallengeCanceled) {
		return "ssh_auth_canceled"
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unable to authenticate") ||
		strings.Contains(msg, "permission denied") ||
		strings.Contains(msg, "no supported methods remain") ||
		strings.Contains(msg, "decrypt") {
		return "ssh_auth_failed"
	}
	return ""
}

// TerminalSession represents a live PTY SSH session with a 64KB ring buffer and detach TTL.
type TerminalSession struct {
	ID           string
	HostID       string
	RemoteBanner string

	mgr       *SessionManager
	store     *store.Store
	logger    *slog.Logger
	handle    *TargetHandle
	sshSess   *ssh.Session
	stdin     io.WriteCloser
	ring      *RingBuffer
	detachTTL time.Duration

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu          sync.Mutex
	status      string
	activeSub   *WSSubscriber
	detachTimer *time.Timer
	closed      bool
}

// SessionManager owns active and detached TerminalSessions.
type SessionManager struct {
	store     *store.Store
	connMgr   *ConnectionManager
	detachTTL time.Duration
	logger    *slog.Logger

	mu       sync.RWMutex
	sessions map[string]*TerminalSession
}

// NewSessionManager creates a SessionManager.
func NewSessionManager(st *store.Store, connMgr *ConnectionManager, detachTTL time.Duration, logger *slog.Logger) *SessionManager {
	if detachTTL <= 0 {
		detachTTL = 60 * time.Second
	}
	return &SessionManager{
		store:     st,
		connMgr:   connMgr,
		detachTTL: detachTTL,
		logger:    logger,
		sessions:  make(map[string]*TerminalSession),
	}
}

// CreateSession dials the target host (reusing jump pool), starts an xterm-256color PTY shell,
// and registers the session for WebSocket attachment.
func (m *SessionManager) CreateSession(ctx context.Context, hostID string, cols, rows int) (SessionInfo, error) {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 40
	}

	host, err := m.store.GetHost(ctx, hostID)
	if err != nil {
		return SessionInfo{}, err
	}
	if host.Protocol == store.ProtocolRDP {
		return SessionInfo{}, fmt.Errorf("%w: host %s uses RDP protocol, not SSH", store.ErrInvalid, host.Name)
	}

	sessionID := uuid.NewString()
	if err := m.store.CreateSessionRecord(ctx, sessionID, hostID, "connecting"); err != nil {
		return SessionInfo{}, err
	}

	var (
		tsPtr     atomic.Pointer[TerminalSession]
		earlyMu   sync.Mutex
		earlyDisc string
		handle    *TargetHandle
		sshSess   *ssh.Session
	)
	for attempt := 0; attempt < 2; attempt++ {
		earlyMu.Lock()
		earlyDisc = ""
		earlyMu.Unlock()

		handle, err = m.connMgr.AcquireTarget(ctx, hostID, func(kaErr error) {
			if ts := tsPtr.Load(); ts != nil {
				ts.CloseWithReason(ReasonKeepaliveTimeout, kaErr.Error())
				return
			}
			earlyMu.Lock()
			earlyDisc = kaErr.Error()
			earlyMu.Unlock()
			if ts := tsPtr.Load(); ts != nil {
				ts.CloseWithReason(ReasonKeepaliveTimeout, kaErr.Error())
			}
		})
		if err != nil {
			if m.logger != nil {
				m.logger.Warn("create ssh session acquire failed", "host_id", hostID, "err", err)
			}
			_ = m.store.UpdateSessionStatus(context.Background(), sessionID, "error", "", err.Error(), true)
			return SessionInfo{}, err
		}

		sshSess, err = handle.Client.NewSession()
		if err == nil {
			break
		}
		wasFresh := handle.Fresh
		handle.Release()
		if !wasFresh && attempt == 0 && ctx.Err() == nil {
			m.connMgr.InvalidateHost(hostID)
			continue
		}
		if m.logger != nil {
			m.logger.Warn("create ssh session open failed", "host_id", hostID, "fresh", wasFresh, "err", err)
		}
		_ = m.store.UpdateSessionStatus(context.Background(), sessionID, "error", handle.RemoteBanner, err.Error(), true)
		return SessionInfo{}, fmt.Errorf("open ssh session: %w", err)
	}

	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sshSess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		_ = sshSess.Close()
		handle.Release()
		_ = m.store.UpdateSessionStatus(context.Background(), sessionID, "error", handle.RemoteBanner, err.Error(), true)
		return SessionInfo{}, fmt.Errorf("request pty: %w", err)
	}

	stdin, err := sshSess.StdinPipe()
	if err != nil {
		_ = sshSess.Close()
		handle.Release()
		_ = m.store.UpdateSessionStatus(context.Background(), sessionID, "error", handle.RemoteBanner, err.Error(), true)
		return SessionInfo{}, fmt.Errorf("stdin pipe: %w", err)
	}
	stdout, err := sshSess.StdoutPipe()
	if err != nil {
		_ = sshSess.Close()
		handle.Release()
		_ = m.store.UpdateSessionStatus(context.Background(), sessionID, "error", handle.RemoteBanner, err.Error(), true)
		return SessionInfo{}, fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := sshSess.StderrPipe()
	if err != nil {
		_ = sshSess.Close()
		handle.Release()
		_ = m.store.UpdateSessionStatus(context.Background(), sessionID, "error", handle.RemoteBanner, err.Error(), true)
		return SessionInfo{}, fmt.Errorf("stderr pipe: %w", err)
	}

	if err := sshSess.Shell(); err != nil {
		_ = sshSess.Close()
		handle.Release()
		_ = m.store.UpdateSessionStatus(context.Background(), sessionID, "error", handle.RemoteBanner, err.Error(), true)
		return SessionInfo{}, fmt.Errorf("start shell: %w", err)
	}

	sessCtx, cancel := context.WithCancel(context.Background())
	ts := &TerminalSession{
		ID:           sessionID,
		HostID:       hostID,
		RemoteBanner: handle.RemoteBanner,
		mgr:          m,
		store:        m.store,
		logger:       m.logger,
		handle:       handle,
		sshSess:      sshSess,
		stdin:        stdin,
		ring:         NewRingBuffer(DefaultRingBufferSize),
		detachTTL:    m.detachTTL,
		ctx:          sessCtx,
		cancel:       cancel,
		status:       "active",
	}
	tsPtr.Store(ts)

	earlyMu.Lock()
	discMsg := earlyDisc
	earlyMu.Unlock()
	if discMsg != "" {
		cancel()
		_ = stdin.Close()
		_ = sshSess.Close()
		handle.Release()
		_ = m.store.UpdateSessionStatus(context.Background(), sessionID, "error", handle.RemoteBanner, discMsg, true)
		return SessionInfo{}, fmt.Errorf("ssh connection disconnected: %s", discMsg)
	}

	ts.mu.Lock()
	if !ts.closed {
		ts.detachTimer = time.AfterFunc(ts.detachTTL, func() {
			ts.CloseWithReason(ReasonDetachedExpired, "detached session expired")
		})
	}
	ts.mu.Unlock()

	_ = m.store.UpdateSessionStatus(context.Background(), sessionID, "active", handle.RemoteBanner, "", false)

	m.mu.Lock()
	m.sessions[sessionID] = ts
	m.mu.Unlock()

	ts.startLoops(stdout, stderr)

	return SessionInfo{
		SessionID:    sessionID,
		HostID:       hostID,
		Status:       "active",
		RemoteBanner: handle.RemoteBanner,
	}, nil
}

// Get returns a live or detached TerminalSession by ID.
func (m *SessionManager) Get(sessionID string) (*TerminalSession, bool) {
	m.mu.RLock()
	ts, ok := m.sessions[sessionID]
	m.mu.RUnlock()
	return ts, ok
}

// Delete force-closes a session and releases its SSH resources immediately.
func (m *SessionManager) Delete(sessionID string) error {
	ts, ok := m.Get(sessionID)
	if !ok {
		return store.ErrNotFound
	}
	ts.CloseWithReason(ReasonUserClosed, "")
	return nil
}

// CloseHost closes all active or detached terminal sessions belonging to hostID.
func (m *SessionManager) CloseHost(hostID string) {
	if hostID == "" {
		return
	}
	m.mu.RLock()
	var list []*TerminalSession
	for _, ts := range m.sessions {
		if ts.HostID == hostID {
			list = append(list, ts)
		}
	}
	m.mu.RUnlock()

	for _, ts := range list {
		ts.CloseWithReason(ReasonHostDeleted, "host deleted or invalidated")
	}
}

// CloseAll closes all active or detached terminal sessions cleanly during shutdown.
func (m *SessionManager) CloseAll() {
	m.mu.RLock()
	list := make([]*TerminalSession, 0, len(m.sessions))
	for _, ts := range m.sessions {
		list = append(list, ts)
	}
	m.mu.RUnlock()

	for _, ts := range list {
		ts.CloseWithReason(ReasonServerShutdown, "server shutting down")
	}

	if len(list) == 0 {
		return
	}
	done := make(chan struct{})
	go func() {
		for _, ts := range list {
			ts.wg.Wait()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func (ts *TerminalSession) startLoops(stdout, stderr io.Reader) {
	ts.wg.Add(3)
	go ts.pumpOutput(stdout)
	go ts.pumpOutput(stderr)
	go ts.waitRemote()
}

func (ts *TerminalSession) pumpOutput(r io.Reader) {
	defer ts.wg.Done()
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])

			ts.mu.Lock()
			ts.ring.Write(chunk)
			sub := ts.activeSub
			if sub != nil {
				if !sub.trySend(WSFrame{Binary: true, Data: chunk}) {
					ts.activeSub = nil
				}
			}
			ts.mu.Unlock()
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && ts.ctx.Err() == nil && ts.logger != nil {
				ts.logger.Debug("pty stream ended", "session_id", ts.ID, "err", err)
			}
			return
		}
	}
}

func (ts *TerminalSession) waitRemote() {
	defer ts.wg.Done()
	err := ts.sshSess.Wait()
	if ts.ctx.Err() != nil {
		return
	}
	if err == nil {
		ts.CloseWithReason(ReasonCleanExit, "")
		return
	}
	var exitErr *ssh.ExitError
	if errors.As(err, &exitErr) {
		if exitErr.Signal() != "" {
			ts.CloseWithReason(ReasonRemoteTerminated, "remote shell exited: "+err.Error())
		} else {
			ts.CloseWithReason(ReasonCleanExit, "remote shell exited: "+err.Error())
		}
		return
	}
	ts.CloseWithReason(ReasonTransportClosed, "remote shell exited: "+err.Error())
}

// Attach binds a WebSocket subscriber atomically and returns the 64KB RingBuffer snapshot.
func (ts *TerminalSession) Attach(sub *WSSubscriber) ([]byte, error) {
	ts.mu.Lock()
	if ts.closed {
		ts.mu.Unlock()
		return nil, store.ErrNotFound
	}
	if ts.detachTimer != nil {
		ts.detachTimer.Stop()
		ts.detachTimer = nil
	}
	if ts.activeSub != nil && ts.activeSub != sub {
		ts.activeSub.Close()
	}

	replay := ts.ring.Snapshot()
	ts.activeSub = sub
	ts.status = "active"
	ts.mu.Unlock()

	dbCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = ts.store.UpdateSessionStatus(dbCtx, ts.ID, "active", "", "", false)

	return replay, nil
}

// Detach unbinds sub and transitions the session to detached with a retention timer.
func (ts *TerminalSession) Detach(sub *WSSubscriber) {
	ts.mu.Lock()
	if ts.closed || ts.activeSub != sub {
		ts.mu.Unlock()
		return
	}
	ts.activeSub = nil
	ts.status = "detached"
	if ts.detachTimer != nil {
		ts.detachTimer.Stop()
	}
	ts.detachTimer = time.AfterFunc(ts.detachTTL, func() {
		ts.CloseWithReason(ReasonDetachedExpired, "detached session expired")
	})
	ts.mu.Unlock()

	dbCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = ts.store.UpdateSessionStatus(dbCtx, ts.ID, "detached", "", "", false)
}

// WriteInput forwards client keystrokes or pasted UTF-8 bytes to the remote PTY stdin.
func (ts *TerminalSession) WriteInput(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	ts.mu.Lock()
	closed := ts.closed
	stdin := ts.stdin
	ts.mu.Unlock()
	if closed || stdin == nil {
		return errors.New("session closed")
	}
	_, err := stdin.Write(data)
	return err
}

// Resize updates the remote PTY window size.
func (ts *TerminalSession) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	ts.mu.Lock()
	closed := ts.closed
	sess := ts.sshSess
	ts.mu.Unlock()
	if closed || sess == nil {
		return errors.New("session closed")
	}
	return sess.WindowChange(rows, cols)
}

// Close tears down the SSH session, notifies any attached subscriber, releases jump refcounts,
// and records the final status in SQLite.
func (ts *TerminalSession) Close(errMsg string) {
	if errMsg != "" {
		ts.CloseWithReason(ReasonTransportClosed, errMsg)
		return
	}
	ts.CloseWithReason(ReasonCleanExit, "")
}

// CloseWithReason tears down the SSH session with an explicit disconnect reason so clients can
// decide whether automatic reconnection is appropriate.
func (ts *TerminalSession) CloseWithReason(reason DisconnectReason, errMsg string) {
	ts.mu.Lock()
	if ts.closed {
		ts.mu.Unlock()
		return
	}
	ts.closed = true
	if ts.detachTimer != nil {
		ts.detachTimer.Stop()
		ts.detachTimer = nil
	}
	sub := ts.activeSub
	ts.activeSub = nil
	finalState := "disconnected"
	if errMsg != "" {
		finalState = "error"
	}
	ts.status = finalState
	ts.mu.Unlock()

	if sub != nil {
		retryable := IsRetryableDisconnectReason(reason)
		if errMsg != "" {
			if payload, err := json.Marshal(map[string]any{
				"type":      "error",
				"message":   errMsg,
				"reason":    string(reason),
				"retryable": retryable,
			}); err == nil {
				sub.trySend(WSFrame{Binary: false, Data: payload})
			}
		} else {
			if payload, err := json.Marshal(map[string]any{
				"type":      "status",
				"state":     "disconnected",
				"reason":    string(reason),
				"retryable": retryable,
			}); err == nil {
				sub.trySend(WSFrame{Binary: false, Data: payload})
			}
		}
		// Give writer a brief moment to flush final frame before closing signal.
		time.AfterFunc(150*time.Millisecond, sub.Close)
	}

	ts.cancel()
	if ts.stdin != nil {
		_ = ts.stdin.Close()
	}
	if ts.sshSess != nil {
		_ = ts.sshSess.Close()
	}
	ts.handle.Release()

	ts.mgr.mu.Lock()
	delete(ts.mgr.sessions, ts.ID)
	ts.mgr.mu.Unlock()

	dbCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = ts.store.UpdateSessionStatus(dbCtx, ts.ID, finalState, "", errMsg, true)
}
