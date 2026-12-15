package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"testbench/internal/crypto"
	"testbench/internal/store"
)

const (
	backupFormatName = "testbench-backup"
	backupVersion    = 1

	argonTime        uint32 = 3
	argonMemory      uint32 = 64 * 1024
	argonThreads     uint8  = 4
	argonKeyLen      uint32 = 32
	backupSaltBytes         = 16
	minBackupPassLen        = 6
)

type backupExportRequest struct {
	IncludeSecrets bool   `json:"include_secrets"`
	Passphrase     string `json:"passphrase"`
}

type backupImportRequest struct {
	Backup     json.RawMessage      `json:"backup"`
	Passphrase string               `json:"passphrase"`
	Mode       store.BackupMode     `json:"mode"`
	Conflict   store.BackupConflict `json:"conflict"`
}

type backupFileEnvelope struct {
	Format         string              `json:"format"`
	Version        int                 `json:"version"`
	ExportedAt     string              `json:"exported_at"`
	IncludeSecrets bool                `json:"include_secrets"`
	KDF            *backupKDFParams    `json:"kdf,omitempty"`
	CiphertextB64  string              `json:"ciphertext_b64,omitempty"`
	Data           *backupPlainPayload `json:"data,omitempty"`
}

type backupKDFParams struct {
	Algorithm string `json:"algorithm"`
	SaltB64   string `json:"salt_b64"`
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memory_kib"`
	Threads   uint8  `json:"threads"`
}

type backupPlainPayload struct {
	Folders     []store.Folder           `json:"folders"`
	Credentials []backupCredentialRecord `json:"credentials"`
	Hosts       []store.SSHHost          `json:"hosts"`
	Snippets    []store.CommandSnippet   `json:"snippets,omitempty"`
}

type backupCredentialRecord struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	AuthType    store.AuthType `json:"auth_type"`
	KeyFilePath *string        `json:"key_file_path,omitempty"`
	Secret      string         `json:"secret,omitempty"`
	Passphrase  string         `json:"passphrase,omitempty"`
	TOTPSecret  string         `json:"totp_secret,omitempty"`
}

func (s *Server) handleBackupExport(w http.ResponseWriter, r *http.Request) {
	var in backupExportRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if in.IncludeSecrets && utf8.RuneCountInString(in.Passphrase) < minBackupPassLen {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("匯出含機密備份時，加密密碼至少需 %d 個字元", minBackupPassLen))
		return
	}

	snap, err := s.store.ExportSnapshot(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}

	payload := backupPlainPayload{
		Folders:     snap.Folders,
		Credentials: make([]backupCredentialRecord, 0, len(snap.Credentials)),
		Hosts:       snap.Hosts,
	}
	// Snippet commands/descriptions are executable content and may embed
	// secrets, so they are only exported in encrypted secret backups.
	if in.IncludeSecrets {
		payload.Snippets = snap.Snippets
	}

	for _, cs := range snap.Credentials {
		rec := backupCredentialRecord{
			ID:          cs.ID,
			Name:        cs.Name,
			AuthType:    cs.AuthType,
			KeyFilePath: cs.KeyFilePath,
		}
		if in.IncludeSecrets {
			if len(cs.SecretEncrypted) > 0 {
				plain, err := s.cipher.Decrypt(cs.SecretEncrypted)
				if err != nil {
					writeError(w, http.StatusInternalServerError, fmt.Sprintf("decrypt credential %q secret failed", cs.Name))
					return
				}
				rec.Secret = string(plain)
			}
			if len(cs.PassphraseEncrypted) > 0 {
				plain, err := s.cipher.Decrypt(cs.PassphraseEncrypted)
				if err != nil {
					writeError(w, http.StatusInternalServerError, fmt.Sprintf("decrypt credential %q passphrase failed", cs.Name))
					return
				}
				rec.Passphrase = string(plain)
			}
			if len(cs.TOTPSecretEncrypted) > 0 {
				plain, err := s.cipher.Decrypt(cs.TOTPSecretEncrypted)
				if err != nil {
					writeError(w, http.StatusInternalServerError, fmt.Sprintf("decrypt credential %q TOTP secret failed", cs.Name))
					return
				}
				rec.TOTPSecret = string(plain)
			}
		}
		payload.Credentials = append(payload.Credentials, rec)
	}

	env := backupFileEnvelope{
		Format:         backupFormatName,
		Version:        backupVersion,
		ExportedAt:     time.Now().UTC().Format(time.RFC3339),
		IncludeSecrets: in.IncludeSecrets,
	}

	if in.IncludeSecrets {
		salt := make([]byte, backupSaltBytes)
		if _, err := rand.Read(salt); err != nil {
			writeError(w, http.StatusInternalServerError, "generate salt failed")
			return
		}
		derivedKey := argon2.IDKey([]byte(in.Passphrase), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
		backupCipher, err := crypto.NewCipher(derivedKey)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "init backup cipher failed")
			return
		}
		rawPayload, err := json.Marshal(payload)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "marshal backup payload failed")
			return
		}
		sealed, err := backupCipher.Encrypt(rawPayload)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "encrypt backup payload failed")
			return
		}
		env.KDF = &backupKDFParams{
			Algorithm: "argon2id",
			SaltB64:   base64.StdEncoding.EncodeToString(salt),
			Time:      argonTime,
			MemoryKiB: argonMemory,
			Threads:   argonThreads,
		}
		env.CiphertextB64 = base64.StdEncoding.EncodeToString(sealed)
	} else {
		env.Data = &payload
	}

	writeJSON(w, http.StatusOK, env)
}

