package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"testbench/internal/crypto"
	"testbench/internal/store"
)

const (
	keepaliveMaxFailures = 3
	// DefaultJumpIdleTTL retains idle jump connections briefly so 2FA jumpers
	// do not re-prompt immediately after closing the last tab.
	DefaultJumpIdleTTL = 10 * time.Minute
)

// TestResult describes the outcome of a single-shot host connectivity test.
type TestResult struct {
	Reachable    bool   `json:"reachable"`
	DialMS       int64  `json:"dial_ms"`
	ServerBanner string `json:"server_banner"`
	Error        string `json:"error"`
}

// TargetHandle represents an acquired target *ssh.Client and its shared pool reference.
type TargetHandle struct {
	Client       *ssh.Client
	Host         store.SSHHost
	RemoteBanner string
	Fresh        bool
	Shared       bool

	mgr        *ConnectionManager
	conn       *pooledConn
	listenerID uint64
	releaseMu  sync.Mutex
	released   bool
}

// Release releases this handle's reference to the pooled target SSH client and jump chain.
func (h *TargetHandle) Release() {
	h.releaseMu.Lock()
	if h.released {
		h.releaseMu.Unlock()
		return
	}
	h.released = true
	h.releaseMu.Unlock()

	if h.mgr != nil && h.conn != nil {
		h.mgr.releaseConn(h.conn, h.listenerID)
	}
}

// ChainHostIDs returns all host IDs along this handle's SSH jump chain (including the target).
func (h *TargetHandle) ChainHostIDs() []string {
	if h == nil || h.conn == nil || h.conn.key == "" {
		return nil
	}
	return strings.Split(h.conn.key, "->")
}

// IsConnClosed reports whether the underlying SSH transport has already closed.
func (h *TargetHandle) IsConnClosed() bool {
	if h == nil || h.conn == nil || h.conn.connClosed == nil {
		return false
	}
	select {
	case <-h.conn.connClosed:
		return true
	default:
		return false
	}
}

type pooledConn struct {
	key               string
	host              store.SSHHost
	credID            string
	client            *ssh.Client
	remoteBanner      string
	parent            *pooledConn
	refCount          int
	keepWarm          bool
	stopKA            context.CancelFunc
	idleTimer         *time.Timer
	dead              atomic.Bool
	connClosed        chan struct{}
	claimFresh        *atomic.Bool
	listeners         map[uint64]func(error)
	closeOnce         sync.Once
	releaseParentOnce sync.Once
}

func (pc *pooledConn) isClosed() bool {
	if pc.connClosed == nil {
		return false
	}
	select {
	case <-pc.connClosed:
		return true
	default:
		return false
	}
}

func (pc *pooledConn) usesCredential(credID string) bool {
	for cur := pc; cur != nil; cur = cur.parent {
		if cur.credID == credID {
			return true
		}
	}
	return false
}

func (pc *pooledConn) closeResources() {
	pc.closeOnce.Do(func() {
		pc.dead.Store(true)
		if pc.stopKA != nil {
			pc.stopKA()
		}
		if pc.client != nil {
			_ = pc.client.Close()
		}
	})
}

type connDialCall struct {
	done        chan struct{}
	err         error
	dialCtx     context.Context
	dialCancel  context.CancelFunc
	waiters     int
	invalidated bool
	credIDs     []string
	winnerTaken atomic.Bool
}

// ConnectionManager manages explicit jump chain dialing, unified path-prefix refcounted
// connection reuse (including direct jump hosts), keepalive heartbeats, and diagnostics.
type ConnectionManager struct {
	store       *store.Store
	cipher      *crypto.Cipher
	logger      *slog.Logger
	challenges  *AuthChallengeManager
	jumpIdleTTL time.Duration

	mu             sync.Mutex
	conns          map[string]*pooledConn
	inflight       map[string]*connDialCall
	lastTOTPStep   map[string]int64
	hostEpoch      map[string]uint64
	credEpoch      map[string]uint64
	closeEpoch     uint64
	nextListenerID uint64
	activeClosers  int
	closersDone    chan struct{}
}

func (m *ConnectionManager) beginCloserLocked() {
	if m.activeClosers == 0 {
		m.closersDone = make(chan struct{})
	}
	m.activeClosers++
}

func (m *ConnectionManager) finishCloser() {
	m.mu.Lock()
	m.activeClosers--
	if m.activeClosers == 0 && m.closersDone != nil {
		close(m.closersDone)
		m.closersDone = nil
	}
	m.mu.Unlock()
}

// NewConnectionManager constructs a ConnectionManager.
func NewConnectionManager(st *store.Store, cipher *crypto.Cipher, logger *slog.Logger) *ConnectionManager {
	return &ConnectionManager{
		store:        st,
		cipher:       cipher,
		logger:       logger,
		challenges:   NewAuthChallengeManager(),
		jumpIdleTTL:  DefaultJumpIdleTTL,
		conns:        make(map[string]*pooledConn),
		inflight:     make(map[string]*connDialCall),
		lastTOTPStep: make(map[string]int64),
		hostEpoch:    make(map[string]uint64),
		credEpoch:    make(map[string]uint64),
	}
}

// totpReplayKey scopes TOTP step tracking to the target jump account rather
// than only the credential. Different servers sharing one TOTP credential may
// legitimately accept the same code within one 30s window, while replaying a
// code against the same server/account must still wait for a fresh window.
func totpReplayKey(hop store.SSHHost) string {
	address := strings.ToLower(strings.TrimSpace(hop.Address))
	if address == "" {
		address = hop.ID
	}
	return fmt.Sprintf("%s:%d|%s", address, hop.EffectiveSSHPort(), strings.TrimSpace(hop.Username))
}

