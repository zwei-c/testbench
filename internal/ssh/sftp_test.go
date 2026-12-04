package ssh

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"testbench/internal/crypto"
	"testbench/internal/store"
)

func TestSFTPHelpers(t *testing.T) {
	t.Run("CleanRemotePath", func(t *testing.T) {
		got, err := CleanRemotePath("/var/log/../log/bmc/")
		if err != nil || got != "/var/log/bmc" {
			t.Fatalf("got (%q, %v), want (/var/log/bmc, nil)", got, err)
		}
		for _, bad := range []string{"", "relative/path", "/bad\x00path"} {
			if _, err := CleanRemotePath(bad); !errors.Is(err, ErrSFTPInvalidPath) {
				t.Fatalf("CleanRemotePath(%q) err=%v, want ErrSFTPInvalidPath", bad, err)
			}
		}
	})

	t.Run("SanitizeUploadFilename", func(t *testing.T) {
		cases := []struct {
			in      string
			want    string
			wantErr bool
		}{
			{"fw.bin", "fw.bin", false},
			{"../../etc/passwd", "passwd", false},
			{`C:\Users\me\test.log`, "test.log", false},
			{"", "", true},
			{".", "", true},
			{"..", "", true},
			{"bad\x00.txt", "", true},
		}
		for _, tc := range cases {
			got, err := SanitizeUploadFilename(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("SanitizeUploadFilename(%q) unexpectedly succeeded: %q", tc.in, got)
				}
				continue
			}
			if err != nil || got != tc.want {
				t.Fatalf("SanitizeUploadFilename(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
			}
		}
	})

	t.Run("ParseOctalMode", func(t *testing.T) {
		mode, canon, err := ParseOctalMode("755")
		if err != nil || mode != 0o755 || canon != "0755" {
			t.Fatalf("got (%v, %q, %v), want (0755, 0755, nil)", mode, canon, err)
		}
		mode, canon, err = ParseOctalMode("0600")
		if err != nil || mode != 0o600 || canon != "0600" {
			t.Fatalf("got (%v, %q, %v), want (0600, 0600, nil)", mode, canon, err)
		}
		for _, bad := range []string{"", "75", "07777", "0888", "rwxr"} {
			if _, _, err := ParseOctalMode(bad); !errors.Is(err, ErrSFTPInvalidPath) {
				t.Fatalf("ParseOctalMode(%q) err=%v, want ErrSFTPInvalidPath", bad, err)
			}
		}
	})
}

type testEnv struct {
	st        *store.Store
	cipher    *crypto.Cipher
	connMgr   *ConnectionManager
	sftpMgr   *SFTPManager
	hostID    string
	credID    string
	sftpRoot  string
	dialCount atomic.Int32
}

