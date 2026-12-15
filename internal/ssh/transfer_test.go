package ssh

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"testbench/internal/crypto"
	"testbench/internal/store"
)

func makeTestHost(id, name, addr string, port int, user string) store.SSHHost {
	return store.SSHHost{
		ID:       id,
		Name:     name,
		Protocol: store.ProtocolSSH,
		Address:  addr,
		Port:     port,
		Username: user,
	}
}

func TestBuildTransferPlanTopologies(t *testing.T) {
	j1 := makeTestHost("j1", "lab-gw", "140.112.1.1", 22, "ops")
	j2 := makeTestHost("j2", "rack-a-gw", "10.0.1.1", 22, "ops")
	j3 := makeTestHost("j3", "rack-b-gw", "10.0.2.1", 22, "ops")
	a := makeTestHost("a", "gpu-01", "10.0.1.10", 22, "alice")
	b := makeTestHost("b", "gpu-02", "10.0.1.20", 22, "alice")
	c := makeTestHost("c", "gpu-03", "10.0.2.30", 22, "bob")
	m := makeTestHost("m", "relay-box", "10.0.0.50", 22, "ops")

	t.Run("same host", func(t *testing.T) {
		plan, err := BuildTransferPlan([]store.SSHHost{a}, []store.SSHHost{a}, nil, TransferModeAuto)
		if err != nil {
			t.Fatalf("BuildTransferPlan error: %v", err)
		}
		if plan.Recommended.Kind != TransferRouteSameHost {
			t.Fatalf("got %s, want %s", plan.Recommended.Kind, TransferRouteSameHost)
		}
	})

	t.Run("flat LAN direct push then pull then stream", func(t *testing.T) {
		plan, err := BuildTransferPlan([]store.SSHHost{a}, []store.SSHHost{b}, nil, TransferModeAuto)
		if err != nil {
			t.Fatalf("BuildTransferPlan error: %v", err)
		}
		if len(plan.Candidates) != 3 {
			t.Fatalf("got %d candidates, want 3", len(plan.Candidates))
		}
		if plan.Candidates[0].Kind != TransferRouteDirect ||
			plan.Candidates[1].Kind != TransferRouteJumpPull ||
			plan.Candidates[2].Kind != TransferRouteStream {
			t.Fatalf("unexpected candidate order: %+v", plan.Candidates)
		}
	})

	t.Run("siblings under common jump host try direct then LCA relay then stream", func(t *testing.T) {
		plan, err := BuildTransferPlan([]store.SSHHost{j1, a}, []store.SSHHost{j1, b}, nil, TransferModeAuto)
		if err != nil {
			t.Fatalf("BuildTransferPlan error: %v", err)
		}
		if plan.CommonJumpID != "j1" {
			t.Fatalf("got CommonJumpID=%q, want j1", plan.CommonJumpID)
		}
		if len(plan.Candidates) != 3 {
			t.Fatalf("got %d candidates, want 3", len(plan.Candidates))
		}
		if plan.Candidates[0].Kind != TransferRouteDirect {
			t.Fatalf("candidate[0] = %s, want direct", plan.Candidates[0].Kind)
		}
		if plan.Candidates[1].Kind != TransferRouteJumpRelay || plan.Candidates[1].PivotHostID != "j1" {
			t.Fatalf("candidate[1] = %+v, want jump-relay via j1", plan.Candidates[1])
		}
		if plan.Candidates[2].Kind != TransferRouteStream {
			t.Fatalf("candidate[2] = %s, want stream", plan.Candidates[2].Kind)
		}
	})

	t.Run("inner host to jump host always pulls from jump host", func(t *testing.T) {
		plan, err := BuildTransferPlan([]store.SSHHost{j1, a}, []store.SSHHost{j1}, nil, TransferModeAuto)
		if err != nil {
			t.Fatalf("BuildTransferPlan error: %v", err)
		}
		if plan.Recommended.Kind != TransferRouteJumpPull {
			t.Fatalf("got %s, want jump-pull", plan.Recommended.Kind)
		}
		if plan.Recommended.PivotHostID != "j1" {
			t.Fatalf("pivot = %s, want j1", plan.Recommended.PivotHostID)
		}
		if len(plan.Recommended.SourceHops) != 1 || plan.Recommended.SourceHops[0].ID != "a" {
			t.Fatalf("unexpected SourceHops: %+v", plan.Recommended.SourceHops)
		}
	})

	t.Run("jump host to inner host pushes directly along chain", func(t *testing.T) {
		plan, err := BuildTransferPlan([]store.SSHHost{j1}, []store.SSHHost{j1, j2, a}, nil, TransferModeAuto)
		if err != nil {
			t.Fatalf("BuildTransferPlan error: %v", err)
		}
		if plan.Recommended.PivotHostID != "j1" {
			t.Fatalf("pivot = %s, want j1", plan.Recommended.PivotHostID)
		}
		if len(plan.Recommended.DestHops) != 2 || plan.Recommended.DestHops[0].ID != "j2" || plan.Recommended.DestHops[1].ID != "a" {
			t.Fatalf("unexpected DestHops: %+v", plan.Recommended.DestHops)
		}
	})

	t.Run("multi-hop behind common jump prefers LCA relay first", func(t *testing.T) {
		plan, err := BuildTransferPlan(
			[]store.SSHHost{j1, j2, a},
			[]store.SSHHost{j1, j3, c},
			nil,
			TransferModeAuto,
		)
		if err != nil {
			t.Fatalf("BuildTransferPlan error: %v", err)
		}
		if plan.Recommended.Kind != TransferRouteJumpRelay || plan.Recommended.PivotHostID != "j1" {
			t.Fatalf("recommended = %+v, want jump-relay via j1", plan.Recommended)
		}
		if len(plan.Recommended.SourceHops) != 2 || plan.Recommended.SourceHops[0].ID != "j2" {
			t.Fatalf("unexpected SourceHops: %+v", plan.Recommended.SourceHops)
		}
		if len(plan.Recommended.DestHops) != 2 || plan.Recommended.DestHops[0].ID != "j3" {
			t.Fatalf("unexpected DestHops: %+v", plan.Recommended.DestHops)
		}
	})

	t.Run("manual relay host overrides auto route", func(t *testing.T) {
		plan, err := BuildTransferPlan([]store.SSHHost{a}, []store.SSHHost{b}, &m, TransferModeRelay)
		if err != nil {
			t.Fatalf("BuildTransferPlan error: %v", err)
		}
		if len(plan.Candidates) != 1 || plan.Recommended.PivotHostID != "m" || plan.Recommended.Kind != TransferRouteJumpRelay {
			t.Fatalf("unexpected relay plan: %+v", plan)
		}
	})

	t.Run("explicit stream mode", func(t *testing.T) {
		plan, err := BuildTransferPlan([]store.SSHHost{j1, a}, []store.SSHHost{j1, b}, nil, TransferModeStream)
		if err != nil {
			t.Fatalf("BuildTransferPlan error: %v", err)
		}
		if len(plan.Candidates) != 1 || plan.Recommended.Kind != TransferRouteStream {
			t.Fatalf("unexpected stream plan: %+v", plan)
		}
	})
}

