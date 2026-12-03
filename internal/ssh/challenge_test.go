package ssh

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"testbench/internal/crypto"
	"testbench/internal/store"
)

func TestAuthChallengeManagerLifecycle(t *testing.T) {
	mgr := NewAuthChallengeManager()
	ch, unsub := mgr.Subscribe()
	defer unsub()

	host := store.SSHHost{
		ID:      "host-1",
		Name:    "jump-prod",
		Address: "10.0.0.1",
	}

	type result struct {
		answers []string
		err     error
	}
	resCh := make(chan result, 1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	go func() {
		ans, err := mgr.Request(ctx, host, "alice", "2FA Required", []string{"Verification code: "}, []bool{true})
		resCh <- result{answers: ans, err: err}
	}()

	var challengeID string
	select {
	case snap := <-ch:
		if len(snap) != 1 {
			t.Fatalf("expected 1 challenge in snapshot, got %d", len(snap))
		}
		challengeID = snap[0].ID
		if snap[0].HostName != "jump-prod" || snap[0].User != "alice" {
			t.Fatalf("unexpected challenge metadata: %+v", snap[0])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for challenge broadcast")
	}

	if err := mgr.Respond(challengeID, []string{"123456"}, false); err != nil {
		t.Fatalf("Respond: %v", err)
	}
	<-ch // drain broadcast emitted by Respond clearing pending

	res := <-resCh
	if res.err != nil {
		t.Fatalf("Request failed: %v", res.err)
	}
	if len(res.answers) != 1 || res.answers[0] != "123456" {
		t.Fatalf("got answers %v, want [123456]", res.answers)
	}

	if pending := mgr.ListPending(); len(pending) != 0 {
		t.Fatalf("expected 0 pending challenges, got %d", len(pending))
	}

	// Cancel case
	resCh2 := make(chan result, 1)
	go func() {
		ans, err := mgr.Request(ctx, host, "alice", "", []string{"OTP: "}, []bool{false})
		resCh2 <- result{answers: ans, err: err}
	}()

	snap2 := <-ch
	if len(snap2) != 1 {
		t.Fatalf("expected 1 pending challenge, got %d", len(snap2))
	}
	if err := mgr.Respond(snap2[0].ID, nil, true); err != nil {
		t.Fatalf("Respond cancel: %v", err)
	}
	res2 := <-resCh2
	if !errors.Is(res2.err, ErrAuthChallengeCanceled) {
		t.Fatalf("got err %v, want ErrAuthChallengeCanceled", res2.err)
	}
}

func TestTwoFactorJumpTOTPAndInteractiveAndIdleTTL(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(tmpDir, "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cipher, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}

	logger := slog.New(slog.DiscardHandler)
	connMgr := NewConnectionManager(st, cipher, logger)
	connMgr.SetJumpIdleTTL(200 * time.Millisecond)
	t.Cleanup(connMgr.CloseAll)

	// Host server key
	serverPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	serverSigner, err := ssh.NewSignerFromKey(serverPriv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}

	const totpSecret = "JBSWY3DPEHPK3PXP"
	const targetPassword = "target-secret"
	var jumpAuthDials atomic.Int32
	var requireInteractiveMode atomic.Bool

	jumpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen jump: %v", err)
	}
	t.Cleanup(func() { _ = jumpLn.Close() })

	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen target: %v", err)
	}
	t.Cleanup(func() { _ = targetLn.Close() })

	// Target SSH server accepts simple password.
	targetCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == targetPassword {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("bad password")
		},
	}
	targetCfg.AddHostKey(serverSigner)
	go acceptSimpleSSHLoop(t, targetLn, targetCfg, false)

	// Jump SSH server accepts password + keyboard-interactive 2FA (TOTP or fixed interactive token).
	jumpCfg := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(conn ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := client(conn.User(), "Authenticator required", []string{"Verification code: "}, []bool{true})
			if err != nil {
				return nil, err
			}
			if len(answers) != 1 {
				return nil, errors.New("missing answer")
			}
			if requireInteractiveMode.Load() {
				if answers[0] == "654321" {
					jumpAuthDials.Add(1)
					return &ssh.Permissions{}, nil
				}
				return nil, errors.New("bad interactive code")
			}

			expected, err := crypto.GenerateTOTP(totpSecret, time.Now())
			if err != nil {
				return nil, err
			}
			if answers[0] == expected {
				jumpAuthDials.Add(1)
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("bad totp code %q != %q", answers[0], expected)
		},
	}
	jumpCfg.AddHostKey(serverSigner)
	go acceptSimpleSSHLoop(t, jumpLn, jumpCfg, true)

	encJumpPass, _ := cipher.Encrypt([]byte("jump-pass"))
	encTOTP, _ := cipher.Encrypt([]byte(totpSecret))
	jumpCredTOTP, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:                "jump-totp",
		AuthType:            store.AuthPassword,
		SecretEncrypted:     encJumpPass,
		TOTPSecretEncrypted: encTOTP,
	})
	if err != nil {
		t.Fatalf("create jump totp cred: %v", err)
	}

	encTargetPass, _ := cipher.Encrypt([]byte(targetPassword))
	targetCred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "target-pass",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encTargetPass,
	})
	if err != nil {
		t.Fatalf("create target cred: %v", err)
	}

	jumpHostAddr, jumpPortStr, _ := net.SplitHostPort(jumpLn.Addr().String())
	jumpPort, _ := strconv.Atoi(jumpPortStr)
	jumpHost, err := st.CreateHost(ctx, store.HostInput{
		Name:         "bastion",
		Address:      jumpHostAddr,
		Port:         jumpPort,
		Username:     "ops",
		CredentialID: jumpCredTOTP.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("create jump host: %v", err)
	}

	targetAddr, targetPortStr, _ := net.SplitHostPort(targetLn.Addr().String())
	targetPort, _ := strconv.Atoi(targetPortStr)
	targetHost, err := st.CreateHost(ctx, store.HostInput{
		Name:         "app",
		Address:      targetAddr,
		Port:         targetPort,
		Username:     "root",
		CredentialID: targetCred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
		JumpHostIDs:  []string{jumpHost.ID},
	})
	if err != nil {
		t.Fatalf("create target host: %v", err)
	}

	// 1. TOTP auto-fills without popping challenge UI, and Idle TTL preserves jump connection.
	h1, err := connMgr.AcquireTarget(ctx, targetHost.ID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget 1 failed: %v", err)
	}
	if jumpAuthDials.Load() != 1 {
		t.Fatalf("jumpAuthDials = %d, want 1", jumpAuthDials.Load())
	}
	h1.Release()

	// Immediately re-acquire within JumpIdleTTL (200ms) -> reuses pooled jump without re-auth!
	h2, err := connMgr.AcquireTarget(ctx, targetHost.ID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget 2 failed: %v", err)
	}
	if jumpAuthDials.Load() != 1 {
		t.Fatalf("expected pooled jump reuse within TTL, jumpAuthDials = %d", jumpAuthDials.Load())
	}
	h2.Release()

	// Wait past JumpIdleTTL so jump expires and closes.
	time.Sleep(350 * time.Millisecond)

	// 2. Clear TOTP on credential and verify interactive 2FA prompt works end-to-end.
	requireInteractiveMode.Store(true)
	_, err = st.UpdateCredential(ctx, jumpCredTOTP.ID, store.CredentialRecord{
		Name:       "jump-totp",
		AuthType:   store.AuthPassword,
		KeepSecret: true,
		ClearTOTP:  true,
	})
	if err != nil {
		t.Fatalf("clear TOTP failed: %v", err)
	}

	subCh, unsub := connMgr.Challenges().Subscribe()
	defer unsub()

	type acqRes struct {
		h   *TargetHandle
		err error
	}
	acqDone := make(chan acqRes, 1)
	go func() {
		h, aErr := connMgr.AcquireTarget(ctx, targetHost.ID, nil)
		acqDone <- acqRes{h: h, err: aErr}
	}()

	select {
	case snap := <-subCh:
		if len(snap) != 1 {
			t.Fatalf("expected 1 interactive challenge, got %d", len(snap))
		}
		if err := connMgr.Challenges().Respond(snap[0].ID, []string{"654321"}, false); err != nil {
			t.Fatalf("Respond interactive 2FA: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for interactive 2FA challenge")
	}

	res := <-acqDone
	if res.err != nil {
		t.Fatalf("AcquireTarget with interactive 2FA failed: %v", res.err)
	}
	res.h.Release()
	if jumpAuthDials.Load() != 2 {
		t.Fatalf("jumpAuthDials = %d, want 2", jumpAuthDials.Load())
	}
}

func TestPasswordPlusTOTPRetryFallsBackToInteractiveModal(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cipher, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.DiscardHandler)
	connMgr := NewConnectionManager(st, cipher, logger)
	t.Cleanup(connMgr.CloseAll)

	serverPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	serverSigner, err := ssh.NewSignerFromKey(serverPriv)
	if err != nil {
		t.Fatal(err)
	}

	const expectedPW = "pam-pass"
	const fallbackCode = "777888"

	// Server simulates PAM password -> code flow where auto-generated TOTP is rejected once
	// (e.g. replay protection or clock drift), but interactive manual entry succeeds on retry.
	var kbiAttempt atomic.Int32
	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			// Require keyboard-interactive (reject single-factor password auth).
			return nil, errors.New("2fa required")
		},
		KeyboardInteractiveCallback: func(conn ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			kbiAttempt.Add(1)
			pwAns, err := client(conn.User(), "", []string{"Password: "}, []bool{false})
			if err != nil || len(pwAns) != 1 || pwAns[0] != expectedPW {
				return nil, errors.New("bad password")
			}
			codeAns, err := client(conn.User(), "", []string{"Enter verification code: "}, []bool{true})
			if err != nil || len(codeAns) != 1 {
				return nil, errors.New("missing code")
			}
			if codeAns[0] == fallbackCode {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("stale or rejected TOTP")
		},
	}
	srvCfg.AddHostKey(serverSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go acceptSimpleSSHLoop(t, ln, srvCfg, false)

	encPW, _ := cipher.Encrypt([]byte(expectedPW))
	encTOTP, _ := cipher.Encrypt([]byte("JBSWY3DPEHPK3PXP"))
	cred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:                "pam-2fa-cred",
		AuthType:            store.AuthPassword,
		SecretEncrypted:     encPW,
		TOTPSecretEncrypted: encTOTP,
	})
	if err != nil {
		t.Fatal(err)
	}

	addr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	host, err := st.CreateHost(ctx, store.HostInput{
		Name:         "pam-jumper",
		Address:      addr,
		Port:         port,
		Username:     "ops",
		CredentialID: cred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatal(err)
	}

	subCh, unsub := connMgr.Challenges().Subscribe()
	defer unsub()

	type acqRes struct {
		h   *TargetHandle
		err error
	}
	done := make(chan acqRes, 1)
	go func() {
		h, aErr := connMgr.AcquireTarget(ctx, host.ID, nil)
		done <- acqRes{h: h, err: aErr}
	}()

	select {
	case snap := <-subCh:
		if len(snap) != 1 {
			t.Fatalf("expected 1 challenge on TOTP retry fallback, got %d", len(snap))
		}
		if len(snap[0].Questions) != 1 || snap[0].Questions[0] != "Enter verification code: " {
			t.Fatalf("expected only OTP prompt on fallback (password auto-filled), got %v", snap[0].Questions)
		}
		if err := connMgr.Challenges().Respond(snap[0].ID, []string{fallbackCode}, false); err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for TOTP retry fallback modal")
	}

	res := <-done
	if res.err != nil {
		t.Fatalf("expected fallback login to succeed, got err: %v", res.err)
	}
	res.h.Release()
	if got := kbiAttempt.Load(); got != 2 {
		t.Fatalf("kbiAttempt = %d, want 2 (1 auto-TOTP + 1 interactive fallback)", got)
	}

	// Verify pure non-2FA wrong-password host does NOT pop interactive modal on retry.
	wrongPWServer := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(conn ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			_, _ = client(conn.User(), "", []string{"Password: "}, []bool{false})
			return nil, errors.New("permission denied")
		},
	}
	wrongPWServer.AddHostKey(serverSigner)
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln2.Close() })
	go acceptSimpleSSHLoop(t, ln2, wrongPWServer, false)

	encWrongTOTP, _ := cipher.Encrypt([]byte("JBSWY3DPEHPK3PXP"))
	credWrong, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:                "wrong-pw-cred",
		AuthType:            store.AuthPassword,
		SecretEncrypted:     encPW,
		TOTPSecretEncrypted: encWrongTOTP,
	})
	addr2, portStr2, _ := net.SplitHostPort(ln2.Addr().String())
	port2, _ := strconv.Atoi(portStr2)
	host2, _ := st.CreateHost(ctx, store.HostInput{
		Name:         "wrong-pw-host",
		Address:      addr2,
		Port:         port2,
		Username:     "ops",
		CredentialID: credWrong.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})

	if _, err := connMgr.AcquireTarget(ctx, host2.ID, nil); err == nil {
		t.Fatal("expected authentication failure for wrong password host")
	}
	select {
	case snap := <-subCh:
		if len(snap) > 0 {
			t.Fatalf("expected no interactive modal for plain password rejection, got %+v", snap)
		}
	default:
	}
}

