package vnc

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"testbench/internal/crypto"
	"testbench/internal/store"
)

type fakeWSBridge struct {
	in  chan []byte
	out chan []byte
}

func newFakeWSBridge() *fakeWSBridge {
	return &fakeWSBridge{
		in:  make(chan []byte, 16),
		out: make(chan []byte, 16),
	}
}

func (f *fakeWSBridge) ReadBinary(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case b, ok := <-f.in:
		if !ok {
			return nil, io.EOF
		}
		return b, nil
	}
}

func (f *fakeWSBridge) WriteBinary(ctx context.Context, data []byte) error {
	cp := make([]byte, len(data))
	copy(cp, data)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case f.out <- cp:
		return nil
	}
}

func startFakeVNCServer(t *testing.T, password string) (string, int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake VNC server: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = c.Write([]byte("RFB 003.008\n"))
				if _, err := io.ReadFull(c, make([]byte, 12)); err != nil {
					return
				}
				if password == "" {
					_, _ = c.Write([]byte{1, secTypeNone})
					choice := make([]byte, 1)
					if _, err := io.ReadFull(c, choice); err != nil {
						return
					}
					_ = binary.Write(c, binary.BigEndian, uint32(0))
				} else {
					_, _ = c.Write([]byte{1, secTypeVNCAuth})
					choice := make([]byte, 1)
					if _, err := io.ReadFull(c, choice); err != nil {
						return
					}
					challenge := []byte("0123456789abcdef")
					_, _ = c.Write(challenge)
					got := make([]byte, 16)
					if _, err := io.ReadFull(c, got); err != nil {
						return
					}
					want, _ := encryptVNCChallenge(challenge, password)
					if !bytes.Equal(got, want) {
						_ = binary.Write(c, binary.BigEndian, uint32(1))
						msg := "bad password"
						_ = binary.Write(c, binary.BigEndian, uint32(len(msg)))
						_, _ = c.Write([]byte(msg))
						return
					}
					_ = binary.Write(c, binary.BigEndian, uint32(0))
				}

				// Wait for ClientInit (1 byte), respond with fake ServerInit payload.
				ci := make([]byte, 1)
				if _, err := io.ReadFull(c, ci); err != nil {
					return
				}
				_, _ = c.Write([]byte("FAKE_SERVER_INIT"))
				// Echo any subsequent bytes back until EOF.
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()

	return host, port, func() { _ = ln.Close() }
}

func TestManagerCreateAttachBridgeAndExpire(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	key := make([]byte, 32)
	cipher, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	encPW, err := cipher.Encrypt([]byte("vncpass9"))
	if err != nil {
		t.Fatalf("encrypt pw: %v", err)
	}
	vncCred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "vnc-pw",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPW,
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}

	hostAddr, port, stopVNC := startFakeVNCServer(t, "vncpass9")
	defer stopVNC()

	tunnelFalse := false
	vncHost, err := st.CreateHost(ctx, store.HostInput{
		Name:        "local-vnc",
		Protocol:    store.ProtocolVNC,
		Address:     hostAddr,
		Port:        port,
		DisableSFTP: true,
		VNCOptions: &store.VNCOptions{
			TunnelViaSSH:    &tunnelFalse,
			VNCCredentialID: vncCred.ID,
		},
	})
	if err != nil {
		t.Fatalf("create VNC host: %v", err)
	}

	mgr := NewManager(st, cipher, nil, nil)
	defer mgr.CloseAll()

	info, err := mgr.CreateSession(ctx, CreateOptions{HostID: vncHost.ID})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if info.SecurityType != "VncAuth" || info.RFBVersion != "RFB 003.008" || info.SFTPAvailable {
		t.Fatalf("unexpected SessionInfo: %+v", info)
	}

	sess, err := mgr.AcquireForAttach(info.SessionID)
	if err != nil {
		t.Fatalf("AcquireForAttach: %v", err)
	}
	// Second attach must fail with ErrConflict.
	if _, err := mgr.AcquireForAttach(info.SessionID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate attach, got %v", err)
	}

	ws := newFakeWSBridge()
	bridgeDone := make(chan error, 1)
	go func() {
		bridgeDone <- sess.ServeLocalBridge(ctx, ws)
	}()

	// Verify local RFB 3.8 SecurityType=None handshake.
	if got := <-ws.out; string(got) != "RFB 003.008\n" {
		t.Fatalf("expected RFB 003.008, got %q", string(got))
	}
	ws.in <- []byte("RFB 003.008\n")
	if got := <-ws.out; !bytes.Equal(got, []byte{1, secTypeNone}) {
		t.Fatalf("expected [1, 1], got %v", got)
	}
	ws.in <- []byte{secTypeNone}
	if got := <-ws.out; !bytes.Equal(got, []byte{0, 0, 0, 0}) {
		t.Fatalf("expected SecurityResult OK, got %v", got)
	}

	// Send ClientInit and expect remote FAKE_SERVER_INIT.
	ws.in <- []byte{1}
	if got := <-ws.out; string(got) != "FAKE_SERVER_INIT" {
		t.Fatalf("expected FAKE_SERVER_INIT, got %q", string(got))
	}

	// Echo payload through the bridge.
	ws.in <- []byte("PING_RFB")
	if got := <-ws.out; string(got) != "PING_RFB" {
		t.Fatalf("expected PING_RFB echo, got %q", string(got))
	}

	close(ws.in)
	<-bridgeDone

	// Verify unattached session expires automatically.
	mgr.SetUnattachedTTL(60 * time.Millisecond)
	expInfo, err := mgr.CreateSession(ctx, CreateOptions{HostID: vncHost.ID})
	if err != nil {
		t.Fatalf("CreateSession for expiry: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	if _, err := mgr.AcquireForAttach(expInfo.SessionID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected expired session to return ErrNotFound, got %v", err)
	}
}