func TestTransferCommandBuildersAndRsyncParser(t *testing.T) {
	j2 := makeTestHost("j2", "rack-gw", "10.0.1.1", 2222, "ops")
	dst := makeTestHost("b", "gpu-02", "10.0.1.20", 22, "alice")

	base, rels, err := groupTransferItemsByParent([]TransferItem{
		{Path: "/data/exp 1/model.pt"},
		{Path: "/data/exp 1/sub's dir"},
	})
	if err != nil {
		t.Fatalf("groupTransferItemsByParent error: %v", err)
	}
	if base != "/data/exp 1" || len(rels) != 2 || rels[0] != "model.pt" || rels[1] != "sub's dir" {
		t.Fatalf("got base=%q rels=%v", base, rels)
	}

	rsyncCmd := buildRsyncCommand("push", []store.SSHHost{j2, dst}, base, "/mnt/out dir", TransferConflictSync, true)
	if !strings.Contains(rsyncCmd, "--from0 --files-from=-") ||
		!strings.Contains(rsyncCmd, "--update") ||
		!strings.Contains(rsyncCmd, "-z") ||
		!strings.Contains(rsyncCmd, "ops@10.0.1.1:2222") {
		t.Fatalf("unexpected rsync cmd: %s", rsyncCmd)
	}

	prog, ok := parseRsyncProgress2Line("      1,234,567  45%   82.50MB/s    0:00:12 (xfr#3, to-chk=5/10)")
	if !ok {
		t.Fatalf("failed to parse rsync progress2 line")
	}
	if prog.TransferredBytes != 1234567 || prog.Percent != 45 || prog.FilesDone != 5 || prog.FilesTotal != 10 {
		t.Fatalf("unexpected parsed progress: %+v", prog)
	}
	wantSpeed := 82.50 * 1024 * 1024
	if prog.SpeedBPS < wantSpeed-1 || prog.SpeedBPS > wantSpeed+1 {
		t.Fatalf("got speed %.2f, want %.2f", prog.SpeedBPS, wantSpeed)
	}
}

func TestEphemeralAgentMuxLifecycle(t *testing.T) {
	mux := newEphemeralAgentMux()
	kp1, err := generateEphemeralKey("task1", false)
	if err != nil {
		t.Fatalf("generate kp1: %v", err)
	}
	kp2, err := generateEphemeralKey("task2", true)
	if err != nil {
		t.Fatalf("generate kp2: %v", err)
	}
	if !strings.Contains(kp1.AuthorizedLine, "no-port-forwarding") {
		t.Fatalf("expected leaf key to disallow port forwarding: %s", kp1.AuthorizedLine)
	}
	if strings.Contains(kp2.AuthorizedLine, "no-port-forwarding") {
		t.Fatalf("expected jump key to allow port forwarding: %s", kp2.AuthorizedLine)
	}

	if err := mux.Register(kp1); err != nil {
		t.Fatalf("register kp1: %v", err)
	}
	if err := mux.Register(kp2); err != nil {
		t.Fatalf("register kp2: %v", err)
	}
	keys, err := mux.List()
	if err != nil || len(keys) != 2 {
		t.Fatalf("list keys: len=%d err=%v", len(keys), err)
	}
	sig, err := mux.Sign(kp1.PublicKey, []byte("hello-transfer"))
	if err != nil {
		t.Fatalf("sign kp1: %v", err)
	}
	if err := kp1.PublicKey.Verify([]byte("hello-transfer"), sig); err != nil {
		t.Fatalf("verify sig: %v", err)
	}

	mux.Unregister(kp1.Tag)
	if _, err := mux.Sign(kp1.PublicKey, []byte("after-remove")); err == nil {
		t.Fatalf("expected sign after Unregister to fail")
	}
}

func startInMemorySFTPServer(t *testing.T, rootDir string) (host string, port int) {
	t.Helper()
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatalf("mkdir rootDir: %v", err)
	}
	hostPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "tester" && string(pass) == "secret123" {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(nc net.Conn) {
				defer func() { _ = nc.Close() }()
				sconn, chans, reqs, err := ssh.NewServerConn(nc, srvCfg)
				if err != nil {
					return
				}
				defer func() { _ = sconn.Close() }()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					if ch.ChannelType() != "session" {
						_ = ch.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					channel, requests, err := ch.Accept()
					if err != nil {
						continue
					}
					go func(c ssh.Channel, in <-chan *ssh.Request) {
						defer func() { _ = c.Close() }()
						for req := range in {
							if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
								_ = req.Reply(true, nil)
								srv, err := sftp.NewServer(c, sftp.WithServerWorkingDirectory(rootDir))
								if err == nil {
									_ = srv.Serve()
								}
								return
							}
							_ = req.Reply(false, nil)
						}
					}(channel, requests)
				}
			}(conn)
		}
	}()

	tcpAddr := ln.Addr().(*net.TCPAddr)
	return "127.0.0.1", tcpAddr.Port
}

