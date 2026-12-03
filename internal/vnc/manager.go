package vnc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"testbench/internal/ssh"
	"testbench/internal/store"
)

const (
	defaultUnattachedTTL = 30 * time.Second
	bridgeReadBufSize    = 64 * 1024
)

// SecretCipher decrypts stored VNC password credentials in memory.
type SecretCipher interface {
	Decrypt(blob []byte) ([]byte, error)
}

// CreateOptions holds parameters for initiating a backend-authenticated VNC session.
type CreateOptions struct {
	HostID      string
	PanelID     string
	VNCPassword string
	VNCUsername string
}

// SessionInfo describes an active or ready-to-attach VNC session.
type SessionInfo struct {
	SessionID     string `json:"session_id"`
	HostID        string `json:"host_id"`
	HostName      string `json:"host_name"`
	TargetAddr    string `json:"target_addr"`
	RFBVersion    string `json:"rfb_version"`
	SecurityType  string `json:"security_type"`
	Tunneled      bool   `json:"tunneled"`
	TunnelViaSSH  bool   `json:"tunnel_via_ssh"`
	JumpCount     int    `json:"jump_count"`
	SFTPAvailable bool   `json:"sftp_available"`
	StartedAt     string `json:"started_at"`
}

// Session represents a single authenticated RFB transport awaiting or attached to one WebSocket client.
type Session struct {
	Info SessionInfo

	mgr        *Manager
	conn       net.Conn
	sshHandle  *ssh.TargetHandle
	expire     *time.Timer
	mu         sync.Mutex
	attached   bool
	closed     bool
	closeOnce  sync.Once
}

// Close tears down the underlying RFB TCP/TLS connection and releases any pooled SSH handle.
func (s *Session) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		if s.expire != nil {
			s.expire.Stop()
			s.expire = nil
		}
		s.mu.Unlock()

		if s.conn != nil {
			err = s.conn.Close()
		}
		if s.sshHandle != nil {
			s.sshHandle.Release()
		}
		if s.mgr != nil {
			s.mgr.removeSession(s.Info.SessionID, s)
		}
	})
	return err
}

// Conn returns the authenticated remote RFB connection (positioned right before ClientInit).
func (s *Session) Conn() net.Conn {
	return s.conn
}

// WSBridgeConn abstracts binary WebSocket I/O for ServeLocalBridge so handlers and tests stay decoupled.
type WSBridgeConn interface {
	ReadBinary(ctx context.Context) ([]byte, error)
	WriteBinary(ctx context.Context, data []byte) error
}