func (m *ConnectionManager) reserveTOTPStep(ctx context.Context, key string, extendDeadline func(time.Duration)) (time.Time, error) {
	for {
		now := time.Now()
		step := now.Unix() / 30
		nextStepAt := time.Unix((step+1)*30, 0)
		remaining := time.Until(nextStepAt)

		m.mu.Lock()
		last, hasLast := m.lastTOTPStep[key]
		// Avoid sending a code in the final 1.5s of a 30s window, which frequently expires
		// in transit or under slight clock skew and triggers an unwanted manual OTP prompt.
		if (!hasLast || step > last) && remaining > 1500*time.Millisecond {
			m.lastTOTPStep[key] = step
			m.mu.Unlock()
			return now, nil
		}
		targetStep := step + 1
		if hasLast && last+1 > targetStep {
			targetStep = last + 1
		}
		waitUntil := time.Unix(targetStep*30, 0).Add(500 * time.Millisecond)
		m.mu.Unlock()

		wait := time.Until(waitUntil)
		if wait <= 0 {
			wait = 100 * time.Millisecond
		}
		if extendDeadline != nil {
			extendDeadline(wait + 30*time.Second)
		}
		if m.logger != nil {
			m.logger.Info("waiting for fresh TOTP window to avoid boundary/replay rejection", "key", key, "wait_ms", wait.Milliseconds())
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return time.Time{}, ctx.Err()
		case <-timer.C:
		}
	}
}

// Challenges returns the interactive 2FA challenge broker for this ConnectionManager.
func (m *ConnectionManager) Challenges() *AuthChallengeManager {
	return m.challenges
}

// SetJumpIdleTTL overrides how long idle jump/2FA connections remain pooled after refCount hits 0.
func (m *ConnectionManager) SetJumpIdleTTL(d time.Duration) {
	m.mu.Lock()
	m.jumpIdleTTL = d
	m.mu.Unlock()
}

// IsHostSFTPDisabled reports whether SFTP auto-connect is disabled for hostID.
func (m *ConnectionManager) IsHostSFTPDisabled(ctx context.Context, hostID string) (bool, error) {
	h, err := m.store.GetHost(ctx, hostID)
	if err != nil {
		return false, err
	}
	return h.DisableSFTP, nil
}

// TestConnection dials the host's jump chain and verifies SSH handshake, RDP TCP, or VNC RFB reachability.
func (m *ConnectionManager) TestConnection(ctx context.Context, hostID string) (TestResult, error) {
	chain, err := m.store.GetHostChain(ctx, hostID)
	if err != nil {
		return TestResult{}, err
	}
	if len(chain) == 0 {
		return TestResult{}, fmt.Errorf("empty host chain for %s", hostID)
	}

	target := chain[len(chain)-1]
	sshHops := chain
	switch target.Protocol {
	case store.ProtocolRDP:
		sshHops = chain[:len(chain)-1]
	case store.ProtocolVNC:
		if !target.EffectiveVNCTunnelViaSSH() {
			sshHops = chain[:len(chain)-1]
		}
	}

	start := time.Now()
	clients := make([]*ssh.Client, 0, len(sshHops)+1)
	defer func() {
		for i := len(clients) - 1; i >= 0; i-- {
			_ = clients[i].Close()
		}
	}()

	var bastion *ssh.Client
	for i, hop := range sshHops {
		h := hop
		client, err := dialSingleHop(ctx, bastion, h, func(authCtx context.Context, extendDeadline func(time.Duration)) ([]ssh.AuthMethod, error) {
			return m.buildAuthMethods(authCtx, h, extendDeadline, nil)
		})
		if err != nil {
			return TestResult{
				Reachable: false,
				DialMS:    time.Since(start).Milliseconds(),
				Error:     fmt.Sprintf("hop %d (%s): %v", i+1, hop.Name, err),
			}, nil
		}
		clients = append(clients, client)
		bastion = client
	}

	if target.Protocol == store.ProtocolRDP {
		timeout := time.Duration(target.TimeoutSec) * time.Second
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		targetAddr := net.JoinHostPort(target.Address, strconv.Itoa(target.Port))
		conn, err := dialTCP(ctx, bastion, targetAddr, timeout)
		if err != nil {
			return TestResult{
				Reachable: false,
				DialMS:    time.Since(start).Milliseconds(),
				Error:     fmt.Sprintf("RDP 連線失敗 (%s): %v", targetAddr, err),
			}, nil
		}
		_ = conn.Close()

		if !target.DisableSFTP && target.SupportsSFTP() {
			sshTarget := resolveSFTPHop(target)
			targetSSH, err := dialSingleHop(ctx, bastion, sshTarget, func(authCtx context.Context, extendDeadline func(time.Duration)) ([]ssh.AuthMethod, error) {
				return m.buildAuthMethods(authCtx, sshTarget, extendDeadline, nil)
			})
			if err != nil {
				return TestResult{
					Reachable: false,
					DialMS:    time.Since(start).Milliseconds(),
					Error:     fmt.Sprintf("RDP 連線正常，但 SSH/SFTP 連線失敗 (%s:%d): %v", sshTarget.Address, sshTarget.EffectiveSSHPort(), err),
				}, nil
			}
			clients = append(clients, targetSSH)
			return TestResult{
				Reachable:    true,
				DialMS:       time.Since(start).Milliseconds(),
				ServerBanner: fmt.Sprintf("RDP TCP reachable | %s", string(targetSSH.ServerVersion())),
				Error:        "",
			}, nil
		}

		return TestResult{
			Reachable:    true,
			DialMS:       time.Since(start).Milliseconds(),
			ServerBanner: "RDP TCP reachable",
			Error:        "",
		}, nil
	}

	if target.Protocol == store.ProtocolVNC {
		timeout := time.Duration(target.TimeoutSec) * time.Second
		if timeout <= 0 {
			timeout = 10 * time.Second
		}
		sshBanner := ""
		vncAddr := net.JoinHostPort(target.Address, strconv.Itoa(target.Port))
		if target.EffectiveVNCTunnelViaSSH() {
			if bastion != nil {
				sshBanner = string(bastion.ServerVersion())
			}
			vncAddr = net.JoinHostPort("127.0.0.1", strconv.Itoa(target.Port))
		} else if !target.DisableSFTP && target.SupportsSSH() {
			// Verify target SSH reachability for SFTP as well when VNC connects directly.
			targetSSH, err := dialSingleHop(ctx, bastion, target, func(authCtx context.Context, extendDeadline func(time.Duration)) ([]ssh.AuthMethod, error) {
				return m.buildAuthMethods(authCtx, target, extendDeadline, nil)
			})
			if err != nil {
				return TestResult{
					Reachable: false,
					DialMS:    time.Since(start).Milliseconds(),
					Error:     fmt.Sprintf("SSH/SFTP 連線失敗 (%s:%d): %v", target.Address, target.EffectiveSSHPort(), err),
				}, nil
			}
			clients = append(clients, targetSSH)
			sshBanner = string(targetSSH.ServerVersion())
		}

		rfbBanner, err := probeVNCBanner(ctx, bastion, vncAddr, timeout)
		if err != nil {
			prefix := "VNC 連線失敗"
			if sshBanner != "" {
				prefix = "SSH 連線正常，但無法連線至 VNC 埠"
			}
			return TestResult{
				Reachable: false,
				DialMS:    time.Since(start).Milliseconds(),
				Error:     fmt.Sprintf("%s (%s): %v", prefix, vncAddr, err),
			}, nil
		}

		combinedBanner := rfbBanner
		if sshBanner != "" {
			combinedBanner = fmt.Sprintf("%s | %s", rfbBanner, sshBanner)
		}
		return TestResult{
			Reachable:    true,
			DialMS:       time.Since(start).Milliseconds(),
			ServerBanner: combinedBanner,
			Error:        "",
		}, nil
	}

	banner := ""
	if bastion != nil {
		banner = string(bastion.ServerVersion())
	}

	return TestResult{
		Reachable:    true,
		DialMS:       time.Since(start).Milliseconds(),
		ServerBanner: banner,
		Error:        "",
	}, nil
}

