package rdp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"testbench/internal/crypto"
	"testbench/internal/ssh"
	"testbench/internal/store"
)

type fakeEmbedBackend struct {
	mu            sync.Mutex
	opened        map[string]EmbedViewParams
	bounds        map[string]EmbedBounds
	windowModes   map[string]WindowMode
	windowHWNDs   map[string]uintptr
	popoutMoves   []string
	titles        map[string]string
	focused       []string
	mainOccluded  []bool
	panelOccluded map[string][]bool
	closed        []string
	closeAll      int
	onOpenView    func(EmbedViewParams) error
}

func newFakeEmbedBackend() *fakeEmbedBackend {
	return &fakeEmbedBackend{
		opened:        make(map[string]EmbedViewParams),
		bounds:        make(map[string]EmbedBounds),
		windowModes:   make(map[string]WindowMode),
		windowHWNDs:   make(map[string]uintptr),
		titles:        make(map[string]string),
		panelOccluded: make(map[string][]bool),
	}
}

func (f *fakeEmbedBackend) Supported() bool { return true }

func (f *fakeEmbedBackend) OpenView(params EmbedViewParams) error {
	f.mu.Lock()
	hook := f.onOpenView
	f.mu.Unlock()
	if hook != nil {
		if err := hook(params); err != nil {
			return err
		}
	}
	f.mu.Lock()
	f.opened[params.PanelID] = params
	f.bounds[params.PanelID] = params.Bounds
	f.windowModes[params.PanelID] = WindowModeEmbedded
	f.mu.Unlock()
	return nil
}

func (f *fakeEmbedBackend) UpdateBounds(panelID string, bounds EmbedBounds) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.opened[panelID]; !ok {
		return store.ErrNotFound
	}
	f.bounds[panelID] = bounds
	return nil
}

func (f *fakeEmbedBackend) SetWindowMode(panelID string, mode WindowMode, title string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.opened[panelID]; !ok {
		return store.ErrNotFound
	}
	f.windowModes[panelID] = mode
	f.titles[panelID] = title
	return nil
}

func (f *fakeEmbedBackend) SetWindowModeWithHWND(panelID string, mode WindowMode, targetHWND uintptr) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.opened[panelID]; !ok {
		return store.ErrNotFound
	}
	f.windowModes[panelID] = mode
	f.windowHWNDs[panelID] = targetHWND
	return nil
}

func (f *fakeEmbedBackend) NotifyPopoutMoved(panelID string) {
	f.mu.Lock()
	f.popoutMoves = append(f.popoutMoves, panelID)
	f.mu.Unlock()
}

func (f *fakeEmbedBackend) FocusView(panelID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.opened[panelID]; !ok {
		return store.ErrNotFound
	}
	f.focused = append(f.focused, panelID)
	return nil
}

func (f *fakeEmbedBackend) SetMainOccluded(occluded bool) {
	f.mu.Lock()
	f.mainOccluded = append(f.mainOccluded, occluded)
	f.mu.Unlock()
}

func (f *fakeEmbedBackend) SetPanelOccluded(panelID string, occluded bool) {
	f.mu.Lock()
	f.panelOccluded[panelID] = append(f.panelOccluded[panelID], occluded)
	f.mu.Unlock()
}

func (f *fakeEmbedBackend) CloseView(panelID string) {
	f.mu.Lock()
	delete(f.opened, panelID)
	delete(f.windowModes, panelID)
	delete(f.titles, panelID)
	f.closed = append(f.closed, panelID)
	f.mu.Unlock()
}

func (f *fakeEmbedBackend) CloseAll() {
	f.mu.Lock()
	clear(f.opened)
	f.closeAll++
	f.mu.Unlock()
}

