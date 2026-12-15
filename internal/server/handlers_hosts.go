package server

import (
	"net/http"
	"reflect"
	"slices"

	"testbench/internal/store"
)

func (s *Server) handleListHosts(w http.ResponseWriter, r *http.Request) {
	hosts, err := s.store.ListHosts(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": hosts})
}

func (s *Server) handleCreateHost(w http.ResponseWriter, r *http.Request) {
	var in store.HostInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	host, err := s.store.CreateHost(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, host)
}

func (s *Server) handleUpdateHost(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in store.HostInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	prev, prevErr := s.store.GetHost(r.Context(), id)
	host, err := s.store.UpdateHost(r.Context(), id, in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if prevErr != nil || hostConnectionChanged(prev, host) {
		if s.sshMgr != nil {
			s.sshMgr.InvalidateHost(id)
		}
		if s.sftpMgr != nil {
			s.sftpMgr.InvalidateHost(id)
		}
	}
	writeJSON(w, http.StatusOK, host)
}

func hostConnectionChanged(a, b store.SSHHost) bool {
	if !equalOptString(a.FolderID, b.FolderID) {
		return true
	}
	if a.Protocol != b.Protocol ||
		a.Address != b.Address ||
		a.Port != b.Port ||
		a.Username != b.Username ||
		a.CredentialID != b.CredentialID ||
		a.KeepaliveSec != b.KeepaliveSec ||
		a.TimeoutSec != b.TimeoutSec ||
		a.DisableSFTP != b.DisableSFTP ||
		a.IgnoreFolderJumps != b.IgnoreFolderJumps {
		return true
	}
	if !slices.Equal(a.JumpHostIDs, b.JumpHostIDs) {
		return true
	}
	if !reflect.DeepEqual(a.RDPOptions, b.RDPOptions) {
		return true
	}
	if !reflect.DeepEqual(a.VNCOptions, b.VNCOptions) {
		return true
	}
	return false
}

func equalOptString(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func (s *Server) handleDeleteHost(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Stop transfers and wait for their ephemeral-key cleanup before the host
	// configuration disappears from the store.
	if s.transferMaintenance != nil {
		if err := s.transferMaintenance.CancelHostAndWait(id); err != nil {
			// Deletion was aborted before touching the store, so the host must
			// remain usable for transfers.
			s.transferMaintenance.UnblockHost(id)
			writeError(w, http.StatusServiceUnavailable, "等待遠端傳輸清理逾時，已取消刪除主機")
			return
		}
	}
	if err := s.store.DeleteHost(r.Context(), id); err != nil {
		// Deletion did not happen, so the host must remain usable for transfers.
		if s.transferMaintenance != nil {
			s.transferMaintenance.UnblockHost(id)
		}
		writeStoreError(w, err)
		return
	}
	// The host is gone. Clear the deletion block so a later backup restore may
	// legitimately reuse the same host ID.
	if s.transferMaintenance != nil {
		s.transferMaintenance.UnblockHost(id)
	}
	if s.popoutMgr != nil {
		s.popoutMgr.CloseHost(id)
	}
	if s.embedRdpMgr != nil {
		s.embedRdpMgr.CloseHostSessions(id)
	}
	if s.vncMgr != nil {
		s.vncMgr.CloseHost(id)
	}
	if s.editMgr != nil {
		s.editMgr.CloseHost(id)
	}
	if s.sftpDlMgr != nil {
		s.sftpDlMgr.CancelHost(id)
	}
	if s.transferMgr != nil {
		s.transferMgr.CancelHost(id)
	}
	if s.sftpMgr != nil {
		s.sftpMgr.InvalidateHost(id)
	}
	if s.sesMgr != nil {
		s.sesMgr.CloseHost(id)
	}
	if s.sshMgr != nil {
		s.sshMgr.InvalidateHost(id)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestHost(w http.ResponseWriter, r *http.Request) {
	if s.sshMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ssh manager unavailable")
		return
	}
	id := r.PathValue("id")
	res, err := s.sshMgr.TestConnection(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