func probeVNCBanner(ctx context.Context, bastion *ssh.Client, targetAddr string, timeout time.Duration) (string, error) {
	conn, err := dialTCP(ctx, bastion, targetAddr, timeout)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 12)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return "", fmt.Errorf("read RFB banner: %w", err)
	}
	banner := strings.TrimSpace(string(buf))
	if !strings.HasPrefix(banner, "RFB ") {
		return "", fmt.Errorf("unexpected banner %q (not an RFB/VNC server)", banner)
	}
	return banner, nil
}

// AcquireTarget acquires a pooled target *ssh.Client along the host's explicit jump chain.
// Direct connections to a jump host and jump-chain prefixes share the same pool entry so
// connecting directly to a 2FA jumper is seamlessly reused by subsequent routed hosts.
func (m *ConnectionManager) AcquireTarget(ctx context.Context, hostID string, onDisconnect func(error)) (*TargetHandle, error) {
	chain, err := m.store.GetHostChain(ctx, hostID)
	if err != nil {
		return nil, err
	}
	if len(chain) == 0 {
		return nil, fmt.Errorf("empty host chain for %s", hostID)
	}
	target := chain[len(chain)-1]
	if target.Protocol == store.ProtocolRDP {
		return nil, fmt.Errorf("%w: host %s uses RDP protocol, not SSH", store.ErrInvalid, target.Name)
	}
	if !target.SupportsSSH() {
		return nil, fmt.Errorf("%w: host %s does not have SSH credentials configured", store.ErrInvalid, target.Name)
	}
	return m.acquireChain(ctx, chain, false, onDisconnect)
}

func resolveSFTPHop(target store.SSHHost) store.SSHHost {
	if target.Protocol != store.ProtocolRDP {
		return target
	}
	resolved := target
	resolved.Port = target.EffectiveSSHPort()
	resolved.Username = target.EffectiveSFTPUsername()
	resolved.CredentialID = target.EffectiveSFTPCredentialID()
	return resolved
}

// AcquireSFTPTarget acquires a pooled target *ssh.Client for SFTP operations along the host's
// explicit jump chain. It supports SSH hosts, VNC hosts with SSH credentials, and Linux xRDP hosts
// with effective SSH authentication when SFTP is not disabled.
func (m *ConnectionManager) AcquireSFTPTarget(ctx context.Context, hostID string, onDisconnect func(error)) (*TargetHandle, error) {
	chain, err := m.store.GetHostChain(ctx, hostID)
	if err != nil {
		return nil, err
	}
	if len(chain) == 0 {
		return nil, fmt.Errorf("empty host chain for %s", hostID)
	}
	target := chain[len(chain)-1]
	if target.DisableSFTP {
		return nil, fmt.Errorf("%w: disabled in host settings", ErrSFTPUnsupported)
	}
	if !target.SupportsSFTP() {
		if target.Protocol == store.ProtocolRDP {
			if target.RDPOptions == nil || target.RDPOptions.ServerType != store.RDPServerXRDP {
				return nil, fmt.Errorf("%w: Windows RDP host %s does not support SFTP", ErrSFTPUnsupported, target.Name)
			}
			return nil, fmt.Errorf("%w: xRDP host %s does not have SSH credentials configured", ErrSFTPUnsupported, target.Name)
		}
		return nil, fmt.Errorf("%w: host %s does not have SSH credentials configured", ErrSFTPUnsupported, target.Name)
	}
	chain[len(chain)-1] = resolveSFTPHop(target)
	return m.acquireChain(ctx, chain, false, onDisconnect)
}