func TestEmbedManagerTunnelLifecycleAndSSE(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()

	cipher, err := crypto.NewCipher(bytes.Repeat([]byte{0x51}, 32))
	if err != nil {
		t.Fatalf("init cipher: %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(tmpRoot, "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sshMgr := ssh.NewConnectionManager(st, cipher, slog.New(slog.DiscardHandler))
	t.Cleanup(sshMgr.CloseAll)

	jumpAddr, jumpPort, echoAddr, echoPort := startMockSSHEchoJump(t, "jump-secret")
	encJumpPass, _ := cipher.Encrypt([]byte("jump-secret"))
	jumpCred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "jump-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encJumpPass,
	})
	encWinPass, _ := cipher.Encrypt([]byte("win-secret"))
	winCred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "win-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encWinPass,
	})

	jumpHost, _ := st.CreateHost(ctx, store.HostInput{
		Name:         "jump-1",
		Protocol:     store.ProtocolSSH,
		Address:      jumpAddr,
		Port:         jumpPort,
		Username:     "ops",
		CredentialID: jumpCred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})

	rdpHost, err := st.CreateHost(ctx, store.HostInput{
		Name:         "win-embed",
		Protocol:     store.ProtocolRDP,
		Address:      echoAddr,
		Port:         echoPort,
		Username:     "Admin",
		CredentialID: winCred.ID,
		JumpHostIDs:  []string{jumpHost.ID},
		RDPOptions:   &store.RDPOptions{Domain: "CORP"},
	})
	if err != nil {
		t.Fatalf("create rdp host: %v", err)
	}

	backend := newFakeEmbedBackend()
	mgr := NewEmbedManagerWithBackend(st, cipher, sshMgr, slog.New(slog.DiscardHandler), backend)
	t.Cleanup(mgr.CloseAll)

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	bounds := EmbedBounds{
		X: 280, Y: 40, Width: 1000, Height: 700,
		ViewportWidth: 1360, ViewportHeight: 860, Visible: true,
	}
	info, err := mgr.Open(ctx, EmbedOpenRequest{
		PanelID: "rdp-panel-1",
		HostID:  rdpHost.ID,
		Bounds:  bounds,
	})
	if err != nil {
		t.Fatalf("EmbedManager.Open failed: %v", err)
	}
	if !info.Tunneled || info.JumpCount != 1 || info.LocalAddr == "" {
		t.Fatalf("expected tunneled 127.0.0.1 embed info, got %+v", info)
	}

	// Verify decrypted password was passed in-memory to backend (never written to disk/CredMan).
	backend.mu.Lock()
	params := backend.opened["rdp-panel-1"]
	backend.mu.Unlock()
	if params.Password != "win-secret" || params.Domain != "CORP" || params.ConnectHost != "127.0.0.1" {
		t.Fatalf("unexpected backend params: %+v", params)
	}

	// Verify initial "connecting" SSE event.
	select {
	case ev := <-evCh:
		if ev.PanelID != "rdp-panel-1" || ev.State != "connecting" {
			t.Fatalf("unexpected initial event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for connecting event")
	}

	// Verify data flows through the embedded LocalForwarder -> SSH jump -> target echo server.
	conn, err := net.DialTimeout("tcp", info.LocalAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial embed forwarder %s: %v", info.LocalAddr, err)
	}
	_, _ = conn.Write([]byte("EMBED-RDP-OK"))
	if wc, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = wc.CloseWrite()
	}
	echoed, _ := io.ReadAll(conn)
	_ = conn.Close()
	if string(echoed) != "EMBED-RDP-OK" {
		t.Fatalf("forwarder echo got %q, want EMBED-RDP-OK", echoed)
	}

	// Simulate OnLoginComplete -> "active", UpdateBounds, SetOccluded, then OnDisconnected.
	params.OnEvent("active", "", 0)
	select {
	case ev := <-evCh:
		if ev.State != "active" {
			t.Fatalf("expected active event, got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for active event")
	}

	bounds.Width = 1100
	if err := mgr.UpdateBounds("rdp-panel-1", bounds); err != nil {
		t.Fatalf("UpdateBounds failed: %v", err)
	}
	mgr.SetOccluded(true)
	mgr.SetOccluded(false)

	params.OnEvent("disconnected", "遠端主機已登出", 3)
	select {
	case ev := <-evCh:
		if ev.State != "disconnected" || ev.DisconnectCode != 3 {
			t.Fatalf("expected disconnected(3) event, got %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for disconnected event")
	}

	// Forwarder should already be closed on disconnect.
	if c, err := net.DialTimeout("tcp", info.LocalAddr, 150*time.Millisecond); err == nil {
		_ = c.Close()
		t.Fatalf("expected forwarder %s to be closed after disconnect", info.LocalAddr)
	}

	if err := mgr.Close("rdp-panel-1"); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if len(mgr.ListSessions()) != 0 {
		t.Fatalf("expected 0 sessions after Close, got %d", len(mgr.ListSessions()))
	}
}

func startMockSSHEchoJump(t *testing.T, password string) (sshAddr string, sshPort int, echoAddr string, echoPort int) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		t.Fatalf("signer from key: %v", err)
	}

	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	t.Cleanup(func() { _ = echoLn.Close() })
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	sshLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ssh: %v", err)
	}
	t.Cleanup(func() { _ = sshLn.Close() })

	cfg := &gossh.ServerConfig{
		PasswordCallback: func(_ gossh.ConnMetadata, pass []byte) (*gossh.Permissions, error) {
			if string(pass) == password {
				return &gossh.Permissions{}, nil
			}
			return nil, errors.New("bad password")
		},
	}
	cfg.AddHostKey(signer)

	go func() {
		for {
			tc, err := sshLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				sc, chans, reqs, err := gossh.NewServerConn(c, cfg)
				if err != nil {
					_ = c.Close()
					return
				}
				defer sc.Close()
				go gossh.DiscardRequests(reqs)

				for newCh := range chans {
					if newCh.ChannelType() != "direct-tcpip" {
						_ = newCh.Reject(gossh.UnknownChannelType, "unsupported")
						continue
					}
					var d struct {
						DestAddr string
						DestPort uint32
						OrigAddr string
						OrigPort uint32
					}
					if err := gossh.Unmarshal(newCh.ExtraData(), &d); err != nil {
						_ = newCh.Reject(gossh.ConnectionFailed, err.Error())
						continue
					}
					targetConn, err := net.DialTimeout("tcp", net.JoinHostPort(d.DestAddr, strconv.Itoa(int(d.DestPort))), 2*time.Second)
					if err != nil {
						_ = newCh.Reject(gossh.ConnectionFailed, err.Error())
						continue
					}
					ch, chReqs, err := newCh.Accept()
					if err != nil {
						_ = targetConn.Close()
						continue
					}
					go gossh.DiscardRequests(chReqs)
					go func() {
						var copyWg sync.WaitGroup
						copyWg.Add(2)
						go func() {
							defer copyWg.Done()
							_, _ = io.Copy(ch, targetConn)
							_ = ch.CloseWrite()
						}()
						go func() {
							defer copyWg.Done()
							_, _ = io.Copy(targetConn, ch)
							if wc, ok := targetConn.(interface{ CloseWrite() error }); ok {
								_ = wc.CloseWrite()
							}
						}()
						copyWg.Wait()
						_ = ch.Close()
						_ = targetConn.Close()
					}()
				}
			}(tc)
		}
	}()

	sHost, sPortStr, _ := net.SplitHostPort(sshLn.Addr().String())
	sPort, _ := strconv.Atoi(sPortStr)
	eHost, ePortStr, _ := net.SplitHostPort(echoLn.Addr().String())
	ePort, _ := strconv.Atoi(ePortStr)
	return sHost, sPort, eHost, ePort
}

