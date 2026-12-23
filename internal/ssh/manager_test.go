package ssh

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"testbench/internal/crypto"
	"testbench/internal/store"
)

func TestPromptClassificationAvoidsHostnameFalsePositives(t *testing.T) {
	passwordPrompts := []string{
		"ops@alpine-01's password: ",
		"root@ping-srv's password:",
		"user@code-box's password:",
		"(ops@token-gw) Password: ",
		"Password for root@otp-host:",
		"Password: ",
		"Enter passphrase for key '/home/alice/.ssh/id_ed25519': ",
	}
	for _, p := range passwordPrompts {
		if isTwoFactorPrompt(p) {
			t.Fatalf("isTwoFactorPrompt(%q) = true, want false", p)
		}
		if !isPasswordPrompt(p) {
			t.Fatalf("isPasswordPrompt(%q) = false, want true", p)
		}
	}

	twoFactorPrompts := []string{
		"Verification code: ",
		"(ops@alpine-01) Verification code: ",
		"Enter OTP:",
		"One-time password (OATH) for ops@alpine-01:",
		"Duo two-factor login for user@host",
		"Enter 2FA token:",
		"Authenticator passcode:",
		"Enter PIN:",
	}
	for _, p := range twoFactorPrompts {
		if !isTwoFactorPrompt(p) {
			t.Fatalf("isTwoFactorPrompt(%q) = false, want true", p)
		}
		if isPasswordPrompt(p) {
			t.Fatalf("isPasswordPrompt(%q) = true, want false", p)
		}
	}
}