// AcquireChain acquires a pooled *ssh.Client across an arbitrary ordered hop slice [Jump1, ..., Last],
// keeping every hop (including the last) eligible for jump-pool reuse.
func (m *ConnectionManager) AcquireChain(ctx context.Context, hops []store.SSHHost, onDisconnect func(error)) (*TargetHandle, error) {
	if len(hops) == 0 {
		return nil, fmt.Errorf("%w: empty SSH hop chain", store.ErrInvalid)
	}
	return m.acquireChain(ctx, hops, true, onDisconnect)
}

func (m *ConnectionManager) acquireChain(ctx context.Context, chain []store.SSHHost, keepLastWarm bool, onDisconnect func(error)) (*TargetHandle, error) {
	var parent *pooledConn
	var prefixParts []string

	for i, hop := range chain {
		prefixParts = append(prefixParts, hop.ID)
		key := strings.Join(prefixParts, "->")
		isLast := i == len(chain)-1

		var listener func(error)
		if isLast {
			listener = onDisconnect
		}

		asJump := !isLast || keepLastWarm
		next, fresh, shared, lid, err := m.acquireConn(ctx, key, parent, hop, asJump, listener)
		if err != nil {
			if parent != nil {
				m.releaseConn(parent, 0)
			}
			if !isLast {
				return nil, fmt.Errorf("dial jump %s (%s): %w", hop.Name, hop.Address, err)
			}
			return nil, fmt.Errorf("dial target %s (%s): %w", hop.Name, hop.Address, err)
		}

		if isLast {
			return &TargetHandle{
				Client:       next.client,
				Host:         next.host,
				RemoteBanner: next.remoteBanner,
				Fresh:        fresh,
				Shared:       shared,
				mgr:          m,
				conn:         next,
				listenerID:   lid,
			}, nil
		}
		parent = next
	}

	return nil, errors.New("empty SSH hop chain")
}

func (m *ConnectionManager) acquireConn(
	ctx context.Context,
	key string,
	parent *pooledConn,
	hop store.SSHHost,
	asJump bool,
	onDisconnect func(error),
) (*pooledConn, bool, bool, uint64, error) {
	for {
		m.mu.Lock()
		if pc, ok := m.conns[key]; ok {
			if !pc.dead.Load() && !pc.isClosed() {
				pc.refCount++
				if asJump {
					pc.keepWarm = true
				}
				if pc.idleTimer != nil {
					pc.idleTimer.Stop()
					pc.idleTimer = nil
				}
				shared := pc.refCount > 1
				fresh := false
				if pc.claimFresh != nil && !pc.claimFresh.Swap(true) {
					fresh = true
					shared = false
				}
				var lid uint64
				if onDisconnect != nil {
					m.nextListenerID++
					lid = m.nextListenerID
					pc.listeners[lid] = onDisconnect
				}
				m.mu.Unlock()

				// The cached child already holds its own reference on pc.parent.
				if parent != nil {
					m.releaseConn(parent, 0)
				}
				return pc, fresh, shared, lid, nil
			}
			if pc.idleTimer != nil {
				pc.idleTimer.Stop()
				pc.idleTimer = nil
			}
			delete(m.conns, key)
		}

		call, pending := m.inflight[key]
		if pending {
			call.waiters++
			m.mu.Unlock()
		} else {
			dialCtx, dialCancel := context.WithCancel(context.Background())
			var credIDs []string
			if hop.CredentialID != "" {
				credIDs = append(credIDs, hop.CredentialID)
			}
			for cur := parent; cur != nil; cur = cur.parent {
				if cur.credID != "" && !slices.Contains(credIDs, cur.credID) {
					credIDs = append(credIDs, cur.credID)
				}
			}
			call = &connDialCall{
				done:       make(chan struct{}),
				dialCtx:    dialCtx,
				dialCancel: dialCancel,
				waiters:    1,
				credIDs:    credIDs,
			}
			m.inflight[key] = call

			startCloseEpoch := m.closeEpoch
			startHostEpoch := m.hostEpoch[hop.ID]
			var startCredEpoch uint64
			if hop.CredentialID != "" {
				startCredEpoch = m.credEpoch[hop.CredentialID]
			}
			var dialParent *pooledConn
			if parent != nil {
				parent.refCount++
				dialParent = parent
			}
			m.mu.Unlock()

			go m.runDialCall(call, key, dialParent, hop, asJump, startCloseEpoch, startHostEpoch, startCredEpoch)
		}

		select {
		case <-call.done:
			if call.err != nil {
				return nil, false, false, 0, call.err
			}
			continue
		case <-ctx.Done():
			m.mu.Lock()
			if call.waiters > 0 {
				call.waiters--
			}
			if call.waiters == 0 {
				if cur, ok := m.inflight[key]; ok && cur == call {
					delete(m.inflight, key)
				}
				call.invalidated = true
				call.dialCancel()
			}
			m.mu.Unlock()
			return nil, false, false, 0, ctx.Err()
		}
	}
}