func setupEmbedTestEnv(t *testing.T) (*store.Store, *crypto.Cipher, *ssh.ConnectionManager, store.SSHHost, store.SSHHost) {
	t.Helper()
	ctx := context.Background()
	tmpRoot := t.TempDir()

	cipher, err := crypto.NewCipher(bytes.Repeat([]byte{0x61}, 32))
	if err != nil {
		t.Fatalf("init cipher: %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(tmpRoot, "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sshMgr := ssh.NewConnectionManager(st, cipher, slog.New(slog.DiscardHandler))
	t.Cleanup(sshMgr.CloseAll)

	jumpAddr, jumpPort, echoAddr, echoPort := startMockSSHEchoJump(t, "jump-secret")
	encJumpPass, _ := cipher.Encrypt([]byte("jump-secret"))
	jumpCred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "jump-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encJumpPass,
	})
	encWinPass, _ := cipher.Encrypt([]byte("win-secret"))
	winCred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "win-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encWinPass,
	})

	jumpHost, _ := st.CreateHost(ctx, store.HostInput{
		Name:         "jump-1",
		Protocol:     store.ProtocolSSH,
		Address:      jumpAddr,
		Port:         jumpPort,
		Username:     "ops",
		CredentialID: jumpCred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})

	rdpHost1, err := st.CreateHost(ctx, store.HostInput{
		Name:         "win-embed-1",
		Protocol:     store.ProtocolRDP,
		Address:      echoAddr,
		Port:         echoPort,
		Username:     "Admin",
		CredentialID: winCred.ID,
		JumpHostIDs:  []string{jumpHost.ID},
		RDPOptions:   &store.RDPOptions{Domain: "CORP"},
	})
	if err != nil {
		t.Fatalf("create rdpHost1: %v", err)
	}

	rdpHost2, err := st.CreateHost(ctx, store.HostInput{
		Name:         "win-embed-2",
		Protocol:     store.ProtocolRDP,
		Address:      echoAddr,
		Port:         echoPort,
		Username:     "Admin2",
		CredentialID: winCred.ID,
		JumpHostIDs:  []string{jumpHost.ID},
	})
	if err != nil {
		t.Fatalf("create rdpHost2: %v", err)
	}
	return st, cipher, sshMgr, rdpHost1, rdpHost2
}

func TestLocalForwarderLoopbackEnforcement(t *testing.T) {
	noopDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("not dialed")
	}

	for _, bad := range []string{"0.0.0.0", "192.168.1.5", "8.8.8.8", "not-an-ip", "::"} {
		t.Setenv("TESTBENCH_RDP_LOOPBACK_IP", bad)
		fwd, err := NewLocalForwarder("10.0.0.1:3389", noopDial, time.Second, nil, nil)
		if err == nil {
			_ = fwd.Close()
			t.Fatalf("expected non-loopback/invalid TESTBENCH_RDP_LOOPBACK_IP %q to be rejected", bad)
		}
	}

	t.Setenv("TESTBENCH_RDP_LOOPBACK_IP", "127.0.0.1")
	fwd, err := NewLocalForwarder("10.0.0.1:3389", noopDial, time.Second, nil, nil)
	if err != nil {
		t.Fatalf("expected valid loopback IP to succeed: %v", err)
	}
	defer func() { _ = fwd.Close() }()
	if fwd.LocalHost() != "127.0.0.1" {
		t.Fatalf("expected LocalHost 127.0.0.1, got %q", fwd.LocalHost())
	}
}

func TestLocalForwarderDialContextCancellation(t *testing.T) {
	dialStarted := make(chan struct{})
	dialCancelled := make(chan error, 1)

	blockingDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		close(dialStarted)
		<-ctx.Done()
		dialCancelled <- ctx.Err()
		return nil, ctx.Err()
	}

	fwd, err := NewLocalForwarder("10.0.0.1:3389", blockingDial, 30*time.Second, nil, nil)
	if err != nil {
		t.Fatalf("NewLocalForwarder: %v", err)
	}

	conn, err := net.DialTimeout("tcp", fwd.LocalAddr(), time.Second)
	if err != nil {
		_ = fwd.Close()
		t.Fatalf("dial forwarder: %v", err)
	}
	defer conn.Close()

	select {
	case <-dialStarted:
	case <-time.After(time.Second):
		_ = fwd.Close()
		t.Fatal("timed out waiting for dial to start")
	}

	start := time.Now()
	if err := fwd.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("expected Close to cancel dial immediately, took %v", elapsed)
	}

	select {
	case err := <-dialCancelled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for dial context cancellation")
	}
}

