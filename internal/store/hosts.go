package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

const MaxJumpHops = 5

// HostInput represents parameters for creating or updating an SSH, RDP, or VNC host.
type HostInput struct {
	FolderID          *string      `json:"folder_id"`
	Name              string       `json:"name"`
	Protocol          HostProtocol `json:"protocol"`
	Address           string       `json:"address"`
	Port              int          `json:"port"`
	Username          string       `json:"username"`
	CredentialID      string       `json:"credential_id"`
	KeepaliveSec      int          `json:"keepalive_sec"`
	TimeoutSec        int          `json:"timeout_sec"`
	Tags              []string     `json:"tags"`
	Notes             string       `json:"notes"`
	DisableSFTP       bool         `json:"disable_sftp"`
	IgnoreFolderJumps bool         `json:"ignore_folder_jumps"`
	RDPOptions        *RDPOptions  `json:"rdp_options,omitempty"`
	VNCOptions        *VNCOptions  `json:"vnc_options,omitempty"`
	SortOrder         int          `json:"sort_order"`
	JumpHostIDs       []string     `json:"jump_host_ids"`
}

// ListHosts returns all hosts with their ordered jump_host_ids and parsed tags/options.
func (s *Store) ListHosts(ctx context.Context) ([]SSHHost, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, folder_id, name, protocol, address, port, username, credential_id, vnc_credential_id, rdp_ssh_credential_id,
		       keepalive_sec, timeout_sec, tags_json, notes, disable_sftp, ignore_folder_jumps,
		       rdp_options_json, vnc_options_json, sort_order, created_at, updated_at
		FROM ssh_hosts
		ORDER BY sort_order ASC, name ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list hosts: %w", err)
	}
	defer rows.Close()

	hosts := make([]SSHHost, 0)
	indexByID := make(map[string]int)
	for rows.Next() {
		var h SSHHost
		var folderID, credID, vncCredID, rdpSSHCredID sql.NullString
		var protoStr, tagsJSON, rdpOptsJSON, vncOptsJSON string
		var disableSFTP, ignoreFolderJumps int
		if err := rows.Scan(
			&h.ID, &folderID, &h.Name, &protoStr, &h.Address, &h.Port, &h.Username, &credID, &vncCredID, &rdpSSHCredID,
			&h.KeepaliveSec, &h.TimeoutSec, &tagsJSON, &h.Notes, &disableSFTP, &ignoreFolderJumps,
			&rdpOptsJSON, &vncOptsJSON, &h.SortOrder, &h.CreatedAt, &h.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan host: %w", err)
		}
		h.Protocol = defaultHostProtocol(HostProtocol(protoStr))
		if credID.Valid {
			h.CredentialID = credID.String
		}
		h.DisableSFTP = disableSFTP != 0
		h.IgnoreFolderJumps = ignoreFolderJumps != 0
		if folderID.Valid {
			f := folderID.String
			h.FolderID = &f
		}
		h.Tags = parseTagsJSON(tagsJSON)
		if h.Protocol == ProtocolRDP {
			h.RDPOptions = parseRDPOptionsJSON(rdpOptsJSON, rdpSSHCredID.String)
		}
		if h.Protocol == ProtocolVNC {
			h.VNCOptions = parseVNCOptionsJSON(vncOptsJSON, vncCredID.String)
		}
		h.JumpHostIDs = make([]string, 0)
		indexByID[h.ID] = len(hosts)
		hosts = append(hosts, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate hosts: %w", err)
	}

	jRows, err := s.db.QueryContext(ctx, `
		SELECT host_id, jump_host_id
		FROM ssh_host_jumps
		ORDER BY host_id ASC, seq ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list host jumps: %w", err)
	}
	defer jRows.Close()

	for jRows.Next() {
		var hostID, jumpID string
		if err := jRows.Scan(&hostID, &jumpID); err != nil {
			return nil, fmt.Errorf("scan host jump: %w", err)
		}
		if idx, ok := indexByID[hostID]; ok {
			hosts[idx].JumpHostIDs = append(hosts[idx].JumpHostIDs, jumpID)
		}
	}
	if err := jRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate host jumps: %w", err)
	}

	return hosts, nil
}

// GetHost returns a single host and its ordered jump chain.
func (s *Store) GetHost(ctx context.Context, id string) (SSHHost, error) {
	var h SSHHost
	var folderID, credID, vncCredID, rdpSSHCredID sql.NullString
	var protoStr, tagsJSON, rdpOptsJSON, vncOptsJSON string
	var disableSFTP, ignoreFolderJumps int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, folder_id, name, protocol, address, port, username, credential_id, vnc_credential_id, rdp_ssh_credential_id,
		       keepalive_sec, timeout_sec, tags_json, notes, disable_sftp, ignore_folder_jumps,
		       rdp_options_json, vnc_options_json, sort_order, created_at, updated_at
		FROM ssh_hosts WHERE id = ?
	`, id).Scan(
		&h.ID, &folderID, &h.Name, &protoStr, &h.Address, &h.Port, &h.Username, &credID, &vncCredID, &rdpSSHCredID,
		&h.KeepaliveSec, &h.TimeoutSec, &tagsJSON, &h.Notes, &disableSFTP, &ignoreFolderJumps,
		&rdpOptsJSON, &vncOptsJSON, &h.SortOrder, &h.CreatedAt, &h.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SSHHost{}, ErrNotFound
		}
		return SSHHost{}, err
	}
	h.Protocol = defaultHostProtocol(HostProtocol(protoStr))
	if credID.Valid {
		h.CredentialID = credID.String
	}
	h.DisableSFTP = disableSFTP != 0
	h.IgnoreFolderJumps = ignoreFolderJumps != 0
	if folderID.Valid {
		f := folderID.String
		h.FolderID = &f
	}
	h.Tags = parseTagsJSON(tagsJSON)
	if h.Protocol == ProtocolRDP {
		h.RDPOptions = parseRDPOptionsJSON(rdpOptsJSON, rdpSSHCredID.String)
	}
	if h.Protocol == ProtocolVNC {
		h.VNCOptions = parseVNCOptionsJSON(vncOptsJSON, vncCredID.String)
	}

	jRows, err := s.db.QueryContext(ctx, `
		SELECT jump_host_id FROM ssh_host_jumps WHERE host_id = ? ORDER BY seq ASC
	`, id)
	if err != nil {
		return SSHHost{}, fmt.Errorf("query host jumps: %w", err)
	}
	defer jRows.Close()

	h.JumpHostIDs = make([]string, 0)
	for jRows.Next() {
		var jid string
		if err := jRows.Scan(&jid); err != nil {
			return SSHHost{}, err
		}
		h.JumpHostIDs = append(h.JumpHostIDs, jid)
	}
	if err := jRows.Err(); err != nil {
		return SSHHost{}, err
	}
	return h, nil
}

