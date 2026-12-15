package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	maxSnippetNameRunes        = 120
	maxSnippetCategoryRunes    = 64
	maxSnippetDescriptionRunes = 500
	maxSnippetCommandBytes     = 64 * 1024
)

// SnippetInput holds validated fields for creating or updating a CommandSnippet.
type SnippetInput struct {
	Name        string   `json:"name"`
	Category    string   `json:"category"`
	Command     string   `json:"command"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	SendEnter   *bool    `json:"send_enter,omitempty"`
	Pinned      bool     `json:"pinned"`
	SortOrder   int      `json:"sort_order"`
}

type normalizedSnippet struct {
	name        string
	category    string
	command     string
	description string
	tags        []string
	sendEnter   bool
	pinned      bool
	sortOrder   int
}

func normalizeSnippetInput(in SnippetInput) (normalizedSnippet, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return normalizedSnippet{}, fmt.Errorf("%w: snippet name is required", ErrInvalid)
	}
	if utf8.RuneCountInString(name) > maxSnippetNameRunes {
		return normalizedSnippet{}, fmt.Errorf("%w: snippet name exceeds %d characters", ErrInvalid, maxSnippetNameRunes)
	}

	if strings.TrimSpace(in.Command) == "" {
		return normalizedSnippet{}, fmt.Errorf("%w: snippet command is required", ErrInvalid)
	}
	if len(in.Command) > maxSnippetCommandBytes {
		return normalizedSnippet{}, fmt.Errorf("%w: snippet command is too large", ErrInvalid)
	}
	// Normalize CRLF to LF for cross-platform consistency while preserving multi-line indentation.
	cmd := strings.ReplaceAll(in.Command, "\r\n", "\n")

	cat := strings.TrimSpace(in.Category)
	if utf8.RuneCountInString(cat) > maxSnippetCategoryRunes {
		return normalizedSnippet{}, fmt.Errorf("%w: snippet category exceeds %d characters", ErrInvalid, maxSnippetCategoryRunes)
	}

	desc := strings.TrimSpace(in.Description)
	if utf8.RuneCountInString(desc) > maxSnippetDescriptionRunes {
		return normalizedSnippet{}, fmt.Errorf("%w: snippet description exceeds %d characters", ErrInvalid, maxSnippetDescriptionRunes)
	}

	tags := normalizeTags(in.Tags)

	sendEnter := true
	if in.SendEnter != nil {
		sendEnter = *in.SendEnter
	}

	return normalizedSnippet{
		name:        name,
		category:    cat,
		command:     cmd,
		description: desc,
		tags:        tags,
		sendEnter:   sendEnter,
		pinned:      in.Pinned,
		sortOrder:   in.SortOrder,
	}, nil
}

func normalizeTags(raw []string) []string {
	if len(raw) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, t := range raw {
		trimmed := strings.TrimSpace(t)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func encodeSnippetTagsJSON(tags []string) (string, error) {
	if tags == nil {
		tags = []string{}
	}
	b, err := json.Marshal(tags)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func scanSnippetRow(scanner interface{ Scan(dest ...any) error }) (CommandSnippet, error) {
	var (
		sn         CommandSnippet
		tagsJSON   string
		sendEnter  int
		pinned     int
		lastUsedAt sql.NullString
	)
	if err := scanner.Scan(
		&sn.ID,
		&sn.Name,
		&sn.Category,
		&sn.Command,
		&sn.Description,
		&tagsJSON,
		&sendEnter,
		&pinned,
		&sn.SortOrder,
		&sn.UseCount,
		&lastUsedAt,
		&sn.CreatedAt,
		&sn.UpdatedAt,
	); err != nil {
		return CommandSnippet{}, err
	}
	sn.Tags = parseTagsJSON(tagsJSON)
	sn.SendEnter = sendEnter != 0
	sn.Pinned = pinned != 0
	if lastUsedAt.Valid && lastUsedAt.String != "" {
		v := lastUsedAt.String
		sn.LastUsedAt = &v
	}
	return sn, nil
}

const snippetSelectColumns = `
	id, name, category, command, description, tags_json,
	send_enter, pinned, sort_order, use_count, last_used_at, created_at, updated_at
`

// ListSnippets returns all command snippets ordered by pinned, sort_order, and name.
func (s *Store) ListSnippets(ctx context.Context) ([]CommandSnippet, error) {
	return listSnippetsQuery(ctx, s.db)
}

type snippetQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func listSnippetsQuery(ctx context.Context, q snippetQuerier) ([]CommandSnippet, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT `+snippetSelectColumns+`
		FROM command_snippets
		ORDER BY pinned DESC, sort_order ASC, name COLLATE NOCASE ASC, created_at ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list command snippets: %w", err)
	}
	defer rows.Close()

	out := make([]CommandSnippet, 0)
	for rows.Next() {
		sn, err := scanSnippetRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan command snippet: %w", err)
		}
		out = append(out, sn)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate command snippets: %w", err)
	}
	return out, nil
}

// GetSnippet returns a single command snippet by ID.
func (s *Store) GetSnippet(ctx context.Context, id string) (CommandSnippet, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT `+snippetSelectColumns+`
		FROM command_snippets
		WHERE id = ?
	`, id)
	sn, err := scanSnippetRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return CommandSnippet{}, ErrNotFound
	}
	if err != nil {
		return CommandSnippet{}, fmt.Errorf("get command snippet: %w", err)
	}
	return sn, nil
}