func acceptSimpleSSHLoop(t *testing.T, ln net.Listener, cfg *ssh.ServerConfig, forwardTCPIP bool) {
	t.Helper()
	for {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
			if err != nil {
				_ = c.Close()
				return
			}
			defer func() { _ = sconn.Close() }()
			go ssh.DiscardRequests(reqs)
			for ch := range chans {
				if forwardTCPIP && ch.ChannelType() == "direct-tcpip" {
					var payload struct {
						DestAddr   string
						DestPort   uint32
						OriginAddr string
						OriginPort uint32
					}
					if err := ssh.Unmarshal(ch.ExtraData(), &payload); err != nil {
						_ = ch.Reject(ssh.UnknownChannelType, "bad forward payload")
						continue
					}
					dst, dErr := net.Dial("tcp", net.JoinHostPort(payload.DestAddr, strconv.Itoa(int(payload.DestPort))))
					if dErr != nil {
						_ = ch.Reject(ssh.ConnectionFailed, dErr.Error())
						continue
					}
					channel, reqs, aErr := ch.Accept()
					if aErr != nil {
						_ = dst.Close()
						continue
					}
					go ssh.DiscardRequests(reqs)
					go func() {
						defer func() {
							_ = channel.Close()
							_ = dst.Close()
						}()
						_, _ = io.Copy(dst, channel)
					}()
					go func() {
						defer func() {
							_ = channel.Close()
							_ = dst.Close()
						}()
						_, _ = io.Copy(channel, dst)
					}()
					continue
				}
				_ = ch.Reject(ssh.UnknownChannelType, "unsupported")
			}
		}(raw)
	}
}