// GetHostChain returns the ordered list of hops [Jump1, Jump2, ..., Target] by prepending
// inherited ancestor folder jump hosts (outermost to innermost) unless target.IgnoreFolderJumps is set.
func (s *Store) GetHostChain(ctx context.Context, hostID string) ([]SSHHost, error) {
	target, err := s.GetHost(ctx, hostID)
	if err != nil {
		return nil, err
	}

	var inheritedJumps []string
	if !target.IgnoreFolderJumps && target.FolderID != nil && *target.FolderID != "" {
		ancestors := make([]Folder, 0)
		visited := make(map[string]struct{})
		curr := *target.FolderID
		for curr != "" {
			if _, seen := visited[curr]; seen {
				break
			}
			visited[curr] = struct{}{}
			f, err := s.getFolder(ctx, curr)
			if err != nil {
				if errors.Is(err, ErrNotFound) {
					break
				}
				return nil, fmt.Errorf("load ancestor folder %s: %w", curr, err)
			}
			ancestors = append(ancestors, f)
			if f.ParentID == nil {
				break
			}
			curr = *f.ParentID
		}
		// Walk outermost -> innermost folder.
		for i := len(ancestors) - 1; i >= 0; i-- {
			inheritedJumps = append(inheritedJumps, ancestors[i].JumpHostIDs...)
		}
		// Self-hop truncation: if target itself is in its folder jump chain, stop before target.
		for i, jid := range inheritedJumps {
			if jid == target.ID {
				inheritedJumps = inheritedJumps[:i]
				break
			}
		}
	}

	seen := make(map[string]struct{}, len(inheritedJumps)+len(target.JumpHostIDs))
	effectiveJumpIDs := make([]string, 0, len(inheritedJumps)+len(target.JumpHostIDs))
	appendUnique := func(ids []string) {
		for _, jid := range ids {
			if jid == "" || jid == target.ID {
				continue
			}
			if _, ok := seen[jid]; ok {
				continue
			}
			seen[jid] = struct{}{}
			effectiveJumpIDs = append(effectiveJumpIDs, jid)
		}
	}
	appendUnique(inheritedJumps)
	appendUnique(target.JumpHostIDs)

	if len(effectiveJumpIDs) > MaxJumpHops {
		return nil, fmt.Errorf("%w: effective jump chain cannot exceed %d hops", ErrInvalid, MaxJumpHops)
	}

	chain := make([]SSHHost, 0, len(effectiveJumpIDs)+1)
	for _, jid := range effectiveJumpIDs {
		jumpHost, err := s.GetHost(ctx, jid)
		if err != nil {
			return nil, fmt.Errorf("load jump host %s: %w", jid, err)
		}
		chain = append(chain, jumpHost)
	}
	chain = append(chain, target)
	return chain, nil
}

