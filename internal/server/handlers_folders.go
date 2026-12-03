package server

import (
	"net/http"

	"testbench/internal/store"
)

func (s *Server) handleListFolders(w http.ResponseWriter, r *http.Request) {
	folders, err := s.store.ListFolders(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

func (s *Server) handleCreateFolder(w http.ResponseWriter, r *http.Request) {
	var in store.FolderInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	folder, err := s.store.CreateFolder(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, folder)
}

func (s *Server) handleUpdateFolder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in store.FolderInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	folder, err := s.store.UpdateFolder(r.Context(), id, in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if affectedHosts, err := s.store.ListHostIDsInFolderSubtree(r.Context(), id); err == nil {
		s.invalidateHosts(affectedHosts)
	}
	writeJSON(w, http.StatusOK, folder)
}

func (s *Server) handleDeleteFolder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	affectedHosts, _ := s.store.ListHostIDsInFolderSubtree(r.Context(), id)
	if err := s.store.DeleteFolder(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	s.invalidateHosts(affectedHosts)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) invalidateHosts(hostIDs []string) {
	for _, hostID := range hostIDs {
		if s.sshMgr != nil {
			s.sshMgr.InvalidateHost(hostID)
		}
		if s.sftpMgr != nil {
			s.sftpMgr.InvalidateHost(hostID)
		}
	}
}