func TestEmbedManagerConcurrentOpenSamePanel(t *testing.T) {
	st, cipher, sshMgr, rdpHost1, rdpHost2 := setupEmbedTestEnv(t)
	backend := newFakeEmbedBackend()

	mgr := NewEmbedManagerWithBackend(st, cipher, sshMgr, slog.New(slog.DiscardHandler), backend)
	t.Cleanup(mgr.CloseAll)

	ctx := context.Background()
	bounds := EmbedBounds{X: 0, Y: 0, Width: 800, Height: 600, ViewportWidth: 1200, ViewportHeight: 800, Visible: true}

	const workers = 6
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]EmbedSessionInfo, workers)
	errs := make([]error, workers)

	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			hostID := rdpHost1.ID
			if idx%2 == 1 {
				hostID = rdpHost2.ID
			}
			results[idx], errs[idx] = mgr.Open(ctx, EmbedOpenRequest{
				PanelID: "panel-race",
				HostID:  hostID,
				Bounds:  bounds,
			})
		}(i)
	}
	close(start)
	wg.Wait()

	succeeded := 0
	for i := range workers {
		if errs[i] == nil {
			succeeded++
		} else if !errors.Is(errs[i], context.Canceled) {
			t.Fatalf("unexpected error from worker %d: %v", i, errs[i])
		}
	}
	if succeeded == 0 {
		t.Fatal("expected at least one concurrent Open to succeed")
	}

	sessions := mgr.ListSessions()
	if len(sessions) != 1 {
		t.Fatalf("expected exactly 1 surviving session, got %d (%+v)", len(sessions), sessions)
	}
	winnerAddr := sessions[0].LocalAddr

	// Every displaced session's forwarder must be closed.
	for i := range workers {
		if results[i].LocalAddr != "" && results[i].LocalAddr != winnerAddr {
			if c, err := net.DialTimeout("tcp", results[i].LocalAddr, 150*time.Millisecond); err == nil {
				_ = c.Close()
				t.Fatalf("expected displaced forwarder %s (worker %d) to be closed", results[i].LocalAddr, i)
			}
		}
	}

	// Surviving session's forwarder must remain functional.
	c, err := net.DialTimeout("tcp", winnerAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial surviving forwarder %s: %v", winnerAddr, err)
	}
	_, _ = c.Write([]byte("OK"))
	if wc, ok := c.(interface{ CloseWrite() error }); ok {
		_ = wc.CloseWrite()
	}
	got, _ := io.ReadAll(c)
	_ = c.Close()
	if string(got) != "OK" {
		t.Fatalf("expected echo OK from surviving forwarder, got %q", got)
	}

	// Also verify Close() while OpenView is in flight cleans up view and forwarder.
	openStarted := make(chan struct{})
	releaseOpen := make(chan struct{})
	backend.mu.Lock()
	backend.onOpenView = func(_ EmbedViewParams) error {
		close(openStarted)
		<-releaseOpen
		return nil
	}
	backend.mu.Unlock()

	var closeInFlightErr error
	var closeWg sync.WaitGroup
	closeWg.Add(1)
	go func() {
		defer closeWg.Done()
		_, closeInFlightErr = mgr.Open(ctx, EmbedOpenRequest{
			PanelID: "panel-close-inflight",
			HostID:  rdpHost1.ID,
			Bounds:  bounds,
		})
	}()

	select {
	case <-openStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for in-flight OpenView")
	}
	if err := mgr.Close("panel-close-inflight"); err != nil {
		t.Fatalf("Close during OpenView failed: %v", err)
	}
	close(releaseOpen)
	closeWg.Wait()

	if !errors.Is(closeInFlightErr, context.Canceled) {
		t.Fatalf("expected context.Canceled when closed during OpenView, got %v", closeInFlightErr)
	}
	backend.mu.Lock()
	_, stillOpen := backend.opened["panel-close-inflight"]
	backend.mu.Unlock()
	if stillOpen {
		t.Fatal("expected backend view to be closed after Close during OpenView")
	}
}

