package desktop

import (
	"context"
	"net/http"
	"strings"

	"testbench/internal/crypto"
	"testbench/internal/store"
)

// CredentialInput is the frontend-facing credential mutation payload.
type CredentialInput struct {
	Name            string         `json:"name"`
	AuthType        store.AuthType `json:"auth_type"`
	Secret          string         `json:"secret"`
	KeyFilePath     *string        `json:"key_file_path"`
	Passphrase      string         `json:"passphrase"`
	ClearPassphrase bool           `json:"clear_passphrase"`
	TOTPSecret      string         `json:"totp_secret"`
	ClearTOTP       bool           `json:"clear_totp"`
}

// CredentialsService exposes encrypted credential metadata CRUD.
type CredentialsService struct {
	deps *Deps
}

func NewCredentialsService(deps *Deps) *CredentialsService {
	return &CredentialsService{deps: deps}
}

func (s *CredentialsService) ListCredentials(ctx context.Context) ([]store.Credential, error) {
	creds, err := s.deps.Store.ListCredentials(ctx)
	if err != nil {
		return nil, StoreError(err)
	}
	return creds, nil
}

func (s *CredentialsService) CreateCredential(ctx context.Context, in CredentialInput) (store.Credential, error) {
	rec, err := s.buildCredentialRecord(in, false)
	if err != nil {
		return store.Credential{}, err
	}
	cred, err := s.deps.Store.CreateCredential(ctx, rec)
	if err != nil {
		return store.Credential{}, StoreError(err)
	}
	return cred, nil
}

func (s *CredentialsService) UpdateCredential(ctx context.Context, id string, in CredentialInput) (store.Credential, error) {
	rec, err := s.buildCredentialRecord(in, true)
	if err != nil {
		return store.Credential{}, err
	}
	cred, err := s.deps.Store.UpdateCredential(ctx, id, rec)
	if err != nil {
		return store.Credential{}, StoreError(err)
	}
	if s.deps.SSH != nil {
		s.deps.SSH.InvalidateByCredential(id)
	}
	if s.deps.SFTP != nil {
		s.deps.SFTP.InvalidateAll()
	}
	return cred, nil
}

func (s *CredentialsService) DeleteCredential(ctx context.Context, id string) error {
	if err := s.deps.Store.DeleteCredential(ctx, id); err != nil {
		return StoreError(err)
	}
	return nil
}

func (s *CredentialsService) buildCredentialRecord(in CredentialInput, isUpdate bool) (store.CredentialRecord, error) {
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
			return store.CredentialRecord{}, NewError(http.StatusBadRequest, "secret is required for "+string(in.AuthType))
		}
	case store.AuthKeyFile:
		if keyPath == nil {
			return store.CredentialRecord{}, NewError(http.StatusBadRequest, "key_file_path is required for key_file")
		}
	default:
		return store.CredentialRecord{}, NewError(http.StatusBadRequest, "auth_type must be password, private_key, or key_file")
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
		if s.deps.Cipher == nil {
			return store.CredentialRecord{}, NewError(http.StatusInternalServerError, "cipher unavailable")
		}
		enc, err := s.deps.Cipher.Encrypt([]byte(in.Secret))
		if err != nil {
			return store.CredentialRecord{}, NewError(http.StatusInternalServerError, "failed to encrypt secret")
		}
		rec.SecretEncrypted = enc
	}

	if in.Passphrase != "" && !in.ClearPassphrase && (in.AuthType == store.AuthPrivateKey || in.AuthType == store.AuthKeyFile) {
		if s.deps.Cipher == nil {
			return store.CredentialRecord{}, NewError(http.StatusInternalServerError, "cipher unavailable")
		}
		enc, err := s.deps.Cipher.Encrypt([]byte(in.Passphrase))
		if err != nil {
			return store.CredentialRecord{}, NewError(http.StatusInternalServerError, "failed to encrypt passphrase")
		}
		rec.PassphraseEncrypted = enc
	}

	if trimmedTOTP := strings.TrimSpace(in.TOTPSecret); trimmedTOTP != "" && !in.ClearTOTP {
		normalized, err := crypto.NormalizeTOTPSecret(trimmedTOTP)
		if err != nil {
			return store.CredentialRecord{}, NewError(http.StatusBadRequest, "invalid TOTP secret: "+err.Error())
		}
		if s.deps.Cipher == nil {
			return store.CredentialRecord{}, NewError(http.StatusInternalServerError, "cipher unavailable")
		}
		enc, err := s.deps.Cipher.Encrypt([]byte(normalized))
		if err != nil {
			return store.CredentialRecord{}, NewError(http.StatusInternalServerError, "failed to encrypt TOTP secret")
		}
		rec.TOTPSecretEncrypted = enc
	}

	return rec, nil
}
