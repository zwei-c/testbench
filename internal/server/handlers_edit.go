package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"testbench/internal/edit"
)

type editOpenRequest struct {
	Path      string `json:"path"`
	EditorCmd string `json:"editor_cmd"`
}

type editSyncRequest struct {
	Force bool `json:"force"`
}

type editAutoSyncRequest struct {
	AutoSync bool `json:"auto_sync"`
}

func (s *Server) handleEditOpen(w http.ResponseWriter, r *http.Request) {
	if s.editMgr == nil {
		writeError(w, http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
		return
	}
	hostID := r.PathValue("id")
	var in editOpenRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	info, alreadyOpen, err := s.editMgr.Open(r.Context(), hostID, in.Path, in.EditorCmd)
	if err != nil {
		writeEditError(w, err)
		return
	}
	status := http.StatusCreated
	if alreadyOpen {
		status = http.StatusOK
	}
	writeJSON(w, status, info)
}

func (s *Server) handleEditList(w http.ResponseWriter, r *http.Request) {
	if s.editMgr == nil {
		writeJSON(w, http.StatusOK, map[string]any{"sessions": []edit.SessionInfo{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": s.editMgr.List()})
}

func (s *Server) handleEditSync(w http.ResponseWriter, r *http.Request) {
	if s.editMgr == nil {
		writeError(w, http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
		return
	}
	id := r.PathValue("id")
	var in editSyncRequest
	if r.Body != nil {
		if err := decodeJSON(w, r, &in); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
	}

	info, err := s.editMgr.SyncNow(r.Context(), id, in.Force)
	if err != nil {
		if errors.Is(err, edit.ErrConflict) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":   err.Error(),
				"session": info,
			})
			return
		}
		writeEditError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleEditAutoSync(w http.ResponseWriter, r *http.Request) {
	if s.editMgr == nil {
		writeError(w, http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
		return
	}
	id := r.PathValue("id")
	var in editAutoSyncRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	info, err := s.editMgr.SetAutoSync(id, in.AutoSync)
	if err != nil {
		writeEditError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleEditReload(w http.ResponseWriter, r *http.Request) {
	if s.editMgr == nil {
		writeError(w, http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
		return
	}
	id := r.PathValue("id")
	info, err := s.editMgr.ReloadRemote(r.Context(), id)
	if err != nil {
		writeEditError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleEditClose(w http.ResponseWriter, r *http.Request) {
	if s.editMgr == nil {
		writeError(w, http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
		return
	}
	id := r.PathValue("id")
	if err := s.editMgr.Close(id); err != nil {
		writeEditError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleEditEvents(w http.ResponseWriter, r *http.Request) {
	if s.editMgr == nil {
		writeError(w, http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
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

	ch, cancel := s.editMgr.Subscribe()
	defer cancel()

	// Send initial comment so EventSource transitions to open immediately.
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()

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

func writeEditError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, edit.ErrUnsupportedPlatform):
		writeError(w, http.StatusNotImplemented, err.Error())
	case errors.Is(err, edit.ErrSessionNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, edit.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, edit.ErrFileTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
	default:
		writeSFTPError(w, err)
	}
}
