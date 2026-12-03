package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// FolderInput represents parameters for creating or updating a folder.
type FolderInput struct {
	Name        string   `json:"name"`
	ParentID    *string  `json:"parent_id"`
	SortOrder   int      `json:"sort_order"`
	JumpHostIDs []string `json:"jump_host_ids"`
}

// ListFolders returns all folders ordered by sort_order, then name.
func (s *Store) ListFolders(ctx context.Context) ([]Folder, error) {
	return listFolders(ctx, s.db)
}

func listFolders(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([]Folder, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT id, name, parent_id, sort_order, created_at, updated_at
		FROM folders
		ORDER BY sort_order ASC, name ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list folders: %w", err)
	}
	defer rows.Close()

	folders := make([]Folder, 0)
	indexByID := make(map[string]int)
	for rows.Next() {
		var f Folder
		var parentID sql.NullString
		if err := rows.Scan(&f.ID, &f.Name, &parentID, &f.SortOrder, &f.CreatedAt, &f.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan folder: %w", err)
		}
		if parentID.Valid {
			p := parentID.String
			f.ParentID = &p
		}
		f.JumpHostIDs = make([]string, 0)
		indexByID[f.ID] = len(folders)
		folders = append(folders, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate folders: %w", err)
	}

	jRows, err := q.QueryContext(ctx, `
		SELECT folder_id, jump_host_id
		FROM folder_jumps
		ORDER BY folder_id ASC, seq ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list folder jumps: %w", err)
	}
	defer jRows.Close()

	for jRows.Next() {
		var folderID, jumpID string
		if err := jRows.Scan(&folderID, &jumpID); err != nil {
			return nil, fmt.Errorf("scan folder jump: %w", err)
		}
		if idx, ok := indexByID[folderID]; ok {
			folders[idx].JumpHostIDs = append(folders[idx].JumpHostIDs, jumpID)
		}
	}
	if err := jRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate folder jumps: %w", err)
	}

	return folders, nil
}

// CreateFolder inserts a new folder after validating name, optional parent_id, and jump hosts.
func (s *Store) CreateFolder(ctx context.Context, in FolderInput) (Folder, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Folder{}, fmt.Errorf("%w: folder name is required", ErrInvalid)
	}
	cleanJumps, err := validateJumpIDs("", in.JumpHostIDs)
	if err != nil {
		return Folder{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Folder{}, err
	}
	defer tx.Rollback()

	parentID := normalizeOptionalID(in.ParentID)
	if parentID != nil {
		if err := ensureFolderExistsTx(ctx, tx, *parentID); err != nil {
			return Folder{}, err
		}
	}
	if err := ensureJumpHostsExistTx(ctx, tx, cleanJumps); err != nil {
		return Folder{}, err
	}

	now := nowUTC()
	id := uuid.NewString()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO folders (id, name, parent_id, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, id, name, nullableString(parentID), in.SortOrder, now, now)
	if err != nil {
		return Folder{}, classifySQLiteErr(err, ErrInvalid)
	}
	if err := replaceFolderJumpsTx(ctx, tx, id, cleanJumps); err != nil {
		return Folder{}, err
	}
	if err := tx.Commit(); err != nil {
		return Folder{}, err
	}
	return s.getFolder(ctx, id)
}

// UpdateFolder updates a folder while preventing ancestor cycles and persisting jump hosts.
func (s *Store) UpdateFolder(ctx context.Context, id string, in FolderInput) (Folder, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Folder{}, fmt.Errorf("%w: folder name is required", ErrInvalid)
	}
	cleanJumps, err := validateJumpIDs("", in.JumpHostIDs)
	if err != nil {
		return Folder{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Folder{}, err
	}
	defer tx.Rollback()

	if err := ensureFolderExistsTx(ctx, tx, id); err != nil {
		return Folder{}, err
	}

	parentID := normalizeOptionalID(in.ParentID)
	if parentID != nil {
		if *parentID == id {
			return Folder{}, fmt.Errorf("%w: folder cannot be its own parent", ErrInvalid)
		}
		if err := ensureFolderExistsTx(ctx, tx, *parentID); err != nil {
			return Folder{}, err
		}
		if err := ensureNoFolderCycleTx(ctx, tx, id, *parentID); err != nil {
			return Folder{}, err
		}
	}
	if err := ensureJumpHostsExistTx(ctx, tx, cleanJumps); err != nil {
		return Folder{}, err
	}

	now := nowUTC()
	res, err := tx.ExecContext(ctx, `
		UPDATE folders
		SET name = ?, parent_id = ?, sort_order = ?, updated_at = ?
		WHERE id = ?
	`, name, nullableString(parentID), in.SortOrder, now, id)
	if err != nil {
		return Folder{}, classifySQLiteErr(err, ErrInvalid)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return Folder{}, ErrNotFound
	}
	if err := replaceFolderJumpsTx(ctx, tx, id, cleanJumps); err != nil {
		return Folder{}, err
	}
	if err := tx.Commit(); err != nil {
		return Folder{}, err
	}
	return s.getFolder(ctx, id)
}

// DeleteFolder removes a folder (cascading to child folders, setting host folder_id NULL).
func (s *Store) DeleteFolder(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM folders WHERE id = ?`, id)
	if err != nil {
		return classifySQLiteErr(err, ErrConflict)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListHostIDsInFolderSubtree returns IDs of all hosts in folderID or any descendant folder.
func (s *Store) ListHostIDsInFolderSubtree(ctx context.Context, folderID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		WITH RECURSIVE sub(id) AS (
			SELECT id FROM folders WHERE id = ?
			UNION ALL
			SELECT f.id FROM folders f JOIN sub s ON f.parent_id = s.id
		)
		SELECT id FROM ssh_hosts WHERE folder_id IN (SELECT id FROM sub)
	`, folderID)
	if err != nil {
		return nil, fmt.Errorf("list hosts in folder subtree: %w", err)
	}
	defer rows.Close()

	ids := make([]string, 0)
	for rows.Next() {
		var hostID string
		if err := rows.Scan(&hostID); err != nil {
			return nil, fmt.Errorf("scan subtree host id: %w", err)
		}
		ids = append(ids, hostID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate subtree host ids: %w", err)
	}
	return ids, nil
}

func (s *Store) getFolder(ctx context.Context, id string) (Folder, error) {
	var f Folder
	var parentID sql.NullString
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, parent_id, sort_order, created_at, updated_at
		FROM folders WHERE id = ?
	`, id).Scan(&f.ID, &f.Name, &parentID, &f.SortOrder, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Folder{}, ErrNotFound
		}
		return Folder{}, err
	}
	if parentID.Valid {
		p := parentID.String
		f.ParentID = &p
	}

	jRows, err := s.db.QueryContext(ctx, `
		SELECT jump_host_id FROM folder_jumps WHERE folder_id = ? ORDER BY seq ASC
	`, id)
	if err != nil {
		return Folder{}, fmt.Errorf("query folder jumps: %w", err)
	}
	defer jRows.Close()

	f.JumpHostIDs = make([]string, 0)
	for jRows.Next() {
		var jid string
		if err := jRows.Scan(&jid); err != nil {
			return Folder{}, err
		}
		f.JumpHostIDs = append(f.JumpHostIDs, jid)
	}
	if err := jRows.Err(); err != nil {
		return Folder{}, err
	}
	return f, nil
}

func ensureFolderExistsTx(ctx context.Context, tx *sql.Tx, id string) error {
	var exists int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM folders WHERE id = ?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: folder %s", ErrNotFound, id)
	}
	return err
}

