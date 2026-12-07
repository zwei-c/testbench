package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"testbench/internal/ssh"
	"testbench/internal/store"
)

type createSessionRequest struct {
	HostID string `json:"host_id"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
}

type wsClientControl struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	if s.sesMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "session manager unavailable")
		return
	}
	var in createSessionRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if in.HostID == "" {
		writeError(w, http.StatusBadRequest, "host_id is required")
		return
	}

	info, err := s.sesMgr.CreateSession(r.Context(), in.HostID, in.Cols, in.Rows)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrInvalid) {
			writeStoreError(w, err)
			return
		}
		if code := ssh.ClassifyDialErrorCode(err); code != "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": err.Error(),
				"code":  code,
			})
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	if s.sesMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "session manager unavailable")
		return
	}
	id := r.PathValue("id")
	if err := s.sesMgr.Delete(id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSessionWS(w http.ResponseWriter, r *http.Request) {
	if s.sesMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "session manager unavailable")
		return
	}
	id := r.PathValue("id")
	ts, ok := s.sesMgr.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "session not found or expired")
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Allow SSH tunnel cross-port forwards (e.g. localhost:6989 -> remote:6989)
		// alongside same-origin host access and desktop origins.
		OriginPatterns: s.wsOriginPatterns(),
	})
	if err != nil {
		s.logger.Warn("websocket accept failed", "session_id", id, "err", err)
		return
	}
	conn.SetReadLimit(1 << 20)

	sub := ssh.NewWSSubscriber()
	replay, err := ts.Attach(sub)
	if err != nil {
		_ = conn.Close(websocket.StatusGoingAway, "session unavailable")
		return
	}
	defer func() {
		sub.Close()
		ts.Detach(sub)
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()

	wsCtx, wsCancel := context.WithCancel(r.Context())
	defer wsCancel()

	// Single writer goroutine preserves strict WebSocket frame ordering.
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		defer wsCancel()

		writeMsg := func(msgType websocket.MessageType, data []byte) error {
			wCtx, cancel := context.WithTimeout(wsCtx, 10*time.Second)
			defer cancel()
			return conn.Write(wCtx, msgType, data)
		}

		statusPayload, _ := json.Marshal(map[string]string{
			"type":   "status",
			"state":  "active",
			"banner": ts.RemoteBanner,
		})
		if err := writeMsg(websocket.MessageText, statusPayload); err != nil {
			return
		}

		if len(replay) > 0 {
			if err := writeMsg(websocket.MessageBinary, replay); err != nil {
				return
			}
		}

		for {
			select {
			case <-wsCtx.Done():
				return
			case <-sub.Done():
				// Drain any final queued status/error frames before exiting.
				for {
					select {
					case f := <-sub.Send:
						mt := websocket.MessageText
						if f.Binary {
							mt = websocket.MessageBinary
						}
						_ = writeMsg(mt, f.Data)
					default:
						return
					}
				}
			case f := <-sub.Send:
				mt := websocket.MessageText
				if f.Binary {
					mt = websocket.MessageBinary
				}
				if err := writeMsg(mt, f.Data); err != nil {
					return
				}
			}
		}
	}()

	// Reader loop: Binary -> PTY stdin, Text JSON -> resize / ping.
readLoop:
	for {
		msgType, data, err := conn.Read(wsCtx)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				status := websocket.CloseStatus(err)
				if status != websocket.StatusNormalClosure && status != websocket.StatusGoingAway {
					s.logger.Debug("websocket closed", "session_id", id, "err", err)
				}
			}
			break
		}

		switch msgType {
		case websocket.MessageBinary:
			if err := ts.WriteInput(data); err != nil {
				break readLoop
			}
		case websocket.MessageText:
			var ctrl wsClientControl
			if err := json.Unmarshal(data, &ctrl); err != nil {
				continue
			}
			switch ctrl.Type {
			case "resize":
				if err := ts.Resize(ctrl.Cols, ctrl.Rows); err != nil {
					s.logger.Debug("pty resize failed", "session_id", id, "err", err)
				}
			case "ping":
				pong, _ := json.Marshal(map[string]string{"type": "pong"})
				select {
				case sub.Send <- ssh.WSFrame{Binary: false, Data: pong}:
				default:
				}
			}
		}
	}

	wsCancel()
	<-writerDone
}