func TestExpandHomePathSupportsUnixAndWindowsTilde(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}

	cases := []struct {
		in   string
		want string
	}{
		{"~", home},
		{"~/.ssh/id_ed25519", filepath.Join(home, ".ssh", "id_ed25519")},
		{`~\.ssh\id_ed25519`, filepath.Join(home, ".ssh", "id_ed25519")},
		{"/etc/ssh/key", "/etc/ssh/key"},
	}
	for _, tc := range cases {
		got, err := expandHomePath(tc.in)
		if err != nil {
			t.Fatalf("expandHomePath(%q) err=%v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("expandHomePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPasswordPlusTOTPCombinedMethodsAndCascadingInvalidate(t *testing.T) {
	hostPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)

	const totpSecret = "JBSWY3DPEHPK3PXP"
	var jumpPwOK atomic.Bool

	// Jump server requires BOTH password AND keyboard-interactive TOTP (OpenSSH password,keyboard-interactive):
	// Round 1 advertises only password; PartialSuccessError switches to keyboard-interactive for Round 2.
	kbiStep := func(conn ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		if !jumpPwOK.Load() {
			return nil, errors.New("password step did not run before keyboard-interactive")
		}
		ans, err := client(conn.User(), "", []string{"Verification code: "}, []bool{true})
		if err != nil || len(ans) != 1 {
			return nil, errors.New("missing totp")
		}
		expected, _ := crypto.GenerateTOTP(totpSecret, time.Now())
		if ans[0] != expected {
			return nil, errors.New("bad totp")
		}
		return &ssh.Permissions{}, nil
	}
	jumpCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == "jump-pw" {
				jumpPwOK.Store(true)
				return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{
					KeyboardInteractiveCallback: kbiStep,
				}}
			}
			return nil, errors.New("bad password")
		},
	}
	jumpCfg.AddHostKey(hostSigner)

	targetCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == "target-pw" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("bad target password")
		},
	}
	targetCfg.AddHostKey(hostSigner)

	jumpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var srvWG sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = jumpLn.Close()
		_ = targetLn.Close()
		srvWG.Wait()
	})

	serveSSH := func(ln net.Listener, cfg *ssh.ServerConfig, allowForward bool, dialCount *atomic.Int32) {
		srvWG.Add(1)
		go func() {
			defer srvWG.Done()
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				if dialCount != nil {
					dialCount.Add(1)
				}
				srvWG.Add(1)
				go func(nc net.Conn) {
					defer srvWG.Done()
					defer nc.Close()
					sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
					if err != nil {
						return
					}
					defer sc.Close()
					go func() {
						<-ctx.Done()
						_ = sc.Close()
					}()
					go ssh.DiscardRequests(reqs)
					for newCh := range chans {
						if allowForward && newCh.ChannelType() == "direct-tcpip" {
							var d struct {
								DestAddr string
								DestPort uint32
								OrigAddr string
								OrigPort uint32
							}
							if err := ssh.Unmarshal(newCh.ExtraData(), &d); err != nil {
								_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
								continue
							}
							tc, err := net.DialTimeout("tcp", net.JoinHostPort(d.DestAddr, strconv.Itoa(int(d.DestPort))), 2*time.Second)
							if err != nil {
								_ = newCh.Reject(ssh.ConnectionFailed, err.Error())
								continue
							}
							ch, chReqs, err := newCh.Accept()
							if err != nil {
								_ = tc.Close()
								continue
							}
							go ssh.DiscardRequests(chReqs)
							go func() {
								var wg sync.WaitGroup
								wg.Add(2)
								go func() { defer wg.Done(); _, _ = io.Copy(ch, tc); _ = ch.CloseWrite() }()
								go func() { defer wg.Done(); _, _ = io.Copy(tc, ch); _ = tc.Close() }()
								wg.Wait()
								_ = ch.Close()
							}()
							continue
						}
						_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
					}
				}(c)
			}
		}()
	}

	var jumpDials, targetDials atomic.Int32
	serveSSH(jumpLn, jumpCfg, true, &jumpDials)
	serveSSH(targetLn, targetCfg, false, &targetDials)

	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cph, _ := crypto.NewCipher(bytes.Repeat([]byte{0x77}, 32))
	encJumpPW, _ := cph.Encrypt([]byte("jump-pw"))
	encTOTP, _ := cph.Encrypt([]byte(totpSecret))
	jumpCred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:                "jump-cred",
		AuthType:            store.AuthPassword,
		SecretEncrypted:     encJumpPW,
		TOTPSecretEncrypted: encTOTP,
	})
	encTargetPW, _ := cph.Encrypt([]byte("target-pw"))
	targetCred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "target-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encTargetPW,
	})

	jHost, jPortStr, _ := net.SplitHostPort(jumpLn.Addr().String())
	jPort, _ := strconv.Atoi(jPortStr)
	jumpHost, _ := st.CreateHost(ctx, store.HostInput{
		Name:         "jump",
		Address:      jHost,
		Port:         jPort,
		Username:     "ops",
		CredentialID: jumpCred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})

	tHost, tPortStr, _ := net.SplitHostPort(targetLn.Addr().String())
	tPort, _ := strconv.Atoi(tPortStr)
	targetHost, _ := st.CreateHost(ctx, store.HostInput{
		Name:         "target",
		Address:      tHost,
		Port:         tPort,
		Username:     "root",
		CredentialID: targetCred.ID,
		JumpHostIDs:  []string{jumpHost.ID},
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})

	mgr := NewConnectionManager(st, cph, slog.New(slog.DiscardHandler))
	mgr.SetJumpIdleTTL(time.Minute)
	t.Cleanup(mgr.CloseAll)

	// 1. AcquireTarget succeeds through password,keyboard-interactive jump + target.
	h1, err := mgr.AcquireTarget(ctx, targetHost.ID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget 1: %v", err)
	}
	if !jumpPwOK.Load() {
		t.Fatal("expected ssh.Password auth step to succeed before keyboard-interactive TOTP")
	}
	h1.Release()

	// 2. InvalidateByCredential(jumpCred.ID) must cascade and evict BOTH jump and jump->target!
	mgr.InvalidateByCredential(jumpCred.ID)

	mgr.mu.Lock()
	remaining := len(mgr.conns)
	mgr.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected cascading InvalidateByCredential to clear all 2 pooled conns, got %d remaining", remaining)
	}

	// Avoid TOTP replay window collision on immediate re-dial by resetting step tracker for test speed.
	mgr.mu.Lock()
	clear(mgr.lastTOTPStep)
	mgr.mu.Unlock()

	h2, err := mgr.AcquireTarget(ctx, targetHost.ID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget 2 after invalidation: %v", err)
	}
	h2.Release()
	if jumpDials.Load() != 2 || targetDials.Load() != 2 {
		t.Fatalf("expected fresh jump & target re-dials after cascading invalidation, got jump=%d target=%d",
			jumpDials.Load(), targetDials.Load())
	}
}

