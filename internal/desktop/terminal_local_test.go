package desktop

import (
	"log/slog"
	"strings"
	"testing"

	"testbench/internal/localterm"
)

func TestTerminalResolverAndSessionsServiceLocalTerminal(t *testing.T) {
	mgr := localterm.NewManager(slog.New(slog.DiscardHandler))
	t.Cleanup(mgr.CloseAll)
	svc := NewSessionsService(&Deps{LocalTerm: mgr})

	info, err := svc.CreateLocalSession(100, 30)
	if err != nil {
		t.Fatalf("CreateLocalSession: %v", err)
	}
	if info.SessionID == "" || info.HostID != localterm.HostID || info.Status != "active" {
		t.Fatalf("unexpected local session info: %+v", info)
	}
	if !strings.Contains(info.RemoteBanner, "本機") {
		t.Fatalf("banner %q should identify the local terminal", info.RemoteBanner)
	}

	resolver := terminalSessionResolver{local: mgr}
	ops, banner, ok := resolver.ResolveTerminalSession(info.SessionID)
	if !ok || ops == nil || banner != info.RemoteBanner {
		t.Fatalf("resolver failed for local session: ok=%v ops=%v banner=%q", ok, ops, banner)
	}
	if _, _, ok := resolver.ResolveTerminalSession("missing-local-session"); ok {
		t.Fatal("resolver should reject unknown session IDs")
	}

	if err := svc.ResizeSession(info.SessionID, 120, 40); err != nil {
		t.Fatalf("ResizeSession: %v", err)
	}
	if err := svc.DeleteSession(info.SessionID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, ok := mgr.Get(info.SessionID); ok {
		t.Fatal("session should be removed after DeleteSession")
	}
}

func TestPopoutDisposeTerminatesLocalTerminalSession(t *testing.T) {
	mgr := localterm.NewManager(slog.New(slog.DiscardHandler))
	t.Cleanup(mgr.CloseAll)
	svc := &PopoutService{deps: &Deps{LocalTerm: mgr}}
	info, err := mgr.Create(80, 24)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	svc.terminateTerminalSession(info.SessionID)
	if _, ok := mgr.Get(info.SessionID); ok {
		t.Fatal("local session should be removed when its popout is discarded")
	}
	// Unknown IDs must be ignored without panicking.
	svc.terminateTerminalSession("missing-local-session")
}
