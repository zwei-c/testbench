package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"testbench/internal/ssh"
	"testbench/internal/store"
	"testbench/internal/vnc"
)

type createVNCSessionRequest struct {
	HostID      string `json:"host_id"`
	PanelID     string `json:"panel_id"`
	VNCPassword string `json:"vnc_password"`
	VNCUsername string `json:"vnc_username"`
}

func (s *Server) handleCreateVNCSession(w http.ResponseWriter, r *http.Request) {
	if s.vncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "vnc manager unavailable")
		return
	}
	var in createVNCSessionRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if in.HostID == "" {
		writeError(w, http.StatusBadRequest, "host_id is required")
		return
	}

	info, err := s.vncMgr.CreateSession(r.Context(), vnc.CreateOptions{
		HostID:      in.HostID,
		PanelID:     in.PanelID,
		VNCPassword: in.VNCPassword,
		VNCUsername: in.VNCUsername,
	})
	if err != nil {
		var authErr *vnc.AuthError
		if errors.As(err, &authErr) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error":     authErr.Message,
				"code":      authErr.Code,
				"auth_mode": authErr.AuthMode,
			})
			return
		}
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

func (s *Server) handleDeleteVNCSession(w http.ResponseWriter, r *http.Request) {
	if s.vncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "vnc manager unavailable")
		return
	}
	id := r.PathValue("id")
	if err := s.vncMgr.Close(id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type coderWSBridge struct {
	conn *websocket.Conn
}

func (b *coderWSBridge) ReadBinary(ctx context.Context) ([]byte, error) {
	_, data, err := b.conn.Read(ctx)
	return data, err
}

func (b *coderWSBridge) WriteBinary(ctx context.Context, data []byte) error {
	wCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return b.conn.Write(wCtx, websocket.MessageBinary, data)
}

func (s *Server) handleVNCWS(w http.ResponseWriter, r *http.Request) {
	if s.vncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "vnc manager unavailable")
		return
	}
	id := r.PathValue("id")
	sess, err := s.vncMgr.AcquireForAttach(id)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: s.wsOriginPatterns(),
		Subprotocols:   []string{"binary"},
	})
	if err != nil {
		_ = sess.Close()
		s.logger.Warn("vnc websocket accept failed", "session_id", id, "err", err)
		return
	}
	conn.SetReadLimit(16 << 20)

	defer func() {
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()

	if err := sess.ServeLocalBridge(r.Context(), &coderWSBridge{conn: conn}); err != nil {
		if !errors.Is(err, context.Canceled) {
			status := websocket.CloseStatus(err)
			if status != websocket.StatusNormalClosure && status != websocket.StatusGoingAway {
				s.logger.Debug("vnc websocket closed", "session_id", id, "err", err)
			}
		}
	}
}