func TestEmbedManagerStaleDisconnectIgnoredAfterReconnect(t *testing.T) {
	st, cipher, sshMgr, rdpHost1, _ := setupEmbedTestEnv(t)
	backend := newFakeEmbedBackend()
	mgr := NewEmbedManagerWithBackend(st, cipher, sshMgr, slog.New(slog.DiscardHandler), backend)
	t.Cleanup(mgr.CloseAll)

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	ctx := context.Background()
	bounds := EmbedBounds{X: 0, Y: 0, Width: 800, Height: 600, ViewportWidth: 1200, ViewportHeight: 800, Visible: true}

	if _, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "panel-1", HostID: rdpHost1.ID, Bounds: bounds}); err != nil {
		t.Fatalf("first Open: %v", err)
	}
	backend.mu.Lock()
	params1 := backend.opened["panel-1"]
	backend.mu.Unlock()

	info2, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "panel-1", HostID: rdpHost1.ID, Bounds: bounds})
	if err != nil {
		t.Fatalf("reconnect Open: %v", err)
	}
	backend.mu.Lock()
	params2 := backend.opened["panel-1"]
	backend.mu.Unlock()

	// Mark new session active and drain prior SSE events.
	params2.OnEvent("active", "", 0)
	for len(evCh) > 0 {
		<-evCh
	}

	// Fire stale disconnect/error from the old view callback.
	params1.OnEvent("disconnected", "stale disconnect", 2)
	params1.OnEvent("error", "stale error", 10)

	select {
	case ev := <-evCh:
		t.Fatalf("expected stale disconnect/error events to be ignored, got %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}

	sessions := mgr.ListSessions()
	if len(sessions) != 1 || sessions[0].State != "active" {
		t.Fatalf("expected active session preserved, got %+v", sessions)
	}

	// New forwarder must still be open and working.
	c, err := net.DialTimeout("tcp", info2.LocalAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("expected new forwarder %s to stay open: %v", info2.LocalAddr, err)
	}
	_ = c.Close()
}

func TestEmbedManagerCloseHostSessionsSSEBroadcast(t *testing.T) {
	st, cipher, sshMgr, rdpHost1, rdpHost2 := setupEmbedTestEnv(t)
	backend := newFakeEmbedBackend()
	mgr := NewEmbedManagerWithBackend(st, cipher, sshMgr, slog.New(slog.DiscardHandler), backend)
	t.Cleanup(mgr.CloseAll)

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	ctx := context.Background()
	bounds := EmbedBounds{X: 0, Y: 0, Width: 800, Height: 600, ViewportWidth: 1200, ViewportHeight: 800, Visible: true}

	if _, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "p-h1", HostID: rdpHost1.ID, Bounds: bounds}); err != nil {
		t.Fatalf("open p-h1: %v", err)
	}
	if _, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "p-h2", HostID: rdpHost2.ID, Bounds: bounds}); err != nil {
		t.Fatalf("open p-h2: %v", err)
	}
	for range 2 {
		<-evCh
	}

	mgr.CloseHostSessions(rdpHost1.ID)

	select {
	case ev := <-evCh:
		if ev.PanelID != "p-h1" || ev.HostID != rdpHost1.ID || ev.State != "disconnected" {
			t.Fatalf("unexpected SSE event from CloseHostSessions: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for CloseHostSessions disconnected SSE event")
	}

	sessions := mgr.ListSessions()
	if len(sessions) != 1 || sessions[0].PanelID != "p-h2" {
		t.Fatalf("expected only p-h2 remaining, got %+v", sessions)
	}

	mgr.CloseAll()
	select {
	case ev := <-evCh:
		if ev.PanelID != "p-h2" || ev.HostID != rdpHost2.ID || ev.State != "disconnected" {
			t.Fatalf("unexpected SSE event from CloseAll: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for CloseAll disconnected SSE event")
	}
}

func TestEmbedManagerWindowModesSeqAndOcclusion(t *testing.T) {
	st, cipher, sshMgr, winHost, _ := setupEmbedTestEnv(t)
	ctx := context.Background()

	encPass, _ := cipher.Encrypt([]byte("xrdp-secret"))
	xrdpCred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "xrdp-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPass,
	})
	if err != nil {
		t.Fatalf("create xrdp cred: %v", err)
	}

	xrdpHost, err := st.CreateHost(ctx, store.HostInput{
		Name:         "ubuntu-xrdp",
		Protocol:     store.ProtocolRDP,
		Address:      "127.0.0.1",
		Port:         3389,
		Username:     "ubuntu",
		CredentialID: xrdpCred.ID,
		RDPOptions:   &store.RDPOptions{ServerType: store.RDPServerXRDP},
	})
	if err != nil {
		t.Fatalf("create xrdp host: %v", err)
	}

	xrdpDisabledHost, err := st.CreateHost(ctx, store.HostInput{
		Name:         "ubuntu-xrdp-nosftp",
		Protocol:     store.ProtocolRDP,
		Address:      "127.0.0.1",
		Port:         3389,
		Username:     "ubuntu",
		CredentialID: xrdpCred.ID,
		DisableSFTP:  true,
		RDPOptions:   &store.RDPOptions{ServerType: store.RDPServerXRDP},
	})
	if err != nil {
		t.Fatalf("create xrdp disabled sftp host: %v", err)
	}

	xrdpIndepSSHHost, err := st.CreateHost(ctx, store.HostInput{
		Name:     "ubuntu-xrdp-indep-ssh",
		Protocol: store.ProtocolRDP,
		Address:  "127.0.0.1",
		Port:     3389,
		Username: "rdpuser",
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         2222,
			SSHUsername:     "sftpuser",
			SSHCredentialID: xrdpCred.ID,
		},
	})
	if err != nil {
		t.Fatalf("create xrdp independent ssh host: %v", err)
	}

	backend := newFakeEmbedBackend()
	mgr := NewEmbedManagerWithBackend(st, cipher, sshMgr, slog.New(slog.DiscardHandler), backend)
	t.Cleanup(mgr.CloseAll)

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	bounds := EmbedBounds{
		X: 100, Y: 50, Width: 900, Height: 650,
		ViewportWidth: 1400, ViewportHeight: 900, Visible: true,
		Seq: 10, SurfaceID: "main",
	}
	winInfo, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "win-1", HostID: winHost.ID, Bounds: bounds})
	if err != nil {
		t.Fatalf("open win-1: %v", err)
	}
	if winInfo.WindowMode != WindowModeEmbedded || winInfo.SFTPAvailable {
		t.Fatalf("unexpected winInfo defaults: %+v", winInfo)
	}
	ev := <-evCh
	if ev.WindowMode != WindowModeEmbedded || ev.State != "connecting" {
		t.Fatalf("expected initial embedded connecting event, got %+v", ev)
	}

	xrdpInfo, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "xrdp-1", HostID: xrdpHost.ID, Bounds: bounds})
	if err != nil {
		t.Fatalf("open xrdp-1: %v", err)
	}
	if !xrdpInfo.SFTPAvailable || xrdpInfo.WindowMode != WindowModeEmbedded {
		t.Fatalf("expected xrdp SFTPAvailable=true and WindowModeEmbedded, got %+v", xrdpInfo)
	}
	<-evCh

	xrdpNoSftpInfo, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "xrdp-nosftp", HostID: xrdpDisabledHost.ID, Bounds: bounds})
	if err != nil {
		t.Fatalf("open xrdp-nosftp: %v", err)
	}
	if xrdpNoSftpInfo.SFTPAvailable {
		t.Fatalf("expected xrdp SFTPAvailable=false when DisableSFTP=true, got %+v", xrdpNoSftpInfo)
	}
	<-evCh

	xrdpIndepInfo, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "xrdp-indep-ssh", HostID: xrdpIndepSSHHost.ID, Bounds: bounds})
	if err != nil {
		t.Fatalf("open xrdp-indep-ssh: %v", err)
	}
	if !xrdpIndepInfo.SFTPAvailable || xrdpIndepInfo.WindowMode != WindowModeEmbedded {
		t.Fatalf("expected xrdp independent SSH SFTPAvailable=true and WindowModeEmbedded, got %+v", xrdpIndepInfo)
	}
	<-evCh

	// xRDP must reject native-popout.
	if _, err := mgr.SetWindowMode("xrdp-1", WindowModeNativePopout, 11); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for xrdp native-popout, got %v", err)
	}
	// Invalid window mode must be rejected.
	if _, err := mgr.SetWindowMode("win-1", WindowMode("bogus"), 11); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bogus mode, got %v", err)
	}

	// Windows RDP: embedded -> native-popout -> embedded.
	popInfo, err := mgr.SetWindowMode("win-1", WindowModeNativePopout, 20)
	if err != nil {
		t.Fatalf("SetWindowMode native-popout: %v", err)
	}
	if popInfo.WindowMode != WindowModeNativePopout {
		t.Fatalf("expected native-popout mode, got %+v", popInfo)
	}
	backend.mu.Lock()
	gotMode := backend.windowModes["win-1"]
	gotTitle := backend.titles["win-1"]
	backend.mu.Unlock()
	if gotMode != WindowModeNativePopout || gotTitle != "win-embed-1 — RDP — Testbench" {
		t.Fatalf("unexpected backend state mode=%q title=%q", gotMode, gotTitle)
	}
	ev = <-evCh
	if ev.PanelID != "win-1" || ev.WindowMode != WindowModeNativePopout {
		t.Fatalf("expected SSE native-popout event, got %+v", ev)
	}

	// Stale seq must be rejected on UpdateBounds and SetWindowMode without overwriting newer state.
	if err := mgr.UpdateBounds("win-1", EmbedBounds{X: 1, Y: 1, Width: 200, Height: 200, Visible: true, Seq: 19}); !errors.Is(err, ErrStaleSeq) || !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrStaleSeq/ErrConflict on stale UpdateBounds, got %v", err)
	}
	backend.mu.Lock()
	curBounds := backend.bounds["win-1"]
	backend.mu.Unlock()
	if curBounds.Width != 900 || curBounds.Seq != 10 {
		t.Fatalf("stale UpdateBounds overwrote backend bounds: %+v", curBounds)
	}
	if _, err := mgr.SetWindowMode("win-1", WindowModeEmbedded, 15); !errors.Is(err, ErrStaleSeq) {
		t.Fatalf("expected ErrStaleSeq on stale SetWindowMode, got %v", err)
	}

	// FocusView succeeds on active panel and returns ErrNotFound on missing panel.
	if err := mgr.FocusView("win-1"); err != nil {
		t.Fatalf("FocusView win-1: %v", err)
	}
	if err := mgr.FocusView("missing"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound on missing FocusView, got %v", err)
	}

	// Native WM_CLOSE callback resets WindowMode to embedded without disconnecting or closing forwarder.
	backend.mu.Lock()
	winParams := backend.opened["win-1"]
	backend.mu.Unlock()
	winParams.OnWindowModeChange(WindowModeEmbedded)
	ev = <-evCh
	if ev.PanelID != "win-1" || ev.WindowMode != WindowModeEmbedded || ev.State != "connecting" {
		t.Fatalf("expected SSE embedded mode reset without disconnect, got %+v", ev)
	}
	c, err := net.DialTimeout("tcp", winInfo.LocalAddr, time.Second)
	if err != nil {
		t.Fatalf("expected forwarder to stay alive after native WM_CLOSE: %v", err)
	}
	_ = c.Close()

	// Pop out again, then simulate remote disconnect -> must auto-reset to embedded in SSE and close forwarder.
	if _, err := mgr.SetWindowMode("win-1", WindowModeNativePopout, 25); err != nil {
		t.Fatalf("re-popout win-1: %v", err)
	}
	<-evCh
	winParams.OnEvent("disconnected", "remote closed", 3)
	ev = <-evCh
	if ev.State != "disconnected" || ev.WindowMode != WindowModeEmbedded {
		t.Fatalf("expected disconnected event to reset native-popout -> embedded, got %+v", ev)
	}
	if conn, err := net.DialTimeout("tcp", winInfo.LocalAddr, 150*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatalf("expected forwarder %s to be closed after remote disconnect", winInfo.LocalAddr)
	}

	// xRDP: embedded -> web-popout -> disconnect keeps web-popout mode; SetMainOccluded and SetPanelOccluded route independently.
	if _, err := mgr.SetWindowMode("xrdp-1", WindowModeWebPopout, 30); err != nil {
		t.Fatalf("SetWindowMode web-popout: %v", err)
	}
	ev = <-evCh
	if ev.WindowMode != WindowModeWebPopout {
		t.Fatalf("expected web-popout SSE event, got %+v", ev)
	}
	mgr.SetMainOccluded(true)
	mgr.SetPanelOccluded("xrdp-1", true)
	mgr.SetPanelOccluded("xrdp-1", false)
	backend.mu.Lock()
	xrdpParams := backend.opened["xrdp-1"]
	mainOcc := append([]bool(nil), backend.mainOccluded...)
	panelOcc := append([]bool(nil), backend.panelOccluded["xrdp-1"]...)
	backend.mu.Unlock()
	if len(mainOcc) != 1 || !mainOcc[0] {
		t.Fatalf("unexpected mainOccluded log: %v", mainOcc)
	}
	if len(panelOcc) != 2 || !panelOcc[0] || panelOcc[1] {
		t.Fatalf("unexpected panelOccluded log: %v", panelOcc)
	}

	xrdpParams.OnEvent("disconnected", "xrdp closed", 2)
	ev = <-evCh
	if ev.State != "disconnected" || ev.WindowMode != WindowModeWebPopout {
		t.Fatalf("expected web-popout to preserve WindowModeWebPopout on disconnect, got %+v", ev)
	}

	// CloseAll cleans up remaining sessions.
	mgr.CloseAll()
	if len(mgr.ListSessions()) != 0 {
		t.Fatalf("expected 0 sessions after CloseAll, got %d", len(mgr.ListSessions()))
	}
}