// ServeLocalBridge performs the local RFB 3.8 SecurityType=None handshake with noVNC
// and then pumps raw RFB bytes bidirectionally between the WebSocket and the authenticated remote conn.
func (s *Session) ServeLocalBridge(ctx context.Context, ws WSBridgeConn) error {
	defer func() { _ = s.Close() }()

	if s.conn == nil {
		return errors.New("vnc session connection unavailable")
	}

	// Local RFB 3.8 SecurityType=None handshake with noVNC.
	if err := ws.WriteBinary(ctx, []byte("RFB 003.008\n")); err != nil {
		return fmt.Errorf("send local RFB version: %w", err)
	}

	var pending bytes.Buffer
	readExactFromWS := func(n int) ([]byte, error) {
		for pending.Len() < n {
			chunk, err := ws.ReadBinary(ctx)
			if err != nil {
				return nil, err
			}
			pending.Write(chunk)
		}
		out := make([]byte, n)
		_, _ = pending.Read(out)
		return out, nil
	}

	clientVer, err := readExactFromWS(12)
	if err != nil {
		return fmt.Errorf("read local RFB client version: %w", err)
	}
	if !bytes.HasPrefix(clientVer, []byte("RFB ")) {
		return fmt.Errorf("unexpected local RFB client version %q", string(clientVer))
	}

	// Offer single security type: None (1).
	if err := ws.WriteBinary(ctx, []byte{1, secTypeNone}); err != nil {
		return fmt.Errorf("send local RFB security types: %w", err)
	}
	chosen, err := readExactFromWS(1)
	if err != nil {
		return fmt.Errorf("read local RFB security choice: %w", err)
	}
	if chosen[0] != secTypeNone {
		return fmt.Errorf("unexpected local RFB security choice %d", chosen[0])
	}
	// SecurityResult = OK (0).
	if err := ws.WriteBinary(ctx, []byte{0, 0, 0, 0}); err != nil {
		return fmt.Errorf("send local RFB security result: %w", err)
	}

	// Forward any trailing bytes that arrived coalesced with the handshake (e.g. ClientInit).
	if pending.Len() > 0 {
		if _, err := writeAll(s.conn, pending.Bytes()); err != nil {
			return fmt.Errorf("forward coalesced RFB bytes: %w", err)
		}
		pending.Reset()
	}

	bridgeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	stopConn := context.AfterFunc(bridgeCtx, func() {
		_ = s.conn.Close()
	})
	defer stopConn()

	errCh := make(chan error, 2)

	// Remote RFB -> WebSocket.
	go func() {
		buf := make([]byte, bridgeReadBufSize)
		for {
			n, rerr := s.conn.Read(buf)
			if n > 0 {
				if werr := ws.WriteBinary(bridgeCtx, buf[:n]); werr != nil {
					cancel()
					errCh <- werr
					return
				}
			}
			if rerr != nil {
				cancel()
				if errors.Is(rerr, io.EOF) {
					errCh <- nil
				} else {
					errCh <- rerr
				}
				return
			}
		}
	}()

	// WebSocket -> Remote RFB.
	go func() {
		for {
			data, rerr := ws.ReadBinary(bridgeCtx)
			if rerr != nil {
				cancel()
				errCh <- rerr
				return
			}
			if len(data) == 0 {
				continue
			}
			if _, werr := writeAll(s.conn, data); werr != nil {
				cancel()
				errCh <- werr
				return
			}
		}
	}()

	firstErr := <-errCh
	cancel()
	_ = s.conn.Close()
	<-errCh
	return firstErr
}

// Manager creates, tracks, and tears down authenticated VNC sessions.
type Manager struct {
	store         *store.Store
	cipher        SecretCipher
	sshMgr        *ssh.ConnectionManager
	logger        *slog.Logger
	unattachedTTL time.Duration

	mu       sync.Mutex
	sessions map[string]*Session
}

// NewManager creates a VNC Session Manager.
func NewManager(st *store.Store, cipher SecretCipher, sshMgr *ssh.ConnectionManager, logger *slog.Logger) *Manager {
	return &Manager{
		store:         st,
		cipher:        cipher,
		sshMgr:        sshMgr,
		logger:        logger,
		unattachedTTL: defaultUnattachedTTL,
		sessions:      make(map[string]*Session),
	}
}

// SetUnattachedTTL overrides how long a created VNC session waits for its WebSocket attach before expiring.
func (m *Manager) SetUnattachedTTL(d time.Duration) {
	m.mu.Lock()
	m.unattachedTTL = d
	m.mu.Unlock()
}