func ensureNoFolderCycleTx(ctx context.Context, tx *sql.Tx, folderID, candidateParentID string) error {
	visited := map[string]struct{}{folderID: {}}
	curr := candidateParentID
	for curr != "" {
		if _, seen := visited[curr]; seen {
			return fmt.Errorf("%w: folder hierarchy cycle detected", ErrInvalid)
		}
		visited[curr] = struct{}{}
		var next sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT parent_id FROM folders WHERE id = ?`, curr).Scan(&next)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: parent folder %s not found", ErrInvalid, curr)
		}
		if err != nil {
			return err
		}
		if !next.Valid {
			break
		}
		curr = next.String
	}
	return nil
}

func validateJumpIDs(selfHostID string, jumpIDs []string) ([]string, error) {
	if len(jumpIDs) > MaxJumpHops {
		return nil, fmt.Errorf("%w: jump chain cannot exceed %d hops", ErrInvalid, MaxJumpHops)
	}
	seen := make(map[string]struct{}, len(jumpIDs))
	cleanJumps := make([]string, 0, len(jumpIDs))
	for _, jid := range jumpIDs {
		jid = strings.TrimSpace(jid)
		if jid == "" {
			continue
		}
		if selfHostID != "" && jid == selfHostID {
			return nil, fmt.Errorf("%w: host cannot jump through itself", ErrInvalid)
		}
		if _, dup := seen[jid]; dup {
			return nil, fmt.Errorf("%w: duplicate jump host %s in chain", ErrInvalid, jid)
		}
		seen[jid] = struct{}{}
		cleanJumps = append(cleanJumps, jid)
	}
	return cleanJumps, nil
}

func ensureJumpHostsExistTx(ctx context.Context, tx *sql.Tx, jumpIDs []string) error {
	for _, jid := range jumpIDs {
		var proto string
		if err := tx.QueryRowContext(ctx, `SELECT protocol FROM ssh_hosts WHERE id = ?`, jid).Scan(&proto); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: jump host %s not found", ErrInvalid, jid)
			}
			return err
		}
		if proto != "" && HostProtocol(proto) != ProtocolSSH {
			return fmt.Errorf("%w: jump host %s must use ssh protocol", ErrInvalid, jid)
		}
	}
	return nil
}

func replaceFolderJumpsTx(ctx context.Context, tx *sql.Tx, folderID string, jumpIDs []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM folder_jumps WHERE folder_id = ?`, folderID); err != nil {
		return err
	}
	for seq, jid := range jumpIDs {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO folder_jumps (folder_id, seq, jump_host_id) VALUES (?, ?, ?)
		`, folderID, seq, jid); err != nil {
			return classifySQLiteErr(err, ErrInvalid)
		}
	}
	return nil
}

func normalizeOptionalID(ptr *string) *string {
	if ptr == nil {
		return nil
	}
	v := strings.TrimSpace(*ptr)
	if v == "" {
		return nil
	}
	return &v
}

func nullableString(ptr *string) sql.NullString {
	if ptr == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *ptr, Valid: true}
}