func setupTestSSHSFTP(t *testing.T) *testEnv {
	t.Helper()

	tmpDir := t.TempDir()
	sftpRoot := filepath.Join(tmpDir, "remote-home")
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
			if c.User() == "tester" && string(pass) == "secret123" {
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

	env := &testEnv{sftpRoot: sftpRoot}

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
			env.dialCount.Add(1)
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
							if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
								_ = req.Reply(true, nil)
								server, err := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(sftpRoot))
								if err != nil {
									return
								}
								_ = server.Serve()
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
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand key: %v", err)
	}
	cph, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}

	st, err := store.Open(context.Background(), filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	encPass, err := cph.Encrypt([]byte("secret123"))
	if err != nil {
		t.Fatalf("encrypt pass: %v", err)
	}
	cred, err := st.CreateCredential(context.Background(), store.CredentialRecord{
		Name:            "test-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPass,
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}

	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	host, err := st.CreateHost(context.Background(), store.HostInput{
		Name:         "local-sftp-sut",
		Address:      "127.0.0.1",
		Port:         port,
		Username:     "tester",
		CredentialID: cred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("create host: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	connMgr := NewConnectionManager(st, cph, logger)
	sftpMgr := NewSFTPManager(connMgr, 5*time.Minute, logger)
	t.Cleanup(func() {
		sftpMgr.CloseAll()
		connMgr.CloseAll()
	})

	env.st = st
	env.cipher = cph
	env.connMgr = connMgr
	env.sftpMgr = sftpMgr
	env.hostID = host.ID
	env.credID = cred.ID
	return env
}

func TestConnectionManagerTargetPooling(t *testing.T) {
	env := setupTestSSHSFTP(t)
	ctx := context.Background()

	// Concurrent AcquireTarget calls should deduplicate into a single SSH dial.
	var wg sync.WaitGroup
	handles := make([]*TargetHandle, 4)
	errs := make([]error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			handles[idx], errs[idx] = env.connMgr.AcquireTarget(ctx, env.hostID, nil)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("AcquireTarget[%d] failed: %v", i, err)
		}
	}
	if got := env.dialCount.Load(); got != 1 {
		t.Fatalf("dialCount = %d, want 1 (shared pooled target)", got)
	}
	for i := 1; i < len(handles); i++ {
		if handles[i].Client != handles[0].Client {
			t.Fatalf("handles[%d].Client != handles[0].Client", i)
		}
	}

	// Releasing 3 handles keeps the pooled target alive.
	for i := 0; i < 3; i++ {
		handles[i].Release()
	}
	extra, err := env.connMgr.AcquireTarget(ctx, env.hostID, nil)
	if err != nil {
		t.Fatalf("re-acquire failed: %v", err)
	}
	if extra.Client != handles[3].Client {
		t.Fatalf("expected pooled client reuse while refCount > 0")
	}
	if got := env.dialCount.Load(); got != 1 {
		t.Fatalf("dialCount = %d, want 1", got)
	}

	// InvalidateHost forces next AcquireTarget to dial fresh without breaking existing handles.
	env.connMgr.InvalidateHost(env.hostID)
	fresh, err := env.connMgr.AcquireTarget(ctx, env.hostID, nil)
	if err != nil {
		t.Fatalf("acquire after invalidate failed: %v", err)
	}
	if fresh.Client == extra.Client {
		t.Fatalf("expected fresh client after InvalidateHost")
	}
	if got := env.dialCount.Load(); got != 2 {
		t.Fatalf("dialCount = %d, want 2 after InvalidateHost", got)
	}

	handles[3].Release()
	extra.Release()
	fresh.Release()
}

func TestSFTPManagerOperations(t *testing.T) {
	env := setupTestSSHSFTP(t)
	ctx := context.Background()

	// Share target SSH connection with an active terminal handle.
	termHandle, err := env.connMgr.AcquireTarget(ctx, env.hostID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget: %v", err)
	}
	defer termHandle.Release()

	// Prepare fixtures in remote home, including outside dir + symlink + broken symlink.
	outsideDir := filepath.Join(filepath.Dir(env.sftpRoot), "outside-secret")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	outsideFile := filepath.Join(outsideDir, "keep-me.txt")
	if err := os.WriteFile(outsideFile, []byte("untouched"), 0o644); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	subDir := filepath.Join(env.sftpRoot, "work")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir work: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(subDir, "link-outside")); err != nil {
		t.Fatalf("symlink outside: %v", err)
	}
	if err := os.Symlink("/nonexistent/target", filepath.Join(env.sftpRoot, "broken-link")); err != nil {
		t.Fatalf("broken symlink: %v", err)
	}

	// List root ("" resolves to sftpRoot) and verify broken symlink doesn't fail listing.
	listRes, err := env.sftpMgr.List(ctx, env.hostID, "")
	if err != nil {
		t.Fatalf("List root: %v", err)
	}
	if env.dialCount.Load() != 1 {
		t.Fatalf("SFTP did not reuse existing SSH target connection: dialCount=%d", env.dialCount.Load())
	}
	if listRes.HomeDir != filepath.ToSlash(env.sftpRoot) {
		t.Fatalf("HomeDir = %q, want %q", listRes.HomeDir, env.sftpRoot)
	}

	var foundBroken, foundWork bool
	for _, e := range listRes.Entries {
		if e.Name == "broken-link" {
			foundBroken = true
			if !e.IsSymlink || e.LinkIsDir || e.LinkTarget != "/nonexistent/target" {
				t.Fatalf("unexpected broken symlink entry: %+v", e)
			}
		}
		if e.Name == "work" && e.IsDir {
			foundWork = true
		}
	}
	if !foundBroken || !foundWork {
		t.Fatalf("missing expected entries: foundBroken=%v foundWork=%v", foundBroken, foundWork)
	}

	// UploadStream: initial upload succeeds; overwrite=false returns ErrSFTPConflict; overwrite=true replaces.
	payload1 := []byte("hello-sftp-v1")
	up1, err := env.sftpMgr.UploadStream(ctx, env.hostID, listRes.HomeDir, "../../evil/demo.txt", bytes.NewReader(payload1), false)
	if err != nil {
		t.Fatalf("UploadStream initial: %v", err)
	}
	wantPath := path.Join(listRes.HomeDir, "demo.txt")
	if up1.Path != wantPath || up1.Size != int64(len(payload1)) {
		t.Fatalf("unexpected upload result: %+v", up1)
	}

	_, err = env.sftpMgr.UploadStream(ctx, env.hostID, listRes.HomeDir, "demo.txt", bytes.NewReader([]byte("v2")), false)
	if !errors.Is(err, ErrSFTPConflict) {
		t.Fatalf("expected ErrSFTPConflict on duplicate without overwrite, got %v", err)
	}

	payload2 := []byte("hello-sftp-v2-updated")
	up2, err := env.sftpMgr.UploadStream(ctx, env.hostID, listRes.HomeDir, "demo.txt", bytes.NewReader(payload2), true)
	if err != nil || up2.Size != int64(len(payload2)) {
		t.Fatalf("UploadStream overwrite failed: %+v, err=%v", up2, err)
	}

	// OpenDownload verifies streamed bytes match payload2.
	dl, err := env.sftpMgr.OpenDownload(ctx, env.hostID, wantPath)
	if err != nil {
		t.Fatalf("OpenDownload: %v", err)
	}
	gotBytes, readErr := io.ReadAll(dl.File)
	_ = dl.Close(readErr)
	if readErr != nil || !bytes.Equal(gotBytes, payload2) {
		t.Fatalf("downloaded %q (err=%v), want %q", gotBytes, readErr, payload2)
	}

	// Chmod updates permissions.
	canonMode, err := env.sftpMgr.Chmod(ctx, env.hostID, wantPath, "755")
	if err != nil || canonMode != "0755" {
		t.Fatalf("Chmod = (%q, %v), want (0755, nil)", canonMode, err)
	}
	fi, err := os.Stat(wantPath)
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("os.Stat perm = %v (err=%v), want 0755", fi.Mode().Perm(), err)
	}

	// Mkdir + Rename.
	newDir := path.Join(listRes.HomeDir, "sub/nested")
	if _, err := env.sftpMgr.Mkdir(ctx, env.hostID, newDir, true); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	renamedPath := path.Join(newDir, "renamed.txt")
	if _, _, err := env.sftpMgr.Rename(ctx, env.hostID, wantPath, renamedPath); err != nil {
		t.Fatalf("Rename: %v", err)
	}

	// Remove refuses "/" and refuses non-empty dir without recursive=true.
	if err := env.sftpMgr.Remove(ctx, env.hostID, "/", true); !errors.Is(err, ErrSFTPInvalidPath) {
		t.Fatalf("Remove(/) err=%v, want ErrSFTPInvalidPath", err)
	}
	if err := env.sftpMgr.Remove(ctx, env.hostID, path.Join(listRes.HomeDir, "work"), false); !errors.Is(err, ErrSFTPConflict) {
		t.Fatalf("Remove non-empty without recursive err=%v, want ErrSFTPConflict", err)
	}

	// Recursive remove deletes work/ and unlinks symlink-to-outside WITHOUT touching outsideFile.
	if err := env.sftpMgr.Remove(ctx, env.hostID, path.Join(listRes.HomeDir, "work"), true); err != nil {
		t.Fatalf("Remove recursive work: %v", err)
	}
	if _, err := os.Stat(path.Join(listRes.HomeDir, "work")); !os.IsNotExist(err) {
		t.Fatalf("work dir still exists after recursive delete: %v", err)
	}
	rawOutside, err := os.ReadFile(outsideFile)
	if err != nil || !strings.EqualFold(string(rawOutside), "untouched") {
		t.Fatalf("outside symlink target was modified or deleted! data=%q err=%v", rawOutside, err)
	}

	// OpenZipDirectory: streams nested files + empty subdir, skips symlinks, refuses "/" and regular files.
	zipBundleDir := filepath.Join(env.sftpRoot, "bundle")
	if err := os.MkdirAll(filepath.Join(zipBundleDir, "empty-sub"), 0o755); err != nil {
		t.Fatalf("mkdir empty-sub: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(zipBundleDir, "logs"), 0o755); err != nil {
		t.Fatalf("mkdir bundle/logs: %v", err)
	}
	if err := os.WriteFile(filepath.Join(zipBundleDir, "logs", "app.log"), []byte("log-line-1"), 0o644); err != nil {
		t.Fatalf("write app.log: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(zipBundleDir, "skip-link")); err != nil {
		t.Fatalf("symlink skip-link: %v", err)
	}

	if _, err := env.sftpMgr.OpenZipDirectory(ctx, env.hostID, "/"); !errors.Is(err, ErrSFTPInvalidPath) {
		t.Fatalf("OpenZipDirectory(/) err=%v, want ErrSFTPInvalidPath", err)
	}
	if _, err := env.sftpMgr.OpenZipDirectory(ctx, env.hostID, renamedPath); !errors.Is(err, ErrSFTPInvalidPath) {
		t.Fatalf("OpenZipDirectory(file) err=%v, want ErrSFTPInvalidPath", err)
	}

	arc, err := env.sftpMgr.OpenZipDirectory(ctx, env.hostID, filepath.ToSlash(zipBundleDir))
	if err != nil {
		t.Fatalf("OpenZipDirectory(bundle): %v", err)
	}
	if arc.ArchiveName != "bundle.zip" {
		t.Fatalf("ArchiveName = %q, want bundle.zip", arc.ArchiveName)
	}
	var zipBuf bytes.Buffer
	streamErr := arc.Stream(ctx, &zipBuf)
	_ = arc.Close(streamErr)
	if streamErr != nil {
		t.Fatalf("arc.Stream: %v", streamErr)
	}

	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	zipNames := make(map[string]string)
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatalf("open zip entry %s: %v", zf.Name, err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		zipNames[zf.Name] = string(b)
	}
	if zipNames["bundle/logs/app.log"] != "log-line-1" {
		t.Fatalf("missing or wrong bundle/logs/app.log: %+v", zipNames)
	}
	if _, ok := zipNames["bundle/empty-sub/"]; !ok {
		t.Fatalf("missing empty directory entry bundle/empty-sub/: %+v", zipNames)
	}
	for k := range zipNames {
		if strings.Contains(k, "skip-link") || strings.Contains(k, "keep-me") {
			t.Fatalf("symlink leaked into zip archive: %s", k)
		}
	}
}

func TestSFTPUnsupportedGracefulAndKeepsSSHAlive(t *testing.T) {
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

	var dialCount atomic.Int32
	var sftpAttemptCount atomic.Int32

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
			dialCount.Add(1)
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
							if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
								sftpAttemptCount.Add(1)
								// Accept then immediately close channel -> client receives open sftp subsystem: EOF.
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
	connMgr := NewConnectionManager(st, cipher, logger)
	sftpMgr := NewSFTPManager(connMgr, time.Minute, logger)
	t.Cleanup(func() {
		sftpMgr.CloseAll()
		connMgr.CloseAll()
	})

	encPW, _ := cipher.Encrypt([]byte("pw"))
	cred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "no-sftp-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPW,
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}

	addr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	host, err := st.CreateHost(ctx, store.HostInput{
		Name:         "no-sftp-host",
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

	// Simulate an active terminal sharing the target SSH connection.
	termHandle, err := connMgr.AcquireTarget(ctx, host.ID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget: %v", err)
	}
	defer termHandle.Release()

	// 1. SFTP List returns ErrSFTPUnsupported and keeps underlying SSH pooled connection alive.
	if _, err := sftpMgr.List(ctx, host.ID, ""); !errors.Is(err, ErrSFTPUnsupported) {
		t.Fatalf("List err = %v, want ErrSFTPUnsupported", err)
	}
	if got := sftpAttemptCount.Load(); got != 1 {
		t.Fatalf("sftpAttemptCount = %d, want 1 (must not transport-retry EOF on live SSH)", got)
	}
	if got := dialCount.Load(); got != 1 {
		t.Fatalf("dialCount = %d, want 1", got)
	}

	// Verify pooled SSH client was NOT invalidated.
	termHandle2, err := connMgr.AcquireTarget(ctx, host.ID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget 2: %v", err)
	}
	defer termHandle2.Release()
	if termHandle2.Client != termHandle.Client || dialCount.Load() != 1 {
		t.Fatalf("underlying SSH connection was unexpectedly invalidated (dialCount=%d)", dialCount.Load())
	}

	// 2. Subsequent List hits unsupported cache without hitting the SSH server again.
	if _, err := sftpMgr.List(ctx, host.ID, ""); !errors.Is(err, ErrSFTPUnsupported) {
		t.Fatalf("cached List err = %v, want ErrSFTPUnsupported", err)
	}
	if got := sftpAttemptCount.Load(); got != 1 {
		t.Fatalf("sftpAttemptCount after cached call = %d, want 1", got)
	}

	// 3. Disconnect clears unsupported cache and allows re-probing.
	sftpMgr.Disconnect(host.ID)
	if _, err := sftpMgr.List(ctx, host.ID, ""); !errors.Is(err, ErrSFTPUnsupported) {
		t.Fatalf("List after Disconnect err = %v, want ErrSFTPUnsupported", err)
	}
	if got := sftpAttemptCount.Load(); got != 2 {
		t.Fatalf("sftpAttemptCount after Disconnect = %d, want 2", got)
	}
}

func TestSFTPUnsupportedEOFWhenKeepaliveIgnored(t *testing.T) {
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

				// Intentionally swallow global requests (like keepalive@openssh.com) without replying.
				go func() {
					for range reqs {
					}
				}()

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
							if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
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

	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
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
	sftpMgr := NewSFTPManager(connMgr, time.Minute, logger)
	t.Cleanup(func() {
		sftpMgr.CloseAll()
		connMgr.CloseAll()
	})

	encPW, _ := cipher.Encrypt([]byte("pw"))
	cred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "silent-keepalive-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPW,
	})
	if err != nil {
		t.Fatal(err)
	}
	addr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	host, err := st.CreateHost(ctx, store.HostInput{
		Name:         "silent-keepalive-host",
		Address:      addr,
		Port:         port,
		Username:     "tester",
		CredentialID: cred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Fresh handle immediately detects EOF as ErrSFTPUnsupported without waiting 2s keepalive timeout.
	start := time.Now()
	if _, err := sftpMgr.List(ctx, host.ID, ""); !errors.Is(err, ErrSFTPUnsupported) {
		t.Fatalf("fresh List err = %v, want ErrSFTPUnsupported", err)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("expected fast EOF fallback via Fresh flag (<1s), took %v", elapsed)
	}

	// 2. Shared handle also detects EOF immediately without blocking or invalidating active SSH.
	sftpMgr.Disconnect(host.ID)
	termHandle, err := connMgr.AcquireTarget(ctx, host.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer termHandle.Release()

	start = time.Now()
	if _, err := sftpMgr.List(ctx, host.ID, ""); !errors.Is(err, ErrSFTPUnsupported) {
		t.Fatalf("shared List err = %v, want ErrSFTPUnsupported", err)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("expected fast EOF fallback via Shared flag (<1s), took %v", elapsed)
	}

	// 3. When DisableSFTP=true in host config, SFTPManager does not dial SSH at all.
	if _, err := st.UpdateHost(ctx, host.ID, store.HostInput{
		Name:         host.Name,
		Address:      host.Address,
		Port:         host.Port,
		Username:     host.Username,
		CredentialID: host.CredentialID,
		KeepaliveSec: host.KeepaliveSec,
		TimeoutSec:   host.TimeoutSec,
		DisableSFTP:  true,
	}); err != nil {
		t.Fatal(err)
	}
	// Close pooled connections so any SFTP attempt would be forced to dial.
	termHandle.Release()
	sftpMgr.CloseAll()
	connMgr.CloseAll()

	sftpMgr2 := NewSFTPManager(connMgr, time.Minute, logger)
	defer sftpMgr2.CloseAll()
	if _, err := sftpMgr2.List(ctx, host.ID, ""); !errors.Is(err, ErrSFTPUnsupported) {
		t.Fatalf("disabled SFTP List err = %v, want ErrSFTPUnsupported", err)
	}
}

func TestSFTPZipMidStreamErrorOmitsCentralDirectoryAndStatWriteCreate(t *testing.T) {
	env := setupTestSSHSFTP(t)
	ctx := context.Background()
	rootPosix := filepath.ToSlash(env.sftpRoot)

	// 1. Stat, CreateEmptyFile, WriteFileInPlace
	createdPath := path.Join(rootPosix, "created.txt")
	created, err := env.sftpMgr.CreateEmptyFile(ctx, env.hostID, createdPath)
	if err != nil {
		t.Fatalf("CreateEmptyFile: %v", err)
	}
	if created.Size != 0 {
		t.Fatalf("expected 0 size for created.txt, got %d", created.Size)
	}
	if _, err := env.sftpMgr.CreateEmptyFile(ctx, env.hostID, createdPath); !errors.Is(err, ErrSFTPConflict) {
		t.Fatalf("expected ErrSFTPConflict for duplicate CreateEmptyFile, got %v", err)
	}

	updated, err := env.sftpMgr.WriteFileInPlace(ctx, env.hostID, createdPath, strings.NewReader("hello-inplace"), 0o640)
	if err != nil {
		t.Fatalf("WriteFileInPlace existing: %v", err)
	}
	if updated.Size != int64(len("hello-inplace")) {
		t.Fatalf("WriteFileInPlace size = %d, want %d", updated.Size, len("hello-inplace"))
	}
	stEntry, err := env.sftpMgr.Stat(ctx, env.hostID, createdPath)
	if err != nil || stEntry.Size != int64(len("hello-inplace")) {
		t.Fatalf("Stat created.txt = %+v, err=%v", stEntry, err)
	}

	// Recreate deleted file via WriteFileInPlace with fallbackMode
	if err := env.sftpMgr.Remove(ctx, env.hostID, createdPath, false); err != nil {
		t.Fatalf("Remove created.txt: %v", err)
	}
	recreated, err := env.sftpMgr.WriteFileInPlace(ctx, env.hostID, createdPath, strings.NewReader("reborn"), 0o600)
	if err != nil || recreated.Size != 6 {
		t.Fatalf("WriteFileInPlace recreate = %+v, err=%v", recreated, err)
	}

	// 2. ZIP stream error: cancel context mid-stream and verify no valid ZIP central directory is written.
	zipDir := filepath.Join(env.sftpRoot, "ziptest")
	if err := os.MkdirAll(zipDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(zipDir, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	incompressible := make([]byte, 256*1024)
	if _, err := rand.Read(incompressible); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(zipDir, "b.txt"), incompressible, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(zipDir, "c.txt"), []byte("charlie"), 0o644); err != nil {
		t.Fatal(err)
	}

	arc, err := env.sftpMgr.OpenZipDirectory(ctx, env.hostID, path.Join(rootPosix, "ziptest"))
	if err != nil {
		t.Fatalf("OpenZipDirectory: %v", err)
	}
	streamCtx, streamCancel := context.WithCancel(ctx)
	var partial bytes.Buffer
	// Cancel right after first write chunk to simulate mid-stream abort.
	abortWriter := &cancelAfterWrite{buf: &partial, limit: 16, cancel: streamCancel}
	streamErr := arc.Stream(streamCtx, abortWriter)
	_ = arc.Close(streamErr)
	if streamErr == nil {
		t.Fatal("expected stream error on canceled context")
	}
	if _, zrErr := zip.NewReader(bytes.NewReader(partial.Bytes()), int64(partial.Len())); zrErr == nil {
		t.Fatal("expected truncated ZIP stream without central directory to fail zip.NewReader")
	}
}

type cancelAfterWrite struct {
	buf    *bytes.Buffer
	limit  int
	cancel context.CancelFunc
}

func (w *cancelAfterWrite) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if w.buf.Len() >= w.limit {
		w.cancel()
	}
	return n, err
}

func TestSFTPDeadSharedConnectionRetriesOnceWithoutCachingUnsupported(t *testing.T) {
	hostPriv, _ := rsa.GenerateKey(rand.Reader, 2048)
	hostSigner, _ := ssh.NewSignerFromKey(hostPriv)

	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "tester" && string(pass) == "pw" {
				return nil, nil
			}
			return nil, errors.New("bad")
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tmpRoot := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	var srvWG sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		srvWG.Wait()
	})

	var connCount atomic.Int32
	var firstServerConnMu sync.Mutex
	var firstServerConn *ssh.ServerConn

	srvWG.Add(1)
	go func() {
		defer srvWG.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			idx := connCount.Add(1)
			srvWG.Add(1)
			go func(nc net.Conn, connIdx int32) {
				defer srvWG.Done()
				defer nc.Close()
				sc, chans, reqs, err := ssh.NewServerConn(nc, srvCfg)
				if err != nil {
					return
				}
				if connIdx == 1 {
					firstServerConnMu.Lock()
					firstServerConn = sc
					firstServerConnMu.Unlock()
				}
				defer sc.Close()
				go func() {
					<-ctx.Done()
					_ = sc.Close()
				}()
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(ssh.UnknownChannelType, "unknown")
						continue
					}
					ch, chReqs, err := newCh.Accept()
					if err != nil {
						continue
					}
					srvWG.Add(1)
					go func(channel ssh.Channel, inReqs <-chan *ssh.Request) {
						defer srvWG.Done()
						defer channel.Close()
						for req := range inReqs {
							if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
								_ = req.Reply(true, nil)
								s, err := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(tmpRoot))
								if err == nil {
									_ = s.Serve()
								}
								return
							}
							if req.WantReply {
								_ = req.Reply(false, nil)
							}
						}
					}(ch, chReqs)
				}
			}(c, idx)
		}
	}()

	st, _ := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	t.Cleanup(func() { _ = st.Close() })
	cph, _ := crypto.NewCipher(bytes.Repeat([]byte{0x91}, 32))
	encPW, _ := cph.Encrypt([]byte("pw"))
	cred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "dead-shared-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPW,
	})
	addr, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	host, _ := st.CreateHost(ctx, store.HostInput{
		Name:         "dead-shared-host",
		Address:      addr,
		Port:         port,
		Username:     "tester",
		CredentialID: cred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
	})

	logger := slog.New(slog.DiscardHandler)
	connMgr := NewConnectionManager(st, cph, logger)
	sftpMgr := NewSFTPManager(connMgr, time.Minute, logger)
	t.Cleanup(func() {
		sftpMgr.CloseAll()
		connMgr.CloseAll()
	})

	// Acquire a shared terminal handle on connection #1, then forcibly kill connection #1 on server!
	termHandle, err := connMgr.AcquireTarget(ctx, host.ID, nil)
	if err != nil {
		t.Fatalf("AcquireTarget: %v", err)
	}
	defer termHandle.Release()

	firstServerConnMu.Lock()
	sc1 := firstServerConn
	firstServerConnMu.Unlock()
	if sc1 == nil {
		t.Fatal("expected firstServerConn to be set")
	}
	_ = sc1.Close()

	// Wait until client.Wait() closes termHandle.IsConnClosed().
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && !termHandle.IsConnClosed() {
		time.Sleep(10 * time.Millisecond)
	}

	// SFTP List on dead shared handle must detect dead SSH, invalidate SSH host, retry once, and succeed!
	res, err := sftpMgr.List(ctx, host.ID, "")
	if err != nil {
		t.Fatalf("expected SFTP List to recover via retry on dead shared SSH, got err=%v", err)
	}
	if !res.Supported {
		t.Fatalf("expected Supported=true after recovery, got %+v", res)
	}
	if connCount.Load() < 2 {
		t.Fatalf("expected second SSH dial after dead shared handle invalidation, got %d", connCount.Load())
	}
}

