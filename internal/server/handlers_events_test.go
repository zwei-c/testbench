package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"testbench/internal/crypto"
	"testbench/internal/ssh"
	"testbench/internal/store"
	"testbench/internal/updater"
)

func TestEventsWSSnapshotsAndLiveUpdates(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	keyBytes, err := crypto.LoadOrCreateKey("", filepath.Join(t.TempDir(), "master.key"))
	if err != nil {
		t.Fatalf("load key: %v", err)
	}
	cipher, err := crypto.NewCipher(keyBytes)
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}

	sshMgr := ssh.NewConnectionManager(st, cipher, nil)
	defer sshMgr.CloseAll()
	sesMgr := ssh.NewSessionManager(st, sshMgr, 30*time.Second, nil)
	defer sesMgr.CloseAll()
	sftpMgr := ssh.NewSFTPManager(sshMgr, 30*time.Second, nil)
	defer sftpMgr.CloseAll()

	updMgr := updater.NewManager(updater.Config{CurrentVersion: "v0.1.0"}, nil)
	defer updMgr.Close()

	srv := NewWithOptions(st, cipher, sshMgr, sesMgr, sftpMgr, nil, Options{
		AuthToken:      "secret-token",
		UpdaterManager: updMgr,
	})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	wsURL := strings.Replace(ts.URL, "http://", "ws://", 1) + "/ws/events?token=secret-token&topics=auth,updater"
	dialCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial /ws/events: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	seenTopics := map[string]bool{}
	for len(seenTopics) < 2 {
		_, data, err := conn.Read(dialCtx)
		if err != nil {
			t.Fatalf("read initial snapshot: %v", err)
		}
		var env struct {
			Topic string          `json:"topic"`
			Type  string          `json:"type"`
			Data  json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(data, &env); err != nil {
			t.Fatalf("unmarshal envelope: %v", err)
		}
		if env.Type != "snapshot" {
			t.Fatalf("expected snapshot type, got %q", env.Type)
		}
		seenTopics[env.Topic] = true
	}

	if !seenTopics["auth"] || !seenTopics["updater"] {
		t.Fatalf("expected auth and updater snapshots, got %#v", seenTopics)
	}
}
