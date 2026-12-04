package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"testbench/internal/crypto"
	"testbench/internal/rdp"
	"testbench/internal/ssh"
	"testbench/internal/store"
)

type httpTestEmbedBackend struct {
	mu            sync.Mutex
	mainOccluded  bool
	panelOccluded map[string]bool
	windowModes   map[string]rdp.WindowMode
	focused       []string
	views         map[string]rdp.EmbedViewParams
}

func (b *httpTestEmbedBackend) Supported() bool { return true }
func (b *httpTestEmbedBackend) OpenView(p rdp.EmbedViewParams) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.views == nil {
		b.views = make(map[string]rdp.EmbedViewParams)
	}
	if b.windowModes == nil {
		b.windowModes = make(map[string]rdp.WindowMode)
	}
	b.views[p.PanelID] = p
	b.windowModes[p.PanelID] = rdp.WindowModeEmbedded
	return nil
}
func (b *httpTestEmbedBackend) UpdateBounds(panelID string, _ rdp.EmbedBounds) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.views[panelID]; !ok {
		return store.ErrNotFound
	}
	return nil
}
func (b *httpTestEmbedBackend) SetWindowMode(panelID string, mode rdp.WindowMode, _ string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.views[panelID]; !ok {
		return store.ErrNotFound
	}
	b.windowModes[panelID] = mode
	return nil
}
func (b *httpTestEmbedBackend) SetWindowModeWithHWND(panelID string, mode rdp.WindowMode, _ uintptr) error {
	return b.SetWindowMode(panelID, mode, "")
}
func (b *httpTestEmbedBackend) NotifyPopoutMoved(_ string) {}
func (b *httpTestEmbedBackend) FocusView(panelID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.views[panelID]; !ok {
		return store.ErrNotFound
	}
	b.focused = append(b.focused, panelID)
	return nil
}
func (b *httpTestEmbedBackend) SetMainOccluded(occ bool) {
	b.mu.Lock()
	b.mainOccluded = occ
	b.mu.Unlock()
}
func (b *httpTestEmbedBackend) SetPanelOccluded(panelID string, occ bool) {
	b.mu.Lock()
	if b.panelOccluded == nil {
		b.panelOccluded = make(map[string]bool)
	}
	b.panelOccluded[panelID] = occ
	b.mu.Unlock()
}
func (b *httpTestEmbedBackend) CloseView(panelID string) {
	b.mu.Lock()
	delete(b.views, panelID)
	delete(b.windowModes, panelID)
	b.mu.Unlock()
}
func (b *httpTestEmbedBackend) CloseAll() {
	b.mu.Lock()
	clear(b.views)
	clear(b.windowModes)
	b.mu.Unlock()
}