func (m *ConnectionManager) runDialCall(
	call *connDialCall,
	key string,
	dialParent *pooledConn,
	hop store.SSHHost,
	asJump bool,
	startCloseEpoch, startHostEpoch, startCredEpoch uint64,
) {
	defer call.dialCancel()

	var bastion *ssh.Client
	if dialParent != nil {
		bastion = dialParent.client
	}

	var used2FA atomic.Bool
	client, err := dialSingleHop(call.dialCtx, bastion, hop, func(authCtx context.Context, extendDeadline func(time.Duration)) ([]ssh.AuthMethod, error) {
		return m.buildAuthMethods(authCtx, hop, extendDeadline, func() {
			used2FA.Store(true)
		})
	})

	if err != nil {
		m.mu.Lock()
		if cur, ok := m.inflight[key]; ok && cur == call {
			delete(m.inflight, key)
		}
		m.mu.Unlock()
		if dialParent != nil {
			m.releaseConn(dialParent, 0)
		}
		call.err = err
		close(call.done)
		return
	}

	m.mu.Lock()
	invalidated := call.invalidated ||
		call.waiters == 0 ||
		m.closeEpoch != startCloseEpoch ||
		m.hostEpoch[hop.ID] != startHostEpoch ||
		(hop.CredentialID != "" && m.credEpoch[hop.CredentialID] != startCredEpoch) ||
		(dialParent != nil && dialParent.dead.Load())
	if invalidated {
		if cur, ok := m.inflight[key]; ok && cur == call {
			delete(m.inflight, key)
		}
		m.mu.Unlock()
		_ = client.Close()
		if dialParent != nil {
			m.releaseConn(dialParent, 0)
		}
		call.err = errors.New("ssh connection closed or invalidated during dial")
		close(call.done)
		return
	}

	kaCtx, stopKA := context.WithCancel(context.Background())
	connClosed := make(chan struct{})
	created := &pooledConn{
		key:          key,
		host:         hop,
		credID:       hop.CredentialID,
		client:       client,
		remoteBanner: string(client.ServerVersion()),
		parent:       dialParent,
		refCount:     0,
		keepWarm:     asJump || used2FA.Load(),
		stopKA:       stopKA,
		connClosed:   connClosed,
		claimFresh:   &call.winnerTaken,
		listeners:    make(map[uint64]func(error)),
	}
	go func() {
		waitErr := client.Wait()
		close(connClosed)
		if !created.dead.Swap(true) {
			if m.logger != nil {
				m.logger.Warn("ssh transport closed", "key", key, "host", hop.Name, "err", waitErr)
			}
			if waitErr == nil {
				waitErr = io.EOF
			}
			m.evictDeadConn(created, waitErr)
		}
	}()

	// Arm a short grace timer in case all waiting callers cancel right as dial finishes.
	graceTTL := 5 * time.Second
	if created.keepWarm && m.jumpIdleTTL > graceTTL {
		graceTTL = m.jumpIdleTTL
	}
	m.armIdleTimerLocked(created, graceTTL)

	m.conns[key] = created
	if cur, ok := m.inflight[key]; ok && cur == call {
		delete(m.inflight, key)
	}
	m.mu.Unlock()

	close(call.done)

	if hop.KeepaliveSec > 0 {
		go m.runKeepaliveLoop(kaCtx, client, time.Duration(hop.KeepaliveSec)*time.Second, func(kaErr error) {
			if m.logger != nil {
				m.logger.Warn("ssh keepalive failed", "key", key, "host", hop.Name, "err", kaErr)
			}
			created.dead.Store(true)
			m.evictDeadConn(created, kaErr)
		})
	}
}

func (m *ConnectionManager) evictDeadConn(pc *pooledConn, reasonErr error) {
	if pc == nil {
		return
	}
	var parentToRelease *pooledConn

	m.mu.Lock()
	if cur, exists := m.conns[pc.key]; exists && cur == pc {
		delete(m.conns, pc.key)
	}
	if pc.idleTimer != nil {
		pc.idleTimer.Stop()
		pc.idleTimer = nil
	}
	listeners := make([]func(error), 0, len(pc.listeners))
	for _, fn := range pc.listeners {
		if fn != nil {
			listeners = append(listeners, fn)
		}
	}
	clear(pc.listeners)
	if pc.refCount <= 0 {
		pc.releaseParentOnce.Do(func() {
			parentToRelease = pc.parent
		})
	}
	m.mu.Unlock()

	pc.closeResources()
	if parentToRelease != nil {
		m.releaseConn(parentToRelease, 0)
	}
	for _, fn := range listeners {
		fn(reasonErr)
	}
}

func (m *ConnectionManager) armIdleTimerLocked(entry *pooledConn, ttl time.Duration) {
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(ttl, func() {
		var toClose *pooledConn
		var parentToRelease *pooledConn

		m.mu.Lock()
		if entry.idleTimer == timer && entry.refCount <= 0 {
			if c, ok := m.conns[entry.key]; ok && c == entry {
				delete(m.conns, entry.key)
			}
			entry.idleTimer = nil
			toClose = entry
			entry.releaseParentOnce.Do(func() {
				parentToRelease = entry.parent
			})
		}
		m.mu.Unlock()

		if toClose != nil {
			toClose.closeResources()
		}
		if parentToRelease != nil {
			m.releaseConn(parentToRelease, 0)
		}
	})
	entry.idleTimer = timer
}

func (m *ConnectionManager) releaseConn(pc *pooledConn, listenerID uint64) {
	curr := pc
	currLid := listenerID

	for curr != nil {
		var closeEntry *pooledConn
		var nextParent *pooledConn

		m.mu.Lock()
		if currLid != 0 {
			delete(curr.listeners, currLid)
		}
		curr.refCount--
		if curr.refCount > 0 {
			m.mu.Unlock()
			return
		}

		curInMap, pooled := m.conns[curr.key]
		if curr.keepWarm && m.jumpIdleTTL > 0 && pooled && curInMap == curr && !curr.dead.Load() {
			m.armIdleTimerLocked(curr, m.jumpIdleTTL)
			m.mu.Unlock()
			return
		}

		if pooled && curInMap == curr {
			delete(m.conns, curr.key)
		}
		if curr.idleTimer != nil {
			curr.idleTimer.Stop()
			curr.idleTimer = nil
		}
		closeEntry = curr
		curr.releaseParentOnce.Do(func() {
			nextParent = curr.parent
		})
		m.mu.Unlock()

		closeEntry.closeResources()
		curr = nextParent
		currLid = 0
	}
}