func TestSingleflightCancelIsolationAndInflightInvalidation(t *testing.T) {
	hostPriv, _ := rsa.GenerateKey(rand.Reader, 2048)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)

	dialReached := make(chan struct{}, 4)
	releaseAuth := make(chan struct{})

	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			select {
			case dialReached <- struct{}{}:
			default:
			}
			<-releaseAuth
			if string(pass) == "pw" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("bad")
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var srvWG sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		srvWG.Wait()
	})

	srvWG.Add(1)
	go func() {
		defer srvWG.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			srvWG.Add(1)
			go func(nc net.Conn) {
				defer srvWG.Done()
				defer nc.Close()
				sc, _, reqs, err := ssh.NewServerConn(nc, srvCfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				<-ctx.Done()
			}(c)
		}
	}()

	st, _ := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() { _ = st.Close() })
	cph, _ := crypto.NewCipher(bytes.Repeat([]byte{0x88}, 32))
	encPW, _ := cph.Encrypt([]byte("pw"))
	cred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "sf-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPW,
	})
	hAddr, hPortStr, _ := net.SplitHostPort(ln.Addr().String())
	hPort, _ := strconv.Atoi(hPortStr)
	host, _ := st.CreateHost(ctx, store.HostInput{
		Name:         "sf-host",
		Address:      hAddr,
		Port:         hPort,
		Username:     "ops",
		CredentialID: cred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})

	mgr := NewConnectionManager(st, cph, slog.New(slog.DiscardHandler))
	t.Cleanup(mgr.CloseAll)

	// 1. Caller 1 cancels ctx1 while Caller 2 stays alive; Caller 2 must still succeed!
	ctx1, cancel1 := context.WithCancel(ctx)
	var err1, err2 error
	var h2 *TargetHandle
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err1 = mgr.AcquireTarget(ctx1, host.ID, nil)
	}()

	<-dialReached
	wg.Add(1)
	go func() {
		defer wg.Done()
		h2, err2 = mgr.AcquireTarget(ctx, host.ID, nil)
	}()

	// Wait until Caller 2 is registered as second waiter on inflight singleflight call.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mgr.mu.Lock()
		call := mgr.inflight[host.ID]
		waiters := 0
		if call != nil {
			waiters = call.waiters
		}
		mgr.mu.Unlock()
		if waiters == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel1()
	// Give Caller 1 a moment to return context.Canceled, then unblock server auth.
	time.Sleep(25 * time.Millisecond)
	close(releaseAuth)
	wg.Wait()

	if !errors.Is(err1, context.Canceled) {
		t.Fatalf("expected Caller 1 to get context.Canceled, got %v", err1)
	}
	if err2 != nil || h2 == nil {
		t.Fatalf("expected Caller 2 to succeed despite Caller 1 cancel, got h2=%v err2=%v", h2, err2)
	}
	h2.Release()

	// 2. Test InvalidateHost during an in-flight dial: completed connection must NOT be cached.
	mgr.InvalidateHost(host.ID)
	releaseAuth = make(chan struct{})
	// Drain dialReached
	for len(dialReached) > 0 {
		<-dialReached
	}

	var err3 error
	var wg3 sync.WaitGroup
	wg3.Add(1)
	go func() {
		defer wg3.Done()
		_, err3 = mgr.AcquireTarget(ctx, host.ID, nil)
	}()

	<-dialReached
	mgr.InvalidateHost(host.ID)
	close(releaseAuth)
	wg3.Wait()

	if err3 == nil {
		t.Fatal("expected error for dial invalidated mid-flight, got nil")
	}
	mgr.mu.Lock()
	cached := len(mgr.conns)
	mgr.mu.Unlock()
	if cached != 0 {
		t.Fatalf("expected invalidated in-flight dial not to be cached, got %d conns", cached)
	}
}

