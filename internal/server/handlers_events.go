package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"testbench/internal/edit"
	"testbench/internal/popout"
	"testbench/internal/rdp"
	"testbench/internal/ssh"
	"testbench/internal/store"
	"testbench/internal/updater"
)

type eventEnvelope struct {
	Topic string `json:"topic"`
	Type  string `json:"type"`
	Data  any    `json:"data"`
}

func parseEventTopics(raw string) map[string]bool {
	all := map[string]bool{
		"auth":     true,
		"rdp":      true,
		"edit":     true,
		"popout":   true,
		"updater":  true,
		"sftp":     true,
		"snippets": true,
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return all
	}
	selected := make(map[string]bool)
	for _, part := range strings.Split(trimmed, ",") {
		topic := strings.TrimSpace(strings.ToLower(part))
		if all[topic] {
			selected[topic] = true
		}
	}
	if len(selected) == 0 {
		return all
	}
	return selected
}

func (s *Server) handleEventsWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: s.wsOriginPatterns(),
	})
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("events websocket accept failed", "err", err)
		}
		return
	}
	conn.SetReadLimit(64 * 1024)

	topics := parseEventTopics(r.URL.Query().Get("topics"))

	wsCtx, wsCancel := context.WithCancel(r.Context())
	defer wsCancel()

	outCh := make(chan eventEnvelope, 256)
	var cleanups []func()
	var wg sync.WaitGroup
	var cleanupOnce sync.Once
	shutdownStreams := func() {
		cleanupOnce.Do(func() {
			wsCancel()
			for _, fn := range cleanups {
				fn()
			}
			cleanups = nil
			_ = conn.CloseNow()
		})
	}
	defer func() {
		shutdownStreams()
		wg.Wait()
	}()

	enqueue := func(ev eventEnvelope) {
		if wsCtx.Err() != nil {
			return
		}
		if isProgressEnvelope(ev) {
			if len(outCh) >= cap(outCh)-32 {
				return
			}
			select {
			case outCh <- ev:
			default:
			}
			return
		}
		select {
		case <-wsCtx.Done():
		case outCh <- ev:
		default:
			// Force reconnect on stateful overflow so the client receives fresh snapshots instead of silent gaps.
			wsCancel()
		}
	}

	buildSnapshot := func(topic string) (eventEnvelope, bool) {
		switch topic {
		case "auth":
			if s.sshMgr == nil {
				return eventEnvelope{}, false
			}
			list := s.sshMgr.Challenges().ListPending()
			if list == nil {
				list = []ssh.AuthChallenge{}
			}
			return eventEnvelope{Topic: "auth", Type: "snapshot", Data: map[string]any{"challenges": list}}, true
		case "rdp":
			if s.embedRdpMgr == nil {
				return eventEnvelope{}, false
			}
			list := s.embedRdpMgr.ListSessions()
			if list == nil {
				list = []rdp.EmbedSessionInfo{}
			}
			return eventEnvelope{Topic: "rdp", Type: "snapshot", Data: map[string]any{"sessions": list}}, true
		case "edit":
			if s.editMgr == nil {
				return eventEnvelope{}, false
			}
			list := s.editMgr.List()
			if list == nil {
				list = []edit.SessionInfo{}
			}
			return eventEnvelope{Topic: "edit", Type: "snapshot", Data: map[string]any{"sessions": list}}, true
		case "popout":
			if s.popoutMgr == nil {
				return eventEnvelope{}, false
			}
			list := s.popoutMgr.List()
			if list == nil {
				list = []popout.PopoutInfo{}
			}
			return eventEnvelope{Topic: "popout", Type: "snapshot", Data: map[string]any{"sessions": list}}, true
		case "updater":
			if s.updaterMgr == nil {
				return eventEnvelope{}, false
			}
			return eventEnvelope{Topic: "updater", Type: "snapshot", Data: map[string]any{"status": s.updaterMgr.Status()}}, true
		case "sftp":
			if s.sftpDlMgr == nil && s.transferMgr == nil {
				return eventEnvelope{}, false
			}
			var dlList []DownloadTaskInfo
			if s.sftpDlMgr != nil {
				dlList = s.sftpDlMgr.List()
			}
			if dlList == nil {
				dlList = []DownloadTaskInfo{}
			}
			var xferList []ssh.TransferTaskInfo
			if s.transferMgr != nil {
				xferList = s.transferMgr.List()
			}
			if xferList == nil {
				xferList = []ssh.TransferTaskInfo{}
			}
			return eventEnvelope{
				Topic: "sftp",
				Type:  "snapshot",
				Data:  map[string]any{"downloads": dlList, "transfers": xferList},
			}, true
		case "snippets":
			if s.store == nil {
				return eventEnvelope{}, false
			}
			list, err := s.store.ListSnippets(wsCtx)
			if err != nil {
				return eventEnvelope{}, false
			}
			if list == nil {
				list = []store.CommandSnippet{}
			}
			return eventEnvelope{
				Topic: "snippets",
				Type:  "snapshot",
				Data:  map[string]any{"snippets": list},
			}, true
		default:
			return eventEnvelope{}, false
		}
	}

	var snapshots []eventEnvelope

	if topics["auth"] && s.sshMgr != nil {
		mgr := s.sshMgr.Challenges()
		ch, unsub := mgr.Subscribe()
		cleanups = append(cleanups, unsub)
		if snap, ok := buildSnapshot("auth"); ok {
			snapshots = append(snapshots, snap)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-wsCtx.Done():
					return
				case next, ok := <-ch:
					if !ok {
						return
					}
					if next == nil {
						next = []ssh.AuthChallenge{}
					}
					enqueue(eventEnvelope{
						Topic: "auth",
						Type:  "challenges",
						Data:  map[string]any{"challenges": next},
					})
				}
			}
		}()
	}

	if topics["rdp"] && s.embedRdpMgr != nil {
		ch, unsub := s.embedRdpMgr.Subscribe()
		cleanups = append(cleanups, unsub)
		if snap, ok := buildSnapshot("rdp"); ok {
			snapshots = append(snapshots, snap)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-wsCtx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					enqueue(eventEnvelope{
						Topic: "rdp",
						Type:  "state",
						Data:  ev,
					})
				}
			}
		}()
	}

	if topics["edit"] && s.editMgr != nil {
		ch, unsub := s.editMgr.Subscribe()
		cleanups = append(cleanups, unsub)
		if snap, ok := buildSnapshot("edit"); ok {
			snapshots = append(snapshots, snap)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-wsCtx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					enqueue(eventEnvelope{
						Topic: "edit",
						Type:  "event",
						Data:  ev,
					})
				}
			}
		}()
	}

	if topics["popout"] && s.popoutMgr != nil {
		ch, unsub := s.popoutMgr.Subscribe()
		cleanups = append(cleanups, unsub)
		if snap, ok := buildSnapshot("popout"); ok {
			snapshots = append(snapshots, snap)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-wsCtx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					enqueue(eventEnvelope{
						Topic: "popout",
						Type:  "event",
						Data:  ev,
					})
				}
			}
		}()
	}

	if topics["updater"] && s.updaterMgr != nil {
		ch, unsub := s.updaterMgr.Subscribe()
		cleanups = append(cleanups, unsub)
		if snap, ok := buildSnapshot("updater"); ok {
			snapshots = append(snapshots, snap)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-wsCtx.Done():
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					enqueue(eventEnvelope{
						Topic: "updater",
						Type:  "event",
						Data:  ev,
					})
				}
			}
		}()
	}

	if topics["sftp"] && (s.sftpDlMgr != nil || s.transferMgr != nil) {
		if snap, ok := buildSnapshot("sftp"); ok {
			snapshots = append(snapshots, snap)
		}
		if s.sftpDlMgr != nil {
			ch, unsub := s.sftpDlMgr.Subscribe()
			cleanups = append(cleanups, unsub)
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-wsCtx.Done():
						return
					case ev, ok := <-ch:
						if !ok {
							return
						}
						enqueue(eventEnvelope{
							Topic: "sftp",
							Type:  "event",
							Data:  ev,
						})
					}
				}
			}()
		}
		if s.transferMgr != nil {
			ch, unsub := s.transferMgr.Subscribe()
			cleanups = append(cleanups, unsub)
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-wsCtx.Done():
						return
					case ev, ok := <-ch:
						if !ok {
							return
						}
						enqueue(eventEnvelope{
							Topic: "sftp",
							Type:  "transfer",
							Data:  ev,
						})
					}
				}
			}()
		}
	}

	if topics["snippets"] && s.store != nil && s.snippetHub != nil {
		ch, unsub := s.snippetHub.Subscribe()
		cleanups = append(cleanups, unsub)
		if snap, ok := buildSnapshot("snippets"); ok {
			snapshots = append(snapshots, snap)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-wsCtx.Done():
					return
				case list, ok := <-ch:
					if !ok {
						return
					}
					if list == nil {
						list = []store.CommandSnippet{}
					}
					enqueue(eventEnvelope{
						Topic: "snippets",
						Type:  "snapshot",
						Data:  map[string]any{"snippets": list},
					})
				}
			}
		}()
	}

	// Reader goroutine detects client close and handles optional resync requests.
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer wsCancel()
		for {
			msgType, data, readErr := conn.Read(wsCtx)
			if readErr != nil {
				return
			}
			if msgType != websocket.MessageText {
				continue
			}
			var req struct {
				Type  string `json:"type"`
				Topic string `json:"topic"`
			}
			if json.Unmarshal(data, &req) == nil && req.Type == "resync" && topics[req.Topic] {
				if snap, ok := buildSnapshot(req.Topic); ok {
					enqueue(snap)
				}
			}
		}
	}()

	writeEnvelope := func(ev eventEnvelope) error {
		payload, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		wCtx, cancel := context.WithTimeout(wsCtx, 10*time.Second)
		defer cancel()
		return conn.Write(wCtx, websocket.MessageText, payload)
	}

	for _, snap := range snapshots {
		if err := writeEnvelope(snap); err != nil {
			shutdownStreams()
			return
		}
	}

	pingTicker := time.NewTicker(25 * time.Second)
	defer pingTicker.Stop()

	for {
		select {
		case <-wsCtx.Done():
			shutdownStreams()
			return
		case <-pingTicker.C:
			pCtx, cancel := context.WithTimeout(wsCtx, 5*time.Second)
			err := conn.Ping(pCtx)
			cancel()
			if err != nil && !errors.Is(err, context.Canceled) {
				shutdownStreams()
				return
			}
		case ev := <-outCh:
			if err := writeEnvelope(ev); err != nil {
				shutdownStreams()
				return
			}
		}
	}
}

func isProgressEnvelope(ev eventEnvelope) bool {
	switch ev.Topic {
	case "sftp":
		if dlEv, ok := ev.Data.(DownloadEvent); ok {
			return dlEv.Type == "progress"
		}
		if xferEv, ok := ev.Data.(ssh.TransferEvent); ok {
			return xferEv.Type == "progress"
		}
	case "updater":
		if upEv, ok := ev.Data.(updater.Event); ok {
			return upEv.Type == "downloading" && upEv.Status.Percent > 0
		}
	}
	return false
}
