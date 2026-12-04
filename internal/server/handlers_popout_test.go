package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"testbench/internal/crypto"
	"testbench/internal/popout"
	"testbench/internal/ssh"
	"testbench/internal/store"
)

type stubPopoutBackend struct {
	mu       sync.Mutex
	opened   map[string]popout.OpenRequest
	onClosed map[string]func()
	focused  []string
}

func newStubPopoutBackend() *stubPopoutBackend {
	return &stubPopoutBackend{
		opened:   make(map[string]popout.OpenRequest),
		onClosed: make(map[string]func()),
	}
}

func (b *stubPopoutBackend) Supported() bool { return true }

func (b *stubPopoutBackend) Open(
	req popout.OpenRequest,
	_ string,
	_ popout.RuntimeInjectConfig,
	onOpened func(uintptr),
	onClosed func(),
) error {
	b.mu.Lock()
	b.opened[req.PanelID] = req
	b.onClosed[req.PanelID] = onClosed
	b.mu.Unlock()
	if onOpened != nil {
		onOpened(0x1001)
	}
	return nil
}

func (b *stubPopoutBackend) Focus(panelID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.opened[panelID]; !ok {
		return store.ErrNotFound
	}
	b.focused = append(b.focused, panelID)
	return nil
}

func (b *stubPopoutBackend) Close(panelID string) {
	b.mu.Lock()
	delete(b.opened, panelID)
	cb := b.onClosed[panelID]
	delete(b.onClosed, panelID)
	b.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (b *stubPopoutBackend) CloseAll() {
	b.mu.Lock()
	clear(b.opened)
	clear(b.onClosed)
	b.mu.Unlock()
}

func TestPopoutHandlersAndStaticFS(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cipher, err := crypto.NewCipher(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatalf("init cipher: %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(tmpDir, "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	logger := slog.New(slog.DiscardHandler)
	sshMgr := ssh.NewConnectionManager(st, cipher, logger)
	t.Cleanup(sshMgr.CloseAll)
	sesMgr := ssh.NewSessionManager(st, sshMgr, 0, logger)
	t.Cleanup(sesMgr.CloseAll)
	sftpMgr := ssh.NewSFTPManager(sshMgr, 0, logger)
	t.Cleanup(sftpMgr.CloseAll)

	const token = "popout-test-token"
	backend := newStubPopoutBackend()
	popoutMgr := popout.NewManagerWithBackend(backend, nil, popout.RuntimeInjectConfig{
		APIBaseURL: "http://127.0.0.1:40000",
		Token:      token,
	}, logger)
	t.Cleanup(popoutMgr.CloseAll)

	staticFS := fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><html><body>popout-spa</body></html>")},
		"assets/app.js": {Data: []byte("console.log('ok');")},
	}

	srv := NewWithOptions(st, cipher, sshMgr, sesMgr, sftpMgr, logger, Options{
		AuthToken:      token,
		AllowedOrigins: []string{"http://127.0.0.1:40000"},
		PopoutManager:  popoutMgr,
		StaticFS:       staticFS,
	})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// 1. Static files load WITHOUT X-Testbench-Token.
	resp, err := http.Get(ts.URL + "/?popout=1&kind=ssh")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "popout-spa") {
		t.Fatalf("expected 200 index.html, got %d: %s", resp.StatusCode, string(body))
	}

	resp, err = http.Get(ts.URL + "/assets/app.js")
	if err != nil {
		t.Fatalf("GET /assets/app.js: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /assets/app.js, got %d", resp.StatusCode)
	}

	// SPA fallback for extensionless route.
	resp, err = http.Get(ts.URL + "/workspace/panel")
	if err != nil {
		t.Fatalf("GET /workspace/panel: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "popout-spa") {
		t.Fatalf("expected SPA fallback 200, got %d", resp.StatusCode)
	}

	// Missing asset with extension returns 404.
	resp, err = http.Get(ts.URL + "/assets/missing.js")
	if err != nil {
		t.Fatalf("GET /assets/missing.js: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing asset, got %d", resp.StatusCode)
	}

	// 2. /api/* still enforces X-Testbench-Token.
	resp, err = http.Get(ts.URL + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health unauth: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauth /api/health, got %d", resp.StatusCode)
	}

	// 3. Subscribe to /api/popout/events via ?token=.
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/popout/events?token="+token, nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /api/popout/events: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /api/popout/events, got %d", sseResp.StatusCode)
	}
	reader := bufio.NewReader(sseResp.Body)
	// Read initial ": connected" comment and "event: sessions" snapshot.
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatalf("read initial sse comment: %v", err)
	}
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatalf("read initial sse blank line: %v", err)
	}
	evLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read initial sessions event line: %v", err)
	}
	if !strings.HasPrefix(evLine, "event: sessions") {
		t.Fatalf("expected event: sessions, got %q", evLine)
	}
	dataLine, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read initial sessions data line: %v", err)
	}
	if !strings.Contains(dataLine, `"sessions":[]`) {
		t.Fatalf("expected empty sessions snapshot, got %q", dataLine)
	}
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatalf("read initial sessions blank line: %v", err)
	}

	// 4. Open popout via POST /api/popout/open.
	openPayload, _ := json.Marshal(popout.OpenRequest{
		Kind:        popout.KindSSH,
		PanelID:     "p-ssh-1",
		HostID:      "h-1",
		HostName:    "bastion",
		HostAddress: "10.0.0.1",
		SessionID:   "ses-1",
	})
	openReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/popout/open", bytes.NewReader(openPayload))
	openReq.Header.Set("X-Testbench-Token", token)
	openReq.Header.Set("Content-Type", "application/json")
	openResp, err := http.DefaultClient.Do(openReq)
	if err != nil {
		t.Fatalf("POST /api/popout/open: %v", err)
	}
	_ = openResp.Body.Close()
	if openResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for /api/popout/open, got %d", openResp.StatusCode)
	}

	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read sse event: %v", err)
	}
	if !strings.Contains(line, `"type":"opened"`) || !strings.Contains(line, `"panel_id":"p-ssh-1"`) {
		t.Fatalf("unexpected SSE opened line: %s", line)
	}
	_, _ = reader.ReadString('\n')

	// 5. Focus popout.
	focusReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/popout/p-ssh-1/focus", nil)
	focusReq.Header.Set("X-Testbench-Token", token)
	focusResp, err := http.DefaultClient.Do(focusReq)
	if err != nil {
		t.Fatalf("POST /api/popout/p-ssh-1/focus: %v", err)
	}
	_ = focusResp.Body.Close()
	if focusResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 for focus, got %d", focusResp.StatusCode)
	}

	// 6. Close popout.
	delReq, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/popout/p-ssh-1", nil)
	delReq.Header.Set("X-Testbench-Token", token)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE /api/popout/p-ssh-1: %v", err)
	}
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 for delete, got %d", delResp.StatusCode)
	}

	line, err = reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read sse closed event: %v", err)
	}
	if !strings.Contains(line, `"type":"closed"`) || !strings.Contains(line, `"panel_id":"p-ssh-1"`) {
		t.Fatalf("unexpected SSE closed line: %s", line)
	}
}