// CreateSession dials the target VNC endpoint (via target SSH tunnel or direct/jump TCP),
// completes backend RFB authentication, and registers the session for one-shot WebSocket attachment.
func (m *Manager) CreateSession(ctx context.Context, opts CreateOptions) (SessionInfo, error) {
	if opts.HostID == "" {
		return SessionInfo{}, fmt.Errorf("%w: host_id is required", store.ErrInvalid)
	}
	chain, err := m.store.GetHostChain(ctx, opts.HostID)
	if err != nil {
		return SessionInfo{}, err
	}
	if len(chain) == 0 {
		return SessionInfo{}, fmt.Errorf("%w: empty host chain for %s", store.ErrInvalid, opts.HostID)
	}
	target := chain[len(chain)-1]
	if target.Protocol != store.ProtocolVNC {
		return SessionInfo{}, fmt.Errorf("%w: host %s uses %s protocol, not VNC", store.ErrInvalid, target.Name, target.Protocol)
	}

	vncOpts := target.VNCOptions
	if vncOpts == nil {
		vncOpts = &store.VNCOptions{}
	}
	tunnelViaSSH := target.EffectiveVNCTunnelViaSSH()
	ignoreTLSVerify := true
	if vncOpts.IgnoreTLSVerify != nil {
		ignoreTLSVerify = *vncOpts.IgnoreTLSVerify
	}

	password := opts.VNCPassword
	if password == "" && vncOpts.VNCCredentialID != "" {
		if m.cipher == nil {
			return SessionInfo{}, errors.New("cipher unavailable for VNC credential")
		}
		cs, err := m.store.GetCredentialSecret(ctx, vncOpts.VNCCredentialID)
		if err != nil {
			return SessionInfo{}, fmt.Errorf("load VNC credential: %w", err)
		}
		if len(cs.SecretEncrypted) > 0 {
			plain, err := m.cipher.Decrypt(cs.SecretEncrypted)
			if err != nil {
				return SessionInfo{}, fmt.Errorf("decrypt VNC password: %w", err)
			}
			password = string(plain)
		}
	}

	username := opts.VNCUsername
	if username == "" {
		username = vncOpts.VNCUsername
	}

	timeout := time.Duration(target.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	jumpCount := len(chain) - 1
	tunneled := tunnelViaSSH || jumpCount > 0

	var targetAddrLabel string
	if tunnelViaSSH {
		targetAddrLabel = fmt.Sprintf("127.0.0.1:%d (SSH -> %s:%d)", target.Port, target.Address, target.EffectiveSSHPort())
	} else {
		targetAddrLabel = net.JoinHostPort(target.Address, strconv.Itoa(target.Port))
	}

	dialAndHandshake := func(skipVeNCrypt bool) (net.Conn, *ssh.TargetHandle, *HandshakeResult, error) {
		rawConn, handle, dialErr := m.dialVNCTransport(ctx, chain, target, tunnelViaSSH, timeout)
		if dialErr != nil {
			return nil, nil, nil, dialErr
		}
		hsRes, hsErr := PerformRFBHandshake(ctx, rawConn, HandshakeOptions{
			Username:        username,
			Password:        password,
			IgnoreTLSVerify: ignoreTLSVerify,
			ServerName:      target.Address,
			Tunneled:        tunneled,
			SkipVeNCrypt:    skipVeNCrypt,
			Timeout:         max(timeout, 15*time.Second),
		})
		if hsErr != nil {
			_ = rawConn.Close()
			if handle != nil {
				handle.Release()
			}
			return nil, nil, nil, hsErr
		}
		return hsRes.Conn, handle, hsRes, nil
	}

	conn, sshHandle, hsRes, err := dialAndHandshake(false)
	if errors.Is(err, errRetryWithoutVeNCrypt) {
		conn, sshHandle, hsRes, err = dialAndHandshake(true)
	}
	if err != nil {
		return SessionInfo{}, err
	}

	sessionID := uuid.NewString()
	info := SessionInfo{
		SessionID:     sessionID,
		HostID:        target.ID,
		HostName:      target.Name,
		TargetAddr:    targetAddrLabel,
		RFBVersion:    hsRes.RFBVersion,
		SecurityType:  hsRes.SecurityType,
		Tunneled:      tunneled,
		TunnelViaSSH:  tunnelViaSSH,
		JumpCount:     jumpCount,
		SFTPAvailable: !target.DisableSFTP && target.SupportsSSH(),
		StartedAt:     time.Now().UTC().Format(time.RFC3339),
	}

	sess := &Session{
		Info:      info,
		mgr:       m,
		conn:      conn,
		sshHandle: sshHandle,
	}

	m.mu.Lock()
	ttl := m.unattachedTTL
	if ttl <= 0 {
		ttl = defaultUnattachedTTL
	}
	sess.mu.Lock()
	sess.expire = time.AfterFunc(ttl, func() {
		sess.mu.Lock()
		attached := sess.attached
		sess.mu.Unlock()
		if !attached {
			if m.logger != nil {
				m.logger.Debug("closing unattached expired vnc session", "session_id", sessionID, "host", target.Name)
			}
			_ = sess.Close()
		}
	})
	sess.mu.Unlock()
	m.sessions[sessionID] = sess
	m.mu.Unlock()

	return info, nil
}

func (m *Manager) dialVNCTransport(
	ctx context.Context,
	chain []store.SSHHost,
	target store.SSHHost,
	tunnelViaSSH bool,
	timeout time.Duration,
) (net.Conn, *ssh.TargetHandle, error) {
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if tunnelViaSSH {
		if m.sshMgr == nil {
			return nil, nil, errors.New("ssh manager unavailable for VNC SSH tunnel")
		}
		handle, err := m.sshMgr.AcquireTarget(ctx, target.ID, nil)
		if err != nil {
			return nil, nil, fmt.Errorf("建立目標 SSH 隧道失敗: %w", err)
		}
		vncLocalAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(target.Port))
		conn, err := handle.Client.DialContext(dialCtx, "tcp", vncLocalAddr)
		if err != nil {
			handle.Release()
			return nil, nil, fmt.Errorf("透過 SSH 連線遠端 VNC (%s) 失敗: %w", vncLocalAddr, err)
		}
		return conn, handle, nil
	}

	targetAddr := net.JoinHostPort(target.Address, strconv.Itoa(target.Port))
	if len(chain) > 1 {
		if m.sshMgr == nil {
			return nil, nil, errors.New("ssh manager unavailable for VNC jump chain")
		}
		handle, err := m.sshMgr.AcquireChain(ctx, chain[:len(chain)-1], nil)
		if err != nil {
			return nil, nil, fmt.Errorf("建立跳板機連線失敗: %w", err)
		}
		conn, err := handle.Client.DialContext(dialCtx, "tcp", targetAddr)
		if err != nil {
			handle.Release()
			return nil, nil, fmt.Errorf("經跳板機連線 VNC (%s) 失敗: %w", targetAddr, err)
		}
		return conn, handle, nil
	}

	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(dialCtx, "tcp", targetAddr)
	if err != nil {
		return nil, nil, fmt.Errorf("直連 VNC (%s) 失敗: %w", targetAddr, err)
	}
	return conn, nil, nil
}

