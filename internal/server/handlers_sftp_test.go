package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	pkgSftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"testbench/internal/crypto"
	appSSH "testbench/internal/ssh"
	"testbench/internal/store"
)

type httpSFTPEnv struct {
	srv      *Server
	handler  http.Handler
	hostID   string
	sftpRoot string
}

func setupHTTPTestServer(t *testing.T) *httpSFTPEnv {
	t.Helper()

	tmpDir := t.TempDir()
	sftpRoot := filepath.Join(tmpDir, "home")
	if err := os.MkdirAll(sftpRoot, 0o755); err != nil {
		t.Fatalf("mkdir sftpRoot: %v", err)
	}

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
				return nil, nil
			}
			return nil, errors.New("unauthorized")
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		wg.Wait()
	})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(nc net.Conn) {
				defer wg.Done()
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
					wg.Add(1)
					go func(channel ssh.Channel, inReqs <-chan *ssh.Request) {
						defer wg.Done()
						defer channel.Close()
						for req := range inReqs {
							if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
								_ = req.Reply(true, nil)
								sftpSrv, err := pkgSftp.NewServer(channel, pkgSftp.WithServerWorkingDirectory(sftpRoot))
								if err != nil {
									return
								}
								_ = sftpSrv.Serve()
								return
							}
							if req.WantReply {
								_ = req.Reply(false, nil)
							}
						}
					}(ch, chReqs)
				}
			}(conn)
		}
	}()

	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cph, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(context.Background(), filepath.Join(tmpDir, "db.sqlite"))
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	enc, _ := cph.Encrypt([]byte("pw"))
	cred, err := st.CreateCredential(context.Background(), store.CredentialRecord{
		Name:            "http-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: enc,
	})
	if err != nil {
		t.Fatalf("cred: %v", err)
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	host, err := st.CreateHost(context.Background(), store.HostInput{
		Name:         "http-host",
		Address:      "127.0.0.1",
		Port:         port,
		Username:     "tester",
		CredentialID: cred.ID,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("host: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sshMgr := appSSH.NewConnectionManager(st, cph, logger)
	sesMgr := appSSH.NewSessionManager(st, sshMgr, 30*time.Second, logger)
	sftpMgr := appSSH.NewSFTPManager(sshMgr, 5*time.Minute, logger)
	t.Cleanup(func() {
		sftpMgr.CloseAll()
		sesMgr.CloseAll()
		sshMgr.CloseAll()
	})

	srv := New(st, cph, sshMgr, sesMgr, sftpMgr, logger)
	return &httpSFTPEnv{
		srv:      srv,
		handler:  srv.Handler(),
		hostID:   host.ID,
		sftpRoot: filepath.ToSlash(sftpRoot),
	}
}

func makeMultipartUploadReq(t *testing.T, targetURL, fieldName, fileName string, content []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile(fieldName, fileName)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, targetURL, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func TestSFTPHTTPHandlers(t *testing.T) {
	env := setupHTTPTestServer(t)

	// 1. Unknown host -> 404.
	req := httptest.NewRequest(http.MethodGet, "/api/hosts/missing-host/sftp/list", nil)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown host status = %d, want 404 (%s)", rec.Code, rec.Body.String())
	}

	// 2. List root directory -> 200.
	req = httptest.NewRequest(http.MethodGet, "/api/hosts/"+env.hostID+"/sftp/list", nil)
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var listRes appSSH.SFTPListResult
	if err := json.Unmarshal(rec.Body.Bytes(), &listRes); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if listRes.HomeDir != env.sftpRoot {
		t.Fatalf("HomeDir = %q, want %q", listRes.HomeDir, env.sftpRoot)
	}

	// 3. Upload initial file -> 200.
	uploadURL := "/api/hosts/" + env.hostID + "/sftp/upload?dir=" + url.QueryEscape(env.sftpRoot) + "&overwrite=false"
	req = makeMultipartUploadReq(t, uploadURL, "files", "firmware.bin", []byte("BIN-V1"))
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload initial status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// 4. Duplicate upload with overwrite=false -> 409 Conflict.
	req = makeMultipartUploadReq(t, uploadURL, "files", "firmware.bin", []byte("BIN-V2"))
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate upload status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}

	// 5. Overwrite upload with overwrite=true -> 200.
	overwriteURL := "/api/hosts/" + env.hostID + "/sftp/upload?dir=" + url.QueryEscape(env.sftpRoot) + "&overwrite=true"
	req = makeMultipartUploadReq(t, overwriteURL, "files", "firmware.bin", []byte("BIN-V2-NEW"))
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("overwrite upload status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// 6. Download verifies headers + body.
	remoteFile := path.Join(env.sftpRoot, "firmware.bin")
	req = httptest.NewRequest(http.MethodGet, "/api/hosts/"+env.hostID+"/sftp/download?path="+url.QueryEscape(remoteFile), nil)
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("download status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "BIN-V2-NEW" {
		t.Fatalf("download body = %q, want BIN-V2-NEW", rec.Body.String())
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := rec.Header().Get("Content-Length"); got != "10" {
		t.Fatalf("Content-Length = %q, want 10", got)
	}
	if disp := rec.Header().Get("Content-Disposition"); !strings.Contains(disp, "attachment") || !strings.Contains(disp, "firmware.bin") {
		t.Fatalf("Content-Disposition = %q", disp)
	}

	// 7. Chmod valid -> 200, invalid -> 400.
	req = httptest.NewRequest(http.MethodPost, "/api/hosts/"+env.hostID+"/sftp/chmod", strings.NewReader(`{"path":"`+remoteFile+`","mode":"0755"}`))
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("chmod status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/hosts/"+env.hostID+"/sftp/chmod", strings.NewReader(`{"path":"`+remoteFile+`","mode":"9999"}`))
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid chmod status = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}

	// 8. Mkdir + Rename.
	subDir := path.Join(env.sftpRoot, "logs")
	req = httptest.NewRequest(http.MethodPost, "/api/hosts/"+env.hostID+"/sftp/mkdir", strings.NewReader(`{"path":"`+subDir+`","recursive":true}`))
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("mkdir status = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}

	movedFile := path.Join(subDir, "fw.bin")
	req = httptest.NewRequest(http.MethodPost, "/api/hosts/"+env.hostID+"/sftp/rename", strings.NewReader(`{"old_path":"`+remoteFile+`","new_path":"`+movedFile+`"}`))
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}

	// 8b. Download directory as .zip -> 200 + valid zip; root "/" -> 400.
	req = httptest.NewRequest(http.MethodGet, "/api/hosts/"+env.hostID+"/sftp/download-zip?path=%2F", nil)
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("download-zip / status = %d, want 400", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/hosts/"+env.hostID+"/sftp/download-zip?path="+url.QueryEscape(subDir), nil)
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("download-zip status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("download-zip Content-Type = %q, want application/zip", ct)
	}
	if disp := rec.Header().Get("Content-Disposition"); !strings.Contains(disp, "logs.zip") {
		t.Fatalf("download-zip Content-Disposition = %q", disp)
	}
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	if len(zr.File) != 1 || zr.File[0].Name != "logs/fw.bin" {
		t.Fatalf("unexpected zip entries: %+v", zr.File)
	}

	// 9. Delete "/" -> 400, non-empty dir without recursive -> 409, recursive -> 204.
	req = httptest.NewRequest(http.MethodDelete, "/api/hosts/"+env.hostID+"/sftp/entry?path=%2F&recursive=true", nil)
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("delete / status = %d, want 400", rec.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/hosts/"+env.hostID+"/sftp/entry?path="+url.QueryEscape(subDir)+"&recursive=false", nil)
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete non-empty dir status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/hosts/"+env.hostID+"/sftp/entry?path="+url.QueryEscape(subDir)+"&recursive=true", nil)
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete recursive status = %d, want 204 (%s)", rec.Code, rec.Body.String())
	}

	// 10. Disconnect -> 204.
	req = httptest.NewRequest(http.MethodPost, "/api/hosts/"+env.hostID+"/sftp/disconnect", nil)
	rec = httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("disconnect status = %d, want 204", rec.Code)
	}
}

func TestSFTPUnsupportedHTTPGracefulResponse(t *testing.T) {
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
				return nil, nil
			}
			return nil, errors.New("unauthorized")
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		wg.Wait()
	})

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(nc net.Conn) {
				defer wg.Done()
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
					wg.Add(1)
					go func(channel ssh.Channel, inReqs <-chan *ssh.Request) {
						defer wg.Done()
						defer channel.Close()
						for req := range inReqs {
							if req.Type == "subsystem" {
								if req.WantReply {
									_ = req.Reply(true, nil)
								}
								return
							}
							if req.WantReply {
								_ = req.Reply(false, nil)
							}
						}
					}(ch, chReqs)
				}
			}(conn)
		}
	}()

	tmpDir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(tmpDir, "test.db"))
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
	connMgr := appSSH.NewConnectionManager(st, cipher, logger)
	sesMgr := appSSH.NewSessionManager(st, connMgr, time.Minute, logger)
	sftpMgr := appSSH.NewSFTPManager(connMgr, time.Minute, logger)
	t.Cleanup(func() {
		sftpMgr.CloseAll()
		sesMgr.CloseAll()
		connMgr.CloseAll()
	})

	encPW, _ := cipher.Encrypt([]byte("pw"))
	cred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "http-no-sftp-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPW,
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}
	addr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	host, err := st.CreateHost(ctx, store.HostInput{
		Name:         "http-no-sftp-host",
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

	srv := New(st, cipher, connMgr, sesMgr, sftpMgr, logger)
	h := srv.Handler()

	// GET list gracefully returns 200 OK with supported=false instead of 502 error.
	req := httptest.NewRequest(http.MethodGet, "/api/hosts/"+host.ID+"/sftp/list", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unsupported list status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var res appSSH.SFTPListResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if res.Supported {
		t.Fatalf("expected Supported=false, got true")
	}
	if res.UnsupportedReason == "" {
		t.Fatalf("expected non-empty UnsupportedReason")
	}

	// Mutating SFTP ops return 501 Not Implemented.
	req = httptest.NewRequest(http.MethodPost, "/api/hosts/"+host.ID+"/sftp/mkdir", bytes.NewBufferString(`{"path":"/tmp/x","recursive":true}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("unsupported mkdir status = %d, want 501 (%s)", rec.Code, rec.Body.String())
	}
}

func TestHandleSFTPXRDPAndUnsupportedHTTP(t *testing.T) {
	env := setupHTTPTestServer(t)
	ctx := context.Background()

	sshHost, err := env.srv.store.GetHost(ctx, env.hostID)
	if err != nil {
		t.Fatalf("GetHost: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.sftpRoot, "xrdp-http.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	encSSH, _ := env.srv.cipher.Encrypt([]byte("pw"))
	sshCred, err := env.srv.store.CreateCredential(ctx, store.CredentialRecord{
		Name:            "http-xrdp-ssh",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encSSH,
	})
	if err != nil {
		t.Fatal(err)
	}

	winHost, err := env.srv.store.CreateHost(ctx, store.HostInput{
		Name:         "http-win-rdp",
		Protocol:     store.ProtocolRDP,
		Address:      "127.0.0.1",
		Port:         3389,
		Username:     "tester",
		CredentialID: sshHost.CredentialID,
		RDPOptions:   &store.RDPOptions{ServerType: store.RDPServerWindows},
	})
	if err != nil {
		t.Fatal(err)
	}
	xrdpNoAuth, err := env.srv.store.CreateHost(ctx, store.HostInput{
		Name:       "http-xrdp-noauth",
		Protocol:   store.ProtocolRDP,
		Address:    "127.0.0.1",
		Port:       3389,
		Username:   "tester",
		RDPOptions: &store.RDPOptions{ServerType: store.RDPServerXRDP, SSHPort: sshHost.Port},
	})
	if err != nil {
		t.Fatal(err)
	}
	xrdpDisabled, err := env.srv.store.CreateHost(ctx, store.HostInput{
		Name:        "http-xrdp-disabled",
		Protocol:    store.ProtocolRDP,
		Address:     "127.0.0.1",
		Port:        3389,
		DisableSFTP: true,
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         sshHost.Port,
			SSHUsername:     "tester",
			SSHCredentialID: sshCred.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	xrdpReady, err := env.srv.store.CreateHost(ctx, store.HostInput{
		Name:       "http-xrdp-ready",
		Protocol:   store.ProtocolRDP,
		Address:    "127.0.0.1",
		Port:       3389,
		TimeoutSec: 5,
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         sshHost.Port,
			SSHUsername:     "tester",
			SSHCredentialID: sshCred.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{winHost.ID, xrdpNoAuth.ID, xrdpDisabled.ID} {
		req := httptest.NewRequest(http.MethodGet, "/api/hosts/"+id+"/sftp/list", nil)
		rec := httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("host %s list status = %d, want 200 (%s)", id, rec.Code, rec.Body.String())
		}
		var res appSSH.SFTPListResult
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatalf("decode list response: %v", err)
		}
		if res.Supported || res.UnsupportedReason == "" {
			t.Fatalf("host %s expected Supported=false and non-empty reason, got %+v", id, res)
		}

		req = httptest.NewRequest(http.MethodPost, "/api/hosts/"+id+"/sftp/mkdir", bytes.NewBufferString(`{"path":"/tmp/x","recursive":true}`))
		rec = httptest.NewRecorder()
		env.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("host %s mkdir status = %d, want 501 (%s)", id, rec.Code, rec.Body.String())
		}
	}

	// Configured xRDP host lists directory successfully over HTTP.
	req := httptest.NewRequest(http.MethodGet, "/api/hosts/"+xrdpReady.ID+"/sftp/list", nil)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("xrdpReady list status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var res appSSH.SFTPListResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode xrdpReady list response: %v", err)
	}
	if !res.Supported || len(res.Entries) == 0 || res.Entries[0].Name != "xrdp-http.txt" {
		t.Fatalf("unexpected xrdpReady list result: %+v", res)
	}
}