// CreateSnippet creates a new custom command snippet.
func (s *Store) CreateSnippet(ctx context.Context, in SnippetInput) (CommandSnippet, error) {
	norm, err := normalizeSnippetInput(in)
	if err != nil {
		return CommandSnippet{}, err
	}
	tagsJSON, err := encodeSnippetTagsJSON(norm.tags)
	if err != nil {
		return CommandSnippet{}, fmt.Errorf("marshal snippet tags: %w", err)
	}

	id := uuid.NewString()
	now := nowUTC()
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO command_snippets (
			id, name, category, command, description, tags_json,
			send_enter, pinned, sort_order, use_count, last_used_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, NULL, ?, ?)
	`, id, norm.name, norm.category, norm.command, norm.description, tagsJSON,
		boolToInt(norm.sendEnter), boolToInt(norm.pinned), norm.sortOrder, now, now); err != nil {
		return CommandSnippet{}, classifySQLiteErr(err, ErrInvalid)
	}
	return s.GetSnippet(ctx, id)
}

// UpdateSnippet updates an existing command snippet.
func (s *Store) UpdateSnippet(ctx context.Context, id string, in SnippetInput) (CommandSnippet, error) {
	norm, err := normalizeSnippetInput(in)
	if err != nil {
		return CommandSnippet{}, err
	}
	tagsJSON, err := encodeSnippetTagsJSON(norm.tags)
	if err != nil {
		return CommandSnippet{}, fmt.Errorf("marshal snippet tags: %w", err)
	}

	now := nowUTC()
	res, err := s.db.ExecContext(ctx, `
		UPDATE command_snippets
		SET name = ?, category = ?, command = ?, description = ?, tags_json = ?,
		    send_enter = ?, pinned = ?, sort_order = ?, updated_at = ?
		WHERE id = ?
	`, norm.name, norm.category, norm.command, norm.description, tagsJSON,
		boolToInt(norm.sendEnter), boolToInt(norm.pinned), norm.sortOrder, now, id)
	if err != nil {
		return CommandSnippet{}, classifySQLiteErr(err, ErrInvalid)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return CommandSnippet{}, err
	}
	if affected == 0 {
		return CommandSnippet{}, ErrNotFound
	}
	return s.GetSnippet(ctx, id)
}

// DeleteSnippet removes a command snippet by ID.
func (s *Store) DeleteSnippet(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM command_snippets WHERE id = ?`, id)
	if err != nil {
		return classifySQLiteErr(err, ErrInvalid)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchSnippetUsage increments use_count and updates last_used_at for a snippet.
func (s *Store) TouchSnippetUsage(ctx context.Context, id string) (CommandSnippet, error) {
	now := nowUTC()
	res, err := s.db.ExecContext(ctx, `
		UPDATE command_snippets
		SET use_count = use_count + 1, last_used_at = ?
		WHERE id = ?
	`, now, id)
	if err != nil {
		return CommandSnippet{}, classifySQLiteErr(err, ErrInvalid)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return CommandSnippet{}, err
	}
	if affected == 0 {
		return CommandSnippet{}, ErrNotFound
	}
	return s.GetSnippet(ctx, id)
}
