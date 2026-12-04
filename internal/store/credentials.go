package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// CredentialRecord holds encrypted credential payloads ready for persistence.
type CredentialRecord struct {
	Name                string
	AuthType            AuthType
	SecretEncrypted     []byte
	KeyFilePath         *string
	PassphraseEncrypted []byte
	TOTPSecretEncrypted []byte
	KeepSecret          bool
	KeepPassphrase      bool
	ClearPassphrase     bool
	KeepTOTP            bool
	ClearTOTP           bool
}

// ListCredentials returns safe credential metadata (never returns secret or passphrase bytes).
func (s *Store) ListCredentials(ctx context.Context) ([]Credential, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, auth_type, key_file_path,
		       (secret_encrypted IS NOT NULL AND length(secret_encrypted) > 0) AS has_secret,
		       (passphrase_encrypted IS NOT NULL AND length(passphrase_encrypted) > 0) AS has_passphrase,
		       (totp_secret_encrypted IS NOT NULL AND length(totp_secret_encrypted) > 0) AS has_totp,
		       created_at, updated_at
		FROM credentials
		ORDER BY name ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list credentials: %w", err)
	}
	defer rows.Close()

	creds := make([]Credential, 0)
	for rows.Next() {
		var c Credential
		var keyPath sql.NullString
		var hasSecret, hasPass, hasTOTP int
		if err := rows.Scan(
			&c.ID, &c.Name, &c.AuthType, &keyPath,
			&hasSecret, &hasPass, &hasTOTP, &c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan credential: %w", err)
		}
		if keyPath.Valid {
			p := keyPath.String
			c.KeyFilePath = &p
		}
		c.HasSecret = hasSecret != 0
		c.HasPassphrase = hasPass != 0
		c.HasTOTP = hasTOTP != 0
		creds = append(creds, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate credentials: %w", err)
	}
	return creds, nil
}

// CreateCredential persists a new encrypted credential and returns its safe DTO.
func (s *Store) CreateCredential(ctx context.Context, rec CredentialRecord) (Credential, error) {
	name := strings.TrimSpace(rec.Name)
	if name == "" {
		return Credential{}, fmt.Errorf("%w: credential name is required", ErrInvalid)
	}
	if !isValidAuthType(rec.AuthType) {
		return Credential{}, fmt.Errorf("%w: invalid auth_type %q", ErrInvalid, rec.AuthType)
	}

	now := nowUTC()
	id := uuid.NewString()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO credentials (
			id, name, auth_type, secret_encrypted, key_file_path, passphrase_encrypted, totp_secret_encrypted, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, name, string(rec.AuthType), nullableBytes(rec.SecretEncrypted), nullableString(rec.KeyFilePath), nullableBytes(rec.PassphraseEncrypted), nullableBytes(rec.TOTPSecretEncrypted), now, now)
	if err != nil {
		return Credential{}, classifySQLiteErr(err, ErrInvalid)
	}
	return s.GetCredential(ctx, id)
}

// GetCredential returns safe credential metadata by ID.
func (s *Store) GetCredential(ctx context.Context, id string) (Credential, error) {
	return getCredential(ctx, s.db, id)
}

func getCredential(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (Credential, error) {
	var c Credential
	var keyPath sql.NullString
	var hasSecret, hasPass, hasTOTP int
	err := q.QueryRowContext(ctx, `
		SELECT id, name, auth_type, key_file_path,
		       (secret_encrypted IS NOT NULL AND length(secret_encrypted) > 0) AS has_secret,
		       (passphrase_encrypted IS NOT NULL AND length(passphrase_encrypted) > 0) AS has_passphrase,
		       (totp_secret_encrypted IS NOT NULL AND length(totp_secret_encrypted) > 0) AS has_totp,
		       created_at, updated_at
		FROM credentials WHERE id = ?
	`, id).Scan(&c.ID, &c.Name, &c.AuthType, &keyPath, &hasSecret, &hasPass, &hasTOTP, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Credential{}, ErrNotFound
		}
		return Credential{}, err
	}
	if keyPath.Valid {
		p := keyPath.String
		c.KeyFilePath = &p
	}
	c.HasSecret = hasSecret != 0
	c.HasPassphrase = hasPass != 0
	c.HasTOTP = hasTOTP != 0
	return c, nil
}

// GetCredentialSecret returns encrypted blobs for internal SSH dialing only.
func (s *Store) GetCredentialSecret(ctx context.Context, id string) (CredentialSecret, error) {
	return getCredentialSecret(ctx, s.db, id)
}