func TestBuildAuthMethodsKBIOrderAndLiveDialSingleHop(t *testing.T) {
	hostPriv, _ := rsa.GenerateKey(rand.Reader, 2048)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)

	const totpSecret = "JBSWY3DPEHPK3PXP"
	var pwCalled atomic.Bool

	// Server accepts both password and keyboard-interactive; if client tries keyboard-interactive first,
	// PasswordCallback will never be called.
	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, _ []byte) (*ssh.Permissions, error) {
			pwCalled.Store(true)
			return nil, errors.New("unexpected password attempt before kbi")
		},
		KeyboardInteractiveCallback: func(conn ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			ans, err := client(conn.User(), "", []string{"Password: ", "Verification code: "}, []bool{false, true})
			if err != nil || len(ans) != 2 {
				return nil, errors.New("bad kbi args")
			}
			expected, _ := crypto.GenerateTOTP(totpSecret, time.Now())
			if ans[0] != "my-pw" || ans[1] != expected {
				return nil, errors.New("bad credentials")
			}
			return &ssh.Permissions{}, nil
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var srvWG sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		srvWG.Wait()
	})

	srvWG.Add(1)
	go func() {
		defer srvWG.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			srvWG.Add(1)
			go func(nc net.Conn) {
				defer srvWG.Done()
				defer nc.Close()
				sc, chans, reqs, err := ssh.NewServerConn(nc, srvCfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go func() {
					<-ctx.Done()
					_ = sc.Close()
				}()
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
				}
			}(c)
		}
	}()

	st, _ := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() { _ = st.Close() })
	cph, _ := crypto.NewCipher(bytes.Repeat([]byte{0x55}, 32))
	encPW, _ := cph.Encrypt([]byte("my-pw"))
	encTOTP, _ := cph.Encrypt([]byte(totpSecret))
	cred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:                "kbi-first-cred",
		AuthType:            store.AuthPassword,
		SecretEncrypted:     encPW,
		TOTPSecretEncrypted: encTOTP,
	})
	addr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	host, _ := st.CreateHost(ctx, store.HostInput{
		Name:         "kbi-first-host",
		Address:      addr,
		Port:         port,
		Username:     "ops",
		CredentialID: cred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})

	mgr := NewConnectionManager(st, cph, slog.New(slog.DiscardHandler))
	t.Cleanup(mgr.CloseAll)

	// Verify dialSingleHop with context.AfterFunc keeps the connection alive after handshake completes.
	client, err := dialSingleHop(ctx, nil, host, func(authCtx context.Context, extendDeadline func(time.Duration)) ([]ssh.AuthMethod, error) {
		return mgr.buildAuthMethods(authCtx, host, extendDeadline, nil)
	})
	if err != nil {
		t.Fatalf("dialSingleHop failed: %v", err)
	}
	defer client.Close()

	if pwCalled.Load() {
		t.Fatal("expected keyboard-interactive to be tried before ssh.Password when totpSecret != \"\"")
	}
	// Connection must remain live after dialSingleHop returns.
	if _, _, err := client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("expected live connection after dialSingleHop, got %v", err)
	}
}

func TestConnectionManagerEvictsAbruptlyClosedConnViaWait(t *testing.T) {
	hostPriv, _ := rsa.GenerateKey(rand.Reader, 2048)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)

	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == "pw" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("bad")
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var srvWG sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		srvWG.Wait()
	})

	var dialCount atomic.Int32
	var mu sync.Mutex
	var conns []*ssh.ServerConn

	srvWG.Add(1)
	go func() {
		defer srvWG.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			dialCount.Add(1)
			srvWG.Add(1)
			go func(nc net.Conn) {
				defer srvWG.Done()
				defer nc.Close()
				sc, chans, reqs, err := ssh.NewServerConn(nc, srvCfg)
				if err != nil {
					return
				}
				mu.Lock()
				conns = append(conns, sc)
				mu.Unlock()
				defer sc.Close()
				go func() {
					<-ctx.Done()
					_ = sc.Close()
				}()
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
				}
			}(c)
		}
	}()

	st, _ := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() { _ = st.Close() })
	cph, _ := crypto.NewCipher(bytes.Repeat([]byte{0x66}, 32))
	encPW, _ := cph.Encrypt([]byte("pw"))
	cred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "wait-evict-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPW,
	})
	addr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	host, _ := st.CreateHost(ctx, store.HostInput{
		Name:         "wait-evict-host",
		Address:      addr,
		Port:         port,
		Username:     "ops",
		CredentialID: cred.ID,
		KeepaliveSec: 0, // No keepalive: eviction must happen solely via client.Wait()
		TimeoutSec:   5,
	})

	mgr := NewConnectionManager(st, cph, slog.New(slog.DiscardHandler))
	mgr.SetJumpIdleTTL(time.Minute)
	t.Cleanup(mgr.CloseAll)

	discCh := make(chan error, 1)
	h1, err := mgr.AcquireChain(ctx, []store.SSHHost{host}, func(discErr error) {
		discCh <- discErr
	})
	if err != nil {
		t.Fatalf("AcquireChain 1: %v", err)
	}
	// Release into idle jump pool (keepWarm = true), then abruptly drop server conn #1.
	// Wait: listener is removed on Release, so keep h1 active for listener check OR test both!
	mu.Lock()
	sc1 := conns[0]
	mu.Unlock()
	_ = sc1.Close()

	select {
	case err := <-discCh:
		if err == nil {
			t.Fatal("expected non-nil error in disconnect listener")
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for client.Wait() disconnect listener")
	}

	h1.Release()

	// Next AcquireChain must dial a fresh live connection (#2) instead of reusing dead #1!
	h2, err := mgr.AcquireChain(ctx, []store.SSHHost{host}, nil)
	if err != nil {
		t.Fatalf("AcquireChain 2: %v", err)
	}
	defer h2.Release()

	if dialCount.Load() != 2 {
		t.Fatalf("expected fresh dial (#2) after abrupt server drop, got dialCount=%d", dialCount.Load())
	}
	if _, _, err := h2.Client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("expected fresh h2 connection to be alive, got %v", err)
	}
}

