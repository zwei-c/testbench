package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"testbench/internal/popout"
	"testbench/internal/ssh"
	"testbench/internal/store"
	"testbench/internal/vnc"
)

type fakeStreamConn struct {
	ctx  context.Context
	sent [][]byte
	recv chan []byte
}

func (f *fakeStreamConn) Context() context.Context {
	if f.ctx != nil {
		return f.ctx
	}
	return context.Background()
}

func (f *fakeStreamConn) Receive() ([]byte, error) {
	frame, ok := <-f.recv
	if !ok {
		return nil, io.EOF
	}
	return frame, nil
}

func (f *fakeStreamConn) Send(data []byte) error {
	copied := append([]byte(nil), data...)
	f.sent = append(f.sent, copied)
	return nil
}

func (f *fakeStreamConn) Close() error { return nil }

func TestTerminalFramingHelpers(t *testing.T) {
	data := terminalDataFrame([]byte("hello"))
	if len(data) != 6 || data[0] != terminalFrameData || string(data[1:]) != "hello" {
		t.Fatalf("unexpected data frame: %v", data)
	}
	ctrl := terminalControlFrame([]byte(`{"type":"ping"}`))
	if len(ctrl) != len(`{"type":"ping"}`)+1 || ctrl[0] != terminalFrameControl {
		t.Fatalf("unexpected control frame: %v", ctrl)
	}
}

func TestServeTerminalStreamSessionMissing(t *testing.T) {
	conn := &fakeStreamConn{}
	mgr := ssh.NewSessionManager(nil, nil, time.Second, nil)
	ServeTerminalStream(conn, mgr, "missing-session")
	if len(conn.sent) != 1 {
		t.Fatalf("expected one error frame, got %d", len(conn.sent))
	}
	frame := conn.sent[0]
	if len(frame) == 0 || frame[0] != terminalFrameControl {
		t.Fatalf("expected control frame, got %v", frame)
	}
	var payload struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(frame[1:], &payload); err != nil {
		t.Fatalf("unmarshal error frame: %v", err)
	}
	if payload.Type != "error" {
		t.Fatalf("expected error control frame, got %q", payload.Type)
	}
}

func TestServeTerminalStreamNilArgs(t *testing.T) {
	ServeTerminalStream(nil, nil, "missing")
	ServeTerminalStream(&fakeStreamConn{}, nil, "missing")
}

func TestServeVNCStreamNilArgs(t *testing.T) {
	ServeVNCStream(nil, nil, "missing")
}

func TestEventServiceSnapshotTopics(t *testing.T) {
	svc := NewEventService(&Deps{})
	ctx := context.Background()
	topics := []string{"auth", "rdp", "edit", "popout", "sftp", "snippets", "updater"}
	for _, topic := range topics {
		env, err := svc.Snapshot(ctx, topic)
		if err != nil {
			t.Fatalf("Snapshot(%q): %v", topic, err)
		}
		if env.Topic != topic || env.Type != "snapshot" {
			t.Fatalf("Snapshot(%q) = %+v", topic, env)
		}
	}
	if _, err := svc.Snapshot(ctx, "unknown"); err == nil {
		t.Fatal("expected unknown topic error")
	} else {
		var svcErr *Error
		if !errors.As(err, &svcErr) || svcErr.Status != 400 {
			t.Fatalf("expected 400 service error, got %v", err)
		}
	}
}

func TestEventServiceStartStop(t *testing.T) {
	svc := NewEventService(&Deps{})
	ctx, cancel := context.WithCancel(context.Background())
	StartEventService(ctx, svc)
	StartEventService(ctx, svc) // idempotent
	StopEventService(svc)
	cancel()
}