// InvalidateHost marks pooled connections involving hostID dead and removes them from the pool.
// Idle entries are closed immediately; active handles finish until released.
func (m *ConnectionManager) InvalidateHost(hostID string) {
	if hostID == "" {
		return
	}
	var toClose []*pooledConn
	var parents []*pooledConn

	m.mu.Lock()
	m.hostEpoch[hostID]++
	for k, call := range m.inflight {
		if keyContainsSegment(k, hostID) {
			call.invalidated = true
			call.dialCancel()
		}
	}
	for k, pc := range m.conns {
		if keyContainsSegment(k, hostID) {
			pc.dead.Store(true)
			if pc.idleTimer != nil {
				pc.idleTimer.Stop()
				pc.idleTimer = nil
			}
			delete(m.conns, k)
			if pc.refCount <= 0 {
				toClose = append(toClose, pc)
				pc.releaseParentOnce.Do(func() {
					if pc.parent != nil {
						parents = append(parents, pc.parent)
					}
				})
			}
		}
	}
	hasWork := len(toClose) > 0 || len(parents) > 0
	if hasWork {
		m.beginCloserLocked()
	}
	m.mu.Unlock()

	if hasWork {
		go func(conns []*pooledConn, rels []*pooledConn) {
			defer m.finishCloser()
			for _, pc := range conns {
				pc.closeResources()
			}
			for _, p := range rels {
				m.releaseConn(p, 0)
			}
		}(toClose, parents)
	}
}

// InvalidateByCredential marks pooled connections whose chain uses credID dead and removes them from the pool.
func (m *ConnectionManager) InvalidateByCredential(credID string) {
	if credID == "" {
		return
	}
	var toClose []*pooledConn
	var parents []*pooledConn

	m.mu.Lock()
	m.credEpoch[credID]++
	for _, call := range m.inflight {
		if slices.Contains(call.credIDs, credID) {
			call.invalidated = true
			call.dialCancel()
		}
	}
	for k, pc := range m.conns {
		if pc.usesCredential(credID) {
			pc.dead.Store(true)
			if pc.idleTimer != nil {
				pc.idleTimer.Stop()
				pc.idleTimer = nil
			}
			delete(m.conns, k)
			if pc.refCount <= 0 {
				toClose = append(toClose, pc)
				pc.releaseParentOnce.Do(func() {
					if pc.parent != nil {
						parents = append(parents, pc.parent)
					}
				})
			}
		}
	}
	hasWork := len(toClose) > 0 || len(parents) > 0
	if hasWork {
		m.beginCloserLocked()
	}
	m.mu.Unlock()

	if hasWork {
		go func(conns []*pooledConn, rels []*pooledConn) {
			defer m.finishCloser()
			for _, pc := range conns {
				pc.closeResources()
			}
			for _, p := range rels {
				m.releaseConn(p, 0)
			}
		}(toClose, parents)
	}
}

func keyContainsSegment(key, targetID string) bool {
	for _, seg := range strings.Split(key, "->") {
		if seg == targetID {
			return true
		}
	}
	return false
}

// CloseAll closes all pooled connections during graceful server shutdown.
func (m *ConnectionManager) CloseAll() {
	m.mu.Lock()
	m.closeEpoch++
	for _, call := range m.inflight {
		call.invalidated = true
		call.dialCancel()
	}
	entries := make([]*pooledConn, 0, len(m.conns))
	for k, pc := range m.conns {
		if pc.idleTimer != nil {
			pc.idleTimer.Stop()
			pc.idleTimer = nil
		}
		pc.dead.Store(true)
		entries = append(entries, pc)
		delete(m.conns, k)
	}
	m.mu.Unlock()

	for _, pc := range entries {
		pc.closeResources()
	}

	m.mu.Lock()
	done := m.closersDone
	m.mu.Unlock()
	if done != nil {
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
	}
}

func (m *ConnectionManager) runKeepaliveLoop(ctx context.Context, client *ssh.Client, interval time.Duration, onDead func(error)) {
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	failures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			errCh := make(chan error, 1)
			go func() {
				_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
				errCh <- err
			}()

			timer := time.NewTimer(min(interval, 10*time.Second))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case err := <-errCh:
				timer.Stop()
				if err != nil {
					failures++
					if failures >= keepaliveMaxFailures {
						onDead(fmt.Errorf("keepalive failed %d times: %w", failures, err))
						return
					}
				} else {
					failures = 0
				}
			case <-timer.C:
				failures++
				if failures >= keepaliveMaxFailures {
					onDead(fmt.Errorf("keepalive timed out %d times", failures))
					return
				}
			}
		}
	}
}