func TestPopoutLifecycleOnDeleteHostAndBackupReplace(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()

	cipher, err := crypto.NewCipher(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatalf("init cipher: %v", err)
	}
	st, err := store.Open(ctx, filepath.Join(tmpDir, "testbench.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	logger := slog.New(slog.DiscardHandler)
	sshMgr := ssh.NewConnectionManager(st, cipher, logger)
	t.Cleanup(sshMgr.CloseAll)
	sesMgr := ssh.NewSessionManager(st, sshMgr, 0, logger)
	t.Cleanup(sesMgr.CloseAll)
	sftpMgr := ssh.NewSFTPManager(sshMgr, 0, logger)
	t.Cleanup(sftpMgr.CloseAll)

	const token = "popout-lifecycle-token"
	backend := newStubPopoutBackend()
	popoutMgr := popout.NewManagerWithBackend(backend, nil, popout.RuntimeInjectConfig{
		APIBaseURL: "http://127.0.0.1:40001",
		Token:      token,
	}, logger)
	t.Cleanup(popoutMgr.CloseAll)

	srv := NewWithOptions(st, cipher, sshMgr, sesMgr, sftpMgr, logger, Options{
		AuthToken:      token,
		AllowedOrigins: []string{"http://127.0.0.1:40001"},
		PopoutManager:  popoutMgr,
	})

	encPass, err := cipher.Encrypt([]byte("pw"))
	if err != nil {
		t.Fatalf("encrypt pass: %v", err)
	}
	cred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "popout-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPass,
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}

	// Create two hosts in store.
	h1, err := st.CreateHost(ctx, store.HostInput{
		Name:         "host-one",
		Address:      "10.0.0.11",
		Port:         22,
		Username:     "root",
		Protocol:     store.ProtocolSSH,
		CredentialID: cred.ID,
	})
	if err != nil {
		t.Fatalf("create host-1: %v", err)
	}
	h2, err := st.CreateHost(ctx, store.HostInput{
		Name:         "host-two",
		Address:      "10.0.0.12",
		Port:         22,
		Username:     "root",
		Protocol:     store.ProtocolSSH,
		CredentialID: cred.ID,
	})
	if err != nil {
		t.Fatalf("create host-2: %v", err)
	}

	// Open popouts for both hosts.
	if _, err := popoutMgr.Open(ctx, popout.OpenRequest{
		Kind: popout.KindSSH, PanelID: "panel-h1", HostID: h1.ID, SessionID: "ses-h1",
	}); err != nil {
		t.Fatalf("open popout h1: %v", err)
	}
	if _, err := popoutMgr.Open(ctx, popout.OpenRequest{
		Kind: popout.KindSSH, PanelID: "panel-h2", HostID: h2.ID, SessionID: "ses-h2",
	}); err != nil {
		t.Fatalf("open popout h2: %v", err)
	}

	// Deleting host-1 closes panel-h1 and leaves panel-h2 open.
	delReq := httptest.NewRequest(http.MethodDelete, "/api/hosts/"+h1.ID, nil)
	delReq.Header.Set("X-Testbench-Token", token)
	delRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/hosts/%s = %d, want 204 body=%s", h1.ID, delRec.Code, delRec.Body.String())
	}

	rem := popoutMgr.List()
	if len(rem) != 1 || rem[0].PanelID != "panel-h2" {
		t.Fatalf("expected only panel-h2 open after deleting host-1, got %+v", rem)
	}

	// Export backup and restore in replace mode -> closes all remaining popouts.
	expReq := httptest.NewRequest(http.MethodPost, "/api/backup/export", bytes.NewBufferString(`{"include_secrets":false}`))
	expReq.Header.Set("X-Testbench-Token", token)
	expRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("POST /api/backup/export = %d, want 200 body=%s", expRec.Code, expRec.Body.String())
	}

	impBody, _ := json.Marshal(backupImportRequest{
		Backup:   expRec.Body.Bytes(),
		Mode:     store.BackupModeReplace,
		Conflict: store.BackupConflictOverwrite,
	})
	impReq := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(impBody))
	impReq.Header.Set("X-Testbench-Token", token)
	impRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusOK {
		t.Fatalf("POST /api/backup/import = %d, want 200 body=%s", impRec.Code, impRec.Body.String())
	}

	if got := popoutMgr.List(); len(got) != 0 {
		t.Fatalf("expected 0 popouts after backup replace, got %+v", got)
	}
}
