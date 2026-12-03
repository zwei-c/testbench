package ssh

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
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

type shellTestEnv struct {
	st          *store.Store
	connMgr     *ConnectionManager
	sesMgr      *SessionManager
	host        store.SSHHost
	host2       store.SSHHost
	lastCols    atomic.Int32
	lastRows    atomic.Int32
	shellClosed chan struct{}
}

func setupShellTestEnv(t *testing.T, detachTTL time.Duration) *shellTestEnv {
	t.Helper()

	hostPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatalf("host signer: %v", err)
	}

	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "tester" && string(pass) == "pw" {
				return &ssh.Permissions{}, nil
			}
			return nil, errors.New("unauthorized")
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	env := &shellTestEnv{
		shellClosed: make(chan struct{}),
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
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			srvWG.Add(1)
			go func(nc net.Conn) {
				defer srvWG.Done()
				defer nc.Close()

				sConn, chans, reqs, err := ssh.NewServerConn(nc, srvCfg)
				if err != nil {
					return
				}
				defer sConn.Close()
				go func() {
					<-ctx.Done()
					_ = sConn.Close()
				}()
				go ssh.DiscardRequests(reqs)

				for newChan := range chans {
					if newChan.ChannelType() != "session" {
						_ = newChan.Reject(ssh.UnknownChannelType, "unknown")
						continue
					}
					ch, chReqs, err := newChan.Accept()
					if err != nil {
						continue
					}
					srvWG.Add(1)
					go func(channel ssh.Channel, inReqs <-chan *ssh.Request) {
						defer srvWG.Done()
						defer channel.Close()
						for req := range inReqs {
							switch req.Type {
							case "pty-req":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
							case "window-change":
								if len(req.Payload) >= 8 {
									cols := binary.BigEndian.Uint32(req.Payload[0:4])
									rows := binary.BigEndian.Uint32(req.Payload[4:8])
									env.lastCols.Store(int32(cols))
									env.lastRows.Store(int32(rows))
								}
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
							case "shell":
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								_, _ = channel.Write([]byte("READY\n"))
								go func() {
									_, _ = io.Copy(channel, channel)
									_, _ = channel.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
									_ = channel.Close()
								}()
							default:
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
							}
						}
					}(ch, chReqs)
				}
			}(conn)
		}
	}()

	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	key := bytes.Repeat([]byte{0x44}, 32)
	cph, _ := crypto.NewCipher(key)
	encPW, _ := cph.Encrypt([]byte("pw"))
	cred, _ := st.CreateCredential(context.Background(), store.CredentialRecord{
		Name:            "shell-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPW,
	})

	addr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	host, err := st.CreateHost(context.Background(), store.HostInput{
		Name:         "shell-host-1",
		Address:      addr,
		Port:         port,
		Username:     "tester",
		CredentialID: cred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("create host: %v", err)
	}
	host2, err := st.CreateHost(context.Background(), store.HostInput{
		Name:         "shell-host-2",
		Address:      addr,
		Port:         port,
		Username:     "tester",
		CredentialID: cred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("create host2: %v", err)
	}

	logger := slog.New(slog.DiscardHandler)
	connMgr := NewConnectionManager(st, cph, logger)
	sesMgr := NewSessionManager(st, connMgr, detachTTL, logger)
	t.Cleanup(func() {
		sesMgr.CloseAll()
		connMgr.CloseAll()
	})

	env.st = st
	env.connMgr = connMgr
	env.sesMgr = sesMgr
	env.host = host
	env.host2 = host2
	return env
}

func TestSessionLifecycleAttachDetachResizeAndCloseHost(t *testing.T) {
	env := setupShellTestEnv(t, 5*time.Second)
	ctx := context.Background()

	info, err := env.sesMgr.CreateSession(ctx, env.host.ID, 100, 30)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	ts, ok := env.sesMgr.Get(info.SessionID)
	if !ok {
		t.Fatal("expected session registered in SessionManager")
	}

	sub := NewWSSubscriber()
	replay, err := ts.Attach(sub)
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}

	// Wait for initial READY or echoed input.
	if err := ts.WriteInput([]byte("hello-pty\n")); err != nil {
		t.Fatalf("WriteInput: %v", err)
	}
	var gotBuf bytes.Buffer
	gotBuf.Write(replay)
	deadline := time.After(2 * time.Second)
	for !strings.Contains(gotBuf.String(), "hello-pty") {
		select {
		case f := <-sub.Send:
			if f.Binary {
				gotBuf.Write(f.Data)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for PTY echo, got %q", gotBuf.String())
		}
	}

	if err := ts.Resize(132, 42); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	// Give window-change request a moment to arrive at server.
	time.Sleep(30 * time.Millisecond)
	if env.lastCols.Load() != 132 || env.lastRows.Load() != 42 {
		t.Fatalf("server saw resize %dx%d, want 132x42", env.lastCols.Load(), env.lastRows.Load())
	}

	// Detach and verify replay on re-Attach.
	ts.Detach(sub)
	sub.Close()

	sub2 := NewWSSubscriber()
	replay2, err := ts.Attach(sub2)
	if err != nil {
		t.Fatalf("re-Attach: %v", err)
	}
	if !strings.Contains(string(replay2), "hello-pty") {
		t.Fatalf("expected replay2 to contain hello-pty, got %q", string(replay2))
	}

	// Open a session on host2, then CloseHost(host1) must only close host1's session.
	info2, err := env.sesMgr.CreateSession(ctx, env.host2.ID, 80, 24)
	if err != nil {
		t.Fatalf("CreateSession host2: %v", err)
	}

	env.sesMgr.CloseHost(env.host.ID)
	if _, ok := env.sesMgr.Get(info.SessionID); ok {
		t.Fatal("expected host1 session to be removed by CloseHost")
	}
	if _, ok := env.sesMgr.Get(info2.SessionID); !ok {
		t.Fatal("expected host2 session to remain alive after CloseHost(host1)")
	}
	if err := env.sesMgr.Delete(info2.SessionID); err != nil {
		t.Fatalf("Delete host2 session: %v", err)
	}
}

func TestSessionUnattachedExpiresAndSlowSubscriberEvicted(t *testing.T) {
	// 1. Unattached session created via REST expires cleanly after detachTTL.
	env := setupShellTestEnv(t, 80*time.Millisecond)
	ctx := context.Background()

	info, err := env.sesMgr.CreateSession(ctx, env.host.ID, 80, 24)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, ok := env.sesMgr.Get(info.SessionID); !ok {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if _, ok := env.sesMgr.Get(info.SessionID); ok {
		t.Fatal("expected unattached session to expire after detachTTL")
	}

	// 2. Slow WebSocket subscriber gets evicted instead of blocking PTY output.
	env2 := setupShellTestEnv(t, 5*time.Second)
	info2, err := env2.sesMgr.CreateSession(ctx, env2.host.ID, 80, 24)
	if err != nil {
		t.Fatalf("CreateSession 2: %v", err)
	}
	ts2, ok := env2.sesMgr.Get(info2.SessionID)
	if !ok {
		t.Fatal("expected session2 registered")
	}

	slowSub := NewWSSubscriber()
	// Pre-fill slowSub.Send buffer before Attach so next PTY output overflows and evicts slowSub.
	for range cap(slowSub.Send) {
		slowSub.Send <- WSFrame{Binary: true, Data: []byte("fill")}
	}
	if _, err := ts2.Attach(slowSub); err != nil {
		t.Fatalf("Attach slowSub: %v", err)
	}
	if err := ts2.WriteInput([]byte("trigger-evict\n")); err != nil {
		t.Fatalf("WriteInput: %v", err)
	}

	select {
	case <-slowSub.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("expected slow WS subscriber to be evicted and Done() closed")
	}
}