// CreateHost validates and creates an SSH, RDP, or VNC host with its explicit ordered jump chain.
func (s *Store) CreateHost(ctx context.Context, in HostInput) (SSHHost, error) {
	id := uuid.NewString()
	normalized, tagsJSON, rdpOptsJSON, vncOptsJSON, err := validateHostInput(id, in)
	if err != nil {
		return SSHHost{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SSHHost{}, err
	}
	defer tx.Rollback()

	if err := ensureHostRefsTx(ctx, tx, normalized); err != nil {
		return SSHHost{}, err
	}

	var vncCredID, rdpSSHCredID string
	if normalized.VNCOptions != nil {
		vncCredID = normalized.VNCOptions.VNCCredentialID
	}
	if normalized.RDPOptions != nil {
		rdpSSHCredID = normalized.RDPOptions.SSHCredentialID
	}

	now := nowUTC()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO ssh_hosts (
			id, folder_id, name, protocol, address, port, username, credential_id, vnc_credential_id, rdp_ssh_credential_id,
			keepalive_sec, timeout_sec, tags_json, notes, disable_sftp, ignore_folder_jumps,
			rdp_options_json, vnc_options_json, sort_order, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, nullableString(normalized.FolderID), normalized.Name, string(normalized.Protocol), normalized.Address,
		normalized.Port, normalized.Username, nullableNonEmptyString(normalized.CredentialID), nullableNonEmptyString(vncCredID), nullableNonEmptyString(rdpSSHCredID),
		normalized.KeepaliveSec, normalized.TimeoutSec, tagsJSON, normalized.Notes,
		boolToInt(normalized.DisableSFTP), boolToInt(normalized.IgnoreFolderJumps),
		rdpOptsJSON, vncOptsJSON, normalized.SortOrder, now, now)
	if err != nil {
		return SSHHost{}, classifySQLiteErr(err, ErrInvalid)
	}

	if err := replaceHostJumpsTx(ctx, tx, id, normalized.JumpHostIDs); err != nil {
		return SSHHost{}, err
	}

	if err := tx.Commit(); err != nil {
		return SSHHost{}, err
	}
	return s.GetHost(ctx, id)
}

// UpdateHost validates and updates an SSH, RDP, or VNC host and its jump chain atomically.
func (s *Store) UpdateHost(ctx context.Context, id string, in HostInput) (SSHHost, error) {
	normalized, tagsJSON, rdpOptsJSON, vncOptsJSON, err := validateHostInput(id, in)
	if err != nil {
		return SSHHost{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SSHHost{}, err
	}
	defer tx.Rollback()

	var existingProto string
	if err := tx.QueryRowContext(ctx, `SELECT protocol FROM ssh_hosts WHERE id = ?`, id).Scan(&existingProto); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SSHHost{}, ErrNotFound
		}
		return SSHHost{}, err
	}

	if defaultHostProtocol(HostProtocol(existingProto)) == ProtocolSSH && normalized.Protocol != ProtocolSSH {
		var used int
		err := tx.QueryRowContext(ctx, `
			SELECT 1 FROM ssh_host_jumps WHERE jump_host_id = ?
			UNION ALL
			SELECT 1 FROM folder_jumps WHERE jump_host_id = ?
			LIMIT 1
		`, id, id).Scan(&used)
		if err == nil {
			return SSHHost{}, fmt.Errorf("%w: host is used as a jump host and cannot be changed to %s", ErrConflict, strings.ToUpper(string(normalized.Protocol)))
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return SSHHost{}, err
		}
	}

	if err := ensureHostRefsTx(ctx, tx, normalized); err != nil {
		return SSHHost{}, err
	}

	var vncCredID, rdpSSHCredID string
	if normalized.VNCOptions != nil {
		vncCredID = normalized.VNCOptions.VNCCredentialID
	}
	if normalized.RDPOptions != nil {
		rdpSSHCredID = normalized.RDPOptions.SSHCredentialID
	}

	now := nowUTC()
	_, err = tx.ExecContext(ctx, `
		UPDATE ssh_hosts
		SET folder_id = ?, name = ?, protocol = ?, address = ?, port = ?, username = ?, credential_id = ?, vnc_credential_id = ?, rdp_ssh_credential_id = ?,
		    keepalive_sec = ?, timeout_sec = ?, tags_json = ?, notes = ?, disable_sftp = ?, ignore_folder_jumps = ?,
		    rdp_options_json = ?, vnc_options_json = ?, sort_order = ?, updated_at = ?
		WHERE id = ?
	`, nullableString(normalized.FolderID), normalized.Name, string(normalized.Protocol), normalized.Address,
		normalized.Port, normalized.Username, nullableNonEmptyString(normalized.CredentialID), nullableNonEmptyString(vncCredID), nullableNonEmptyString(rdpSSHCredID),
		normalized.KeepaliveSec, normalized.TimeoutSec, tagsJSON, normalized.Notes,
		boolToInt(normalized.DisableSFTP), boolToInt(normalized.IgnoreFolderJumps),
		rdpOptsJSON, vncOptsJSON, normalized.SortOrder, now, id)
	if err != nil {
		return SSHHost{}, classifySQLiteErr(err, ErrInvalid)
	}

	if err := replaceHostJumpsTx(ctx, tx, id, normalized.JumpHostIDs); err != nil {
		return SSHHost{}, err
	}

	if err := tx.Commit(); err != nil {
		return SSHHost{}, err
	}
	return s.GetHost(ctx, id)
}