func getCredentialSecret(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) (CredentialSecret, error) {
	var cs CredentialSecret
	var keyPath sql.NullString
	err := q.QueryRowContext(ctx, `
		SELECT id, name, auth_type, secret_encrypted, key_file_path, passphrase_encrypted, totp_secret_encrypted
		FROM credentials WHERE id = ?
	`, id).Scan(&cs.ID, &cs.Name, &cs.AuthType, &cs.SecretEncrypted, &keyPath, &cs.PassphraseEncrypted, &cs.TOTPSecretEncrypted)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return CredentialSecret{}, ErrNotFound
		}
		return CredentialSecret{}, err
	}
	if keyPath.Valid {
		p := keyPath.String
		cs.KeyFilePath = &p
	}
	return cs, nil
}

// UpdateCredential updates credential fields, preserving existing encrypted blobs when omitted.
func (s *Store) UpdateCredential(ctx context.Context, id string, rec CredentialRecord) (Credential, error) {
	name := strings.TrimSpace(rec.Name)
	if name == "" {
		return Credential{}, fmt.Errorf("%w: credential name is required", ErrInvalid)
	}
	if !isValidAuthType(rec.AuthType) {
		return Credential{}, fmt.Errorf("%w: invalid auth_type %q", ErrInvalid, rec.AuthType)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Credential{}, err
	}
	defer tx.Rollback()

	existing, err := getCredentialSecret(ctx, tx, id)
	if err != nil {
		return Credential{}, err
	}

	if rec.AuthType != AuthPassword {
		var used int
		err := tx.QueryRowContext(ctx, `
			SELECT 1 FROM ssh_hosts
			WHERE (credential_id = ? AND protocol = ?) OR vnc_credential_id = ?
			LIMIT 1
		`, id, string(ProtocolRDP), id).Scan(&used)
		if err == nil {
			return Credential{}, fmt.Errorf("%w: credential is referenced by an RDP or VNC host and must remain password auth_type", ErrInvalid)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Credential{}, err
		}
	}

	secretBlob := rec.SecretEncrypted
	if rec.KeepSecret {
		if existing.AuthType != rec.AuthType && (rec.AuthType == AuthPassword || rec.AuthType == AuthPrivateKey) {
			return Credential{}, fmt.Errorf("%w: secret is required when switching auth_type to %s", ErrInvalid, rec.AuthType)
		}
		secretBlob = existing.SecretEncrypted
	}
	if (rec.AuthType == AuthPassword || rec.AuthType == AuthPrivateKey) && len(secretBlob) == 0 {
		return Credential{}, fmt.Errorf("%w: secret is required for %s", ErrInvalid, rec.AuthType)
	}
	if rec.AuthType == AuthKeyFile {
		secretBlob = nil
	}

	passBlob := rec.PassphraseEncrypted
	if rec.ClearPassphrase || rec.AuthType == AuthPassword {
		passBlob = nil
	} else if rec.KeepPassphrase {
		passBlob = existing.PassphraseEncrypted
	}

	keyPath := rec.KeyFilePath
	if rec.AuthType != AuthKeyFile {
		keyPath = nil
	}

	totpBlob := rec.TOTPSecretEncrypted
	if rec.ClearTOTP {
		totpBlob = nil
	} else if rec.KeepTOTP {
		totpBlob = existing.TOTPSecretEncrypted
	}

	now := nowUTC()
	_, err = tx.ExecContext(ctx, `
		UPDATE credentials
		SET name = ?, auth_type = ?, secret_encrypted = ?, key_file_path = ?, passphrase_encrypted = ?, totp_secret_encrypted = ?, updated_at = ?
		WHERE id = ?
	`, name, string(rec.AuthType), nullableBytes(secretBlob), nullableString(keyPath), nullableBytes(passBlob), nullableBytes(totpBlob), now, id)
	if err != nil {
		return Credential{}, classifySQLiteErr(err, ErrInvalid)
	}

	updated, err := getCredential(ctx, tx, id)
	if err != nil {
		return Credential{}, err
	}
	if err := tx.Commit(); err != nil {
		return Credential{}, err
	}
	return updated, nil
}

// DeleteCredential deletes a credential, returning ErrConflict if still referenced by any host.
func (s *Store) DeleteCredential(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM credentials WHERE id = ?`, id)
	if err != nil {
		if errors.Is(classifySQLiteErr(err, ErrConflict), ErrConflict) {
			return fmt.Errorf("%w: credential is in use by one or more hosts", ErrConflict)
		}
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func isValidAuthType(t AuthType) bool {
	return t == AuthPassword || t == AuthPrivateKey || t == AuthKeyFile
}

func nullableBytes(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b
}