func TestDirectTargetReusedAsJumpHopWithoutReauth(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tmpDir := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(tmpDir, "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cipher, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}

	logger := slog.New(slog.DiscardHandler)
	connMgr := NewConnectionManager(st, cipher, logger)
	connMgr.SetJumpIdleTTL(5 * time.Second)
	t.Cleanup(connMgr.CloseAll)

	subCh, unsub := connMgr.Challenges().Subscribe()
	defer unsub()

	serverPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	serverSigner, err := ssh.NewSignerFromKey(serverPriv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}

	const totpSecret = "JBSWY3DPEHPK3PXP"
	const jumpPassword = "jump-secret"
	const targetPassword = "target-secret"
	var jumpAuthDials atomic.Int32

	jumpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen jump: %v", err)
	}
	t.Cleanup(func() { _ = jumpLn.Close() })

	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen target: %v", err)
	}
	t.Cleanup(func() { _ = targetLn.Close() })

	targetCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == targetPassword {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("bad target password")
		},
	}
	targetCfg.AddHostKey(serverSigner)
	go acceptSimpleSSHLoop(t, targetLn, targetCfg, false)

	jumpCfg := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(conn ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			pwAns, err := client("", "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if len(pwAns) != 1 || pwAns[0] != jumpPassword {
				return nil, errors.New("bad jump password")
			}

			otpAns, err := client("", "", []string{"Verification code: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			expected, err := crypto.GenerateTOTP(totpSecret, time.Now())
			if err != nil {
				return nil, err
			}
			if len(otpAns) != 1 || otpAns[0] != expected {
				return nil, fmt.Errorf("bad totp code %v != %q", otpAns, expected)
			}
			jumpAuthDials.Add(1)
			return &ssh.Permissions{}, nil
		},
	}
	jumpCfg.AddHostKey(serverSigner)
	go acceptSimpleSSHLoop(t, jumpLn, jumpCfg, true)

	encJumpPass, _ := cipher.Encrypt([]byte(jumpPassword))
	encTOTP, _ := cipher.Encrypt([]byte(totpSecret))
	jumpCred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:                "jump-totp",
		AuthType:            store.AuthPassword,
		SecretEncrypted:     encJumpPass,
		TOTPSecretEncrypted: encTOTP,
	})
	if err != nil {
		t.Fatalf("create jump cred: %v", err)
	}

	encTargetPass, _ := cipher.Encrypt([]byte(targetPassword))
	targetCred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "target-pass",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encTargetPass,
	})
	if err != nil {
		t.Fatalf("create target cred: %v", err)
	}

	jumpHostAddr, jumpPortStr, _ := net.SplitHostPort(jumpLn.Addr().String())
	jumpPort, _ := strconv.Atoi(jumpPortStr)
	jumpHost, err := st.CreateHost(ctx, store.HostInput{
		Name:         "bastion-01",
		Address:      jumpHostAddr,
		Port:         jumpPort,
		Username:     "ops",
		CredentialID: jumpCred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("create jump host: %v", err)
	}

	targetAddr, targetPortStr, _ := net.SplitHostPort(targetLn.Addr().String())
	targetPort, _ := strconv.Atoi(targetPortStr)
	targetHost, err := st.CreateHost(ctx, store.HostInput{
		Name:         "internal-app",
		Address:      targetAddr,
		Port:         targetPort,
		Username:     "root",
		CredentialID: targetCred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
		JumpHostIDs:  []string{jumpHost.ID},
	})
	if err != nil {
		t.Fatalf("create target host: %v", err)
	}

	// (a) Direct connection to the 2FA jumper dials once.
	directHandle, err := connMgr.AcquireTarget(ctx, jumpHost.ID, nil)
	if err != nil {
		t.Fatalf("direct AcquireTarget failed: %v", err)
	}
	if jumpAuthDials.Load() != 1 {
		t.Fatalf("after direct acquire, jumpAuthDials = %d, want 1", jumpAuthDials.Load())
	}

	// (b) Keeping direct handle open and dialing internal host via jumper must reuse the pooled jump connection.
	targetHandle, err := connMgr.AcquireTarget(ctx, targetHost.ID, nil)
	if err != nil {
		t.Fatalf("target AcquireTarget via direct jump failed: %v", err)
	}
	if jumpAuthDials.Load() != 1 {
		t.Fatalf("after target acquire via pooled jump, jumpAuthDials = %d, want 1", jumpAuthDials.Load())
	}

	// (c) Releasing both handles keeps the jump/target warm within jumpIdleTTL for subsequent reuse.
	targetHandle.Release()
	directHandle.Release()

	targetHandle2, err := connMgr.AcquireTarget(ctx, targetHost.ID, nil)
	if err != nil {
		t.Fatalf("re-acquire target failed: %v", err)
	}
	directHandle2, err := connMgr.AcquireTarget(ctx, jumpHost.ID, nil)
	if err != nil {
		t.Fatalf("re-acquire direct jump failed: %v", err)
	}
	if jumpAuthDials.Load() != 1 {
		t.Fatalf("after re-acquiring target and direct jump within jumpIdleTTL, jumpAuthDials = %d, want 1", jumpAuthDials.Load())
	}
	directHandle2.Release()
	targetHandle2.Release()

	select {
	case snap := <-subCh:
		if len(snap) > 0 {
			t.Fatalf("expected no interactive modal when TOTP auto-fills and jump is reused, got %+v", snap)
		}
	default:
	}
}

