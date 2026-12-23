package localterm

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"testbench/internal/ssh"
)

func TestManagerStartsShellAndStreamsOutput(t *testing.T) {
	mgr := NewManager(slog.New(slog.DiscardHandler))
	defer mgr.CloseAll()

	info, err := mgr.Create(80, 24)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if info.SessionID == "" || info.HostID != HostID || info.Status != "active" {
		t.Fatalf("unexpected info: %+v", info)
	}
	sess, ok := mgr.Get(info.SessionID)
	if !ok {
		t.Fatal("created session not found")
	}
	sub := ssh.NewWSSubscriber()
	defer sub.Close()
	replay, err := sess.Attach(sub)
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	_ = replay

	if err := sess.WriteInput([]byte("printf 'LOCAL_TERMINAL_OK\\n'\nexit\n")); err != nil {
		t.Fatalf("WriteInput: %v", err)
	}

	deadline := time.After(8 * time.Second)
	var output bytes.Buffer
	for !strings.Contains(output.String(), "LOCAL_TERMINAL_OK") {
		select {
		case frame := <-sub.Send:
			if frame.Binary {
				output.Write(frame.Data)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for shell output; got %q", output.String())
		}
	}

	// The shell should terminate cleanly after `exit`, releasing the session.
	cleanupDeadline := time.After(8 * time.Second)
	for {
		select {
		case <-sess.done:
			return
		case <-cleanupDeadline:
			t.Fatalf("local shell did not exit after `exit`; output=%q", output.String())
		}
	}
}

func TestDeleteUnknownSession(t *testing.T) {
	mgr := NewManager(slog.New(slog.DiscardHandler))
	if err := mgr.Delete("missing"); err == nil {
		t.Fatal("expected error for missing session")
	}
}

func TestAttachDetachReplaysOutput(t *testing.T) {
	mgr := NewManager(slog.New(slog.DiscardHandler))
	defer mgr.CloseAll()
	info, err := mgr.Create(80, 24)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	sess, _ := mgr.Get(info.SessionID)

	sub1 := ssh.NewWSSubscriber()
	if _, err := sess.Attach(sub1); err != nil {
		t.Fatalf("Attach #1: %v", err)
	}
	if err := sess.WriteInput([]byte("printf 'REPLAY_MARKER\\n'\n")); err != nil {
		t.Fatalf("WriteInput: %v", err)
	}
	deadline := time.After(8 * time.Second)
	var first bytes.Buffer
	for !strings.Contains(first.String(), "REPLAY_MARKER") {
		select {
		case frame := <-sub1.Send:
			if frame.Binary {
				first.Write(frame.Data)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for output; got %q", first.String())
		}
	}
	sess.Detach(sub1)
	sub1.Close()

	sub2 := ssh.NewWSSubscriber()
	defer sub2.Close()
	replay, err := sess.Attach(sub2)
	if err != nil {
		t.Fatalf("Attach #2: %v", err)
	}
	if !strings.Contains(string(replay), "REPLAY_MARKER") {
		t.Fatalf("replay missing marker: %q", string(replay))
	}
	// Drain any queued frames so the subscriber does not stall on close.
	go func() {
		for range sub2.Send {
		}
	}()
	_ = sess.WriteInput([]byte("exit\n"))
	select {
	case <-sess.done:
	case <-time.After(8 * time.Second):
		t.Fatal("session did not exit after `exit`")
	}
}
