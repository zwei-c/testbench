package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"testbench/internal/popout"
)

func (s *Server) handlePopoutOpen(w http.ResponseWriter, r *http.Request) {
	if s.popoutMgr == nil {
		writeError(w, http.StatusNotImplemented, popout.ErrUnsupportedPlatform.Error())
		return
	}
	var req popout.OpenRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	info, err := s.popoutMgr.Open(r.Context(), req)
	if err != nil {
		if errors.Is(err, popout.ErrUnsupportedPlatform) {
			writeError(w, http.StatusNotImplemented, err.Error())
			return
		}
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handlePopoutFocus(w http.ResponseWriter, r *http.Request) {
	if s.popoutMgr == nil {
		writeError(w, http.StatusNotImplemented, popout.ErrUnsupportedPlatform.Error())
		return
	}
	panelID := r.PathValue("panelId")
	if err := s.popoutMgr.Focus(panelID); err != nil {
		if errors.Is(err, popout.ErrUnsupportedPlatform) {
			writeError(w, http.StatusNotImplemented, err.Error())
			return
		}
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePopoutClose(w http.ResponseWriter, r *http.Request) {
	if s.popoutMgr == nil {
		writeError(w, http.StatusNotImplemented, popout.ErrUnsupportedPlatform.Error())
		return
	}
	panelID := r.PathValue("panelId")
	if err := s.popoutMgr.Close(panelID); err != nil {
		if errors.Is(err, popout.ErrUnsupportedPlatform) {
			writeError(w, http.StatusNotImplemented, err.Error())
			return
		}
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePopoutEvents(w http.ResponseWriter, r *http.Request) {
	if s.popoutMgr == nil {
		writeError(w, http.StatusNotImplemented, popout.ErrUnsupportedPlatform.Error())
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, cancel := s.popoutMgr.Subscribe()
	defer cancel()

	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()

	snapshot, err := json.Marshal(struct {
		Sessions []popout.PopoutInfo `json:"sessions"`
	}{
		Sessions: s.popoutMgr.List(),
	})
	if err == nil {
		if _, err := fmt.Fprintf(w, "event: sessions\ndata: %s\n\n", snapshot); err != nil {
			return
		}
		flusher.Flush()
	}

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