func (s *Server) handleBackupImport(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<20))
	dec.DisallowUnknownFields()
	var in backupImportRequest
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body: trailing JSON tokens")
		return
	}
	if len(in.Backup) == 0 {
		writeError(w, http.StatusBadRequest, "備份檔內容不可為空")
		return
	}

	var env backupFileEnvelope
	if err := json.Unmarshal(in.Backup, &env); err != nil {
		writeError(w, http.StatusBadRequest, "備份檔 JSON 格式錯誤: "+err.Error())
		return
	}
	if env.Format != backupFormatName || env.Version != backupVersion {
		writeError(w, http.StatusBadRequest, "不支援的備份檔格式或版本")
		return
	}

	var payload backupPlainPayload
	if env.IncludeSecrets {
		if in.Passphrase == "" {
			writeError(w, http.StatusBadRequest, "此備份檔已加密，請輸入解密密碼")
			return
		}
		if env.KDF == nil || env.KDF.Algorithm != "argon2id" || env.CiphertextB64 == "" {
			writeError(w, http.StatusBadRequest, "加密備份檔缺少金鑰參數或密文")
			return
		}
		if env.KDF.Time == 0 || env.KDF.Time > 10 || env.KDF.MemoryKiB == 0 || env.KDF.MemoryKiB > 256*1024 || env.KDF.Threads == 0 || env.KDF.Threads > 8 {
			writeError(w, http.StatusBadRequest, "備份檔 KDF 參數超出安全範圍")
			return
		}

		salt, err := base64.StdEncoding.DecodeString(env.KDF.SaltB64)
		if err != nil || len(salt) < 8 {
			writeError(w, http.StatusBadRequest, "備份檔 salt 格式錯誤")
			return
		}
		sealed, err := base64.StdEncoding.DecodeString(env.CiphertextB64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "備份檔密文編碼錯誤")
			return
		}

		derivedKey := argon2.IDKey([]byte(in.Passphrase), salt, env.KDF.Time, env.KDF.MemoryKiB, env.KDF.Threads, argonKeyLen)
		backupCipher, err := crypto.NewCipher(derivedKey)
		if err != nil {
			writeError(w, http.StatusBadRequest, "初始化解密器失敗")
			return
		}
		rawPayload, err := backupCipher.Decrypt(sealed)
		if err != nil {
			writeError(w, http.StatusBadRequest, "解密失敗，請確認密碼是否正確或檔案是否損壞")
			return
		}
		if err := json.Unmarshal(rawPayload, &payload); err != nil {
			writeError(w, http.StatusBadRequest, "備份檔內部資料損壞")
			return
		}
	} else {
		if env.Data == nil {
			writeError(w, http.StatusBadRequest, "備份檔缺少設定資料 (data)")
			return
		}
		payload = *env.Data
	}

	importData := store.ImportSnapshotData{
		IncludeSecrets: env.IncludeSecrets,
		Folders:        payload.Folders,
		Credentials:    make([]store.ImportCredentialItem, 0, len(payload.Credentials)),
		Hosts:          payload.Hosts,
	}
	// Structural backups must never carry executable snippets or secret
	// material, even if a crafted payload includes them.
	if env.IncludeSecrets {
		importData.Snippets = payload.Snippets
	}

	for _, c := range payload.Credentials {
		item := store.ImportCredentialItem{
			ID:          c.ID,
			Name:        c.Name,
			AuthType:    c.AuthType,
			KeyFilePath: c.KeyFilePath,
		}
		if env.IncludeSecrets {
			if c.Secret != "" && (c.AuthType == store.AuthPassword || c.AuthType == store.AuthPrivateKey) {
				enc, err := s.cipher.Encrypt([]byte(c.Secret))
				if err != nil {
					writeError(w, http.StatusInternalServerError, "re-encrypt secret failed")
					return
				}
				item.SecretEncrypted = enc
				item.HasSecretMaterial = true
			}
			if c.Passphrase != "" && (c.AuthType == store.AuthPrivateKey || c.AuthType == store.AuthKeyFile) {
				enc, err := s.cipher.Encrypt([]byte(c.Passphrase))
				if err != nil {
					writeError(w, http.StatusInternalServerError, "re-encrypt passphrase failed")
					return
				}
				item.PassphraseEncrypted = enc
				item.HasSecretMaterial = true
			}
			if trimmedTOTP := strings.TrimSpace(c.TOTPSecret); trimmedTOTP != "" {
				normalized, err := crypto.NormalizeTOTPSecret(trimmedTOTP)
				if err != nil {
					writeError(w, http.StatusBadRequest, fmt.Sprintf("憑證 %q 的 TOTP 金鑰格式無效: %v", c.Name, err))
					return
				}
				enc, err := s.cipher.Encrypt([]byte(normalized))
				if err != nil {
					writeError(w, http.StatusInternalServerError, "re-encrypt TOTP secret failed")
					return
				}
				item.TOTPSecretEncrypted = enc
				item.HasSecretMaterial = true
			}
		}
		importData.Credentials = append(importData.Credentials, item)
	}

	// Replace/overwrite imports may delete or rewrite host connection settings.
	// Atomically pause admission and cancel transfers so no new task can slip
	// in between the wait and the store import. The resume closure releases
	// exactly this maintenance scope, including on error paths.
	if in.Mode == store.BackupModeReplace || in.Conflict == store.BackupConflictOverwrite {
		if s.transferMaintenance != nil {
			resume, err := s.transferMaintenance.PauseAndCancelAll()
			if err != nil {
				resume()
				writeError(w, http.StatusServiceUnavailable, "等待遠端傳輸清理逾時，已取消匯入")
				return
			}
			defer resume()
		}
	}

	summary, err := s.store.ImportSnapshot(r.Context(), importData, in.Mode, in.Conflict)
	if err != nil {
		if errors.Is(err, store.ErrInvalid) || errors.Is(err, store.ErrConflict) {
			writeStoreError(w, err)
			return
		}
		writeError(w, http.StatusInternalServerError, "匯入設定失敗: "+err.Error())
		return
	}

	if in.Mode == store.BackupModeReplace || in.Conflict == store.BackupConflictOverwrite {
		if s.popoutMgr != nil {
			s.popoutMgr.CloseAll()
		}
		if s.embedRdpMgr != nil {
			s.embedRdpMgr.CloseAll()
		}
		if s.vncMgr != nil {
			s.vncMgr.CloseAll()
		}
		if s.editMgr != nil {
			s.editMgr.CloseAllSessions()
		}
		if s.sftpDlMgr != nil {
			s.sftpDlMgr.Reset()
		}
		if s.transferMaintenance != nil {
			// Clear task history only. The deferred resume owns admission and
			// runs after the remaining subsystem teardown below.
			s.transferMaintenance.Reset()
		}
		if s.sftpMgr != nil {
			s.sftpMgr.InvalidateAll()
		}
		if s.sesMgr != nil {
			s.sesMgr.CloseAll()
		}
		if s.sshMgr != nil {
			s.sshMgr.CloseAll()
		}
	}

	s.broadcastSnippets(r.Context())
	writeJSON(w, http.StatusOK, summary)
}