// AcquireForAttach claims a created session once for WebSocket bridging.
func (m *Manager) AcquireForAttach(sessionID string) (*Session, error) {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok {
		return nil, store.ErrNotFound
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.closed {
		return nil, store.ErrNotFound
	}
	if sess.attached {
		return nil, fmt.Errorf("%w: vnc session already attached", store.ErrConflict)
	}
	sess.attached = true
	if sess.expire != nil {
		sess.expire.Stop()
		sess.expire = nil
	}
	return sess, nil
}

// Close closes a single VNC session by ID.
func (m *Manager) Close(sessionID string) error {
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	m.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	return sess.Close()
}

// CloseHost closes all active VNC sessions belonging to hostID.
func (m *Manager) CloseHost(hostID string) {
	m.mu.Lock()
	var targets []*Session
	for _, s := range m.sessions {
		if s.Info.HostID == hostID {
			targets = append(targets, s)
		}
	}
	m.mu.Unlock()

	for _, s := range targets {
		_ = s.Close()
	}
}

// CloseAll closes every VNC session during graceful shutdown or full backup replace.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	targets := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		targets = append(targets, s)
	}
	m.mu.Unlock()

	for _, s := range targets {
		_ = s.Close()
	}
}

func (m *Manager) removeSession(sessionID string, target *Session) {
	m.mu.Lock()
	if cur, ok := m.sessions[sessionID]; ok && cur == target {
		delete(m.sessions, sessionID)
	}
	m.mu.Unlock()
}