func TestSFTPManagerXRDPAndUnsupported(t *testing.T) {
	env := setupTestSSHSFTP(t)
	ctx := context.Background()

	sshHost, err := env.st.GetHost(ctx, env.hostID)
	if err != nil {
		t.Fatalf("GetHost: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.sftpRoot, "xrdp-hello.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	encSSH, _ := env.cipher.Encrypt([]byte("secret123"))
	altSSHCred, err := env.st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "xrdp-alt-ssh",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encSSH,
	})
	if err != nil {
		t.Fatal(err)
	}
	encRDP, _ := env.cipher.Encrypt([]byte("rdp-only"))
	rdpOnlyCred, err := env.st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "xrdp-only-pw",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encRDP,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Windows RDP -> ErrSFTPUnsupported (not ErrSFTPConnect).
	winHost, err := env.st.CreateHost(ctx, store.HostInput{
		Name:         "win-rdp-sftp",
		Protocol:     store.ProtocolRDP,
		Address:      "127.0.0.1",
		Port:         3389,
		Username:     "tester",
		CredentialID: env.credID,
		RDPOptions:   &store.RDPOptions{ServerType: store.RDPServerWindows},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.sftpMgr.List(ctx, winHost.ID, ""); !errors.Is(err, ErrSFTPUnsupported) {
		t.Fatalf("Windows RDP List err = %v, want ErrSFTPUnsupported", err)
	}

	// 2. xRDP without SSH auth -> ErrSFTPUnsupported.
	xrdpNoAuth, err := env.st.CreateHost(ctx, store.HostInput{
		Name:       "xrdp-no-auth-sftp",
		Protocol:   store.ProtocolRDP,
		Address:    "127.0.0.1",
		Port:       3389,
		Username:   "tester",
		RDPOptions: &store.RDPOptions{ServerType: store.RDPServerXRDP, SSHPort: sshHost.Port},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.sftpMgr.List(ctx, xrdpNoAuth.ID, ""); !errors.Is(err, ErrSFTPUnsupported) {
		t.Fatalf("xRDP unconfigured List err = %v, want ErrSFTPUnsupported", err)
	}

	// 3. xRDP with DisableSFTP -> ErrSFTPUnsupported.
	xrdpDisabled, err := env.st.CreateHost(ctx, store.HostInput{
		Name:        "xrdp-disabled-sftp",
		Protocol:    store.ProtocolRDP,
		Address:     "127.0.0.1",
		Port:        3389,
		DisableSFTP: true,
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         sshHost.Port,
			SSHUsername:     "tester",
			SSHCredentialID: altSSHCred.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.sftpMgr.List(ctx, xrdpDisabled.ID, ""); !errors.Is(err, ErrSFTPUnsupported) {
		t.Fatalf("xRDP disabled List err = %v, want ErrSFTPUnsupported", err)
	}

	// 4. xRDP with independent SSHPort / SSHUsername / SSHCredentialID succeeds!
	xrdpCustom, err := env.st.CreateHost(ctx, store.HostInput{
		Name:         "xrdp-custom-sftp",
		Protocol:     store.ProtocolRDP,
		Address:      "127.0.0.1",
		Port:         3389,
		Username:     "windows-like-rdp-user",
		CredentialID: rdpOnlyCred.ID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
		RDPOptions: &store.RDPOptions{
			ServerType:      store.RDPServerXRDP,
			SSHPort:         sshHost.Port,
			SSHUsername:     "tester",
			SSHCredentialID: altSSHCred.ID,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := env.sftpMgr.List(ctx, xrdpCustom.ID, "")
	if err != nil {
		t.Fatalf("xRDP custom SFTP List failed: %v", err)
	}
	if !res.Supported || len(res.Entries) == 0 || res.Entries[0].Name != "xrdp-hello.txt" {
		t.Fatalf("unexpected xRDP SFTP List result: %+v", res)
	}

	// 5. xRDP with RDP password fallback succeeds!
	xrdpFallback, err := env.st.CreateHost(ctx, store.HostInput{
		Name:         "xrdp-fallback-sftp",
		Protocol:     store.ProtocolRDP,
		Address:      "127.0.0.1",
		Port:         3389,
		Username:     "tester",
		CredentialID: env.credID,
		KeepaliveSec: 0,
		TimeoutSec:   5,
		RDPOptions: &store.RDPOptions{
			ServerType: store.RDPServerXRDP,
			SSHPort:    sshHost.Port,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	res2, err := env.sftpMgr.List(ctx, xrdpFallback.ID, "")
	if err != nil {
		t.Fatalf("xRDP fallback SFTP List failed: %v", err)
	}
	if !res2.Supported || len(res2.Entries) == 0 {
		t.Fatalf("unexpected xRDP fallback SFTP List result: %+v", res2)
	}
}