func (m *ConnectionManager) buildAuthMethods(
	ctx context.Context,
	hop store.SSHHost,
	extendDeadline func(time.Duration),
	on2FA func(),
) ([]ssh.AuthMethod, error) {
	cs, err := m.store.GetCredentialSecret(ctx, hop.CredentialID)
	if err != nil {
		return nil, err
	}

	var totpSecret string
	if len(cs.TOTPSecretEncrypted) > 0 {
		plainTOTP, err := m.cipher.Decrypt(cs.TOTPSecretEncrypted)
		if err != nil {
			return nil, fmt.Errorf("decrypt totp secret: %w", err)
		}
		totpSecret = strings.TrimSpace(string(plainTOTP))
		if on2FA != nil && totpSecret != "" {
			on2FA()
		}
	}

	switch cs.AuthType {
	case store.AuthPassword:
		if len(cs.SecretEncrypted) == 0 {
			return nil, errors.New("credential password is empty")
		}
		plain, err := m.cipher.Decrypt(cs.SecretEncrypted)
		if err != nil {
			return nil, fmt.Errorf("decrypt password: %w", err)
		}
		pw := string(plain)
		kbi := ssh.RetryableAuthMethod(
			m.buildKeyboardInteractiveHandler(ctx, hop, cs.AuthType, pw, totpSecret, extendDeadline, on2FA),
			2,
		)
		if totpSecret != "" {
			return []ssh.AuthMethod{
				kbi,
				ssh.Password(pw),
			}, nil
		}
		return []ssh.AuthMethod{
			ssh.Password(pw),
			kbi,
		}, nil

	case store.AuthPrivateKey:
		if len(cs.SecretEncrypted) == 0 {
			return nil, errors.New("credential private key is empty")
		}
		keyBytes, err := m.cipher.Decrypt(cs.SecretEncrypted)
		if err != nil {
			return nil, fmt.Errorf("decrypt private key: %w", err)
		}
		var passBytes []byte
		if len(cs.PassphraseEncrypted) > 0 {
			passBytes, err = m.cipher.Decrypt(cs.PassphraseEncrypted)
			if err != nil {
				return nil, fmt.Errorf("decrypt passphrase: %w", err)
			}
		}
		signer, err := parseSigner(keyBytes, passBytes)
		if err != nil {
			return nil, err
		}
		kbi := ssh.RetryableAuthMethod(
			m.buildKeyboardInteractiveHandler(ctx, hop, cs.AuthType, "", totpSecret, extendDeadline, on2FA),
			2,
		)
		return []ssh.AuthMethod{
			ssh.PublicKeys(signer),
			kbi,
		}, nil

	case store.AuthKeyFile:
		if cs.KeyFilePath == nil || strings.TrimSpace(*cs.KeyFilePath) == "" {
			return nil, errors.New("missing key_file_path")
		}
		resolvedPath, err := expandHomePath(*cs.KeyFilePath)
		if err != nil {
			return nil, err
		}
		keyBytes, err := os.ReadFile(resolvedPath)
		if err != nil {
			return nil, fmt.Errorf("read key file %s: %w", resolvedPath, err)
		}
		var passBytes []byte
		if len(cs.PassphraseEncrypted) > 0 {
			passBytes, err = m.cipher.Decrypt(cs.PassphraseEncrypted)
			if err != nil {
				return nil, fmt.Errorf("decrypt passphrase: %w", err)
			}
		}
		signer, err := parseSigner(keyBytes, passBytes)
		if err != nil {
			return nil, err
		}
		kbi := ssh.RetryableAuthMethod(
			m.buildKeyboardInteractiveHandler(ctx, hop, cs.AuthType, "", totpSecret, extendDeadline, on2FA),
			2,
		)
		return []ssh.AuthMethod{
			ssh.PublicKeys(signer),
			kbi,
		}, nil

	default:
		return nil, fmt.Errorf("unsupported auth_type %q", cs.AuthType)
	}
}

func (m *ConnectionManager) buildKeyboardInteractiveHandler(
	ctx context.Context,
	hop store.SSHHost,
	authType store.AuthType,
	storedPassword string,
	totpSecret string,
	extendDeadline func(time.Duration),
	on2FA func(),
) ssh.AuthMethod {
	var usedPasswordOnce atomic.Bool
	var totpAttempts atomic.Int32
	var sawTwoFactor atomic.Bool
	var sawUserPrompt atomic.Bool
	var userCanceled atomic.Bool

	return ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
		if userCanceled.Load() {
			return nil, ErrAuthChallengeCanceled
		}
		if len(questions) == 0 {
			return []string{}, nil
		}

		// If a previous keyboard-interactive attempt only answered a password prompt
		// (never saw a 2FA or interactive prompt) and still failed, abort retry cleanly.
		if usedPasswordOnce.Load() && !sawTwoFactor.Load() && !sawUserPrompt.Load() &&
			len(questions) == 1 && isPasswordPrompt(questions[0]) {
			return nil, errors.New("stored password rejected")
		}

		answers := make([]string, len(questions))
		var promptIdxs []int
		var promptQuestions []string
		var promptEchos []bool

		filledPassword := false
		filledTOTP := false

		for i, q := range questions {
			if authType == store.AuthPassword && isPasswordPrompt(q) {
				answers[i] = storedPassword
				filledPassword = true
				continue
			}
			if isTwoFactorPrompt(q) || (!isPasswordPrompt(q) && isTwoFactorPrompt(instruction)) {
				sawTwoFactor.Store(true)
				if on2FA != nil {
					on2FA()
				}
				if totpSecret != "" && totpAttempts.Load() == 0 {
					totpKey := totpReplayKey(hop)
					totpAt, waitErr := m.reserveTOTPStep(ctx, totpKey, extendDeadline)
					if waitErr != nil {
						return nil, waitErr
					}
					code, err := crypto.GenerateTOTP(totpSecret, totpAt)
					if err == nil {
						answers[i] = code
						filledTOTP = true
						continue
					}
				}
			}
			promptIdxs = append(promptIdxs, i)
			promptQuestions = append(promptQuestions, q)
			if i < len(echos) {
				promptEchos = append(promptEchos, echos[i])
			} else {
				promptEchos = append(promptEchos, false)
			}
		}

		if filledPassword {
			usedPasswordOnce.Store(true)
		}
		if filledTOTP {
			totpAttempts.Add(1)
		}
		if len(promptQuestions) > 0 {
			sawUserPrompt.Store(true)
			if on2FA != nil {
				on2FA()
			}
		}

		if m.logger != nil {
			m.logger.Info("ssh keyboard-interactive challenge",
				"host", hop.Name,
				"user", user,
				"instruction", instruction,
				"questions", questions,
				"echos", echos,
				"auto_pw", filledPassword,
				"auto_totp", filledTOTP,
				"prompt_user", len(promptQuestions) > 0,
			)
		}

		if len(promptQuestions) == 0 {
			return answers, nil
		}

		if extendDeadline != nil {
			extendDeadline(DefaultAuthChallengeTimeout + 5*time.Second)
		}

		userAnswers, err := m.challenges.Request(ctx, hop, user, instruction, promptQuestions, promptEchos)
		if err != nil {
			if errors.Is(err, ErrAuthChallengeCanceled) {
				userCanceled.Store(true)
			}
			return nil, err
		}
		for pos, origIdx := range promptIdxs {
			answers[origIdx] = userAnswers[pos]
		}
		return answers, nil
	})
}

