package desktop

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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

type BackupExportRequest struct {
	IncludeSecrets bool   `json:"include_secrets"`
	Passphrase     string `json:"passphrase"`
}

type BackupImportRequest struct {
	Backup     json.RawMessage      `json:"backup"`
	Passphrase string               `json:"passphrase"`
	Mode       store.BackupMode     `json:"mode"`
	Conflict   store.BackupConflict `json:"conflict"`
}

type BackupKDFParams struct {
	Algorithm string `json:"algorithm"`
	SaltB64   string `json:"salt_b64"`
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memory_kib"`
	Threads   uint8  `json:"threads"`
}

type BackupPlainPayload struct {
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

type BackupFileEnvelope struct {
	Format         string              `json:"format"`
	Version        int                 `json:"version"`
	ExportedAt     string              `json:"exported_at"`
	IncludeSecrets bool                `json:"include_secrets"`
	KDF            *BackupKDFParams    `json:"kdf,omitempty"`
	CiphertextB64  string              `json:"ciphertext_b64,omitempty"`
	Data           *BackupPlainPayload `json:"data,omitempty"`
}

// BackupService exposes backup export/import with the existing encryption
// contract. The transport is a Wails v3 service method instead of REST.
type BackupService struct {
	deps *Deps
}

func NewBackupService(deps *Deps) *BackupService {
	return &BackupService{deps: deps}
}

func (s *BackupService) Export(ctx context.Context, in BackupExportRequest) (BackupFileEnvelope, error) {
	if in.IncludeSecrets && utf8.RuneCountInString(in.Passphrase) < minBackupPassLen {
		return BackupFileEnvelope{}, NewError(http.StatusBadRequest, fmt.Sprintf("匯出含機密備份時，加密密碼至少需 %d 個字元", minBackupPassLen))
	}
	snap, err := s.deps.Store.ExportSnapshot(ctx)
	if err != nil {
		return BackupFileEnvelope{}, StoreError(err)
	}
	payload := BackupPlainPayload{
		Folders:     snap.Folders,
		Credentials: make([]backupCredentialRecord, 0, len(snap.Credentials)),
		Hosts:       snap.Hosts,
	}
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
				plain, err := s.deps.Cipher.Decrypt(cs.SecretEncrypted)
				if err != nil {
					return BackupFileEnvelope{}, NewError(http.StatusInternalServerError, fmt.Sprintf("decrypt credential %q secret failed", cs.Name))
				}
				rec.Secret = string(plain)
			}
			if len(cs.PassphraseEncrypted) > 0 {
				plain, err := s.deps.Cipher.Decrypt(cs.PassphraseEncrypted)
				if err != nil {
					return BackupFileEnvelope{}, NewError(http.StatusInternalServerError, fmt.Sprintf("decrypt credential %q passphrase failed", cs.Name))
				}
				rec.Passphrase = string(plain)
			}
			if len(cs.TOTPSecretEncrypted) > 0 {
				plain, err := s.deps.Cipher.Decrypt(cs.TOTPSecretEncrypted)
				if err != nil {
					return BackupFileEnvelope{}, NewError(http.StatusInternalServerError, fmt.Sprintf("decrypt credential %q TOTP secret failed", cs.Name))
				}
				rec.TOTPSecret = string(plain)
			}
		}
		payload.Credentials = append(payload.Credentials, rec)
	}
	env := BackupFileEnvelope{
		Format:         backupFormatName,
		Version:        backupVersion,
		ExportedAt:     time.Now().UTC().Format(time.RFC3339),
		IncludeSecrets: in.IncludeSecrets,
	}
	if in.IncludeSecrets {
		salt := make([]byte, backupSaltBytes)
		if _, err := rand.Read(salt); err != nil {
			return BackupFileEnvelope{}, NewError(http.StatusInternalServerError, "generate salt failed")
		}
		derivedKey := argon2.IDKey([]byte(in.Passphrase), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
		backupCipher, err := crypto.NewCipher(derivedKey)
		if err != nil {
			return BackupFileEnvelope{}, NewError(http.StatusInternalServerError, "init backup cipher failed")
		}
		rawPayload, err := json.Marshal(payload)
		if err != nil {
			return BackupFileEnvelope{}, NewError(http.StatusInternalServerError, "marshal backup payload failed")
		}
		sealed, err := backupCipher.Encrypt(rawPayload)
		if err != nil {
			return BackupFileEnvelope{}, NewError(http.StatusInternalServerError, "encrypt backup payload failed")
		}
		env.KDF = &BackupKDFParams{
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
	return env, nil
}

func (s *BackupService) Import(ctx context.Context, in BackupImportRequest) (store.ImportSummary, error) {
	if len(in.Backup) == 0 {
		return store.ImportSummary{}, NewError(http.StatusBadRequest, "備份檔內容不可為空")
	}
	var env BackupFileEnvelope
	if err := json.Unmarshal(in.Backup, &env); err != nil {
		return store.ImportSummary{}, NewError(http.StatusBadRequest, "備份檔 JSON 格式錯誤: "+err.Error())
	}
	if env.Format != backupFormatName || env.Version != backupVersion {
		return store.ImportSummary{}, NewError(http.StatusBadRequest, "不支援的備份檔格式或版本")
	}
	var payload BackupPlainPayload
	if env.IncludeSecrets {
		if in.Passphrase == "" {
			return store.ImportSummary{}, NewError(http.StatusBadRequest, "此備份檔已加密，請輸入解密密碼")
		}
		if env.KDF == nil || env.KDF.Algorithm != "argon2id" || env.CiphertextB64 == "" {
			return store.ImportSummary{}, NewError(http.StatusBadRequest, "加密備份檔缺少金鑰參數或密文")
		}
		if env.KDF.Time == 0 || env.KDF.Time > 10 || env.KDF.MemoryKiB == 0 || env.KDF.MemoryKiB > 256*1024 || env.KDF.Threads == 0 || env.KDF.Threads > 8 {
			return store.ImportSummary{}, NewError(http.StatusBadRequest, "備份檔 KDF 參數超出安全範圍")
		}
		salt, err := base64.StdEncoding.DecodeString(env.KDF.SaltB64)
		if err != nil || len(salt) < 8 {
			return store.ImportSummary{}, NewError(http.StatusBadRequest, "備份檔 salt 格式錯誤")
		}
		sealed, err := base64.StdEncoding.DecodeString(env.CiphertextB64)
		if err != nil {
			return store.ImportSummary{}, NewError(http.StatusBadRequest, "備份檔密文編碼錯誤")
		}
		derivedKey := argon2.IDKey([]byte(in.Passphrase), salt, env.KDF.Time, env.KDF.MemoryKiB, env.KDF.Threads, argonKeyLen)
		backupCipher, err := crypto.NewCipher(derivedKey)
		if err != nil {
			return store.ImportSummary{}, NewError(http.StatusBadRequest, "初始化解密器失敗")
		}
		rawPayload, err := backupCipher.Decrypt(sealed)
		if err != nil {
			return store.ImportSummary{}, NewError(http.StatusBadRequest, "解密失敗，請確認密碼是否正確或檔案是否損壞")
		}
		if err := json.Unmarshal(rawPayload, &payload); err != nil {
			return store.ImportSummary{}, NewError(http.StatusBadRequest, "備份檔內部資料損壞")
		}
	} else {
		if env.Data == nil {
			return store.ImportSummary{}, NewError(http.StatusBadRequest, "備份檔缺少設定資料 (data)")
		}
		payload = *env.Data
	}

	importData := store.ImportSnapshotData{
		IncludeSecrets: env.IncludeSecrets,
		Folders:        payload.Folders,
		Credentials:    make([]store.ImportCredentialItem, 0, len(payload.Credentials)),
		Hosts:          payload.Hosts,
	}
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
				enc, err := s.deps.Cipher.Encrypt([]byte(c.Secret))
				if err != nil {
					return store.ImportSummary{}, NewError(http.StatusInternalServerError, "re-encrypt secret failed")
				}
				item.SecretEncrypted = enc
				item.HasSecretMaterial = true
			}
			if c.Passphrase != "" && (c.AuthType == store.AuthPrivateKey || c.AuthType == store.AuthKeyFile) {
				enc, err := s.deps.Cipher.Encrypt([]byte(c.Passphrase))
				if err != nil {
					return store.ImportSummary{}, NewError(http.StatusInternalServerError, "re-encrypt passphrase failed")
				}
				item.PassphraseEncrypted = enc
				item.HasSecretMaterial = true
			}
			if trimmedTOTP := strings.TrimSpace(c.TOTPSecret); trimmedTOTP != "" {
				normalized, err := crypto.NormalizeTOTPSecret(trimmedTOTP)
				if err != nil {
					return store.ImportSummary{}, NewError(http.StatusBadRequest, fmt.Sprintf("憑證 %q 的 TOTP 金鑰格式無效: %v", c.Name, err))
				}
				enc, err := s.deps.Cipher.Encrypt([]byte(normalized))
				if err != nil {
					return store.ImportSummary{}, NewError(http.StatusInternalServerError, "re-encrypt TOTP secret failed")
				}
				item.TOTPSecretEncrypted = enc
				item.HasSecretMaterial = true
			}
		}
		importData.Credentials = append(importData.Credentials, item)
	}

	if in.Mode == store.BackupModeReplace || in.Conflict == store.BackupConflictOverwrite {
		if s.deps.Transfers != nil {
			resume, err := s.deps.Transfers.PauseAndCancelAll()
			if err != nil {
				resume()
				return store.ImportSummary{}, NewError(http.StatusServiceUnavailable, "等待遠端傳輸清理逾時，已取消匯入")
			}
			defer resume()
		}
	}

	summary, err := s.deps.Store.ImportSnapshot(ctx, importData, in.Mode, in.Conflict)
	if err != nil {
		if errors.Is(err, store.ErrInvalid) || errors.Is(err, store.ErrConflict) {
			return store.ImportSummary{}, StoreError(err)
		}
		return store.ImportSummary{}, NewError(http.StatusInternalServerError, "匯入設定失敗: "+err.Error())
	}

	if in.Mode == store.BackupModeReplace || in.Conflict == store.BackupConflictOverwrite {
		if s.deps.Popout != nil {
			s.deps.Popout.CloseAll()
		}
		if s.deps.RDP != nil {
			s.deps.RDP.CloseAll()
		}
		if s.deps.VNC != nil {
			s.deps.VNC.CloseAll()
		}
		if s.deps.Edit != nil {
			s.deps.Edit.CloseAllSessions()
		}
		if s.deps.Downloads != nil {
			s.deps.Downloads.Reset()
		}
		if s.deps.Transfers != nil {
			s.deps.Transfers.Reset()
		}
		if s.deps.SFTP != nil {
			s.deps.SFTP.InvalidateAll()
		}
		if s.deps.Sessions != nil {
			s.deps.Sessions.CloseAll()
		}
		if s.deps.SSH != nil {
			s.deps.SSH.CloseAll()
		}
	}

	s.deps.emit("snippets", "snapshot", map[string]any{"snippets": s.snippetsForEvent(ctx)})
	return summary, nil
}

func (s *BackupService) snippetsForEvent(ctx context.Context) []store.CommandSnippet {
	list, err := s.deps.Store.ListSnippets(ctx)
	if err != nil || list == nil {
		return []store.CommandSnippet{}
	}
	return list
}
