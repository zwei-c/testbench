package server

import (
	"net/http"
	"strings"

	"testbench/internal/crypto"
	"testbench/internal/store"
)

type credentialPayload struct {
	Name            string         `json:"name"`
	AuthType        store.AuthType `json:"auth_type"`
	Secret          string         `json:"secret"`
	KeyFilePath     *string        `json:"key_file_path"`
	Passphrase      string         `json:"passphrase"`
	ClearPassphrase bool           `json:"clear_passphrase"`
	TOTPSecret      string         `json:"totp_secret"`
	ClearTOTP       bool           `json:"clear_totp"`
}

func (s *Server) handleListCredentials(w http.ResponseWriter, r *http.Request) {
	creds, err := s.store.ListCredentials(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"credentials": creds})
}

func (s *Server) handleCreateCredential(w http.ResponseWriter, r *http.Request) {
	var in credentialPayload
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	rec, errStatus, errMsg := s.buildCredentialRecord(in, false)
	if errMsg != "" {
		writeError(w, errStatus, errMsg)
		return
	}

	cred, err := s.store.CreateCredential(r.Context(), rec)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, cred)
}

func (s *Server) handleUpdateCredential(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in credentialPayload
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	rec, errStatus, errMsg := s.buildCredentialRecord(in, true)
	if errMsg != "" {
		writeError(w, errStatus, errMsg)
		return
	}

	cred, err := s.store.UpdateCredential(r.Context(), id, rec)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if s.sshMgr != nil {
		s.sshMgr.InvalidateByCredential(id)
	}
	if s.sftpMgr != nil {
		s.sftpMgr.InvalidateAll()
	}
	writeJSON(w, http.StatusOK, cred)
}

func (s *Server) handleDeleteCredential(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteCredential(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) buildCredentialRecord(in credentialPayload, isUpdate bool) (store.CredentialRecord, int, string) {
	var keyPath *string
	if in.KeyFilePath != nil {
		trimmed := strings.TrimSpace(*in.KeyFilePath)
		if trimmed != "" {
			keyPath = &trimmed
		}
	}

	switch in.AuthType {
	case store.AuthPassword, store.AuthPrivateKey:
		if !isUpdate && in.Secret == "" {
			return store.CredentialRecord{}, http.StatusBadRequest, "secret is required for " + string(in.AuthType)
		}
	case store.AuthKeyFile:
		if keyPath == nil {
			return store.CredentialRecord{}, http.StatusBadRequest, "key_file_path is required for key_file"
		}
	default:
		return store.CredentialRecord{}, http.StatusBadRequest, "auth_type must be password, private_key, or key_file"
	}

	rec := store.CredentialRecord{
		Name:            in.Name,
		AuthType:        in.AuthType,
		KeyFilePath:     keyPath,
		KeepSecret:      isUpdate && in.Secret == "",
		KeepPassphrase:  isUpdate && in.Passphrase == "" && !in.ClearPassphrase,
		ClearPassphrase: in.ClearPassphrase,
		KeepTOTP:        isUpdate && strings.TrimSpace(in.TOTPSecret) == "" && !in.ClearTOTP,
		ClearTOTP:       in.ClearTOTP,
	}

	if in.Secret != "" && (in.AuthType == store.AuthPassword || in.AuthType == store.AuthPrivateKey) {
		if s.cipher == nil {
			return store.CredentialRecord{}, http.StatusInternalServerError, "cipher unavailable"
		}
		enc, err := s.cipher.Encrypt([]byte(in.Secret))
		if err != nil {
			return store.CredentialRecord{}, http.StatusInternalServerError, "failed to encrypt secret"
		}
		rec.SecretEncrypted = enc
	}

	if in.Passphrase != "" && !in.ClearPassphrase && (in.AuthType == store.AuthPrivateKey || in.AuthType == store.AuthKeyFile) {
		if s.cipher == nil {
			return store.CredentialRecord{}, http.StatusInternalServerError, "cipher unavailable"
		}
		enc, err := s.cipher.Encrypt([]byte(in.Passphrase))
		if err != nil {
			return store.CredentialRecord{}, http.StatusInternalServerError, "failed to encrypt passphrase"
		}
		rec.PassphraseEncrypted = enc
	}

	if trimmedTOTP := strings.TrimSpace(in.TOTPSecret); trimmedTOTP != "" && !in.ClearTOTP {
		normalized, err := crypto.NormalizeTOTPSecret(trimmedTOTP)
		if err != nil {
			return store.CredentialRecord{}, http.StatusBadRequest, "invalid TOTP secret: " + err.Error()
		}
		if s.cipher == nil {
			return store.CredentialRecord{}, http.StatusInternalServerError, "cipher unavailable"
		}
		enc, err := s.cipher.Encrypt([]byte(normalized))
		if err != nil {
			return store.CredentialRecord{}, http.StatusInternalServerError, "failed to encrypt TOTP secret"
		}
		rec.TOTPSecretEncrypted = enc
	}

	return rec, 0, ""
}