func TestFolderJumpInheritanceAndSelfTruncation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tmpDir := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(tmpDir, "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cipher, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}

	logger := slog.New(slog.DiscardHandler)
	connMgr := NewConnectionManager(st, cipher, logger)
	connMgr.SetJumpIdleTTL(5 * time.Second)
	t.Cleanup(connMgr.CloseAll)

	serverPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	serverSigner, err := ssh.NewSignerFromKey(serverPriv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}

	const totpSecret = "JBSWY3DPEHPK3PXP"
	const jumpPassword = "jump-secret"
	const targetPassword = "target-secret"
	var jumpAuthDials atomic.Int32
	var targetAuthDials atomic.Int32

	jumpLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen jump: %v", err)
	}
	t.Cleanup(func() { _ = jumpLn.Close() })

	targetLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen target: %v", err)
	}
	t.Cleanup(func() { _ = targetLn.Close() })

	targetCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == targetPassword {
				targetAuthDials.Add(1)
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("bad target password")
		},
	}
	targetCfg.AddHostKey(serverSigner)
	go acceptSimpleSSHLoop(t, targetLn, targetCfg, false)

	jumpCfg := &ssh.ServerConfig{
		KeyboardInteractiveCallback: func(conn ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			pwAns, err := client("", "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if len(pwAns) != 1 || pwAns[0] != jumpPassword {
				return nil, errors.New("bad jump password")
			}
			otpAns, err := client("", "", []string{"Verification code: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			expected, err := crypto.GenerateTOTP(totpSecret, time.Now())
			if err != nil {
				return nil, err
			}
			if len(otpAns) != 1 || otpAns[0] != expected {
				return nil, fmt.Errorf("bad totp code %v != %q", otpAns, expected)
			}
			jumpAuthDials.Add(1)
			return &ssh.Permissions{}, nil
		},
	}
	jumpCfg.AddHostKey(serverSigner)
	go acceptSimpleSSHLoop(t, jumpLn, jumpCfg, true)

	encJumpPass, _ := cipher.Encrypt([]byte(jumpPassword))
	encTOTP, _ := cipher.Encrypt([]byte(totpSecret))
	jumpCred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:                "folder-jump-totp",
		AuthType:            store.AuthPassword,
		SecretEncrypted:     encJumpPass,
		TOTPSecretEncrypted: encTOTP,
	})
	if err != nil {
		t.Fatalf("create jump cred: %v", err)
	}

	encTargetPass, _ := cipher.Encrypt([]byte(targetPassword))
	targetCred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "folder-target-pass",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encTargetPass,
	})
	if err != nil {
		t.Fatalf("create target cred: %v", err)
	}

	// Create folder F1 first, place jumper J1 inside F1, and mount J1 onto F1.
	f1, err := st.CreateFolder(ctx, store.FolderInput{Name: "QC3"})
	if err != nil {
		t.Fatalf("create f1: %v", err)
	}

	jumpAddr, jumpPortStr, _ := net.SplitHostPort(jumpLn.Addr().String())
	jumpPort, _ := strconv.Atoi(jumpPortStr)
	jumpHost, err := st.CreateHost(ctx, store.HostInput{
		FolderID:     &f1.ID,
		Name:         "bastion-01",
		Address:      jumpAddr,
		Port:         jumpPort,
		Username:     "ops",
		CredentialID: jumpCred.ID,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("create jumpHost: %v", err)
	}

	if _, err := st.UpdateFolder(ctx, f1.ID, store.FolderInput{
		Name:        "QC3",
		JumpHostIDs: []string{jumpHost.ID},
	}); err != nil {
		t.Fatalf("mount jump on f1: %v", err)
	}

	f2, err := st.CreateFolder(ctx, store.FolderInput{
		Name:     "QC3-App",
		ParentID: &f1.ID,
	})
	if err != nil {
		t.Fatalf("create f2: %v", err)
	}

	// Internal target host T1 inside F2 has NO explicit JumpHostIDs; inherits F1's J1.
	targetAddr, targetPortStr, _ := net.SplitHostPort(targetLn.Addr().String())
	targetPort, _ := strconv.Atoi(targetPortStr)
	targetHost, err := st.CreateHost(ctx, store.HostInput{
		FolderID:     &f2.ID,
		Name:         "app-01",
		Address:      targetAddr,
		Port:         targetPort,
		Username:     "root",
		CredentialID: targetCred.ID,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("create targetHost: %v", err)
	}

	// 1. Target inside child folder inherits F1 jump host.
	hTarget, err := connMgr.AcquireTarget(ctx, targetHost.ID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget targetHost failed: %v", err)
	}
	if jumpAuthDials.Load() != 1 || targetAuthDials.Load() != 1 {
		t.Fatalf("dials jump=%d target=%d, want 1/1", jumpAuthDials.Load(), targetAuthDials.Load())
	}

	// 2. Jumper J1 inside F1 self-truncates and reuses pooled J1 without reauth or self-jump error.
	hJump, err := connMgr.AcquireTarget(ctx, jumpHost.ID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget jumpHost (inside F1) failed: %v", err)
	}
	if jumpAuthDials.Load() != 1 {
		t.Fatalf("jumpAuthDials = %d, want 1", jumpAuthDials.Load())
	}
	hJump.Release()
	hTarget.Release()

	// 3. Invalidating subtree hosts forces fresh dials on next acquire.
	affected, err := st.ListHostIDsInFolderSubtree(ctx, f1.ID)
	if err != nil {
		t.Fatalf("ListHostIDsInFolderSubtree: %v", err)
	}
	connMgr.mu.Lock()
	connMgr.lastTOTPStep = make(map[string]int64)
	connMgr.mu.Unlock()
	for _, id := range affected {
		connMgr.InvalidateHost(id)
	}

	hTarget2, err := connMgr.AcquireTarget(ctx, targetHost.ID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget after InvalidateHost failed: %v", err)
	}
	hTarget2.Release()
	if jumpAuthDials.Load() != 2 || targetAuthDials.Load() != 2 {
		t.Fatalf("after invalidate dials jump=%d target=%d, want 2/2", jumpAuthDials.Load(), targetAuthDials.Load())
	}
}

// Unused import guard if bytes wasn't needed
var _ = bytes.Compare