var (
	rePromptUserHost = regexp.MustCompile(`(?i)(?:^|[\s(])[^\s()@]+@[^\s():']+(?:'s)?\)?:?`)
	reTwoFactorWord  = regexp.MustCompile(`(?i)\b(?:verification|otp|one-time|passcodes?|tokens?|authenticator|totp|2fa|mfa|code|duo|pin(?:code)?)\b`)
)

func isPasswordPrompt(q string) bool {
	if isTwoFactorPrompt(q) {
		return false
	}
	low := strings.ToLower(rePromptUserHost.ReplaceAllString(q, " "))
	return strings.Contains(low, "password") || strings.Contains(low, "passphrase")
}

func isTwoFactorPrompt(q string) bool {
	cleaned := rePromptUserHost.ReplaceAllString(q, " ")
	return reTwoFactorWord.MatchString(cleaned)
}

func parseSigner(keyBytes, passBytes []byte) (ssh.Signer, error) {
	if len(passBytes) > 0 {
		s, err := ssh.ParsePrivateKeyWithPassphrase(keyBytes, passBytes)
		if err != nil {
			return nil, fmt.Errorf("parse encrypted private key: %w", err)
		}
		return s, nil
	}
	s, err := ssh.ParsePrivateKey(keyBytes)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	return s, nil
}

func expandHomePath(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		if p == "~" {
			return home, nil
		}
		rest := strings.ReplaceAll(p[2:], `\`, "/")
		return filepath.Join(home, filepath.FromSlash(rest)), nil
	}
	return p, nil
}

func dialTCP(ctx context.Context, bastion *ssh.Client, targetAddr string, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialCtx, dialCancel := context.WithTimeout(ctx, timeout)
	defer dialCancel()

	if bastion == nil {
		dialer := net.Dialer{Timeout: timeout}
		return dialer.DialContext(dialCtx, "tcp", targetAddr)
	}

	conn, err := bastion.DialContext(dialCtx, "tcp", targetAddr)
	if err != nil {
		return nil, fmt.Errorf("jump dial failed: %w", err)
	}
	return conn, nil
}

func dialSingleHop(
	ctx context.Context,
	bastion *ssh.Client,
	host store.SSHHost,
	buildAuth func(authCtx context.Context, extendDeadline func(time.Duration)) ([]ssh.AuthMethod, error),
) (*ssh.Client, error) {
	timeout := time.Duration(host.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialCtx, dialCancel := context.WithTimeout(ctx, timeout)
	defer dialCancel()

	targetAddr := net.JoinHostPort(host.Address, strconv.Itoa(host.EffectiveSSHPort()))

	rawConn, err := dialTCP(dialCtx, bastion, targetAddr, timeout)
	if err != nil {
		return nil, err
	}

	handshakeCtx, handshakeCancel := context.WithCancel(ctx)
	defer handshakeCancel()

	handshakeTimeout := max(timeout, 15*time.Second)
	var timerMu sync.Mutex
	deadlineTimer := time.AfterFunc(handshakeTimeout, handshakeCancel)
	defer func() {
		timerMu.Lock()
		if deadlineTimer != nil {
			deadlineTimer.Stop()
			deadlineTimer = nil
		}
		timerMu.Unlock()
	}()

	extendDeadline := func(d time.Duration) {
		timerMu.Lock()
		defer timerMu.Unlock()
		if deadlineTimer != nil && handshakeCtx.Err() == nil {
			deadlineTimer.Reset(d)
		}
	}

	auth, err := buildAuth(handshakeCtx, extendDeadline)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("auth setup: %w", err)
	}

	// Ensure handshake unblocks immediately if handshakeCtx is canceled or times out.
	stopWatch := context.AfterFunc(handshakeCtx, func() {
		_ = rawConn.Close()
	})
	defer stopWatch()

	cfg := &ssh.ClientConfig{
		User:            host.Username,
		Auth:            auth,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         0,
	}

	sshConn, chans, reqs, err := ssh.NewClientConn(rawConn, targetAddr, cfg)
	if !stopWatch() {
		if sshConn != nil {
			_ = sshConn.Close()
		}
		_ = rawConn.Close()
		if err != nil {
			return nil, err
		}
		if ctxErr := handshakeCtx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, errors.New("ssh handshake canceled")
	}
	if err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	return ssh.NewClient(sshConn, chans, reqs), nil
}
