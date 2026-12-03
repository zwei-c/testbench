package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"testbench/internal/crypto"
	"testbench/internal/ssh"
	"testbench/internal/store"
)

type failingCipher struct{}

func (failingCipher) Encrypt([]byte) ([]byte, error) { return nil, errors.New("encrypt boom") }
func (failingCipher) Decrypt([]byte) ([]byte, error) { return nil, errors.New("decrypt boom") }

func TestServerHandlersGuardsStatusCodesAndJSONValidation(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// 1. Nil logger defaults safely; nil managers return 503 instead of panicking.
	nilMgrSrv := NewWithOptions(st, failingCipher{}, nil, nil, nil, nil, Options{})

	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/hosts/h1/test", ""},
		{http.MethodPost, "/api/sessions", `{"host_id":"h1","cols":80,"rows":24}`},
		{http.MethodDelete, "/api/sessions/s1", ""},
		{http.MethodGet, "/ws/sessions/s1", ""},
		{http.MethodGet, "/api/hosts/h1/sftp/list", ""},
		{http.MethodGet, "/api/hosts/h1/sftp/download?path=/a", ""},
		{http.MethodGet, "/api/hosts/h1/sftp/download-zip?path=/a", ""},
		{http.MethodPost, "/api/hosts/h1/sftp/mkdir", `{"path":"/a"}`},
	} {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		rec := httptest.NewRecorder()
		nilMgrSrv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s with nil manager: status=%d, want 503 body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 2. Cipher encryption failure returns 500 Internal Server Error on credential create/update.
	credReq := httptest.NewRequest(http.MethodPost, "/api/credentials", bytes.NewBufferString(`{"name":"c1","auth_type":"password","secret":"pw"}`))
	credRec := httptest.NewRecorder()
	nilMgrSrv.Handler().ServeHTTP(credRec, credReq)
	if credRec.Code != http.StatusInternalServerError {
		t.Fatalf("cipher failure status = %d, want 500 body=%s", credRec.Code, credRec.Body.String())
	}

	// 3. Trailing JSON tokens rejected by decodeJSON.
	trailReq := httptest.NewRequest(http.MethodPost, "/api/folders", bytes.NewBufferString(`{"name":"lab"}{"extra":true}`))
	trailRec := httptest.NewRecorder()
	nilMgrSrv.Handler().ServeHTTP(trailRec, trailReq)
	if trailRec.Code != http.StatusBadRequest {
		t.Fatalf("trailing JSON status = %d, want 400 body=%s", trailRec.Code, trailRec.Body.String())
	}

	// 4. Full server with real managers tests credential CRUD, host CRUD, and session error mapping (404 / 502).
	cph, err := crypto.NewCipher(bytes.Repeat([]byte{0x22}, 32))
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	sshMgr := ssh.NewConnectionManager(st, cph, logger)
	sesMgr := ssh.NewSessionManager(st, sshMgr, time.Minute, logger)
	sftpMgr := ssh.NewSFTPManager(sshMgr, time.Minute, logger)
	t.Cleanup(func() {
		sftpMgr.CloseAll()
		sesMgr.CloseAll()
		sshMgr.CloseAll()
	})
	srv := New(st, cph, sshMgr, sesMgr, sftpMgr, logger)

	// Create credential via HTTP.
	createCredReq := httptest.NewRequest(http.MethodPost, "/api/credentials", bytes.NewBufferString(`{"name":"pw-1","auth_type":"password","secret":"pw"}`))
	createCredRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(createCredRec, createCredReq)
	if createCredRec.Code != http.StatusCreated {
		t.Fatalf("create cred status=%d body=%s", createCredRec.Code, createCredRec.Body.String())
	}
	var createdCred store.Credential
	if err := json.Unmarshal(createCredRec.Body.Bytes(), &createdCred); err != nil {
		t.Fatal(err)
	}

	// Update credential via HTTP.
	updCredReq := httptest.NewRequest(http.MethodPut, "/api/credentials/"+createdCred.ID, bytes.NewBufferString(`{"name":"pw-1-upd","auth_type":"password","secret":"pw2"}`))
	updCredRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(updCredRec, updCredReq)
	if updCredRec.Code != http.StatusOK {
		t.Fatalf("update cred status=%d body=%s", updCredRec.Code, updCredRec.Body.String())
	}

	// Bind an unreachable closed local port for host so CreateSession returns 502 Bad Gateway.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := closedLn.Addr().(*net.TCPAddr)
	_ = closedLn.Close()

	hostBody, _ := json.Marshal(store.HostInput{
		Name:         "unreachable-ssh",
		Protocol:     store.ProtocolSSH,
		Address:      "127.0.0.1",
		Port:         closedAddr.Port,
		Username:     "root",
		CredentialID: createdCred.ID,
		TimeoutSec:   1,
	})
	createHostReq := httptest.NewRequest(http.MethodPost, "/api/hosts", bytes.NewReader(hostBody))
	createHostRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(createHostRec, createHostReq)
	if createHostRec.Code != http.StatusCreated {
		t.Fatalf("create host status=%d body=%s", createHostRec.Code, createHostRec.Body.String())
	}
	var createdHost store.SSHHost
	_ = json.Unmarshal(createHostRec.Body.Bytes(), &createdHost)

	// Missing host_id -> 400; unknown host_id -> 404; unreachable SSH -> 502 Bad Gateway.
	for _, tc := range []struct {
		name   string
		body   string
		status int
	}{
		{"missing host_id", `{"cols":80,"rows":24}`, http.StatusBadRequest},
		{"unknown host_id", `{"host_id":"no-such-host","cols":80,"rows":24}`, http.StatusNotFound},
		{"unreachable ssh", `{"host_id":"` + createdHost.ID + `","cols":80,"rows":24}`, http.StatusBadGateway},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewBufferString(tc.body))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("%s: status=%d, want %d body=%s", tc.name, rec.Code, tc.status, rec.Body.String())
		}
	}

	// Delete host and credential cleanly.
	delHostReq := httptest.NewRequest(http.MethodDelete, "/api/hosts/"+createdHost.ID, nil)
	delHostRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(delHostRec, delHostReq)
	if delHostRec.Code != http.StatusNoContent {
		t.Fatalf("delete host status=%d body=%s", delHostRec.Code, delHostRec.Body.String())
	}

	delCredReq := httptest.NewRequest(http.MethodDelete, "/api/credentials/"+createdCred.ID, nil)
	delCredRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(delCredRec, delCredReq)
	if delCredRec.Code != http.StatusNoContent {
		t.Fatalf("delete cred status=%d body=%s", delCredRec.Code, delCredRec.Body.String())
	}
}

func TestSFTPDownloadZeroSizeOmitsContentLength(t *testing.T) {
	env := setupHTTPTestServer(t)
	if err := os.WriteFile(filepath.Join(env.sftpRoot, "empty.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	remotePath := path.Join(filepath.ToSlash(env.sftpRoot), "empty.txt")
	req := httptest.NewRequest(http.MethodGet, "/api/hosts/"+env.hostID+"/sftp/download?path="+url.QueryEscape(remotePath), nil)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200 body=%s", rec.Code, rec.Body.String())
	}
	if cl := rec.Header().Get("Content-Length"); cl != "" {
		t.Fatalf("expected Content-Length to be omitted for 0-size file, got %q", cl)
	}
}
