package desktop

import (
	"context"
	"sync"

	"testbench/internal/edit"
	"testbench/internal/popout"
	"testbench/internal/rdp"
	"testbench/internal/sftpdownloads"
	"testbench/internal/ssh"
	"testbench/internal/store"
)

// EventService builds initial event snapshots and pumps backend managers into
// Wails v3 events. It replaces the legacy event multiplexer.
type EventService struct {
	deps *Deps

	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
}

func NewEventService(deps *Deps) *EventService {
	return &EventService{deps: deps}
}

// start subscribes to backend manager event streams and emits Wails events.
func (s *EventService) start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.started = true
	s.mu.Unlock()

	if s.deps.SSH != nil {
		ch, unsub := s.deps.SSH.Challenges().Subscribe()
		go func() {
			defer unsub()
			for {
				select {
				case <-runCtx.Done():
					return
				case next, ok := <-ch:
					if !ok {
						return
					}
					if next == nil {
						next = []ssh.AuthChallenge{}
					}
					s.deps.emit("auth", "challenges", map[string]any{"challenges": next})
				}
			}
		}()
	}
	if s.deps.RDP != nil {
		ch, unsub := s.deps.RDP.Subscribe()
		go func() {
			defer unsub()
			for {
				select {
				case <-runCtx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					s.deps.emit("rdp", "state", ev)
				}
			}
		}()
	}
	if s.deps.Edit != nil {
		ch, unsub := s.deps.Edit.Subscribe()
		go func() {
			defer unsub()
			for {
				select {
				case <-runCtx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					s.deps.emit("edit", "event", ev)
				}
			}
		}()
	}
	if s.deps.Popout != nil {
		ch, unsub := s.deps.Popout.Subscribe()
		go func() {
			defer unsub()
			for {
				select {
				case <-runCtx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					s.deps.emit("popout", "event", ev)
				}
			}
		}()
	}
	if s.deps.Downloads != nil {
		ch, unsub := s.deps.Downloads.Subscribe()
		go func() {
			defer unsub()
			for {
				select {
				case <-runCtx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					s.deps.emit("sftp", "event", ev)
				}
			}
		}()
	}
	if s.deps.Transfers != nil {
		ch, unsub := s.deps.Transfers.Subscribe()
		go func() {
			defer unsub()
			for {
				select {
				case <-runCtx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					s.deps.emit("sftp", "transfer", ev)
				}
			}
		}()
	}
}

// stop cancels all event pump goroutines.
func (s *EventService) stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.started = false
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Snapshot returns the current state for a topic. The frontend event hub calls
// this when a topic gets its first subscriber (the old resync request).
func (s *EventService) Snapshot(ctx context.Context, topic string) (EventEnvelope, error) {
	switch topic {
	case "auth":
		list := []ssh.AuthChallenge{}
		if s.deps.SSH != nil {
			if pending := s.deps.SSH.Challenges().ListPending(); pending != nil {
				list = pending
			}
		}
		return EventEnvelope{Topic: "auth", Type: "snapshot", Data: map[string]any{"challenges": list}}, nil
	case "rdp":
		list := []rdp.EmbedSessionInfo{}
		if s.deps.RDP != nil {
			if sessions := s.deps.RDP.ListSessions(); sessions != nil {
				list = sessions
			}
		}
		return EventEnvelope{Topic: "rdp", Type: "snapshot", Data: map[string]any{"sessions": list}}, nil
	case "edit":
		list := []edit.SessionInfo{}
		if s.deps.Edit != nil {
			if sessions := s.deps.Edit.List(); sessions != nil {
				list = sessions
			}
		}
		return EventEnvelope{Topic: "edit", Type: "snapshot", Data: map[string]any{"sessions": list}}, nil
	case "popout":
		list := []popout.PopoutInfo{}
		if s.deps.Popout != nil {
			if sessions := s.deps.Popout.List(); sessions != nil {
				list = sessions
			}
		}
		return EventEnvelope{Topic: "popout", Type: "snapshot", Data: map[string]any{"sessions": list}}, nil
	case "sftp":
		downloads := []sftpdownloads.DownloadTaskInfo{}
		if s.deps.Downloads != nil {
			if list := s.deps.Downloads.List(); list != nil {
				downloads = list
			}
		}
		transfers := []ssh.TransferTaskInfo{}
		if s.deps.Transfers != nil {
			if list := s.deps.Transfers.List(); list != nil {
				transfers = list
			}
		}
		return EventEnvelope{Topic: "sftp", Type: "snapshot", Data: map[string]any{
			"downloads": downloads,
			"transfers": transfers,
		}}, nil
	case "snippets":
		list := []store.CommandSnippet{}
		if s.deps.Store != nil {
			if items, err := s.deps.Store.ListSnippets(ctx); err == nil && items != nil {
				list = items
			}
		}
		return EventEnvelope{Topic: "snippets", Type: "snapshot", Data: map[string]any{"snippets": list}}, nil
	case "updater":
		status := UpdaterStatus{State: "idle"}
		if s.deps.Updater != nil {
			status = s.deps.Updater.Status()
		}
		return EventEnvelope{Topic: "updater", Type: "snapshot", Data: map[string]any{"status": status}}, nil
	default:
		return EventEnvelope{}, NewError(400, "unknown event topic: "+topic)
	}
}

// StartEventService starts the backend event pumps. Exported as a package
// function so the Wails binding generator does not expose lifecycle methods
// as frontend service methods.
func StartEventService(ctx context.Context, svc *EventService) {
	if svc != nil {
		svc.start(ctx)
	}
}

func StopEventService(svc *EventService) {
	if svc != nil {
		svc.stop()
	}
}