func TestEmbeddedRDPEndpoints(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	st, err := store.Open(ctx, filepath.Join(tmpDir, "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cipher, _ := crypto.NewCipher(bytes.Repeat([]byte{0x31}, 32))
	logger := slog.New(slog.DiscardHandler)
	sshMgr := ssh.NewConnectionManager(st, cipher, logger)
	t.Cleanup(sshMgr.CloseAll)
	sesMgr := ssh.NewSessionManager(st, sshMgr, 10*time.Second, logger)
	t.Cleanup(sesMgr.CloseAll)
	sftpMgr := ssh.NewSFTPManager(sshMgr, time.Minute, logger)
	t.Cleanup(sftpMgr.CloseAll)

	encPass, _ := cipher.Encrypt([]byte("pw1234"))
	cred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "pw",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPass,
	})
	sshHost, err := st.CreateHost(ctx, store.HostInput{
		Name:         "linux-box",
		Protocol:     store.ProtocolSSH,
		Address:      "127.0.0.1",
		Port:         22,
		Username:     "root",
		CredentialID: cred.ID,
	})
	if err != nil {
		t.Fatalf("create ssh host: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dummy tcp: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	tcpHost, tcpPortStr, _ := net.SplitHostPort(ln.Addr().String())
	tcpPort, _ := strconv.Atoi(tcpPortStr)

	rdpHost, err := st.CreateHost(ctx, store.HostInput{
		Name:         "win-embed-api",
		Protocol:     store.ProtocolRDP,
		Address:      tcpHost,
		Port:         tcpPort,
		Username:     "Admin",
		CredentialID: cred.ID,
	})
	if err != nil {
		t.Fatalf("create rdp host: %v", err)
	}

	// Default non-Windows EmbedManager returns 501; SSH terminal endpoint rejects RDP hosts; host test works.
	defaultEmbed := rdp.NewEmbedManager(st, cipher, sshMgr, logger)
	t.Cleanup(defaultEmbed.CloseAll)
	defaultSrv := NewWithOptions(st, cipher, sshMgr, sesMgr, sftpMgr, logger, Options{
		EmbedRDPManager: defaultEmbed,
	})

	openBody, _ := json.Marshal(rdp.EmbedOpenRequest{
		PanelID: "rdp-1",
		HostID:  rdpHost.ID,
		Bounds:  rdp.EmbedBounds{X: 0, Y: 0, Width: 800, Height: 600, ViewportWidth: 1200, ViewportHeight: 800, Visible: true},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/rdp/embed/open", bytes.NewReader(openBody))
	rec := httptest.NewRecorder()
	defaultSrv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 on non-Windows embed open, got %d body=%s", rec.Code, rec.Body.String())
	}

	sshBody, _ := json.Marshal(map[string]any{"host_id": rdpHost.ID, "cols": 80, "rows": 24})
	req = httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewReader(sshBody))
	rec = httptest.NewRecorder()
	defaultSrv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 creating SSH session for RDP host, got %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/hosts/"+rdpHost.ID+"/test", nil)
	rec = httptest.NewRecorder()
	defaultSrv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on RDP host test, got %d body=%s", rec.Code, rec.Body.String())
	}

	// Hooked EmbedBackend + AuthToken tests 400 on SSH host, 201 open, 204 bounds, 204 occlude, 200 list, 204 close, 404 on removed external endpoints.
	fakeBackend := &httpTestEmbedBackend{}
	hookedEmbed := rdp.NewEmbedManagerWithBackend(st, cipher, sshMgr, logger, fakeBackend)
	t.Cleanup(hookedEmbed.CloseAll)
	srv := NewWithOptions(st, cipher, sshMgr, sesMgr, sftpMgr, logger, Options{
		AuthToken:       "secret-token",
		EmbedRDPManager: hookedEmbed,
	})

	badOpenBody, _ := json.Marshal(rdp.EmbedOpenRequest{
		PanelID: "rdp-bad",
		HostID:  sshHost.ID,
		Bounds:  rdp.EmbedBounds{X: 0, Y: 0, Width: 800, Height: 600, ViewportWidth: 1200, ViewportHeight: 800, Visible: true},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/rdp/embed/open", bytes.NewReader(badOpenBody))
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 opening embedded RDP on SSH host, got %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/rdp/embed/open", bytes.NewReader(openBody))
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 embed open, got %d body=%s", rec.Code, rec.Body.String())
	}

	boundsBody, _ := json.Marshal(rdp.EmbedBounds{X: 10, Y: 20, Width: 900, Height: 700, ViewportWidth: 1200, ViewportHeight: 800, Visible: true})
	req = httptest.NewRequest(http.MethodPut, "/api/rdp/embed/rdp-1/bounds", bytes.NewReader(boundsBody))
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 bounds update, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/rdp/embed/occlude", bytes.NewBufferString(`{"occluded":true}`))
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	fakeBackend.mu.Lock()
	occluded := fakeBackend.mainOccluded
	fakeBackend.mu.Unlock()
	if rec.Code != http.StatusNoContent || !occluded {
		t.Fatalf("expected 204 occlude, got code=%d occluded=%v", rec.Code, occluded)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/rdp/embed/rdp-1/occlude", bytes.NewBufferString(`{"occluded":true}`))
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	fakeBackend.mu.Lock()
	panelOccluded := fakeBackend.panelOccluded["rdp-1"]
	fakeBackend.mu.Unlock()
	if rec.Code != http.StatusNoContent || !panelOccluded {
		t.Fatalf("expected 204 panel occlude, got code=%d panelOccluded=%v", rec.Code, panelOccluded)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/rdp/embed/rdp-1/window-mode", bytes.NewBufferString(`{"window_mode":"native-popout","seq":5}`))
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 window-mode, got %d body=%s", rec.Code, rec.Body.String())
	}
	var modeInfo rdp.EmbedSessionInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &modeInfo); err != nil || modeInfo.WindowMode != rdp.WindowModeNativePopout {
		t.Fatalf("unexpected window-mode response: %+v err=%v", modeInfo, err)
	}

	// Stale seq on bounds and window-mode must return 409 Conflict.
	staleBoundsBody, _ := json.Marshal(rdp.EmbedBounds{X: 1, Y: 2, Width: 500, Height: 400, Visible: true, Seq: 4})
	req = httptest.NewRequest(http.MethodPut, "/api/rdp/embed/rdp-1/bounds", bytes.NewReader(staleBoundsBody))
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale bounds seq, got %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPut, "/api/rdp/embed/rdp-1/window-mode", bytes.NewBufferString(`{"window_mode":"embedded","seq":3}`))
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale window-mode seq, got %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/rdp/embed/rdp-1/focus", nil)
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 focus, got %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/rdp/embed/missing/focus", nil)
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 focus missing panel, got %d body=%s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/rdp/embed/sessions", nil)
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	var listRes struct {
		Sessions []rdp.EmbedSessionInfo `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listRes); err != nil || len(listRes.Sessions) != 1 {
		t.Fatalf("expected 1 embed session, got %+v err=%v", listRes, err)
	}

	// Verify SSE query token guard accepts ?token=... for /api/rdp/embed/events.
	sseReq := httptest.NewRequest(http.MethodGet, "/api/rdp/embed/events?token=secret-token", nil)
	if !allowsQueryToken(sseReq) {
		t.Fatal("expected /api/rdp/embed/events GET to allow query token")
	}

	// Verify removed external RDP endpoints return 404.
	req = httptest.NewRequest(http.MethodGet, "/api/rdp/sessions", nil)
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on removed external GET /api/rdp/sessions, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/rdp/embed/rdp-1", nil)
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 close embed session, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/rdp/embed/rdp-1", nil)
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 closing already-closed embed session, got %d", rec.Code)
	}
}
