package store

import (
	"context"
	"database/sql"
	"fmt"
)

// CreateSessionRecord inserts an initial session audit row in ssh_sessions.
func (s *Store) CreateSessionRecord(ctx context.Context, id, hostID, status string) error {
	now := nowUTC()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ssh_sessions (id, host_id, status, remote_banner, error_message, started_at)
		VALUES (?, ?, ?, '', '', ?)
	`, id, hostID, status, now)
	if err != nil {
		return fmt.Errorf("create session record: %w", classifySQLiteErr(err, ErrInvalid))
	}
	return nil
}

// UpdateSessionStatus updates a session's status, banner, error message, and optional ended_at timestamp.
func (s *Store) UpdateSessionStatus(ctx context.Context, id, status, banner, errMsg string, ended bool) error {
	var endedAt sql.NullString
	if ended {
		endedAt = sql.NullString{String: nowUTC(), Valid: true}
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE ssh_sessions
		SET status = ?,
		    remote_banner = CASE WHEN ? != '' THEN ? ELSE remote_banner END,
		    error_message = CASE WHEN ? != '' THEN ? ELSE error_message END,
		    ended_at = COALESCE(?, ended_at)
		WHERE id = ?
	`, status, banner, banner, errMsg, errMsg, endedAt, id)
	if err != nil {
		return fmt.Errorf("update session %s status: %w", id, err)
	}
	return nil
}
