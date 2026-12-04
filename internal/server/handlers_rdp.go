package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"testbench/internal/rdp"
	"testbench/internal/store"
)

type rdpEmbedOccludeRequest struct {
	Occluded bool `json:"occluded"`
}

type rdpEmbedWindowModeRequest struct {
	WindowMode rdp.WindowMode `json:"window_mode"`
	Seq        uint64         `json:"seq,omitempty"`
}

func (s *Server) handleRDPEmbedOpen(w http.ResponseWriter, r *http.Request) {
	if s.embedRdpMgr == nil {
		writeError(w, http.StatusNotImplemented, "內嵌 RDP 功能未啟用")
		return
	}
	var req rdp.EmbedOpenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	info, err := s.embedRdpMgr.Open(r.Context(), req)
	if err != nil {
		switch {
		case errors.Is(err, rdp.ErrUnsupportedPlatform):
			writeError(w, http.StatusNotImplemented, "內嵌 RDP 分頁僅支援 Windows 桌面版 (testbench.exe)")
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, store.ErrInvalid):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusBadGateway, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

func (s *Server) handleRDPEmbedBounds(w http.ResponseWriter, r *http.Request) {
	if s.embedRdpMgr == nil {
		writeError(w, http.StatusNotImplemented, "內嵌 RDP 功能未啟用")
		return
	}
	panelID := r.PathValue("panelId")
	var bounds rdp.EmbedBounds
	if err := decodeJSON(w, r, &bounds); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if err := s.embedRdpMgr.UpdateBounds(panelID, bounds); err != nil {
		if errors.Is(err, rdp.ErrUnsupportedPlatform) {
			writeError(w, http.StatusNotImplemented, err.Error())
			return
		}
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRDPEmbedWindowMode(w http.ResponseWriter, r *http.Request) {
	if s.embedRdpMgr == nil {
		writeError(w, http.StatusNotImplemented, "內嵌 RDP 功能未啟用")
		return
	}
	panelID := r.PathValue("panelId")
	var req rdpEmbedWindowModeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	info, err := s.embedRdpMgr.SetWindowMode(panelID, req.WindowMode, req.Seq)
	if err != nil {
		if errors.Is(err, rdp.ErrUnsupportedPlatform) {
			writeError(w, http.StatusNotImplemented, err.Error())
			return
		}
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleRDPEmbedFocus(w http.ResponseWriter, r *http.Request) {
	if s.embedRdpMgr == nil {
		writeError(w, http.StatusNotImplemented, "內嵌 RDP 功能未啟用")
		return
	}
	panelID := r.PathValue("panelId")
	if err := s.embedRdpMgr.FocusView(panelID); err != nil {
		if errors.Is(err, rdp.ErrUnsupportedPlatform) {
			writeError(w, http.StatusNotImplemented, err.Error())
			return
		}
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRDPEmbedPanelOcclude(w http.ResponseWriter, r *http.Request) {
	if s.embedRdpMgr == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	panelID := r.PathValue("panelId")
	var req rdpEmbedOccludeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	s.embedRdpMgr.SetPanelOccluded(panelID, req.Occluded)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRDPEmbedOcclude(w http.ResponseWriter, r *http.Request) {
	if s.embedRdpMgr == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var req rdpEmbedOccludeRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	s.embedRdpMgr.SetMainOccluded(req.Occluded)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRDPEmbedClose(w http.ResponseWriter, r *http.Request) {
	if s.embedRdpMgr == nil {
		writeError(w, http.StatusNotFound, store.ErrNotFound.Error())
		return
	}
	panelID := r.PathValue("panelId")
	if err := s.embedRdpMgr.Close(panelID); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRDPEmbedList(w http.ResponseWriter, r *http.Request) {
	sessions := []rdp.EmbedSessionInfo{}
	if s.embedRdpMgr != nil {
		sessions = s.embedRdpMgr.ListSessions()
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

func (s *Server) handleRDPEmbedEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sendEvent := func(eventName string, v any) bool {
		payload, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if _, err := w.Write([]byte("event: " + eventName + "\ndata: ")); err != nil {
			return false
		}
		if _, err := w.Write(payload); err != nil {
			return false
		}
		if _, err := w.Write([]byte("\n\n")); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	if s.embedRdpMgr == nil {
		_ = sendEvent("sessions", map[string]any{"sessions": []rdp.EmbedSessionInfo{}})
		return
	}

	ch, unsub := s.embedRdpMgr.Subscribe()
	defer unsub()

	if !sendEvent("sessions", map[string]any{"sessions": s.embedRdpMgr.ListSessions()}) {
		return
	}

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			if !sendEvent("state", ev) {
				return
			}
		case <-ticker.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