func TestMarshalErrorAndStoreError(t *testing.T) {
	raw := MarshalError(NewCodedError(401, "vnc_auth", "authentication failed"))
	if raw == nil {
		t.Fatal("expected serialized error")
	}
	var parsed Error
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if parsed.Status != 401 || parsed.Code != "vnc_auth" || parsed.Message != "authentication failed" {
		t.Fatalf("unexpected error payload: %+v", parsed)
	}
	if MarshalError(errors.New("plain")) != nil {
		t.Fatal("plain errors should not serialize")
	}
	cases := []struct {
		input  error
		status int
	}{
		{store.ErrNotFound, 404},
		{store.ErrConflict, 409},
		{store.ErrInvalid, 400},
		{errors.New("boom"), 500},
	}
	for _, tc := range cases {
		var svcErr *Error
		if err := StoreError(tc.input); !errors.As(err, &svcErr) || svcErr.Status != tc.status {
			t.Fatalf("StoreError(%v) = %v, want status %d", tc.input, err, tc.status)
		}
	}
}

func TestExpandLocalUploadPaths(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "nested", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	topFile := filepath.Join(root, "top.txt")
	nestedFile := filepath.Join(root, "nested", "deep", "inner.txt")
	if err := os.WriteFile(topFile, []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedFile, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}

	entries, err := expandLocalUploadPaths([]string{topFile}, false)
	if err != nil {
		t.Fatalf("expand file: %v", err)
	}
	if len(entries) != 1 || entries[0].RelativeDir != "" || entries[0].Name != "top.txt" || entries[0].Size != 5 {
		t.Fatalf("unexpected file entry: %+v", entries)
	}

	entries, err = expandLocalUploadPaths([]string{root}, true)
	if err != nil {
		t.Fatalf("expand dir: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %+v", entries)
	}
	rootName := filepath.Base(root)
	got := map[string]LocalUploadEntry{}
	for _, entry := range entries {
		got[entry.RelativeDir] = entry
	}
	if entry, ok := got[rootName]; !ok || entry.Size != 5 {
		t.Fatalf("missing top-level relative dir %q: %+v", rootName, entries)
	}
	if _, ok := got[rootName+"/nested/deep"]; !ok {
		t.Fatalf("missing nested relative dir: %+v", entries)
	}
}

func TestPopoutServiceWithoutManager(t *testing.T) {
	svc := NewPopoutService(&Deps{})
	_, err := svc.Open(context.Background(), popout.OpenRequest{})
	var svcErr *Error
	if !errors.As(err, &svcErr) || svcErr.Status != 501 {
		t.Fatalf("expected 501 service error, got %v", err)
	}
}

func TestServeTerminalHandshakeMissingSession(t *testing.T) {
	conn := &fakeStreamConn{recv: make(chan []byte, 1)}
	conn.recv <- terminalControlFrame([]byte(`{"type":"attach","session_id":"missing"}`))
	close(conn.recv)
	mgr := ssh.NewSessionManager(nil, nil, time.Second, nil)
	ServeTerminalHandshake(conn, mgr)
	if len(conn.sent) != 1 || conn.sent[0][0] != terminalFrameControl {
		t.Fatalf("expected one error control frame, got %v", conn.sent)
	}
	var payload struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(conn.sent[0][1:], &payload); err != nil || payload.Type != "error" {
		t.Fatalf("unexpected handshake response: %s err=%v", conn.sent[0][1:], err)
	}
}

func TestServeVNCHandshakeUnknownSession(t *testing.T) {
	conn := &fakeStreamConn{recv: make(chan []byte, 1)}
	conn.recv <- terminalControlFrame([]byte(`{"type":"attach","session_id":"missing"}`))
	close(conn.recv)
	mgr := vnc.NewManager(nil, nil, nil, nil)
	ServeVNCHandshake(conn, mgr)
	if len(conn.sent) != 1 || conn.sent[0][0] != terminalFrameControl {
		t.Fatalf("expected one error control frame, got %v", conn.sent)
	}
	var payload struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(conn.sent[0][1:], &payload); err != nil || payload.Type != "error" {
		t.Fatalf("unexpected handshake response: %s err=%v", conn.sent[0][1:], err)
	}
}