func TestEmbedManagerSetWindowModeWithHWND(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()

	cipher, err := crypto.NewCipher(bytes.Repeat([]byte{0x53}, 32))
	if err != nil {
		t.Fatalf("init cipher: %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(tmpRoot, "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sshMgr := ssh.NewConnectionManager(st, cipher, slog.New(slog.DiscardHandler))
	t.Cleanup(sshMgr.CloseAll)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	echoAddr := "127.0.0.1"
	echoPort := ln.Addr().(*net.TCPAddr).Port
	winHost, err := st.CreateHost(ctx, store.HostInput{
		Name:       "win-hwnd",
		Protocol:   store.ProtocolRDP,
		Address:    echoAddr,
		Port:       echoPort,
		Username:   "Admin",
		RDPOptions: &store.RDPOptions{ServerType: store.RDPServerWindows},
	})
	if err != nil {
		t.Fatalf("create win host: %v", err)
	}
	xrdpHost, err := st.CreateHost(ctx, store.HostInput{
		Name:       "xrdp-hwnd",
		Protocol:   store.ProtocolRDP,
		Address:    echoAddr,
		Port:       echoPort,
		Username:   "ubuntu",
		RDPOptions: &store.RDPOptions{ServerType: store.RDPServerXRDP},
	})
	if err != nil {
		t.Fatalf("create xrdp host: %v", err)
	}

	backend := newFakeEmbedBackend()
	mgr := NewEmbedManagerWithBackend(st, cipher, sshMgr, slog.New(slog.DiscardHandler), backend)
	t.Cleanup(mgr.CloseAll)

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	bounds := EmbedBounds{X: 0, Y: 0, Width: 800, Height: 600, ViewportWidth: 1200, ViewportHeight: 800, Visible: true}
	if _, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "win-1", HostID: winHost.ID, PromptCredentials: true, Bounds: bounds}); err != nil {
		t.Fatalf("open win-1: %v", err)
	}
	<-evCh
	if _, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "xrdp-1", HostID: xrdpHost.ID, PromptCredentials: true, Bounds: bounds}); err != nil {
		t.Fatalf("open xrdp-1: %v", err)
	}
	<-evCh

	// Windows RDP rejects web-popout.
	if err := mgr.SetWindowModeWithHWND("win-1", WindowModeWebPopout, 0x1234); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for win-1 web-popout, got %v", err)
	}
	// xRDP rejects native-popout.
	if err := mgr.SetWindowModeWithHWND("xrdp-1", WindowModeNativePopout, 0); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for xrdp-1 native-popout, got %v", err)
	}
	// xRDP accepts web-popout with targetHWND and broadcasts SSE.
	if err := mgr.SetWindowModeWithHWND("xrdp-1", WindowModeWebPopout, 0xBEEF); err != nil {
		t.Fatalf("SetWindowModeWithHWND xrdp-1 web-popout: %v", err)
	}
	ev := <-evCh
	if ev.PanelID != "xrdp-1" || ev.WindowMode != WindowModeWebPopout {
		t.Fatalf("expected web-popout SSE event, got %+v", ev)
	}
	backend.mu.Lock()
	gotHWND := backend.windowHWNDs["xrdp-1"]
	backend.mu.Unlock()
	if gotHWND != 0xBEEF {
		t.Fatalf("expected backend hwnd 0xBEEF, got %#x", gotHWND)
	}

	mgr.NotifyPopoutMoved("xrdp-1")
	backend.mu.Lock()
	moves := append([]string(nil), backend.popoutMoves...)
	backend.mu.Unlock()
	if len(moves) != 1 || moves[0] != "xrdp-1" {
		t.Fatalf("expected NotifyPopoutMoved for xrdp-1, got %v", moves)
	}

	// Switch back to embedded clears hwnd.
	if err := mgr.SetWindowModeWithHWND("xrdp-1", WindowModeEmbedded, 0); err != nil {
		t.Fatalf("SetWindowModeWithHWND xrdp-1 embedded: %v", err)
	}
	ev = <-evCh
	if ev.PanelID != "xrdp-1" || ev.WindowMode != WindowModeEmbedded {
		t.Fatalf("expected embedded SSE event, got %+v", ev)
	}
}

