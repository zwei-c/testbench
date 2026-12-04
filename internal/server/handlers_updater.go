package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"testbench/internal/updater"
	"testbench/internal/version"
)

func (s *Server) handleUpdaterStatus(w http.ResponseWriter, _ *http.Request) {
	if s.updaterMgr == nil {
		writeJSON(w, http.StatusOK, updater.Status{
			CurrentVersion:       version.Version,
			State:                updater.StateIdle,
			CanSelfUpdate:        false,
			CantSelfUpdateReason: "自動更新服務尚未啟用",
		})
		return
	}
	writeJSON(w, http.StatusOK, s.updaterMgr.Status())
}

func (s *Server) handleUpdaterCheck(w http.ResponseWriter, r *http.Request) {
	if s.updaterMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "updater manager is not configured")
		return
	}
	status, err := s.updaterMgr.Check(r.Context())
	if err != nil {
		if errors.Is(err, updater.ErrBusy) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":  err.Error(),
				"status": status,
			})
			return
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":  err.Error(),
			"status": status,
		})
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleUpdaterDownload(w http.ResponseWriter, _ *http.Request) {
	if s.updaterMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "updater manager is not configured")
		return
	}
	status, err := s.updaterMgr.StartDownload()
	if err != nil {
		writeUpdaterError(w, err, status)
		return
	}
	code := http.StatusAccepted
	if status.State == updater.StateReady {
		code = http.StatusOK
	}
	writeJSON(w, code, status)
}

func (s *Server) handleUpdaterApply(w http.ResponseWriter, r *http.Request) {
	if s.updaterMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "updater manager is not configured")
		return
	}
	status, err := s.updaterMgr.Apply(r.Context())
	if err != nil {
		writeUpdaterError(w, err, status)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) handleUpdaterEvents(w http.ResponseWriter, r *http.Request) {
	if s.updaterMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "updater manager is not configured")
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

	ch, cancel := s.updaterMgr.Subscribe()
	defer cancel()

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

func writeUpdaterError(w http.ResponseWriter, err error, status updater.Status) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, updater.ErrBusy):
		code = http.StatusConflict
	case errors.Is(err, updater.ErrNoUpdateAvailable), errors.Is(err, updater.ErrUpdateNotReady):
		code = http.StatusBadRequest
	case errors.Is(err, updater.ErrSelfUpdateBlocked):
		code = http.StatusForbidden
	}
	writeJSON(w, code, map[string]any{
		"error":  err.Error(),
		"status": status,
	})
}