// DeleteHost deletes an SSH host, returning ErrConflict if used as a jump host.
func (s *Store) DeleteHost(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM ssh_hosts WHERE id = ?`, id)
	if err != nil {
		if errors.Is(classifySQLiteErr(err, ErrConflict), ErrConflict) {
			return fmt.Errorf("%w: host is used as a jump host by other hosts or folders", ErrConflict)
		}
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func defaultHostProtocol(p HostProtocol) HostProtocol {
	switch HostProtocol(strings.TrimSpace(strings.ToLower(string(p)))) {
	case "", ProtocolSSH:
		return ProtocolSSH
	case ProtocolRDP:
		return ProtocolRDP
	case ProtocolVNC:
		return ProtocolVNC
	default:
		return p
	}
}

func containsControlChars(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func nullableNonEmptyString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func validateHostInput(hostID string, in HostInput) (HostInput, string, string, string, error) {
	out := in
	out.FolderID = normalizeOptionalID(in.FolderID)
	out.Name = strings.TrimSpace(in.Name)
	out.Address = strings.TrimSpace(in.Address)
	out.Username = strings.TrimSpace(in.Username)
	out.CredentialID = strings.TrimSpace(in.CredentialID)
	out.Protocol = defaultHostProtocol(in.Protocol)

	if out.Protocol != ProtocolSSH && out.Protocol != ProtocolRDP && out.Protocol != ProtocolVNC {
		return out, "", "", "", fmt.Errorf("%w: unsupported host protocol %q", ErrInvalid, in.Protocol)
	}
	if out.Name == "" {
		return out, "", "", "", fmt.Errorf("%w: host name is required", ErrInvalid)
	}
	if out.Address == "" {
		return out, "", "", "", fmt.Errorf("%w: host address is required", ErrInvalid)
	}
	if containsControlChars(out.Address) || containsControlChars(out.Username) {
		return out, "", "", "", fmt.Errorf("%w: address and username cannot contain control characters", ErrInvalid)
	}

	rdpOptsJSON := "{}"
	vncOptsJSON := "{}"

	switch out.Protocol {
	case ProtocolSSH:
		if out.Username == "" {
			return out, "", "", "", fmt.Errorf("%w: username is required", ErrInvalid)
		}
		if out.CredentialID == "" {
			return out, "", "", "", fmt.Errorf("%w: credential_id is required", ErrInvalid)
		}
		if out.Port == 0 {
			out.Port = 22
		}
		out.RDPOptions = nil
		out.VNCOptions = nil

	case ProtocolRDP:
		if out.CredentialID != "" && out.Username == "" {
			return out, "", "", "", fmt.Errorf("%w: username is required when a credential is bound to an RDP host", ErrInvalid)
		}
		if out.Port == 0 {
			out.Port = 3389
		}
		out.VNCOptions = nil
		normOpts, encodedOpts, err := normalizeRDPOptions(in.RDPOptions)
		if err != nil {
			return out, "", "", "", err
		}
		out.RDPOptions = normOpts
		rdpOptsJSON = encodedOpts

	case ProtocolVNC:
		if out.Port == 0 {
			out.Port = 5901
		}
		out.RDPOptions = nil
		normVNC, encodedVNC, err := normalizeVNCOptions(in.VNCOptions)
		if err != nil {
			return out, "", "", "", err
		}
		out.VNCOptions = normVNC
		vncOptsJSON = encodedVNC

		requiresSSH := normVNC.TunnelViaSSH == nil || *normVNC.TunnelViaSSH || !out.DisableSFTP
		if requiresSSH {
			if out.Username == "" {
				return out, "", "", "", fmt.Errorf("%w: SSH username is required when SSH tunnel or SFTP is enabled for a VNC host", ErrInvalid)
			}
			if out.CredentialID == "" {
				return out, "", "", "", fmt.Errorf("%w: SSH credential_id is required when SSH tunnel or SFTP is enabled for a VNC host", ErrInvalid)
			}
		} else if out.CredentialID != "" && out.Username == "" {
			return out, "", "", "", fmt.Errorf("%w: SSH username is required when an SSH credential is bound to a VNC host", ErrInvalid)
		}
	}

	if out.Port < 1 || out.Port > 65535 {
		return out, "", "", "", fmt.Errorf("%w: port must be between 1 and 65535", ErrInvalid)
	}
	if out.KeepaliveSec < 0 {
		return out, "", "", "", fmt.Errorf("%w: keepalive_sec cannot be negative", ErrInvalid)
	}
	if out.KeepaliveSec == 0 {
		out.KeepaliveSec = 15
	}
	if out.TimeoutSec <= 0 {
		out.TimeoutSec = 10
	}

	cleanJumps, err := validateJumpIDs(hostID, out.JumpHostIDs)
	if err != nil {
		return out, "", "", "", err
	}
	out.JumpHostIDs = cleanJumps

	cleanTags := make([]string, 0, len(out.Tags))
	tagSeen := make(map[string]struct{}, len(out.Tags))
	for _, t := range out.Tags {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if _, dup := tagSeen[t]; !dup {
			tagSeen[t] = struct{}{}
			cleanTags = append(cleanTags, t)
		}
	}
	tagsBytes, err := json.Marshal(cleanTags)
	if err != nil {
		return out, "", "", "", err
	}
	return out, string(tagsBytes), rdpOptsJSON, vncOptsJSON, nil
}

func normalizeRDPOptions(opts *RDPOptions) (*RDPOptions, string, error) {
	var clean RDPOptions
	if opts != nil {
		clean = *opts
	}
	clean.Domain = strings.TrimSpace(clean.Domain)
	if containsControlChars(clean.Domain) {
		return nil, "", fmt.Errorf("%w: RDP domain cannot contain control characters", ErrInvalid)
	}
	if clean.ServerType == "" {
		clean.ServerType = RDPServerWindows
	}
	if clean.ServerType != RDPServerWindows && clean.ServerType != RDPServerXRDP {
		return nil, "", fmt.Errorf("%w: invalid RDP server_type %q", ErrInvalid, clean.ServerType)
	}
	if clean.ColorDepth == 0 {
		clean.ColorDepth = 32
	}
	if clean.ColorDepth != 16 && clean.ColorDepth != 24 && clean.ColorDepth != 32 {
		return nil, "", fmt.Errorf("%w: invalid RDP color_depth %d (allowed: 16, 24, 32)", ErrInvalid, clean.ColorDepth)
	}
	if clean.AudioMode == "" {
		clean.AudioMode = RDPAudioLocal
	}
	if clean.AudioMode != RDPAudioLocal && clean.AudioMode != RDPAudioRemote && clean.AudioMode != RDPAudioNone {
		return nil, "", fmt.Errorf("%w: invalid RDP audio_mode %q", ErrInvalid, clean.AudioMode)
	}
	if clean.KeyboardHookMode == "" {
		clean.KeyboardHookMode = RDPKeyboardRemote
	}
	if clean.KeyboardHookMode != RDPKeyboardLocal && clean.KeyboardHookMode != RDPKeyboardRemote && clean.KeyboardHookMode != RDPKeyboardFullscreen {
		return nil, "", fmt.Errorf("%w: invalid RDP keyboard_hook_mode %q", ErrInvalid, clean.KeyboardHookMode)
	}
	if clean.RedirectClipboard == nil {
		v := true
		clean.RedirectClipboard = &v
	}
	if clean.IgnoreCertWarning == nil {
		v := true
		clean.IgnoreCertWarning = &v
	}

	if clean.ServerType != RDPServerXRDP {
		// Clear xRDP SSH/SFTP fields when switching back to Windows RDP so no orphan FK remains.
		clean.SSHPort = 0
		clean.SSHUsername = ""
		clean.SSHCredentialID = ""
	} else {
		if clean.SSHPort == 0 {
			clean.SSHPort = 22
		}
		if clean.SSHPort < 1 || clean.SSHPort > 65535 {
			return nil, "", fmt.Errorf("%w: RDP ssh_port must be between 1 and 65535", ErrInvalid)
		}
		clean.SSHUsername = strings.TrimSpace(clean.SSHUsername)
		if containsControlChars(clean.SSHUsername) {
			return nil, "", fmt.Errorf("%w: RDP ssh_username cannot contain control characters", ErrInvalid)
		}
		clean.SSHCredentialID = strings.TrimSpace(clean.SSHCredentialID)
	}

	// Store ssh_credential_id in its dedicated FK column (rdp_ssh_credential_id) rather than duplicating inside JSON.
	jsonCopy := clean
	jsonCopy.SSHCredentialID = ""
	b, err := json.Marshal(jsonCopy)
	if err != nil {
		return nil, "", err
	}
	return &clean, string(b), nil
}

func parseRDPOptionsJSON(raw string, rdpSSHCredID string) *RDPOptions {
	var parsed RDPOptions
	if raw != "" && raw != "{}" {
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			norm, _, normErr := normalizeRDPOptions(nil)
			if normErr != nil {
				return &RDPOptions{}
			}
			return norm
		}
	}
	parsed.SSHCredentialID = strings.TrimSpace(rdpSSHCredID)
	norm, _, err := normalizeRDPOptions(&parsed)
	if err != nil {
		return &parsed
	}
	return norm
}

func normalizeVNCOptions(opts *VNCOptions) (*VNCOptions, string, error) {
	var clean VNCOptions
	if opts != nil {
		clean = *opts
	}
	if clean.SSHPort == 0 {
		clean.SSHPort = 22
	}
	if clean.SSHPort < 1 || clean.SSHPort > 65535 {
		return nil, "", fmt.Errorf("%w: VNC ssh_port must be between 1 and 65535", ErrInvalid)
	}
	clean.VNCCredentialID = strings.TrimSpace(clean.VNCCredentialID)
	clean.VNCUsername = strings.TrimSpace(clean.VNCUsername)
	if containsControlChars(clean.VNCUsername) {
		return nil, "", fmt.Errorf("%w: VNC username cannot contain control characters", ErrInvalid)
	}
	if clean.TunnelViaSSH == nil {
		v := true
		clean.TunnelViaSSH = &v
	}
	if clean.IgnoreTLSVerify == nil {
		v := true
		clean.IgnoreTLSVerify = &v
	}
	if clean.SharedSession == nil {
		v := true
		clean.SharedSession = &v
	}
	if clean.ScaleMode == "" {
		clean.ScaleMode = VNCScaleFit
	}
	if clean.ScaleMode != VNCScaleFit && clean.ScaleMode != VNCScaleActual && clean.ScaleMode != VNCScaleRemote {
		return nil, "", fmt.Errorf("%w: invalid VNC scale_mode %q", ErrInvalid, clean.ScaleMode)
	}

	// Store vnc_credential_id in its dedicated FK column rather than duplicating inside JSON.
	jsonCopy := clean
	jsonCopy.VNCCredentialID = ""
	b, err := json.Marshal(jsonCopy)
	if err != nil {
		return nil, "", err
	}
	return &clean, string(b), nil
}

func parseVNCOptionsJSON(raw string, vncCredID string) *VNCOptions {
	var parsed VNCOptions
	if raw != "" && raw != "{}" {
		_ = json.Unmarshal([]byte(raw), &parsed)
	}
	parsed.VNCCredentialID = strings.TrimSpace(vncCredID)
	norm, _, err := normalizeVNCOptions(&parsed)
	if err != nil {
		return &parsed
	}
	return norm
}

func ensureHostRefsTx(ctx context.Context, tx *sql.Tx, in HostInput) error {
	if in.FolderID != nil {
		var ok int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM folders WHERE id = ?`, *in.FolderID).Scan(&ok); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: folder %s not found", ErrInvalid, *in.FolderID)
			}
			return err
		}
	}

	if in.CredentialID != "" {
		var authType string
		if err := tx.QueryRowContext(ctx, `SELECT auth_type FROM credentials WHERE id = ?`, in.CredentialID).Scan(&authType); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: credential %s not found", ErrInvalid, in.CredentialID)
			}
			return err
		}
		if in.Protocol == ProtocolRDP && AuthType(authType) != AuthPassword {
			return fmt.Errorf("%w: RDP hosts only support password credentials", ErrInvalid)
		}
	}

	if in.Protocol == ProtocolRDP && in.RDPOptions != nil && in.RDPOptions.SSHCredentialID != "" {
		var authType string
		if err := tx.QueryRowContext(ctx, `SELECT auth_type FROM credentials WHERE id = ?`, in.RDPOptions.SSHCredentialID).Scan(&authType); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: RDP SSH credential %s not found", ErrInvalid, in.RDPOptions.SSHCredentialID)
			}
			return err
		}
		if !isValidAuthType(AuthType(authType)) {
			return fmt.Errorf("%w: invalid RDP SSH credential auth_type %q", ErrInvalid, authType)
		}
	}

	if in.Protocol == ProtocolVNC && in.VNCOptions != nil && in.VNCOptions.VNCCredentialID != "" {
		var authType string
		if err := tx.QueryRowContext(ctx, `SELECT auth_type FROM credentials WHERE id = ?`, in.VNCOptions.VNCCredentialID).Scan(&authType); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: VNC credential %s not found", ErrInvalid, in.VNCOptions.VNCCredentialID)
			}
			return err
		}
		if AuthType(authType) != AuthPassword {
			return fmt.Errorf("%w: VNC password credential must use password auth_type", ErrInvalid)
		}
	}

	return ensureJumpHostsExistTx(ctx, tx, in.JumpHostIDs)
}

func replaceHostJumpsTx(ctx context.Context, tx *sql.Tx, hostID string, jumpIDs []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM ssh_host_jumps WHERE host_id = ?`, hostID); err != nil {
		return err
	}
	for seq, jid := range jumpIDs {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ssh_host_jumps (host_id, seq, jump_host_id) VALUES (?, ?, ?)
		`, hostID, seq, jid); err != nil {
			return classifySQLiteErr(err, ErrInvalid)
		}
	}
	return nil
}

func parseTagsJSON(raw string) []string {
	if raw == "" {
		return []string{}
	}
	var tags []string
	if err := json.Unmarshal([]byte(raw), &tags); err != nil || tags == nil {
		return []string{}
	}
	return tags
}
