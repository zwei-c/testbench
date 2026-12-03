package server

import (
	"encoding/json"
	"net/http"
	"time"

	"testbench/internal/ssh"
)

type respondAuthChallengeRequest struct {
	Answers []string `json:"answers"`
	Cancel  bool     `json:"cancel"`
}

func (s *Server) handleListAuthChallenges(w http.ResponseWriter, r *http.Request) {
	list := make([]ssh.AuthChallenge, 0)
	if s.sshMgr != nil {
		list = s.sshMgr.Challenges().ListPending()
	}
	writeJSON(w, http.StatusOK, map[string]any{"challenges": list})
}

func (s *Server) handleStreamAuthChallenges(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sendSnapshot := func(list []ssh.AuthChallenge) bool {
		if list == nil {
			list = []ssh.AuthChallenge{}
		}
		payload, err := json.Marshal(map[string]any{"challenges": list})
		if err != nil {
			return false
		}
		if _, err := w.Write([]byte("event: challenges\ndata: ")); err != nil {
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

	if s.sshMgr == nil {
		_ = sendSnapshot(nil)
		return
	}

	mgr := s.sshMgr.Challenges()
	ch, unsubscribe := mgr.Subscribe()
	defer unsubscribe()

	if !sendSnapshot(mgr.ListPending()) {
		return
	}

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case list, open := <-ch:
			if !open {
				return
			}
			if !sendSnapshot(list) {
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

func (s *Server) handleRespondAuthChallenge(w http.ResponseWriter, r *http.Request) {
	if s.sshMgr == nil {
		writeError(w, http.StatusNotFound, "ssh manager unavailable")
		return
	}

	id := r.PathValue("id")
	var in respondAuthChallengeRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	if err := s.sshMgr.Challenges().Respond(id, in.Answers, in.Cancel); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
