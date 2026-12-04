package server

import (
	"encoding/json"
	"net/http"
)

type settingsPayload struct {
	Settings map[string]json.RawMessage `json:"settings"`
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetAppSettings(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settingsPayload{Settings: settings})
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var req settingsPayload
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Settings == nil {
		writeError(w, http.StatusBadRequest, "settings field is required")
		return
	}
	if len(req.Settings) > 64 {
		writeError(w, http.StatusBadRequest, "too many settings entries in a single request")
		return
	}
	if err := s.store.UpsertAppSettings(r.Context(), req.Settings); err != nil {
		writeStoreError(w, err)
		return
	}
	updated, err := s.store.GetAppSettings(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settingsPayload{Settings: updated})
}
