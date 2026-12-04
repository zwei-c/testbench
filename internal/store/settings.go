package store

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	maxSettingKeyLength   = 128
	maxSettingValueLength = 64 * 1024
)

// GetAppSettings returns all persisted application settings keyed by setting name.
func (s *Store) GetAppSettings(ctx context.Context) (map[string]json.RawMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM app_settings ORDER BY key ASC;`)
	if err != nil {
		return nil, fmt.Errorf("query app_settings: %w", err)
	}
	defer rows.Close()

	out := make(map[string]json.RawMessage)
	for rows.Next() {
		var key, rawVal string
		if err := rows.Scan(&key, &rawVal); err != nil {
			return nil, fmt.Errorf("scan app_settings row: %w", err)
		}
		if !json.Valid([]byte(rawVal)) {
			continue
		}
		out[key] = json.RawMessage(rawVal)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate app_settings rows: %w", err)
	}
	return out, nil
}

// UpsertAppSettings validates and atomically persists one or more application settings.
func (s *Store) UpsertAppSettings(ctx context.Context, entries map[string]json.RawMessage) error {
	if len(entries) == 0 {
		return nil
	}

	normalized := make(map[string]string, len(entries))
	for rawKey, rawVal := range entries {
		key := strings.TrimSpace(rawKey)
		if key == "" || len(key) > maxSettingKeyLength {
			return fmt.Errorf("%w: setting key must be 1..%d characters", ErrInvalid, maxSettingKeyLength)
		}
		trimmedVal := bytes.TrimSpace(rawVal)
		if len(trimmedVal) == 0 || len(trimmedVal) > maxSettingValueLength {
			return fmt.Errorf("%w: setting %q value must be 1..%d bytes", ErrInvalid, key, maxSettingValueLength)
		}
		if !json.Valid(trimmedVal) {
			return fmt.Errorf("%w: setting %q contains invalid JSON", ErrInvalid, key)
		}
		var compacted bytes.Buffer
		if err := json.Compact(&compacted, trimmedVal); err != nil {
			return fmt.Errorf("%w: compact setting %q JSON: %v", ErrInvalid, key, err)
		}
		normalized[key] = compacted.String()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin app_settings tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := nowUTC()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO app_settings (key, value, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			value = excluded.value,
			updated_at = excluded.updated_at;
	`)
	if err != nil {
		return fmt.Errorf("prepare app_settings upsert: %w", err)
	}
	defer stmt.Close()

	for key, val := range normalized {
		if _, err := stmt.ExecContext(ctx, key, val, now); err != nil {
			return fmt.Errorf("upsert setting %q: %w", key, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit app_settings tx: %w", err)
	}
	return nil
}
