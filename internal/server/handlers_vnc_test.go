package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"testbench/internal/crypto"
	"testbench/internal/store"
	"testbench/internal/vnc"
)

func startFakeVNCAuthServer(t *testing.T, requirePass bool) (string, int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake VNC: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = conn.Write([]byte("RFB 003.008\n"))
				if _, err := io.ReadFull(conn, make([]byte, 12)); err != nil {
					return
				}
				if requirePass {
					_, _ = conn.Write([]byte{1, 2}) // VncAuth
					if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
						return
					}
					_, _ = conn.Write([]byte("0123456789abcdef"))
					if _, err := io.ReadFull(conn, make([]byte, 16)); err != nil {
						return
					}
					_ = binary.Write(conn, binary.BigEndian, uint32(0))
				} else {
					_, _ = conn.Write([]byte{1, 1}) // None
					if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
						return
					}
					_ = binary.Write(conn, binary.BigEndian, uint32(0))
				}
				// ClientInit -> ServerInit echo
				ci := make([]byte, 1)
				if _, err := io.ReadFull(conn, ci); err != nil {
					return
				}
				_, _ = conn.Write([]byte("SERVER_INIT_OK"))
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return host, port, func() { _ = ln.Close() }
}

func TestVNCAuthRequiredAndWebSocketBridge(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cipher, err := crypto.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	vncMgr := vnc.NewManager(st, cipher, nil, nil)
	defer vncMgr.CloseAll()

	const tok = "test-vnc-token"
	srv := NewWithOptions(st, cipher, nil, nil, nil, nil, Options{
		AuthToken:  tok,
		VNCManager: vncMgr,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	vncHostIP, vncPort, stopVNC := startFakeVNCAuthServer(t, true)
	defer stopVNC()

	tunnelFalse := false
	host, err := st.CreateHost(ctx, store.HostInput{
		Name:        "lab-vnc",
		Protocol:    store.ProtocolVNC,
		Address:     vncHostIP,
		Port:        vncPort,
		DisableSFTP: true,
		VNCOptions: &store.VNCOptions{
			TunnelViaSSH: &tunnelFalse,
		},
	})
	if err != nil {
		t.Fatalf("create VNC host: %v", err)
	}

	// 1. Without VNC password -> 401 with vnc_auth_required.
	body, _ := json.Marshal(map[string]any{"host_id": host.ID})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/vnc/sessions", bytes.NewReader(body))
	req.Header.Set("X-Testbench-Token", tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/vnc/sessions: %v", err)
	}
	var authBody map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&authBody)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || authBody["code"] != string(vnc.AuthCodeRequired) {
		t.Fatalf("expected 401 vnc_auth_required, got status=%d body=%v", resp.StatusCode, authBody)
	}

	// 2. With one-time VNC password -> 201 Created.
	body2, _ := json.Marshal(map[string]any{"host_id": host.ID, "vnc_password": "secret"})
	req2, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/vnc/sessions", bytes.NewReader(body2))
	req2.Header.Set("X-Testbench-Token", tok)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("POST /api/vnc/sessions with pw: %v", err)
	}
	var info vnc.SessionInfo
	_ = json.NewDecoder(resp2.Body).Decode(&info)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusCreated || info.SessionID == "" {
		t.Fatalf("expected 201 Created, got status=%d info=%+v", resp2.StatusCode, info)
	}

	// 3. Connect WebSocket with query token and verify local RFB None handshake + ClientInit forwarding.
	wsURL := strings.Replace(ts.URL, "http://", "ws://", 1) + "/ws/vnc/" + info.SessionID + "?token=" + tok
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	wsConn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial vnc ws: %v", err)
	}
	defer wsConn.Close(websocket.StatusNormalClosure, "")

	_, ver, err := wsConn.Read(dialCtx)
	if err != nil || string(ver) != "RFB 003.008\n" {
		t.Fatalf("expected RFB 003.008, got %q err=%v", string(ver), err)
	}
	if err := wsConn.Write(dialCtx, websocket.MessageBinary, []byte("RFB 003.008\n")); err != nil {
		t.Fatalf("write ver: %v", err)
	}
	_, secTypes, err := wsConn.Read(dialCtx)
	if err != nil || !bytes.Equal(secTypes, []byte{1, 1}) {
		t.Fatalf("expected [1,1], got %v err=%v", secTypes, err)
	}
	if err := wsConn.Write(dialCtx, websocket.MessageBinary, []byte{1}); err != nil {
		t.Fatalf("write sec choice: %v", err)
	}
	_, secRes, err := wsConn.Read(dialCtx)
	if err != nil || !bytes.Equal(secRes, []byte{0, 0, 0, 0}) {
		t.Fatalf("expected [0,0,0,0], got %v err=%v", secRes, err)
	}
	// Send ClientInit -> expect SERVER_INIT_OK from remote fake VNC server.
	if err := wsConn.Write(dialCtx, websocket.MessageBinary, []byte{1}); err != nil {
		t.Fatalf("write ClientInit: %v", err)
	}
	_, serverInit, err := wsConn.Read(dialCtx)
	if err != nil || string(serverInit) != "SERVER_INIT_OK" {
		t.Fatalf("expected SERVER_INIT_OK, got %q err=%v", string(serverInit), err)
	}
}