func TestRemoteTransferManagerSFTPStreamingEndToEnd(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	srcRoot := filepath.Join(tmpDir, "hostA")
	dstRoot := filepath.Join(tmpDir, "hostB")
	if err := os.MkdirAll(filepath.Join(srcRoot, "dataset", "nested"), 0o755); err != nil {
		t.Fatalf("mkdir dataset: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "alpha.txt"), []byte("hello-alpha"), 0o644); err != nil {
		t.Fatalf("write alpha: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "dataset", "weights.bin"), []byte("weights-payload-123456"), 0o644); err != nil {
		t.Fatalf("write weights: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "dataset", "nested", "meta.json"), []byte(`{"ok":true}`), 0o644); err != nil {
		t.Fatalf("write meta: %v", err)
	}

	hostA, portA := startInMemorySFTPServer(t, srcRoot)
	hostB, portB := startInMemorySFTPServer(t, dstRoot)

	st, err := store.Open(ctx, filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	keyBytes, err := crypto.LoadOrCreateKey("", filepath.Join(tmpDir, "master.key"))
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	cph, err := crypto.NewCipher(keyBytes)
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	encPass, err := cph.Encrypt([]byte("secret123"))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	cred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "lab-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPass,
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}
	hA, err := st.CreateHost(ctx, store.HostInput{
		Name:         "HostA",
		Protocol:     store.ProtocolSSH,
		Address:      hostA,
		Port:         portA,
		Username:     "tester",
		CredentialID: cred.ID,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("create hostA: %v", err)
	}
	hB, err := st.CreateHost(ctx, store.HostInput{
		Name:         "HostB",
		Protocol:     store.ProtocolSSH,
		Address:      hostB,
		Port:         portB,
		Username:     "tester",
		CredentialID: cred.ID,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("create hostB: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sshMgr := NewConnectionManager(st, cph, logger)
	sftpMgr := NewSFTPManager(sshMgr, time.Minute, logger)
	xferMgr := NewRemoteTransferManager(st, sshMgr, sftpMgr, logger)
	t.Cleanup(func() {
		xferMgr.CloseAll()
		sftpMgr.CloseAll()
		sshMgr.CloseAll()
	})

	ch, unsub := xferMgr.Subscribe()
	defer unsub()

	// Note: startInMemorySFTPServer rejects "exec", so TransferModeAuto will probe
	// direct/pull, detect shell unavailable, and automatically fall back to sftp-stream!
	destSubDir := path.Join(filepath.ToSlash(dstRoot), "incoming")
	task, err := xferMgr.StartTransfer(ctx, TransferRequest{
		SourceHostID: hA.ID,
		DestHostID:   hB.ID,
		Items: []TransferItem{
			{Path: path.Join(filepath.ToSlash(srcRoot), "alpha.txt"), Name: "alpha.txt", IsDir: false},
			{Path: path.Join(filepath.ToSlash(srcRoot), "dataset"), Name: "dataset", IsDir: true},
		},
		DestDir:  destSubDir,
		Mode:     TransferModeAuto,
		Conflict: TransferConflictOverwrite,
	})
	if err != nil {
		t.Fatalf("StartTransfer error: %v", err)
	}

	deadline := time.After(15 * time.Second)
	var final TransferTaskInfo
	for {
		select {
		case ev := <-ch:
			if ev.Task.ID == task.ID && (ev.Task.Status == TransferStatusDone || ev.Task.Status == TransferStatusError) {
				final = ev.Task
				goto done
			}
		case <-deadline:
			t.Fatalf("timed out waiting for transfer completion; current=%+v", xferMgr.List())
		}
	}

done:
	if final.Status != TransferStatusDone {
		t.Fatalf("transfer status=%s err=%q", final.Status, final.Error)
	}
	if final.Engine != TransferEngineSFTPStream {
		t.Fatalf("expected fallback engine sftp-stream, got %s", final.Engine)
	}
	if final.FilesTotal != 3 || final.FilesDone != 3 {
		t.Fatalf("got files %d/%d, want 3/3", final.FilesDone, final.FilesTotal)
	}

	gotAlpha, err := os.ReadFile(filepath.Join(dstRoot, "incoming", "alpha.txt"))
	if err != nil || string(gotAlpha) != "hello-alpha" {
		t.Fatalf("alpha mismatch: %q err=%v", string(gotAlpha), err)
	}
	gotMeta, err := os.ReadFile(filepath.Join(dstRoot, "incoming", "dataset", "nested", "meta.json"))
	if err != nil || string(gotMeta) != `{"ok":true}` {
		t.Fatalf("meta mismatch: %q err=%v", string(gotMeta), err)
	}
}

func TestBuildTransferPlanReviewEdgeCases(t *testing.T) {
	hostA := makeTestHost("a", "gpu-01", "10.0.0.11", 22, "alice")
	hostB := makeTestHost("b", "gpu-02", "10.0.0.12", 22, "alice")
	relayM := makeTestHost("m", "relay-01", "10.0.0.99", 22, "ops")

	t.Run("same host auto includes stream fallback", func(t *testing.T) {
		plan, err := BuildTransferPlan([]store.SSHHost{hostA}, []store.SSHHost{hostA}, nil, TransferModeAuto)
		if err != nil {
			t.Fatalf("BuildTransferPlan error: %v", err)
		}
		if len(plan.Candidates) != 2 ||
			plan.Candidates[0].Kind != TransferRouteSameHost ||
			plan.Candidates[1].Kind != TransferRouteStream {
			t.Fatalf("expected [same-host, stream], got %+v", plan.Candidates)
		}
	})

	t.Run("explicit direct mode ignores relayHost", func(t *testing.T) {
		plan, err := BuildTransferPlan([]store.SSHHost{hostA}, []store.SSHHost{hostB}, &relayM, TransferModeDirect)
		if err != nil {
			t.Fatalf("BuildTransferPlan error: %v", err)
		}
		if plan.Recommended.Kind != TransferRouteDirect || plan.RelayHostID != "" {
			t.Fatalf("expected direct route ignoring relayHost, got %+v", plan)
		}
	})
}

func TestAuthorizedKeysSafeReadWriteAndSizeGuard(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	homeRoot := filepath.Join(tmpDir, "home")
	if err := os.MkdirAll(filepath.Join(homeRoot, ".ssh"), 0o700); err != nil {
		t.Fatalf("mkdir .ssh: %v", err)
	}
	authPath := filepath.Join(homeRoot, ".ssh", "authorized_keys")
	origLine := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExistingKey user@lab\n"
	if err := os.WriteFile(authPath, []byte(origLine), 0o600); err != nil {
		t.Fatalf("write authorized_keys: %v", err)
	}

	hostAddr, port := startInMemorySFTPServer(t, homeRoot)
	st, err := store.Open(ctx, filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	keyBytes, err := crypto.LoadOrCreateKey("", filepath.Join(tmpDir, "master.key"))
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	cph, err := crypto.NewCipher(keyBytes)
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	encPass, err := cph.Encrypt([]byte("secret123"))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	cred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "ak-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPass,
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}
	h, err := st.CreateHost(ctx, store.HostInput{
		Name:         "HostAK",
		Protocol:     store.ProtocolSSH,
		Address:      hostAddr,
		Port:         port,
		Username:     "tester",
		CredentialID: cred.ID,
		TimeoutSec:   5,
	})
	if err != nil {
		t.Fatalf("create host: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sshMgr := NewConnectionManager(st, cph, logger)
	sftpMgr := NewSFTPManager(sshMgr, time.Minute, logger)
	xferMgr := NewRemoteTransferManager(st, sshMgr, sftpMgr, logger)
	t.Cleanup(func() {
		xferMgr.CloseAll()
		sftpMgr.CloseAll()
		sshMgr.CloseAll()
	})

	// 1. Normal install + remove preserves existing line.
	kp, err := generateEphemeralKey("task-safe-1", false)
	if err != nil {
		t.Fatalf("generateEphemeralKey: %v", err)
	}
	if err := xferMgr.installEphemeralAuthorizedKey(ctx, h.ID, kp); err != nil {
		t.Fatalf("installEphemeralAuthorizedKey: %v", err)
	}
	afterInstall, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read after install: %v", err)
	}
	if !strings.Contains(string(afterInstall), origLine) || !strings.Contains(string(afterInstall), kp.Tag) {
		t.Fatalf("unexpected authorized_keys after install: %q", string(afterInstall))
	}

	xferMgr.removeEphemeralAuthorizedKey(h.ID, kp.Tag)
	afterRemove, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read after remove: %v", err)
	}
	if strings.Contains(string(afterRemove), kp.Tag) || !strings.Contains(string(afterRemove), "AAAAC3NzaC1lZDI1NTE5AAAAIExistingKey") {
		t.Fatalf("unexpected authorized_keys after remove: %q", string(afterRemove))
	}

	// 2. Oversized authorized_keys (>2 MiB) must refuse modification and never truncate.
	oversized := make([]byte, maxAuthorizedKeysBytes+1024)
	for i := range oversized {
		oversized[i] = 'A'
	}
	if err := os.WriteFile(authPath, oversized, 0o600); err != nil {
		t.Fatalf("write oversized: %v", err)
	}
	if err := xferMgr.installEphemeralAuthorizedKey(ctx, h.ID, kp); err == nil {
		t.Fatalf("expected error when authorized_keys exceeds safety limit")
	}
	stillOversized, err := os.ReadFile(authPath)
	if err != nil {
		t.Fatalf("read oversized: %v", err)
	}
	if len(stillOversized) != len(oversized) {
		t.Fatalf("oversized authorized_keys was modified: got %d bytes, want %d", len(stillOversized), len(oversized))
	}
}

func TestSFTPStreamPreservesRelativeDirsForDuplicateBasenames(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	srcRoot := filepath.Join(tmpDir, "src")
	dstRoot := filepath.Join(tmpDir, "dst")
	if err := os.MkdirAll(filepath.Join(srcRoot, "dir1"), 0o755); err != nil {
		t.Fatalf("mkdir dir1: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(srcRoot, "dir2"), 0o755); err != nil {
		t.Fatalf("mkdir dir2: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "dir1", "dup.txt"), []byte("from-dir1"), 0o644); err != nil {
		t.Fatalf("write dir1/dup.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "dir2", "dup.txt"), []byte("from-dir2"), 0o644); err != nil {
		t.Fatalf("write dir2/dup.txt: %v", err)
	}

	hostA, portA := startInMemorySFTPServer(t, srcRoot)
	hostB, portB := startInMemorySFTPServer(t, dstRoot)

	st, err := store.Open(ctx, filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	keyBytes, _ := crypto.LoadOrCreateKey("", filepath.Join(tmpDir, "master.key"))
	cph, _ := crypto.NewCipher(keyBytes)
	encPass, _ := cph.Encrypt([]byte("secret123"))
	cred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "dup-cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: encPass,
	})
	hA, _ := st.CreateHost(ctx, store.HostInput{
		Name: "Src", Protocol: store.ProtocolSSH, Address: hostA, Port: portA, Username: "tester", CredentialID: cred.ID, TimeoutSec: 5,
	})
	hB, _ := st.CreateHost(ctx, store.HostInput{
		Name: "Dst", Protocol: store.ProtocolSSH, Address: hostB, Port: portB, Username: "tester", CredentialID: cred.ID, TimeoutSec: 5,
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sshMgr := NewConnectionManager(st, cph, logger)
	sftpMgr := NewSFTPManager(sshMgr, time.Minute, logger)
	xferMgr := NewRemoteTransferManager(st, sshMgr, sftpMgr, logger)
	t.Cleanup(func() {
		xferMgr.CloseAll()
		sftpMgr.CloseAll()
		sshMgr.CloseAll()
	})

	ch, unsub := xferMgr.Subscribe()
	defer unsub()

	destOut := path.Join(filepath.ToSlash(dstRoot), "out")
	task, err := xferMgr.StartTransfer(ctx, TransferRequest{
		SourceHostID: hA.ID,
		DestHostID:   hB.ID,
		Items: []TransferItem{
			{Path: path.Join(filepath.ToSlash(srcRoot), "dir1", "dup.txt"), Name: "dup.txt"},
			{Path: path.Join(filepath.ToSlash(srcRoot), "dir2", "dup.txt"), Name: "dup.txt"},
		},
		DestDir:  destOut,
		Mode:     TransferModeStream,
		Conflict: TransferConflictOverwrite,
	})
	if err != nil {
		t.Fatalf("StartTransfer: %v", err)
	}

	deadline := time.After(15 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Task.ID == task.ID && (ev.Task.Status == TransferStatusDone || ev.Task.Status == TransferStatusError) {
				if ev.Task.Status != TransferStatusDone {
					t.Fatalf("expected done, got %s err=%q", ev.Task.Status, ev.Task.Error)
				}
				goto verify
			}
		case <-deadline:
			t.Fatalf("timed out waiting for transfer")
		}
	}

verify:
	got1, err := os.ReadFile(filepath.Join(dstRoot, "out", "dir1", "dup.txt"))
	if err != nil || string(got1) != "from-dir1" {
		t.Fatalf("dir1/dup.txt mismatch: %q err=%v", string(got1), err)
	}
	got2, err := os.ReadFile(filepath.Join(dstRoot, "out", "dir2", "dup.txt"))
	if err != nil || string(got2) != "from-dir2" {
		t.Fatalf("dir2/dup.txt mismatch: %q err=%v", string(got2), err)
	}
}

func TestRemoteTransferQueueLimitAndSFTPDisabledRelay(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	keyBytes, _ := crypto.LoadOrCreateKey("", filepath.Join(tmpDir, "master.key"))
	cph, _ := crypto.NewCipher(keyBytes)
	encPass, _ := cph.Encrypt([]byte("pw"))
	cred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name: "c", AuthType: store.AuthPassword, SecretEncrypted: encPass,
	})
	hA, _ := st.CreateHost(ctx, store.HostInput{
		Name: "A", Protocol: store.ProtocolSSH, Address: "10.0.0.1", Port: 22, Username: "u", CredentialID: cred.ID,
	})
	hB, _ := st.CreateHost(ctx, store.HostInput{
		Name: "B", Protocol: store.ProtocolSSH, Address: "10.0.0.2", Port: 22, Username: "u", CredentialID: cred.ID,
	})
	hJumpNoSFTP, _ := st.CreateHost(ctx, store.HostInput{
		Name: "JumpNoSFTP", Protocol: store.ProtocolSSH, Address: "10.0.0.254", Port: 22, Username: "u", CredentialID: cred.ID, DisableSFTP: true,
	})
	hVncNoSFTP, _ := st.CreateHost(ctx, store.HostInput{
		Name: "VNCNoSFTP", Protocol: store.ProtocolVNC, Address: "10.0.0.253", Port: 5901, Username: "u", CredentialID: cred.ID, DisableSFTP: true,
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sshMgr := NewConnectionManager(st, cph, logger)
	sftpMgr := NewSFTPManager(sshMgr, time.Minute, logger)
	xferMgr := NewRemoteTransferManager(st, sshMgr, sftpMgr, logger)
	t.Cleanup(func() {
		xferMgr.CloseAll()
		sftpMgr.CloseAll()
		sshMgr.CloseAll()
	})

	// 1. Jump host with disable_sftp=true is accepted as a relay/pivot in PlanTransfer.
	plan, err := xferMgr.PlanTransfer(ctx, TransferRequest{
		SourceHostID: hA.ID,
		DestHostID:   hB.ID,
		RelayHostID:  hJumpNoSFTP.ID,
		Mode:         TransferModeRelay,
	})
	if err != nil {
		t.Fatalf("expected SFTP-disabled SSH relay host to be allowed, got %v", err)
	}
	if plan.Recommended.PivotHostID != hJumpNoSFTP.ID {
		t.Fatalf("expected pivot=%s, got %+v", hJumpNoSFTP.ID, plan.Recommended)
	}

	// 1b. Non-SSH host (e.g. VNC) with disable_sftp=true is rejected at plan time, matching acquirePivotHandle.
	if _, err := xferMgr.PlanTransfer(ctx, TransferRequest{
		SourceHostID: hA.ID,
		DestHostID:   hB.ID,
		RelayHostID:  hVncNoSFTP.ID,
		Mode:         TransferModeRelay,
	}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("expected ErrInvalid for SFTP-disabled VNC relay host, got %v", err)
	}

	// 2. Filling active+queued slots rejects additional StartTransfer with ErrTransferQueueFull.
	xferMgr.mu.Lock()
	for i := 0; i < maxConcurrentRemoteTransfers+maxQueuedRemoteTransfers; i++ {
		id := fmt.Sprintf("synthetic-%d", i)
		xferMgr.tasks[id] = &remoteTransferTask{
			id:     id,
			status: TransferStatusQueued,
		}
	}
	xferMgr.mu.Unlock()

	_, err = xferMgr.StartTransfer(ctx, TransferRequest{
		SourceHostID: hA.ID,
		DestHostID:   hB.ID,
		Items:        []TransferItem{{Path: "/tmp/a.txt", Name: "a.txt"}},
		DestDir:      "/tmp/out",
		Mode:         TransferModeStream,
	})
	if !errors.Is(err, ErrTransferQueueFull) {
		t.Fatalf("expected ErrTransferQueueFull, got %v", err)
	}
}

func TestTransferPlanRejectsOptionLikeIdentity(t *testing.T) {
	goodA := makeTestHost("a", "gpu-01", "10.0.0.11", 22, "alice")
	goodB := makeTestHost("b", "gpu-02", "10.0.0.12", 22, "bob")

	cases := []struct {
		name   string
		chainA []store.SSHHost
		chainB []store.SSHHost
		relay  *store.SSHHost
	}{
		{
			name:   "source username starts with dash",
			chainA: []store.SSHHost{makeTestHost("a", "gpu-01", "10.0.0.11", 22, "-oProxyCommand=evil")},
			chainB: []store.SSHHost{goodB},
		},
		{
			name:   "destination address starts with dash",
			chainA: []store.SSHHost{goodA},
			chainB: []store.SSHHost{makeTestHost("b", "gpu-02", "-oProxyCommand=evil", 22, "bob")},
		},
		{
			name:   "hop username contains whitespace",
			chainA: []store.SSHHost{goodA, makeTestHost("j", "jump", "10.0.0.1", 22, "alice bob")},
			chainB: []store.SSHHost{goodB},
		},
		{
			name:   "relay address contains control char",
			chainA: []store.SSHHost{goodA},
			chainB: []store.SSHHost{goodB},
			relay: func() *store.SSHHost {
				h := makeTestHost("m", "relay", "10.0.0.1\nProxyCommand=evil", 22, "ops")
				return &h
			}(),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BuildTransferPlan(tc.chainA, tc.chainB, tc.relay, TransferModeAuto)
			if !errors.Is(err, store.ErrInvalid) {
				t.Fatalf("expected store.ErrInvalid, got %v", err)
			}
		})
	}
}

func TestPlanTransferRejectsMaliciousStoredIdentity(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	keyBytes, _ := crypto.LoadOrCreateKey("", filepath.Join(tmpDir, "master.key"))
	cph, _ := crypto.NewCipher(keyBytes)
	encPass, _ := cph.Encrypt([]byte("pw"))
	cred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name: "c", AuthType: store.AuthPassword, SecretEncrypted: encPass,
	})
	malicious, err := st.CreateHost(ctx, store.HostInput{
		Name: "evil", Protocol: store.ProtocolSSH, Address: "10.0.0.11", Port: 22,
		Username: "-oProxyCommand=evil", CredentialID: cred.ID,
	})
	if err != nil {
		t.Fatalf("create malicious host: %v", err)
	}
	dest, err := st.CreateHost(ctx, store.HostInput{
		Name: "dest", Protocol: store.ProtocolSSH, Address: "10.0.0.12", Port: 22,
		Username: "bob", CredentialID: cred.ID,
	})
	if err != nil {
		t.Fatalf("create dest host: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	xferMgr := NewRemoteTransferManager(st, nil, nil, logger)
	t.Cleanup(xferMgr.CloseAll)

	if _, err := xferMgr.PlanTransfer(ctx, TransferRequest{
		SourceHostID: malicious.ID,
		DestHostID:   dest.ID,
		Mode:         TransferModeAuto,
	}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("expected PlanTransfer to reject malicious username, got %v", err)
	}
}

func TestSSHCommandBuildersTerminateOpenSSHOptions(t *testing.T) {
	jump := makeTestHost("j", "jump", "10.0.0.1", 2222, "ops")
	dst := makeTestHost("b", "gpu-02", "10.0.0.12", 22, "alice")
	hops := []store.SSHHost{jump, dst}

	if cmd := buildSSHCommandString(hops); strings.Contains(cmd, " -- ") {
		t.Fatalf("rsync -e command must not contain `--`: %s", cmd)
	}
	execCmd := buildSSHExecCommand(hops, "true")
	if !strings.Contains(execCmd, " -- 'alice@10.0.0.12' 'true'") {
		t.Fatalf("ssh exec command missing option terminator: %s", execCmd)
	}

	direct := buildTarPipeCommand(TransferRouteStep{
		Kind:     TransferRouteDirect,
		DestHops: []store.SSHHost{dst},
	}, "/data", []string{"a.txt"}, "/out", TransferConflictOverwrite, false)
	if !strings.Contains(direct, " -- 'alice@10.0.0.12' ") {
		t.Fatalf("direct tar ssh command missing `--`: %s", direct)
	}

	pull := buildTarPipeCommand(TransferRouteStep{
		Kind:       TransferRouteJumpPull,
		SourceHops: []store.SSHHost{dst},
	}, "/data", []string{"a.txt"}, "/out", TransferConflictOverwrite, false)
	if !strings.Contains(pull, " -- 'alice@10.0.0.12' ") {
		t.Fatalf("pull tar ssh command missing `--`: %s", pull)
	}

	relay := buildTarPipeCommand(TransferRouteStep{
		Kind:       TransferRouteJumpRelay,
		SourceHops: []store.SSHHost{dst},
		DestHops:   []store.SSHHost{jump},
	}, "/data", []string{"a.txt"}, "/out", TransferConflictOverwrite, false)
	if !strings.Contains(relay, " -- 'alice@10.0.0.12' ") || !strings.Contains(relay, " -- 'ops@10.0.0.1' ") {
		t.Fatalf("relay tar ssh commands missing `--`: %s", relay)
	}
}

type fakeRenameOps struct {
	posixCalls  int
	renameCalls int
	removed     []string
	posixErr    error
	renameErrs  []error
}

func (f *fakeRenameOps) PosixRename(_, _ string) error {
	f.posixCalls++
	return f.posixErr
}

func (f *fakeRenameOps) Rename(_, _ string) error {
	f.renameCalls++
	if len(f.renameErrs) == 0 {
		return nil
	}
	err := f.renameErrs[0]
	f.renameErrs = f.renameErrs[1:]
	return err
}

func (f *fakeRenameOps) Remove(path string) error {
	f.removed = append(f.removed, path)
	return nil
}

func TestAuthorizedKeysFallbackOnlyOnOpUnsupported(t *testing.T) {
	tmpPath := "/home/u/.ssh/.authorized_keys.tmp"
	authPath := "/home/u/.ssh/authorized_keys"
	backupPath := "/home/u/.ssh/.authorized_keys.bak.tmp"

	t.Run("non-OpUnsupported leaves original untouched", func(t *testing.T) {
		fake := &fakeRenameOps{posixErr: &sftp.StatusError{Code: 5}}
		err := replaceAuthorizedKeysWithFallback(fake, tmpPath, authPath, backupPath, true)
		if err == nil || !strings.Contains(err.Error(), "atomic replace authorized_keys failed") {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(err.Error(), "original restored") {
			t.Fatalf("must not claim original restored: %v", err)
		}
		if fake.renameCalls != 0 {
			t.Fatalf("fallback rename must not run for non-OpUnsupported errors, calls=%d", fake.renameCalls)
		}
		if len(fake.removed) != 1 || fake.removed[0] != tmpPath {
			t.Fatalf("expected temp removal, got %v", fake.removed)
		}
	})

	t.Run("OpUnsupported uses fallback", func(t *testing.T) {
		fake := &fakeRenameOps{posixErr: &sftp.StatusError{Code: 8}}
		if err := replaceAuthorizedKeysWithFallback(fake, tmpPath, authPath, backupPath, true); err != nil {
			t.Fatalf("fallback should succeed: %v", err)
		}
		if fake.renameCalls != 2 {
			t.Fatalf("expected auth->backup and tmp->auth renames, got %d", fake.renameCalls)
		}
		if len(fake.removed) != 1 || fake.removed[0] != backupPath {
			t.Fatalf("expected backup cleanup, got %v", fake.removed)
		}
	})

	t.Run("restore failure retains backup and reports truthfully", func(t *testing.T) {
		fake := &fakeRenameOps{
			posixErr:   &sftp.StatusError{Code: 8},
			renameErrs: []error{nil, errors.New("disk full"), errors.New("restore I/O error")},
		}
		err := replaceAuthorizedKeysWithFallback(fake, tmpPath, authPath, backupPath, true)
		if err == nil {
			t.Fatalf("expected error")
		}
		if !strings.Contains(err.Error(), "restore original failed") || !strings.Contains(err.Error(), "backup retained") {
			t.Fatalf("expected truthful restore failure, got %v", err)
		}
		if strings.Contains(err.Error(), "original restored") {
			t.Fatalf("must not claim original restored: %v", err)
		}
		if len(fake.removed) != 1 || fake.removed[0] != tmpPath {
			t.Fatalf("expected only temp removal, got %v", fake.removed)
		}
	})
}

func TestSFTPStreamSkipsSymlinksOutsideSelectedTree(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	srcRoot := filepath.Join(tmpDir, "src")
	dstRoot := filepath.Join(tmpDir, "dst")
	outsideDir := filepath.Join(tmpDir, "outside")
	if err := os.MkdirAll(filepath.Join(srcRoot, "bundle"), 0o755); err != nil {
		t.Fatalf("mkdir bundle: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(outsideDir, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "bundle", "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatalf("write keep: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "secret.txt"), []byte("TOP-SECRET"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "sub", "deep.txt"), []byte("DEEP-SECRET"), 0o644); err != nil {
		t.Fatalf("write deep: %v", err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "secret.txt"), filepath.Join(srcRoot, "bundle", "link-file")); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(srcRoot, "bundle", "link-dir")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	if err := os.Symlink(filepath.Join(outsideDir, "secret.txt"), filepath.Join(srcRoot, "link-item")); err != nil {
		t.Fatalf("symlink item: %v", err)
	}

	hostA, portA := startInMemorySFTPServer(t, srcRoot)
	hostB, portB := startInMemorySFTPServer(t, dstRoot)
	st, err := store.Open(ctx, filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	keyBytes, _ := crypto.LoadOrCreateKey("", filepath.Join(tmpDir, "master.key"))
	cph, _ := crypto.NewCipher(keyBytes)
	encPass, _ := cph.Encrypt([]byte("secret123"))
	cred, _ := st.CreateCredential(ctx, store.CredentialRecord{
		Name: "symlink-cred", AuthType: store.AuthPassword, SecretEncrypted: encPass,
	})
	hA, _ := st.CreateHost(ctx, store.HostInput{
		Name: "Src", Protocol: store.ProtocolSSH, Address: hostA, Port: portA, Username: "tester", CredentialID: cred.ID, TimeoutSec: 5,
	})
	hB, _ := st.CreateHost(ctx, store.HostInput{
		Name: "Dst", Protocol: store.ProtocolSSH, Address: hostB, Port: portB, Username: "tester", CredentialID: cred.ID, TimeoutSec: 5,
	})

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sshMgr := NewConnectionManager(st, cph, logger)
	sftpMgr := NewSFTPManager(sshMgr, time.Minute, logger)
	xferMgr := NewRemoteTransferManager(st, sshMgr, sftpMgr, logger)
	t.Cleanup(func() {
		xferMgr.CloseAll()
		sftpMgr.CloseAll()
		sshMgr.CloseAll()
	})

	ch, unsub := xferMgr.Subscribe()
	defer unsub()

	destOut := path.Join(filepath.ToSlash(dstRoot), "out")
	task, err := xferMgr.StartTransfer(ctx, TransferRequest{
		SourceHostID: hA.ID,
		DestHostID:   hB.ID,
		Items: []TransferItem{
			{Path: path.Join(filepath.ToSlash(srcRoot), "bundle"), Name: "bundle", IsDir: true},
			{Path: path.Join(filepath.ToSlash(srcRoot), "link-item"), Name: "link-item"},
		},
		DestDir:  destOut,
		Mode:     TransferModeStream,
		Conflict: TransferConflictOverwrite,
	})
	if err != nil {
		t.Fatalf("StartTransfer: %v", err)
	}

	deadline := time.After(15 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Task.ID == task.ID && (ev.Task.Status == TransferStatusDone || ev.Task.Status == TransferStatusError) {
				if ev.Task.Status != TransferStatusDone {
					t.Fatalf("expected done, got %s err=%q", ev.Task.Status, ev.Task.Error)
				}
				goto verify
			}
		case <-deadline:
			t.Fatalf("timed out waiting for symlink transfer")
		}
	}

verify:
	if got, err := os.ReadFile(filepath.Join(dstRoot, "out", "bundle", "keep.txt")); err != nil || string(got) != "keep" {
		t.Fatalf("keep.txt mismatch: %q err=%v", string(got), err)
	}
	for _, name := range []string{"link-file", "link-dir"} {
		if _, err := os.Lstat(filepath.Join(dstRoot, "out", "bundle", name)); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be skipped, lstat err=%v", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(dstRoot, "out", "link-item")); !os.IsNotExist(err) {
		t.Fatalf("expected selected symlink item to be skipped, lstat err=%v", err)
	}
	if err := filepath.WalkDir(filepath.Join(dstRoot, "out"), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			data, readErr := os.ReadFile(p)
			if readErr != nil {
				return readErr
			}
			if strings.Contains(string(data), "SECRET") {
				t.Fatalf("external symlink content leaked to %s", p)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("walk destination: %v", err)
	}
}

func TestTransferAdmissionHostDeletionAndMaintenancePause(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	items := []TransferItem{{Path: "/data/a.txt", Name: "a.txt"}}

	t.Run("deleting host blocks plan and start", func(t *testing.T) {
		mgr := NewRemoteTransferManager(nil, nil, nil, logger)
		t.Cleanup(mgr.CloseAll)
		mgr.CancelHostAndWait("host-del")

		cases := map[string]TransferRequest{
			"source": {SourceHostID: "host-del", DestHostID: "host-b", Items: items},
			"dest":   {SourceHostID: "host-a", DestHostID: "host-del", Items: items},
			"relay":  {SourceHostID: "host-a", DestHostID: "host-b", RelayHostID: "host-del", Items: items},
		}
		for name, req := range cases {
			if _, err := mgr.PlanTransfer(context.Background(), req); !errors.Is(err, ErrTransferHostDeleting) {
				t.Fatalf("%s PlanTransfer err = %v, want ErrTransferHostDeleting", name, err)
			}
			if _, err := mgr.StartTransfer(context.Background(), req); !errors.Is(err, ErrTransferHostDeleting) {
				t.Fatalf("%s StartTransfer err = %v, want ErrTransferHostDeleting", name, err)
			}
		}
	})

	t.Run("failed deletion can unblock host", func(t *testing.T) {
		mgr := NewRemoteTransferManager(nil, nil, nil, logger)
		t.Cleanup(mgr.CloseAll)
		mgr.CancelHostAndWait("host-del")
		mgr.UnblockHost("host-del")

		req := TransferRequest{SourceHostID: "host-del", DestHostID: "host-b", Items: items}
		if _, err := mgr.PlanTransfer(context.Background(), req); errors.Is(err, ErrTransferHostDeleting) {
			t.Fatalf("PlanTransfer still blocked after UnblockHost: %v", err)
		}
		if _, err := mgr.StartTransfer(context.Background(), req); errors.Is(err, ErrTransferHostDeleting) {
			t.Fatalf("StartTransfer still blocked after UnblockHost: %v", err)
		}
	})

	t.Run("pause blocks start and plan until resume", func(t *testing.T) {
		mgr := NewRemoteTransferManager(nil, nil, nil, logger)
		t.Cleanup(mgr.CloseAll)
		req := TransferRequest{SourceHostID: "host-a", DestHostID: "host-b", Items: items}

		mgr.Pause()
		if _, err := mgr.StartTransfer(context.Background(), req); !errors.Is(err, ErrTransferPaused) {
			t.Fatalf("StartTransfer err = %v, want ErrTransferPaused", err)
		}
		if _, err := mgr.PlanTransfer(context.Background(), req); !errors.Is(err, ErrTransferPaused) {
			t.Fatalf("PlanTransfer err = %v, want ErrTransferPaused", err)
		}

		mgr.Resume()
		_, err := mgr.StartTransfer(context.Background(), req)
		if errors.Is(err, ErrTransferPaused) {
			t.Fatalf("StartTransfer still paused after Resume: %v", err)
		}
		if err == nil || err.Error() != "transfer subsystem unavailable" {
			t.Fatalf("expected admission to pass after Resume, got %v", err)
		}
	})

	t.Run("concurrent deletion blocks are reference counted", func(t *testing.T) {
		mgr := NewRemoteTransferManager(nil, nil, nil, logger)
		t.Cleanup(mgr.CloseAll)
		if err := mgr.CancelHostAndWait("host-del"); err != nil {
			t.Fatalf("first CancelHostAndWait: %v", err)
		}
		if err := mgr.CancelHostAndWait("host-del"); err != nil {
			t.Fatalf("second CancelHostAndWait: %v", err)
		}

		req := TransferRequest{SourceHostID: "host-del", DestHostID: "host-b", Items: items}
		mgr.UnblockHost("host-del")
		if _, err := mgr.PlanTransfer(context.Background(), req); !errors.Is(err, ErrTransferHostDeleting) {
			t.Fatalf("PlanTransfer after first UnblockHost err = %v, want ErrTransferHostDeleting", err)
		}
		if _, err := mgr.StartTransfer(context.Background(), req); !errors.Is(err, ErrTransferHostDeleting) {
			t.Fatalf("StartTransfer after first UnblockHost err = %v, want ErrTransferHostDeleting", err)
		}

		mgr.UnblockHost("host-del")
		if _, err := mgr.PlanTransfer(context.Background(), req); errors.Is(err, ErrTransferHostDeleting) {
			t.Fatalf("PlanTransfer still blocked after final UnblockHost: %v", err)
		}
		if _, err := mgr.StartTransfer(context.Background(), req); errors.Is(err, ErrTransferHostDeleting) {
			t.Fatalf("StartTransfer still blocked after final UnblockHost: %v", err)
		}

		// An extra UnblockHost must not drive the count negative.
		mgr.UnblockHost("host-del")
		if err := mgr.CancelHostAndWait("host-del"); err != nil {
			t.Fatalf("CancelHostAndWait after extra UnblockHost: %v", err)
		}
		if _, err := mgr.PlanTransfer(context.Background(), req); !errors.Is(err, ErrTransferHostDeleting) {
			t.Fatalf("PlanTransfer err = %v, want ErrTransferHostDeleting", err)
		}
		mgr.UnblockHost("host-del")
	})

	t.Run("CancelAllAndWait pauses until Resume and Reset does not clear pause", func(t *testing.T) {
		mgr := NewRemoteTransferManager(nil, nil, nil, logger)
		t.Cleanup(mgr.CloseAll)
		req := TransferRequest{SourceHostID: "host-a", DestHostID: "host-b", Items: items}

		if err := mgr.CancelAllAndWait(); err != nil {
			t.Fatalf("CancelAllAndWait: %v", err)
		}
		if _, err := mgr.StartTransfer(context.Background(), req); !errors.Is(err, ErrTransferPaused) {
			t.Fatalf("StartTransfer err = %v, want ErrTransferPaused", err)
		}

		// Reset clears task history but must not release the maintenance pause.
		mgr.Reset()
		if _, err := mgr.StartTransfer(context.Background(), req); !errors.Is(err, ErrTransferPaused) {
			t.Fatalf("Reset must not clear maintenance pause, err = %v", err)
		}

		mgr.Resume()
		_, err := mgr.StartTransfer(context.Background(), req)
		if errors.Is(err, ErrTransferPaused) {
			t.Fatalf("StartTransfer still paused after Resume: %v", err)
		}
	})
}

func TestTransferPauseDoesNotInterruptEnqueuedTask(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	srcRoot := filepath.Join(tmpDir, "src")
	dstRoot := filepath.Join(tmpDir, "dst")
	if err := os.MkdirAll(srcRoot, 0o755); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		t.Fatalf("mkdir dst: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "payload.txt"), []byte("pause-payload"), 0o644); err != nil {
		t.Fatalf("write source: %v", err)
	}

	hostA, portA := startInMemorySFTPServer(t, srcRoot)
	hostB, portB := startInMemorySFTPServer(t, dstRoot)

	st, err := store.Open(ctx, filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	keyBytes, err := crypto.LoadOrCreateKey("", filepath.Join(tmpDir, "master.key"))
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	cph, err := crypto.NewCipher(keyBytes)
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	encPass, err := cph.Encrypt([]byte("secret123"))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	cred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name: "pause-cred", AuthType: store.AuthPassword, SecretEncrypted: encPass,
	})
	if err != nil {
		t.Fatalf("create credential: %v", err)
	}
	hA, err := st.CreateHost(ctx, store.HostInput{
		Name: "PauseA", Protocol: store.ProtocolSSH, Address: hostA, Port: portA,
		Username: "tester", CredentialID: cred.ID, TimeoutSec: 5,
	})
	if err != nil {
		t.Fatalf("create host A: %v", err)
	}
	hB, err := st.CreateHost(ctx, store.HostInput{
		Name: "PauseB", Protocol: store.ProtocolSSH, Address: hostB, Port: portB,
		Username: "tester", CredentialID: cred.ID, TimeoutSec: 5,
	})
	if err != nil {
		t.Fatalf("create host B: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	sshMgr := NewConnectionManager(st, cph, logger)
	sftpMgr := NewSFTPManager(sshMgr, time.Minute, logger)
	mgr := NewRemoteTransferManager(st, sshMgr, sftpMgr, logger)
	t.Cleanup(func() {
		mgr.CloseAll()
		sftpMgr.CloseAll()
		sshMgr.CloseAll()
	})

	req := TransferRequest{
		SourceHostID: hA.ID,
		DestHostID:   hB.ID,
		Items:        []TransferItem{{Path: path.Join(filepath.ToSlash(srcRoot), "payload.txt"), Name: "payload.txt"}},
		DestDir:      path.Join(filepath.ToSlash(dstRoot), "out"),
		Mode:         TransferModeStream,
		Conflict:     TransferConflictOverwrite,
	}

	// Occupy every worker slot so the enqueued task cannot re-plan until after
	// Pause() is in effect.
	for i := 0; i < maxConcurrentRemoteTransfers; i++ {
		mgr.sem <- struct{}{}
	}
	task, err := mgr.StartTransfer(ctx, req)
	if err != nil {
		t.Fatalf("StartTransfer: %v", err)
	}

	mgr.Pause()
	if _, err := mgr.StartTransfer(ctx, req); !errors.Is(err, ErrTransferPaused) {
		t.Fatalf("StartTransfer while paused err = %v, want ErrTransferPaused", err)
	}

	// Release the workers; runTask now re-plans while the pause is active.
	for i := 0; i < maxConcurrentRemoteTransfers; i++ {
		<-mgr.sem
	}

	deadline := time.Now().Add(15 * time.Second)
	for {
		var snap *TransferTaskInfo
		for _, candidate := range mgr.List() {
			if candidate.ID == task.ID {
				c := candidate
				snap = &c
				break
			}
		}
		if snap != nil && (snap.Status == TransferStatusDone || snap.Status == TransferStatusError || snap.Status == TransferStatusCanceled) {
			if snap.Status != TransferStatusDone {
				t.Fatalf("enqueued task status = %s err = %q, want done", snap.Status, snap.Error)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for enqueued task; current=%+v", mgr.List())
		}
		time.Sleep(10 * time.Millisecond)
	}

	got, err := os.ReadFile(filepath.Join(dstRoot, "out", "payload.txt"))
	if err != nil || string(got) != "pause-payload" {
		t.Fatalf("destination payload = %q err=%v", string(got), err)
	}
	mgr.Resume()
}

func TestTransferPauseAndCancelAllNestedScopes(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := NewRemoteTransferManager(nil, nil, nil, logger)
	t.Cleanup(mgr.CloseAll)
	req := TransferRequest{SourceHostID: "host-a", DestHostID: "host-b", Items: []TransferItem{{Path: "/a"}}}

	resume1, err := mgr.PauseAndCancelAll()
	if err != nil {
		t.Fatalf("first PauseAndCancelAll: %v", err)
	}
	resume2, err := mgr.PauseAndCancelAll()
	if err != nil {
		t.Fatalf("second PauseAndCancelAll: %v", err)
	}

	if _, err := mgr.StartTransfer(context.Background(), req); !errors.Is(err, ErrTransferPaused) {
		t.Fatalf("StartTransfer err = %v, want ErrTransferPaused", err)
	}

	// The first scope to finish must not release the second scope's pause.
	resume1()
	if _, err := mgr.StartTransfer(context.Background(), req); !errors.Is(err, ErrTransferPaused) {
		t.Fatalf("nested pause cleared too early, err = %v", err)
	}

	// ResetAndWait also must not touch pauseCount.
	if err := mgr.ResetAndWait(); err != nil {
		t.Fatalf("ResetAndWait: %v", err)
	}
	if _, err := mgr.StartTransfer(context.Background(), req); !errors.Is(err, ErrTransferPaused) {
		t.Fatalf("ResetAndWait must not clear maintenance pause, err = %v", err)
	}

	resume2()
	resume2() // idempotent
	_, err = mgr.StartTransfer(context.Background(), req)
	if errors.Is(err, ErrTransferPaused) {
		t.Fatalf("StartTransfer still paused after final resume: %v", err)
	}
	if err == nil || err.Error() != "transfer subsystem unavailable" {
		t.Fatalf("expected admission to pass after final resume, got %v", err)
	}
}

func TestTransferCancelHostAndWaitTimeout(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr := NewRemoteTransferManager(nil, nil, nil, logger)
	t.Cleanup(mgr.CloseAll)
	mgr.SetCleanupWaitTimeout(30 * time.Millisecond)

	never := make(chan struct{})
	mgr.tasks["stuck"] = &remoteTransferTask{
		id:      "stuck",
		req:     TransferRequest{SourceHostID: "host-1"},
		status:  TransferStatusRunning,
		runDone: never,
	}
	start := time.Now()
	err := mgr.CancelHostAndWait("host-1")
	if !errors.Is(err, ErrTransferCleanupTimeout) {
		t.Fatalf("CancelHostAndWait err = %v, want ErrTransferCleanupTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
	// The deletion block remains until the caller aborts or completes deletion.
	req := TransferRequest{SourceHostID: "host-1", DestHostID: "host-b", Items: []TransferItem{{Path: "/a"}}}
	if _, err := mgr.PlanTransfer(context.Background(), req); !errors.Is(err, ErrTransferHostDeleting) {
		t.Fatalf("expected deletion block after timeout, got %v", err)
	}
	mgr.UnblockHost("host-1")

	// PauseAndCancelAll reports the same timeout and its resume still works.
	mgr.tasks["stuck2"] = &remoteTransferTask{
		id:      "stuck2",
		req:     TransferRequest{SourceHostID: "host-2"},
		status:  TransferStatusRunning,
		runDone: make(chan struct{}),
	}
	resume, err := mgr.PauseAndCancelAll()
	if !errors.Is(err, ErrTransferCleanupTimeout) {
		t.Fatalf("PauseAndCancelAll err = %v, want ErrTransferCleanupTimeout", err)
	}
	if _, err := mgr.StartTransfer(context.Background(), req); !errors.Is(err, ErrTransferPaused) {
		t.Fatalf("StartTransfer err = %v, want ErrTransferPaused", err)
	}
	resume()
	if _, err := mgr.StartTransfer(context.Background(), req); errors.Is(err, ErrTransferPaused) {
		t.Fatalf("StartTransfer still paused after resume: %v", err)
	}
}

func TestTransferInvolvedHostIDsIncludeJumpHosts(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cred, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "cred",
		AuthType:        store.AuthPassword,
		SecretEncrypted: []byte("pw"),
	})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	jump, err := st.CreateHost(ctx, store.HostInput{
		Name: "jump", Protocol: store.ProtocolSSH, Address: "10.0.0.1", Port: 22,
		Username: "ops", CredentialID: cred.ID,
	})
	if err != nil {
		t.Fatalf("create jump: %v", err)
	}
	hostA, err := st.CreateHost(ctx, store.HostInput{
		Name: "a", Protocol: store.ProtocolSSH, Address: "10.0.0.2", Port: 22,
		Username: "ops", CredentialID: cred.ID, JumpHostIDs: []string{jump.ID},
	})
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	hostB, err := st.CreateHost(ctx, store.HostInput{
		Name: "b", Protocol: store.ProtocolSSH, Address: "10.0.0.3", Port: 22,
		Username: "ops", CredentialID: cred.ID, JumpHostIDs: []string{jump.ID},
	})
	if err != nil {
		t.Fatalf("create B: %v", err)
	}

	mgr := NewRemoteTransferManager(st, nil, nil, logger)
	t.Cleanup(mgr.CloseAll)
	req := TransferRequest{
		SourceHostID: hostA.ID,
		DestHostID:   hostB.ID,
		Items:        []TransferItem{{Path: "/data/a.txt", Name: "a.txt"}},
		Mode:         TransferModeAuto,
	}
	plan, err := mgr.PlanTransfer(ctx, req)
	if err != nil {
		t.Fatalf("PlanTransfer: %v", err)
	}
	involved := collectInvolvedHostIDs(req, plan)
	for _, id := range []string{hostA.ID, hostB.ID, jump.ID} {
		if _, ok := involved[id]; !ok {
			t.Fatalf("involvedHostIDs missing %s: %v", id, involved)
		}
	}

	// CancelHost must see a task whose request endpoints are A/B but whose
	// route goes through J.
	cancelCalled := make(chan struct{}, 1)
	mgr.tasks["via-j-cancel"] = &remoteTransferTask{
		id:     "via-j-cancel",
		req:    req,
		status: TransferStatusRunning,
		cancel: func() {
			select {
			case cancelCalled <- struct{}{}:
			default:
			}
		},
		involvedHostIDs: involved,
	}
	mgr.CancelHost(jump.ID)
	select {
	case <-cancelCalled:
	case <-time.After(time.Second):
		t.Fatal("CancelHost did not cancel task routed through jump host")
	}

	// CancelHostAndWait must wait for the same task.
	done := make(chan struct{})
	mgr.tasks["via-j-wait"] = &remoteTransferTask{
		id:              "via-j-wait",
		req:             req,
		status:          TransferStatusRunning,
		runDone:         done,
		involvedHostIDs: involved,
	}
	go func() {
		time.Sleep(120 * time.Millisecond)
		close(done)
	}()
	start := time.Now()
	if err := mgr.CancelHostAndWait(jump.ID); err != nil {
		t.Fatalf("CancelHostAndWait: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("CancelHostAndWait did not wait for jump-routed task: %v", elapsed)
	}

	// Once J is deletion-blocked, a new plan routed through J must be rejected.
	if _, err := mgr.PlanTransfer(ctx, req); !errors.Is(err, ErrTransferHostDeleting) {
		t.Fatalf("PlanTransfer via blocked jump err = %v, want ErrTransferHostDeleting", err)
	}
}

func TestTransferCancelHostAndWaitAndResetAndWait(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("CancelHostAndWait waits for matching task", func(t *testing.T) {
		mgr := NewRemoteTransferManager(nil, nil, nil, logger)
		t.Cleanup(mgr.CloseAll)
		done := make(chan struct{})
		mgr.tasks["synthetic"] = &remoteTransferTask{
			id:      "synthetic",
			req:     TransferRequest{SourceHostID: "host-1"},
			status:  TransferStatusRunning,
			runDone: done,
		}
		go func() {
			time.Sleep(120 * time.Millisecond)
			close(done)
		}()
		start := time.Now()
		mgr.CancelHostAndWait("host-1")
		if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
			t.Fatalf("CancelHostAndWait returned before task cleanup: %v", elapsed)
		}
	})

	t.Run("CancelAllAndWait waits for queued task runDone", func(t *testing.T) {
		mgr := NewRemoteTransferManager(nil, nil, nil, logger)
		t.Cleanup(mgr.CloseAll)
		done := make(chan struct{})
		mgr.tasks["queued"] = &remoteTransferTask{
			id:      "queued",
			req:     TransferRequest{SourceHostID: "host-q"},
			status:  TransferStatusQueued,
			runDone: done,
		}
		go func() {
			time.Sleep(120 * time.Millisecond)
			close(done)
		}()
		start := time.Now()
		mgr.CancelAllAndWait()
		if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
			t.Fatalf("CancelAllAndWait returned before queued task cleanup: %v", elapsed)
		}
	})

	t.Run("ResetAndWait waits and removes tasks", func(t *testing.T) {
		mgr := NewRemoteTransferManager(nil, nil, nil, logger)
		t.Cleanup(mgr.CloseAll)
		done := make(chan struct{})
		mgr.tasks["synthetic"] = &remoteTransferTask{
			id:      "synthetic",
			req:     TransferRequest{DestHostID: "host-2"},
			status:  TransferStatusRunning,
			runDone: done,
		}
		events, unsub := mgr.Subscribe()
		defer unsub()
		go func() {
			time.Sleep(120 * time.Millisecond)
			close(done)
		}()
		start := time.Now()
		mgr.ResetAndWait()
		if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
			t.Fatalf("ResetAndWait returned before task cleanup: %v", elapsed)
		}
		if got := mgr.List(); len(got) != 0 {
			t.Fatalf("expected tasks cleared, got %+v", got)
		}
		select {
		case ev := <-events:
			if ev.Type != "removed" || ev.Task.ID != "synthetic" {
				t.Fatalf("unexpected event: %+v", ev)
			}
		case <-time.After(time.Second):
			t.Fatalf("expected removed event")
		}
	})

	t.Run("wait helper times out", func(t *testing.T) {
		never := make(chan struct{})
		start := time.Now()
		if waitForTransferRuns([]<-chan struct{}{never}, 30*time.Millisecond) {
			t.Fatalf("expected timeout")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("timeout helper blocked too long: %v", elapsed)
		}
	})
}