func TestEmbedManagerWebPopoutSeqAndSurfaceIsolation(t *testing.T) {
	ctx := context.Background()
	tmpRoot := t.TempDir()

	cipher, err := crypto.NewCipher(bytes.Repeat([]byte{0x54}, 32))
	if err != nil {
		t.Fatalf("init cipher: %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(tmpRoot, "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	sshMgr := ssh.NewConnectionManager(st, cipher, slog.New(slog.DiscardHandler))
	t.Cleanup(sshMgr.CloseAll)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	echoAddr := "127.0.0.1"
	echoPort := ln.Addr().(*net.TCPAddr).Port
	xrdpHost, err := st.CreateHost(ctx, store.HostInput{
		Name:       "xrdp-seq",
		Protocol:   store.ProtocolRDP,
		Address:    echoAddr,
		Port:       echoPort,
		Username:   "ubuntu",
		RDPOptions: &store.RDPOptions{ServerType: store.RDPServerXRDP},
	})
	if err != nil {
		t.Fatalf("create xrdp host: %v", err)
	}

	backend := newFakeEmbedBackend()
	mgr := NewEmbedManagerWithBackend(st, cipher, sshMgr, slog.New(slog.DiscardHandler), backend)
	t.Cleanup(mgr.CloseAll)

	mainBounds := EmbedBounds{
		X: 10, Y: 20, Width: 800, Height: 600,
		ViewportWidth: 1200, ViewportHeight: 800,
		Visible: true, Seq: 50, SurfaceID: "main-1",
	}
	if _, err := mgr.Open(ctx, EmbedOpenRequest{PanelID: "xrdp-seq-1", HostID: xrdpHost.ID, PromptCredentials: true, Bounds: mainBounds}); err != nil {
		t.Fatalf("open xrdp-seq-1: %v", err)
	}

	// Switch to web-popout: resets lastSeq to 0 so PopoutApp can start seq from 1.
	if err := mgr.SetWindowModeWithHWND("xrdp-seq-1", WindowModeWebPopout, 0xCAFE); err != nil {
		t.Fatalf("SetWindowModeWithHWND web-popout: %v", err)
	}

	// Stale/delayed main-window bounds (even with higher seq) must be ignored in web-popout mode.
	staleMain := EmbedBounds{
		X: 99, Y: 99, Width: 500, Height: 400,
		ViewportWidth: 1200, ViewportHeight: 800,
		Visible: true, Seq: 51, SurfaceID: "main-1",
	}
	if err := mgr.UpdateBounds("xrdp-seq-1", staleMain); err != nil {
		t.Fatalf("expected nil when ignoring main-window bounds in web-popout, got %v", err)
	}
	backend.mu.Lock()
	gotBounds := backend.bounds["xrdp-seq-1"]
	backend.mu.Unlock()
	if gotBounds.SurfaceID != "main-1" || gotBounds.Seq != 50 {
		t.Fatalf("expected backend bounds untouched by ignored main update, got %+v", gotBounds)
	}

	// Popout bounds starting at seq=1 must be accepted (proving lastSeq was reset and not polluted by seq=51).
	popoutBounds := EmbedBounds{
		X: 0, Y: 36, Width: 1160, Height: 704,
		ViewportWidth: 1160, ViewportHeight: 740,
		Visible: true, Seq: 1, SurfaceID: "popout-xrdp-seq-1",
	}
	if err := mgr.UpdateBounds("xrdp-seq-1", popoutBounds); err != nil {
		t.Fatalf("expected popout UpdateBounds seq=1 to succeed, got %v", err)
	}
	backend.mu.Lock()
	gotBounds = backend.bounds["xrdp-seq-1"]
	backend.mu.Unlock()
	if gotBounds.SurfaceID != "popout-xrdp-seq-1" || gotBounds.Seq != 1 {
		t.Fatalf("expected popout bounds applied, got %+v", gotBounds)
	}

	// Switch back to embedded: resets lastSeq to 0.
	if err := mgr.SetWindowModeWithHWND("xrdp-seq-1", WindowModeEmbedded, 0); err != nil {
		t.Fatalf("SetWindowModeWithHWND embedded: %v", err)
	}

	// Delayed popout bounds (even with higher seq) must be ignored in embedded mode.
	stalePopout := EmbedBounds{
		X: 0, Y: 36, Width: 1160, Height: 704,
		ViewportWidth: 1160, ViewportHeight: 740,
		Visible: true, Seq: 99, SurfaceID: "popout-xrdp-seq-1",
	}
	if err := mgr.UpdateBounds("xrdp-seq-1", stalePopout); err != nil {
		t.Fatalf("expected nil when ignoring popout bounds in embedded, got %v", err)
	}

	// Main-window bounds starting at seq=1 must be accepted after switching back to embedded.
	mainResume := EmbedBounds{
		X: 20, Y: 30, Width: 820, Height: 620,
		ViewportWidth: 1200, ViewportHeight: 800,
		Visible: true, Seq: 1, SurfaceID: "main-1",
	}
	if err := mgr.UpdateBounds("xrdp-seq-1", mainResume); err != nil {
		t.Fatalf("expected main UpdateBounds seq=1 to succeed after returning to embedded, got %v", err)
	}
	backend.mu.Lock()
	gotBounds = backend.bounds["xrdp-seq-1"]
	backend.mu.Unlock()
	if gotBounds.SurfaceID != "main-1" || gotBounds.Seq != 1 || gotBounds.Width != 820 {
		t.Fatalf("expected resumed main bounds applied, got %+v", gotBounds)
	}
}

func TestEmbedManagerOpenReturnsLatestStateWhenConnectedFiresDuringOpen(t *testing.T) {
	ctx := context.Background()
	st, cipher, sshMgr, rdpHost, _ := setupEmbedTestEnv(t)
	_ = cipher

	backend := newFakeEmbedBackend()
	backend.onOpenView = func(params EmbedViewParams) error {
		// Simulate OnLoginComplete firing before OpenView returns.
		params.OnEvent("active", "", 0)
		return nil
	}

	mgr := NewEmbedManagerWithBackend(st, cipher, sshMgr, slog.New(slog.DiscardHandler), backend)
	t.Cleanup(mgr.CloseAll)

	evCh, unsub := mgr.Subscribe()
	defer unsub()

	info, err := mgr.Open(ctx, EmbedOpenRequest{
		PanelID: "rdp-fast-connect",
		HostID:  rdpHost.ID,
		Bounds: EmbedBounds{
			X: 0, Y: 0, Width: 800, Height: 600,
			ViewportWidth: 1200, ViewportHeight: 800, Visible: true,
		},
	})
	if err != nil {
		t.Fatalf("EmbedManager.Open failed: %v", err)
	}
	if info.State != "active" {
		t.Fatalf("expected Open to return latest state active, got %q", info.State)
	}

	// No stale "connecting" event may be published after the active transition.
	timeout := time.After(200 * time.Millisecond)
	sawActive := false
	for {
		select {
		case ev := <-evCh:
			if ev.State == "connecting" && sawActive {
				t.Fatalf("received stale connecting event after active: %+v", ev)
			}
			if ev.State == "active" {
				sawActive = true
			}
		case <-timeout:
			if !sawActive {
				t.Fatal("expected at least one active status event")
			}
			return
		}
	}
}