func TestAcquireSFTPTargetXRDPAndInvalidateByCredential(t *testing.T) {
	hostPriv, _ := rsa.GenerateKey(rand.Reader, 2048)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)

	var dialCount atomic.Int32
	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "ssh-ops" && string(pass) == "ssh-secret" {
				return &ssh.Permissions{}, nil
			}
			if c.User() == "rdp-user" && string(pass) == "rdp-secret" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("unauthorized")
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var srvWG sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		srvWG.Wait()
	})
	srvWG.Add(1)
	go func() {
		defer srvWG.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			srvWG.Add(1)
			dialCount.Add(1)
			go func(nc net.Conn) {
				defer srvWG.Done()
				defer nc.Close()
				sc, chans, reqs, err := ssh.NewServerConn(nc, srvCfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go func() {
					<-ctx.Done()
					_ = sc.Close()
				}()
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
				}
			}(c)
		}
	}()

	st, _ := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() { _ = st.Close() })
	cph, _ := crypto.NewCipher(bytes.Repeat([]byte{0x77}, 32))
	encRDP, _ := cph.Encrypt([]byte("rdp-secret"))
	encSSH, _ := cph.Encrypt([]byte("ssh-secret"))

	rdpCred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "rdp-pw",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encRDP,
	})
	if err != nil {
		t.Fatal(err)
	}
	sshCred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "ssh-pw",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encSSH,
	})
	if err != nil {
		t.Fatal(err)
	}

	addr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	sshPort, _ := strconv.Atoi(portStr)

	winHost, err := st.CreateHost(ctx, store.HostInput{
		Name:         "win-rdp",
		Protocol:     store.ProtocolRDP,
		Address:      addr,
		Port:         3389,
		Username:     "rdp-user",
		CredentialID: rdpCred.ID,
		RDPOptions:   &store.RDPOptions{ServerType: store.RDPServerWindows},
	})
	if err != nil {
		t.Fatal(err)
	}
	xrdpDisabled, err := st.CreateHost(ctx, store.HostInput{
		Name:         "xrdp-disabled",
		Protocol:     store.ProtocolRDP,
		Address:      addr,
		Port:         3389,
		Username:     "rdp-user",
		CredentialID: rdpCred.ID,
		DisableSFTP:  true,
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         sshPort,
			SSHUsername:     "ssh-ops",
			SSHCredentialID: sshCred.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	xrdpNoAuth, err := st.CreateHost(ctx, store.HostInput{
		Name:       "xrdp-no-auth",
		Protocol:   store.ProtocolRDP,
		Address:    addr,
		Port:       3389,
		Username:   "rdp-user",
		RDPOptions: &store.RDPOptions{ServerType: store.RDPServerXRDP, SSHPort: sshPort},
	})
	if err != nil {
		t.Fatal(err)
	}
	xrdpCustom, err := st.CreateHost(ctx, store.HostInput{
		Name:         "xrdp-custom-ssh",
		Protocol:     store.ProtocolRDP,
		Address:      addr,
		Port:         3389,
		Username:     "rdp-user",
		CredentialID: rdpCred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         sshPort,
			SSHUsername:     "ssh-ops",
			SSHCredentialID: sshCred.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	xrdpFallback, err := st.CreateHost(ctx, store.HostInput{
		Name:         "xrdp-fallback-ssh",
		Protocol:     store.ProtocolRDP,
		Address:      addr,
		Port:         3389,
		Username:     "rdp-user",
		CredentialID: rdpCred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
		RDPOptions: &store.RDPOptions{
			ServerType: store.RDPServerXRDP,
			SSHPort:    sshPort,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.DiscardHandler)
	mgr := NewConnectionManager(st, cph, logger)
	sesMgr := NewSessionManager(st, mgr, time.Minute, logger)
	t.Cleanup(func() {
		sesMgr.CloseAll()
		mgr.CloseAll()
	})

	// Reject Windows RDP, disabled xRDP, and xRDP without SSH auth with ErrSFTPUnsupported.
	for _, h := range []store.SSHHost{winHost, xrdpDisabled, xrdpNoAuth} {
		if _, err := mgr.AcquireSFTPTarget(ctx, h.ID, nil); !errors.Is(err, ErrSFTPUnsupported) {
			t.Fatalf("AcquireSFTPTarget(%s) err = %v, want ErrSFTPUnsupported", h.Name, err)
		}
	}

	// AcquireTarget and SessionManager.CreateSession must STILL reject all RDP hosts including xRDP.
	if _, err := mgr.AcquireTarget(ctx, xrdpCustom.ID, nil); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("AcquireTarget(xrdp) err = %v, want ErrInvalid", err)
	}
	if _, err := sesMgr.CreateSession(ctx, xrdpCustom.ID, 80, 24); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("CreateSession(xrdp) err = %v, want ErrInvalid", err)
	}

	// AcquireSFTPTarget succeeds on xRDP with independent SSH settings and resolves target hop fields.
	hCustom, err := mgr.AcquireSFTPTarget(ctx, xrdpCustom.ID, nil)
	if err != nil {
		t.Fatalf("AcquireSFTPTarget(xrdpCustom): %v", err)
	}
	if hCustom.Host.Port != sshPort || hCustom.Host.Username != "ssh-ops" || hCustom.Host.CredentialID != sshCred.ID {
		t.Fatalf("expected resolved SSH target hop, got %+v", hCustom.Host)
	}
	hCustom.Release()

	// Calling InvalidateByCredential on the unused RDP password cred must NOT evict xrdpCustom if keepWarm,
	// and more importantly calling InvalidateByCredential(sshCred.ID) MUST evict an active xrdpCustom pooledConn.
	hCustomActive, err := mgr.AcquireSFTPTarget(ctx, xrdpCustom.ID, nil)
	if err != nil {
		t.Fatalf("AcquireSFTPTarget(xrdpCustom) 2: %v", err)
	}
	dialsBefore := dialCount.Load()
	mgr.InvalidateByCredential(rdpCred.ID)
	hCustomReuse, err := mgr.AcquireSFTPTarget(ctx, xrdpCustom.ID, nil)
	if err != nil {
		t.Fatalf("AcquireSFTPTarget(xrdpCustom) reuse after unrelated cred invalidation: %v", err)
	}
	if dialCount.Load() != dialsBefore {
		t.Fatalf("expected unrelated RDP credential invalidation not to evict xrdpCustom SFTP conn")
	}
	hCustomActive.Release()
	hCustomReuse.Release()

	hCustomActive2, err := mgr.AcquireSFTPTarget(ctx, xrdpCustom.ID, nil)
	if err != nil {
		t.Fatalf("AcquireSFTPTarget(xrdpCustom) 3: %v", err)
	}
	mgr.InvalidateByCredential(sshCred.ID)
	dialsBefore = dialCount.Load()
	hCustomFresh, err := mgr.AcquireSFTPTarget(ctx, xrdpCustom.ID, nil)
	if err != nil {
		t.Fatalf("AcquireSFTPTarget(xrdpCustom) after sshCred invalidation: %v", err)
	}
	if dialCount.Load() != dialsBefore+1 {
		t.Fatalf("expected InvalidateByCredential(%s) to evict xRDP SFTP conn and force fresh dial", sshCred.ID)
	}
	hCustomActive2.Release()
	hCustomFresh.Release()

	// Fallback xRDP uses RDP password credential and is invalidated by InvalidateByCredential(rdpCred.ID).
	hFallback, err := mgr.AcquireSFTPTarget(ctx, xrdpFallback.ID, nil)
	if err != nil {
		t.Fatalf("AcquireSFTPTarget(xrdpFallback): %v", err)
	}
	if hFallback.Host.Username != "rdp-user" || hFallback.Host.CredentialID != rdpCred.ID {
		t.Fatalf("expected fallback SSH username/cred, got %+v", hFallback.Host)
	}
	mgr.InvalidateByCredential(rdpCred.ID)
	dialsBefore = dialCount.Load()
	hFallback2, err := mgr.AcquireSFTPTarget(ctx, xrdpFallback.ID, nil)
	if err != nil {
		t.Fatalf("AcquireSFTPTarget(xrdpFallback) after rdpCred invalidation: %v", err)
	}
	if dialCount.Load() != dialsBefore+1 {
		t.Fatalf("expected InvalidateByCredential(%s) to evict fallback xRDP SFTP conn", rdpCred.ID)
	}
	hFallback.Release()
	hFallback2.Release()
}

func TestTestConnectionXRDP(t *testing.T) {
	hostPriv, _ := rsa.GenerateKey(rand.Reader, 2048)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)

	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "ssh-ops" && string(pass) == "ssh-pw" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("unauthorized")
		},
	}
	srvCfg.AddHostKey(hostSigner)

	sshLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rdpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr, closedPortStr, _ := net.SplitHostPort(closedLn.Addr().String())
	closedPort, _ := strconv.Atoi(closedPortStr)
	_ = closedLn.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = sshLn.Close()
		_ = rdpLn.Close()
		wg.Wait()
	})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := sshLn.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(nc net.Conn) {
				defer wg.Done()
				defer nc.Close()
				sc, chans, reqs, err := ssh.NewServerConn(nc, srvCfg)
				if err != nil {
					return
				}
				defer sc.Close()
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
				}
			}(c)
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := rdpLn.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	st, _ := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() { _ = st.Close() })
	cph, _ := crypto.NewCipher(bytes.Repeat([]byte{0x88}, 32))
	encPW, _ := cph.Encrypt([]byte("ssh-pw"))
	sshCred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "ssh-pw",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPW,
	})

	_, rdpPortStr, _ := net.SplitHostPort(rdpLn.Addr().String())
	rdpPort, _ := strconv.Atoi(rdpPortStr)
	_, sshPortStr, _ := net.SplitHostPort(sshLn.Addr().String())
	sshPort, _ := strconv.Atoi(sshPortStr)

	mgr := NewConnectionManager(st, cph, slog.New(slog.DiscardHandler))
	t.Cleanup(mgr.CloseAll)

	// 1. xRDP with both RDP TCP and SSH/SFTP reachable -> Reachable=true with combined banner.
	bothOK, err := st.CreateHost(ctx, store.HostInput{
		Name:       "xrdp-both-ok",
		Protocol:   store.ProtocolRDP,
		Address:    closedAddr,
		Port:       rdpPort,
		TimeoutSec: 5,
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         sshPort,
			SSHUsername:     "ssh-ops",
			SSHCredentialID: sshCred.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := mgr.TestConnection(ctx, bothOK.ID)
	if err != nil {
		t.Fatalf("TestConnection bothOK: %v", err)
	}
	if !res.Reachable || !strings.Contains(res.ServerBanner, "RDP TCP reachable") || !strings.Contains(res.ServerBanner, "SSH-") {
		t.Fatalf("expected Reachable=true with RDP + SSH banner, got %+v", res)
	}

	// 2. xRDP with DisableSFTP=true and unreachable SSH port -> skips SSH check, returns Reachable=true.
	disabledSFTP, err := st.CreateHost(ctx, store.HostInput{
		Name:        "xrdp-disable-sftp",
		Protocol:    store.ProtocolRDP,
		Address:     closedAddr,
		Port:        rdpPort,
		DisableSFTP: true,
		TimeoutSec:  5,
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         closedPort,
			SSHUsername:     "ssh-ops",
			SSHCredentialID: sshCred.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err = mgr.TestConnection(ctx, disabledSFTP.ID)
	if err != nil {
		t.Fatalf("TestConnection disabledSFTP: %v", err)
	}
	if !res.Reachable || res.ServerBanner != "RDP TCP reachable" {
		t.Fatalf("expected Reachable=true skipping SSH when DisableSFTP=true, got %+v", res)
	}

	// 3. xRDP without SSH auth and unreachable SSH port -> skips SSH check, returns Reachable=true.
	noAuth, err := st.CreateHost(ctx, store.HostInput{
		Name:       "xrdp-no-ssh-auth",
		Protocol:   store.ProtocolRDP,
		Address:    closedAddr,
		Port:       rdpPort,
		TimeoutSec: 5,
		RDPOptions: &store.RDPOptions{
			ServerType: store.RDPServerXRDP,
			SSHPort:    closedPort,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err = mgr.TestConnection(ctx, noAuth.ID)
	if err != nil {
		t.Fatalf("TestConnection noAuth: %v", err)
	}
	if !res.Reachable || res.ServerBanner != "RDP TCP reachable" {
		t.Fatalf("expected Reachable=true skipping SSH when unconfigured, got %+v", res)
	}

	// 4. xRDP with reachable RDP TCP but unreachable SSH port -> Reachable=false, clearly indicates SSH/SFTP error.
	sshFail, err := st.CreateHost(ctx, store.HostInput{
		Name:       "xrdp-ssh-fail",
		Protocol:   store.ProtocolRDP,
		Address:    closedAddr,
		Port:       rdpPort,
		TimeoutSec: 5,
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         closedPort,
			SSHUsername:     "ssh-ops",
			SSHCredentialID: sshCred.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err = mgr.TestConnection(ctx, sshFail.ID)
	if err != nil {
		t.Fatalf("TestConnection sshFail: %v", err)
	}
	if res.Reachable || !strings.Contains(res.Error, "SSH/SFTP") {
		t.Fatalf("expected Reachable=false with SSH/SFTP error source, got %+v", res)
	}

	// 5. xRDP with unreachable RDP port -> Reachable=false, clearly indicates RDP error.
	rdpFail, err := st.CreateHost(ctx, store.HostInput{
		Name:       "xrdp-rdp-fail",
		Protocol:   store.ProtocolRDP,
		Address:    closedAddr,
		Port:       closedPort,
		TimeoutSec: 5,
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         sshPort,
			SSHUsername:     "ssh-ops",
			SSHCredentialID: sshCred.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err = mgr.TestConnection(ctx, rdpFail.ID)
	if err != nil {
		t.Fatalf("TestConnection rdpFail: %v", err)
	}
	if res.Reachable || !strings.Contains(res.Error, "RDP") {
		t.Fatalf("expected Reachable=false with RDP error source, got %+v", res)
	}
}

func TestTOTPReplayKeyScopedPerJumpAccount(t *testing.T) {
	hostA := store.SSHHost{ID: "host-a", Address: "10.0.0.10", Port: 22, Username: "ops", CredentialID: "shared-cred"}
	hostB := store.SSHHost{ID: "host-b", Address: "10.0.0.11", Port: 22, Username: "ops", CredentialID: "shared-cred"}
	if got, want := totpReplayKey(hostA), "10.0.0.10:22|ops"; got != want {
		t.Fatalf("hostA key = %q, want %q", got, want)
	}
	if got := totpReplayKey(hostB); got == totpReplayKey(hostA) {
		t.Fatalf("different jump hosts sharing a credential must get distinct replay keys, both got %q", got)
	}

	// Editing the credential binding for the same server/account must not reset
	// replay protection.
	sameAccount := hostA
	sameAccount.CredentialID = "another-cred"
	if got := totpReplayKey(sameAccount); got != totpReplayKey(hostA) {
		t.Fatalf("same jump account with changed credential got key %q, want %q", got, totpReplayKey(hostA))
	}

	// Hostnames are normalized, and a different account on the same host is a
	// separate replay scope.
	upper := store.SSHHost{ID: "host-c", Address: " JUMP.Example.COM ", Port: 2222, Username: "admin"}
	if got, want := totpReplayKey(upper), "jump.example.com:2222|admin"; got != want {
		t.Fatalf("normalized key = %q, want %q", got, want)
	}
	otherUser := upper
	otherUser.Username = "ops"
	if totpReplayKey(otherUser) == totpReplayKey(upper) {
		t.Fatal("different accounts on the same jump host must get distinct replay keys")
	}
}
