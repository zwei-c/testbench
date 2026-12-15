package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// BackupMode controls how imported records interact with existing store data.
type BackupMode string

const (
	BackupModeMerge   BackupMode = "merge"
	BackupModeReplace BackupMode = "replace"
)

// BackupConflict controls merge behavior when a record with the same identity already exists.
type BackupConflict string

const (
	BackupConflictSkip      BackupConflict = "skip"
	BackupConflictOverwrite BackupConflict = "overwrite"
)

// StoreSnapshot holds an atomic snapshot of all folders, credentials (with encrypted blobs), hosts, and command snippets.
type StoreSnapshot struct {
	Folders     []Folder
	Credentials []CredentialSecret
	Hosts       []SSHHost
	Snippets    []CommandSnippet
}

// ImportCredentialItem represents a credential record prepared for store import.
type ImportCredentialItem struct {
	ID                  string
	Name                string
	AuthType            AuthType
	SecretEncrypted     []byte
	KeyFilePath         *string
	PassphraseEncrypted []byte
	TOTPSecretEncrypted []byte
	HasSecretMaterial   bool
}

// ImportSnapshotData represents validated records ready to persist inside a transaction.
type ImportSnapshotData struct {
	IncludeSecrets bool
	Folders        []Folder
	Credentials    []ImportCredentialItem
	Hosts          []SSHHost
	Snippets       []CommandSnippet
}

// ImportSummary reports counts and follow-up notices from an import transaction.
type ImportSummary struct {
	FoldersImported          int      `json:"folders_imported"`
	FoldersSkipped           int      `json:"folders_skipped"`
	CredentialsImported      int      `json:"credentials_imported"`
	CredentialsSkipped       int      `json:"credentials_skipped"`
	HostsImported            int      `json:"hosts_imported"`
	HostsSkipped             int      `json:"hosts_skipped"`
	SnippetsImported         int      `json:"snippets_imported"`
	SnippetsSkipped          int      `json:"snippets_skipped"`
	MissingSecretCredentials []string `json:"missing_secret_credentials"`
}

// ExportSnapshot exports all folders, credential secrets, and SSH hosts consistently.
func (s *Store) ExportSnapshot(ctx context.Context) (StoreSnapshot, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return StoreSnapshot{}, err
	}
	defer tx.Rollback()

	folders, err := listFolders(ctx, tx)
	if err != nil {
		return StoreSnapshot{}, err
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT id, name, auth_type, secret_encrypted, key_file_path, passphrase_encrypted, totp_secret_encrypted
		FROM credentials
		ORDER BY name ASC
	`)
	if err != nil {
		return StoreSnapshot{}, fmt.Errorf("export credentials: %w", err)
	}
	defer rows.Close()

	creds := make([]CredentialSecret, 0)
	for rows.Next() {
		var cs CredentialSecret
		var keyPath sql.NullString
		if err := rows.Scan(
			&cs.ID, &cs.Name, &cs.AuthType, &cs.SecretEncrypted, &keyPath, &cs.PassphraseEncrypted, &cs.TOTPSecretEncrypted,
		); err != nil {
			return StoreSnapshot{}, fmt.Errorf("scan credential: %w", err)
		}
		if keyPath.Valid {
			p := keyPath.String
			cs.KeyFilePath = &p
		}
		creds = append(creds, cs)
	}
	if err := rows.Err(); err != nil {
		return StoreSnapshot{}, fmt.Errorf("iterate credentials: %w", err)
	}

	hosts, err := listHostsTx(ctx, tx)
	if err != nil {
		return StoreSnapshot{}, err
	}

	snippets, err := listSnippetsQuery(ctx, tx)
	if err != nil {
		return StoreSnapshot{}, err
	}

	if err := tx.Commit(); err != nil {
		return StoreSnapshot{}, err
	}

	return StoreSnapshot{
		Folders:     folders,
		Credentials: creds,
		Hosts:       hosts,
		Snippets:    snippets,
	}, nil
}

// ImportSnapshot atomically merges or replaces folders, credentials, and hosts inside a single SQLite transaction.
func (s *Store) ImportSnapshot(
	ctx context.Context,
	data ImportSnapshotData,
	mode BackupMode,
	conflict BackupConflict,
) (ImportSummary, error) {
	if mode == "" {
		mode = BackupModeMerge
	}
	if mode != BackupModeMerge && mode != BackupModeReplace {
		return ImportSummary{}, fmt.Errorf("%w: invalid import mode %q", ErrInvalid, mode)
	}
	if conflict == "" {
		conflict = BackupConflictSkip
	}
	if conflict != BackupConflictSkip && conflict != BackupConflictOverwrite {
		return ImportSummary{}, fmt.Errorf("%w: invalid conflict strategy %q", ErrInvalid, conflict)
	}

	// Structural imports must never persist secret material or executable
	// snippets, even if a crafted payload carries them. Work on a copy so the
	// caller's slice is not mutated.
	if !data.IncludeSecrets {
		data.Snippets = nil
		if len(data.Credentials) > 0 {
			creds := make([]ImportCredentialItem, len(data.Credentials))
			copy(creds, data.Credentials)
			for i := range creds {
				creds[i].SecretEncrypted = nil
				creds[i].PassphraseEncrypted = nil
				creds[i].TOTPSecretEncrypted = nil
				creds[i].HasSecretMaterial = false
			}
			data.Credentials = creds
		}
	}

	orderedFolders, err := sortFoldersTopologically(data.Folders)
	if err != nil {
		return ImportSummary{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ImportSummary{}, err
	}
	defer tx.Rollback()

	summary := ImportSummary{
		MissingSecretCredentials: make([]string, 0),
	}

	if mode == BackupModeReplace {
		for _, stmt := range []string{
			`DELETE FROM folder_jumps`,
			`DELETE FROM ssh_host_jumps`,
			`DELETE FROM ssh_sessions`,
			`DELETE FROM ssh_hosts`,
			`DELETE FROM folders`,
			`DELETE FROM credentials`,
			`DELETE FROM command_snippets`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return ImportSummary{}, fmt.Errorf("clear existing data: %w", err)
			}
		}
	}

	existingFoldersByID, existingFoldersByKey, err := loadExistingFoldersTx(ctx, tx)
	if err != nil {
		return ImportSummary{}, err
	}
	existingCredsByID, existingCredsByName, err := loadExistingCredsTx(ctx, tx)
	if err != nil {
		return ImportSummary{}, err
	}
	credAuthTypes := make(map[string]AuthType, len(existingCredsByName)+len(data.Credentials))
	for _, c := range existingCredsByName {
		credAuthTypes[c.ID] = c.AuthType
	}
	existingHostsByID, existingHostsByKey, err := loadExistingHostsTx(ctx, tx)
	if err != nil {
		return ImportSummary{}, err
	}

	now := nowUTC()
	folderIDMap := make(map[string]string, len(orderedFolders))
	foldersToWriteJumps := make([]struct {
		newFolderID string
		oldJumpIDs  []string
	}, 0, len(orderedFolders))
	for _, f := range orderedFolders {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			return ImportSummary{}, fmt.Errorf("%w: folder name cannot be empty", ErrInvalid)
		}
		var resolvedParent *string
		if f.ParentID != nil && strings.TrimSpace(*f.ParentID) != "" {
			mappedParent, ok := folderIDMap[*f.ParentID]
			if !ok {
				if _, exists := existingFoldersByID[*f.ParentID]; exists {
					mappedParent = *f.ParentID
				} else {
					return ImportSummary{}, fmt.Errorf("%w: unknown parent folder reference %q", ErrInvalid, *f.ParentID)
				}
			}
			resolvedParent = &mappedParent
		}

		key := folderLookupKey(resolvedParent, name)
		if existingID, exists := existingFoldersByKey[key]; exists && mode == BackupModeMerge {
			folderIDMap[f.ID] = existingID
			if conflict == BackupConflictOverwrite {
				if _, err := tx.ExecContext(ctx, `
					UPDATE folders SET sort_order = ?, updated_at = ? WHERE id = ?
				`, f.SortOrder, now, existingID); err != nil {
					return ImportSummary{}, classifySQLiteErr(err, ErrInvalid)
				}
				foldersToWriteJumps = append(foldersToWriteJumps, struct {
					newFolderID string
					oldJumpIDs  []string
				}{newFolderID: existingID, oldJumpIDs: f.JumpHostIDs})
				summary.FoldersImported++
			} else {
				summary.FoldersSkipped++
			}
			continue
		}

		newID := chooseImportID(f.ID, existingFoldersByID)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO folders (id, name, parent_id, sort_order, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
		`, newID, name, nullableString(resolvedParent), f.SortOrder, now, now); err != nil {
			return ImportSummary{}, classifySQLiteErr(err, ErrInvalid)
		}
		folderIDMap[f.ID] = newID
		existingFoldersByID[newID] = struct{}{}
		existingFoldersByKey[key] = newID
		foldersToWriteJumps = append(foldersToWriteJumps, struct {
			newFolderID string
			oldJumpIDs  []string
		}{newFolderID: newID, oldJumpIDs: f.JumpHostIDs})
		summary.FoldersImported++
	}

	credIDMap := make(map[string]string, len(data.Credentials))
	for _, c := range data.Credentials {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			return ImportSummary{}, fmt.Errorf("%w: credential name cannot be empty", ErrInvalid)
		}
		if !isValidAuthType(c.AuthType) {
			return ImportSummary{}, fmt.Errorf("%w: invalid credential auth_type %q", ErrInvalid, c.AuthType)
		}

		var keyPath *string
		if c.AuthType == AuthKeyFile {
			if c.KeyFilePath == nil || strings.TrimSpace(*c.KeyFilePath) == "" {
				return ImportSummary{}, fmt.Errorf("%w: credential %q with auth_type key_file requires key_file_path", ErrInvalid, name)
			}
			trimmed := strings.TrimSpace(*c.KeyFilePath)
			keyPath = &trimmed
		}

		if existingCred, exists := existingCredsByName[name]; exists && mode == BackupModeMerge {
			credIDMap[c.ID] = existingCred.ID
			if conflict == BackupConflictSkip {
				summary.CredentialsSkipped++
				continue
			}

			secretBlob := c.SecretEncrypted
			passBlob := c.PassphraseEncrypted
			totpBlob := c.TOTPSecretEncrypted
			if !data.IncludeSecrets && !c.HasSecretMaterial {
				// Preserve local encrypted secrets on structural overwrite when auth_type matches.
				if existingCred.AuthType == c.AuthType {
					secretBlob = existingCred.SecretEncrypted
				}
				if c.AuthType == AuthPrivateKey || c.AuthType == AuthKeyFile {
					passBlob = existingCred.PassphraseEncrypted
				} else {
					passBlob = nil
				}
				totpBlob = existingCred.TOTPSecretEncrypted
			}
			if c.AuthType == AuthPassword {
				passBlob = nil
			}

			if _, err := tx.ExecContext(ctx, `
				UPDATE credentials
				SET auth_type = ?, secret_encrypted = ?, key_file_path = ?, passphrase_encrypted = ?, totp_secret_encrypted = ?, updated_at = ?
				WHERE id = ?
			`, string(c.AuthType), nullableBytes(secretBlob), nullableString(keyPath), nullableBytes(passBlob), nullableBytes(totpBlob), now, existingCred.ID); err != nil {
				return ImportSummary{}, classifySQLiteErr(err, ErrInvalid)
			}
			if (c.AuthType == AuthPassword || c.AuthType == AuthPrivateKey) && len(secretBlob) == 0 {
				summary.MissingSecretCredentials = append(summary.MissingSecretCredentials, name)
			}
			credAuthTypes[existingCred.ID] = c.AuthType
			summary.CredentialsImported++
			continue
		}

		newID := chooseImportID(c.ID, existingCredsByID)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO credentials (
				id, name, auth_type, secret_encrypted, key_file_path, passphrase_encrypted, totp_secret_encrypted, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, newID, name, string(c.AuthType), nullableBytes(c.SecretEncrypted), nullableString(keyPath), nullableBytes(c.PassphraseEncrypted), nullableBytes(c.TOTPSecretEncrypted), now, now); err != nil {
			return ImportSummary{}, classifySQLiteErr(err, ErrInvalid)
		}
		credIDMap[c.ID] = newID
		existingCredsByID[newID] = struct{}{}
		credAuthTypes[newID] = c.AuthType
		existingCredsByName[name] = CredentialSecret{
			ID:                  newID,
			Name:                name,
			AuthType:            c.AuthType,
			SecretEncrypted:     c.SecretEncrypted,
			KeyFilePath:         keyPath,
			PassphraseEncrypted: c.PassphraseEncrypted,
			TOTPSecretEncrypted: c.TOTPSecretEncrypted,
		}
		if (c.AuthType == AuthPassword || c.AuthType == AuthPrivateKey) && len(c.SecretEncrypted) == 0 {
			summary.MissingSecretCredentials = append(summary.MissingSecretCredentials, name)
		}
		summary.CredentialsImported++
	}

	hostIDMap := make(map[string]string, len(data.Hosts))
	hostsToWriteJumps := make([]struct {
		newHostID  string
		oldJumpIDs []string
	}, 0, len(data.Hosts))

	// Pass 1: insert or update all host rows before writing ssh_host_jumps so arbitrary host ordering works.
	for _, h := range data.Hosts {
		proto := defaultHostProtocol(h.Protocol)
		var resolvedCredID string
		if strings.TrimSpace(h.CredentialID) != "" {
			resolvedCredID = credIDMap[h.CredentialID]
			if resolvedCredID == "" {
				if _, ok := existingCredsByID[h.CredentialID]; ok {
					resolvedCredID = h.CredentialID
				} else {
					return ImportSummary{}, fmt.Errorf("%w: host %q references missing credential %q", ErrInvalid, h.Name, h.CredentialID)
				}
			}
			if proto == ProtocolRDP && credAuthTypes[resolvedCredID] != AuthPassword {
				return ImportSummary{}, fmt.Errorf("%w: RDP host %q only supports password credentials", ErrInvalid, h.Name)
			}
		} else if proto == ProtocolSSH {
			return ImportSummary{}, fmt.Errorf("%w: host %q references missing credential %q", ErrInvalid, h.Name, h.CredentialID)
		}

		var rdpOptsCopy *RDPOptions
		if proto == ProtocolRDP {
			var copyVal RDPOptions
			if h.RDPOptions != nil {
				copyVal = *h.RDPOptions
			}
			if copyVal.ServerType == RDPServerXRDP {
				if strings.TrimSpace(copyVal.SSHCredentialID) != "" {
					rawSSHCred := strings.TrimSpace(copyVal.SSHCredentialID)
					mappedSSHCred := credIDMap[rawSSHCred]
					if mappedSSHCred == "" {
						if _, ok := existingCredsByID[rawSSHCred]; ok {
							mappedSSHCred = rawSSHCred
						} else {
							return ImportSummary{}, fmt.Errorf("%w: RDP host %q references missing SSH credential %q", ErrInvalid, h.Name, rawSSHCred)
						}
					}
					if !isValidAuthType(credAuthTypes[mappedSSHCred]) {
						return ImportSummary{}, fmt.Errorf("%w: RDP host %q SSH credential %q has invalid auth_type", ErrInvalid, h.Name, rawSSHCred)
					}
					copyVal.SSHCredentialID = mappedSSHCred
				}
			} else {
				copyVal.SSHPort = 0
				copyVal.SSHUsername = ""
				copyVal.SSHCredentialID = ""
			}
			rdpOptsCopy = &copyVal
		}

		var vncOptsCopy *VNCOptions
		if proto == ProtocolVNC {
			var copyVal VNCOptions
			if h.VNCOptions != nil {
				copyVal = *h.VNCOptions
			}
			if strings.TrimSpace(copyVal.VNCCredentialID) != "" {
				rawVncCred := strings.TrimSpace(copyVal.VNCCredentialID)
				mappedVncCred := credIDMap[rawVncCred]
				if mappedVncCred == "" {
					if _, ok := existingCredsByID[rawVncCred]; ok {
						mappedVncCred = rawVncCred
					} else {
						return ImportSummary{}, fmt.Errorf("%w: VNC host %q references missing VNC credential %q", ErrInvalid, h.Name, rawVncCred)
					}
				}
				if credAuthTypes[mappedVncCred] != AuthPassword {
					return ImportSummary{}, fmt.Errorf("%w: VNC host %q VNC credential must use password auth_type", ErrInvalid, h.Name)
				}
				copyVal.VNCCredentialID = mappedVncCred
			}
			vncOptsCopy = &copyVal
		}

		var resolvedFolderID *string
		if h.FolderID != nil && strings.TrimSpace(*h.FolderID) != "" {
			mappedFolder := folderIDMap[*h.FolderID]
			if mappedFolder == "" {
				if _, ok := existingFoldersByID[*h.FolderID]; ok {
					mappedFolder = *h.FolderID
				} else {
					return ImportSummary{}, fmt.Errorf("%w: host %q references missing folder %q", ErrInvalid, h.Name, *h.FolderID)
				}
			}
			resolvedFolderID = &mappedFolder
		}

		in := HostInput{
			FolderID:          resolvedFolderID,
			Name:              h.Name,
			Protocol:          proto,
			Address:           h.Address,
			Port:              h.Port,
			Username:          h.Username,
			CredentialID:      resolvedCredID,
			KeepaliveSec:      h.KeepaliveSec,
			TimeoutSec:        h.TimeoutSec,
			Tags:              h.Tags,
			Notes:             h.Notes,
			DisableSFTP:       h.DisableSFTP,
			IgnoreFolderJumps: h.IgnoreFolderJumps,
			RDPOptions:        rdpOptsCopy,
			VNCOptions:        vncOptsCopy,
			SortOrder:         h.SortOrder,
			JumpHostIDs:       nil,
		}
		normalized, tagsJSON, rdpOptsJSON, vncOptsJSON, err := validateHostInput(chooseImportID(h.ID, existingHostsByID), in)
		if err != nil {
			return ImportSummary{}, err
		}
		var normalizedVNCCredID, normalizedRDPSSHCredID string
		if normalized.VNCOptions != nil {
			normalizedVNCCredID = normalized.VNCOptions.VNCCredentialID
		}
		if normalized.RDPOptions != nil {
			normalizedRDPSSHCredID = normalized.RDPOptions.SSHCredentialID
		}

		matchedID := ""
		if mode == BackupModeMerge {
			if _, ok := existingHostsByID[h.ID]; ok {
				matchedID = h.ID
			} else if idByKey, ok := existingHostsByKey[hostLookupKey(normalized.Protocol, normalized.Name, normalized.Address, normalized.Port, normalized.Username)]; ok {
				matchedID = idByKey
			}
		}

		if matchedID != "" {
			hostIDMap[h.ID] = matchedID
			if conflict == BackupConflictSkip {
				summary.HostsSkipped++
				continue
			}

			if normalized.Protocol != ProtocolSSH {
				var used int
				err := tx.QueryRowContext(ctx, `
					SELECT 1 FROM ssh_host_jumps WHERE jump_host_id = ?
					UNION ALL
					SELECT 1 FROM folder_jumps WHERE jump_host_id = ?
					LIMIT 1
				`, matchedID, matchedID).Scan(&used)
				if err == nil {
					return ImportSummary{}, fmt.Errorf("%w: host %q is used as a jump host and cannot be overwritten as %s", ErrConflict, normalized.Name, strings.ToUpper(string(normalized.Protocol)))
				}
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return ImportSummary{}, err
				}
			}

			if _, err := tx.ExecContext(ctx, `
				UPDATE ssh_hosts
				SET folder_id = ?, name = ?, protocol = ?, address = ?, port = ?, username = ?, credential_id = ?, vnc_credential_id = ?, rdp_ssh_credential_id = ?,
				    keepalive_sec = ?, timeout_sec = ?, tags_json = ?, notes = ?, disable_sftp = ?, ignore_folder_jumps = ?,
				    rdp_options_json = ?, vnc_options_json = ?, sort_order = ?, updated_at = ?
				WHERE id = ?
			`, nullableString(normalized.FolderID), normalized.Name, string(normalized.Protocol), normalized.Address,
				normalized.Port, normalized.Username, nullableNonEmptyString(normalized.CredentialID), nullableNonEmptyString(normalizedVNCCredID), nullableNonEmptyString(normalizedRDPSSHCredID),
				normalized.KeepaliveSec, normalized.TimeoutSec, tagsJSON, normalized.Notes,
				boolToInt(normalized.DisableSFTP), boolToInt(normalized.IgnoreFolderJumps), rdpOptsJSON, vncOptsJSON, normalized.SortOrder, now, matchedID); err != nil {
				return ImportSummary{}, classifySQLiteErr(err, ErrInvalid)
			}
			hostsToWriteJumps = append(hostsToWriteJumps, struct {
				newHostID  string
				oldJumpIDs []string
			}{newHostID: matchedID, oldJumpIDs: h.JumpHostIDs})
			summary.HostsImported++
			continue
		}

		newID := chooseImportID(h.ID, existingHostsByID)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO ssh_hosts (
				id, folder_id, name, protocol, address, port, username, credential_id, vnc_credential_id, rdp_ssh_credential_id,
				keepalive_sec, timeout_sec, tags_json, notes, disable_sftp, ignore_folder_jumps,
				rdp_options_json, vnc_options_json, sort_order, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, newID, nullableString(normalized.FolderID), normalized.Name, string(normalized.Protocol), normalized.Address,
			normalized.Port, normalized.Username, nullableNonEmptyString(normalized.CredentialID), nullableNonEmptyString(normalizedVNCCredID), nullableNonEmptyString(normalizedRDPSSHCredID),
			normalized.KeepaliveSec, normalized.TimeoutSec, tagsJSON, normalized.Notes,
			boolToInt(normalized.DisableSFTP), boolToInt(normalized.IgnoreFolderJumps), rdpOptsJSON, vncOptsJSON, normalized.SortOrder, now, now); err != nil {
			return ImportSummary{}, classifySQLiteErr(err, ErrInvalid)
		}
		hostIDMap[h.ID] = newID
		existingHostsByID[newID] = struct{}{}
		existingHostsByKey[hostLookupKey(normalized.Protocol, normalized.Name, normalized.Address, normalized.Port, normalized.Username)] = newID
		hostsToWriteJumps = append(hostsToWriteJumps, struct {
			newHostID  string
			oldJumpIDs []string
		}{newHostID: newID, oldJumpIDs: h.JumpHostIDs})
		summary.HostsImported++
	}

	// Pass 2: resolve and persist jump chains.
	for _, item := range hostsToWriteJumps {
		mappedJumps := make([]string, 0, len(item.oldJumpIDs))
		for _, oldJumpID := range item.oldJumpIDs {
			trimmed := strings.TrimSpace(oldJumpID)
			if trimmed == "" {
				return ImportSummary{}, fmt.Errorf("%w: jump_host_id cannot be blank", ErrInvalid)
			}
			mappedJump := hostIDMap[trimmed]
			if mappedJump == "" {
				if _, ok := existingHostsByID[trimmed]; ok {
					mappedJump = trimmed
				} else {
					return ImportSummary{}, fmt.Errorf("%w: unknown jump_host_id %q", ErrInvalid, oldJumpID)
				}
			}
			mappedJumps = append(mappedJumps, mappedJump)
		}
		cleanJumps, err := validateJumpIDs(item.newHostID, mappedJumps)
		if err != nil {
			return ImportSummary{}, err
		}
		if err := ensureJumpHostsExistTx(ctx, tx, cleanJumps); err != nil {
			return ImportSummary{}, err
		}
		if err := replaceHostJumpsTx(ctx, tx, item.newHostID, cleanJumps); err != nil {
			return ImportSummary{}, err
		}
	}

	// Pass 2b: resolve and persist folder jump chains now that all hosts exist.
	for _, item := range foldersToWriteJumps {
		mappedJumps := make([]string, 0, len(item.oldJumpIDs))
		for _, oldJumpID := range item.oldJumpIDs {
			trimmed := strings.TrimSpace(oldJumpID)
			if trimmed == "" {
				return ImportSummary{}, fmt.Errorf("%w: folder jump_host_id cannot be blank", ErrInvalid)
			}
			mappedJump := hostIDMap[trimmed]
			if mappedJump == "" {
				if _, ok := existingHostsByID[trimmed]; ok {
					mappedJump = trimmed
				} else {
					return ImportSummary{}, fmt.Errorf("%w: folder references unknown jump_host_id %q", ErrInvalid, oldJumpID)
				}
			}
			mappedJumps = append(mappedJumps, mappedJump)
		}
		cleanJumps, err := validateJumpIDs("", mappedJumps)
		if err != nil {
			return ImportSummary{}, err
		}
		if err := ensureJumpHostsExistTx(ctx, tx, cleanJumps); err != nil {
			return ImportSummary{}, err
		}
		if err := replaceFolderJumpsTx(ctx, tx, item.newFolderID, cleanJumps); err != nil {
			return ImportSummary{}, err
		}
	}

	// Pass 3: import command snippets (backward-compatible when old backups omit snippets).
	existingSnippetsByID, existingSnippetsByKey, err := loadExistingSnippetsTx(ctx, tx)
	if err != nil {
		return ImportSummary{}, err
	}
	for _, sn := range data.Snippets {
		sendEnter := sn.SendEnter
		norm, err := normalizeSnippetInput(SnippetInput{
			Name:        sn.Name,
			Category:    sn.Category,
			Command:     sn.Command,
			Description: sn.Description,
			Tags:        sn.Tags,
			SendEnter:   &sendEnter,
			Pinned:      sn.Pinned,
			SortOrder:   sn.SortOrder,
		})
		if err != nil {
			return ImportSummary{}, err
		}
		tagsJSON, err := encodeSnippetTagsJSON(norm.tags)
		if err != nil {
			return ImportSummary{}, err
		}

		matchedID := ""
		if mode == BackupModeMerge {
			if sn.ID != "" {
				if _, ok := existingSnippetsByID[sn.ID]; ok {
					matchedID = sn.ID
				}
			}
			if matchedID == "" {
				if id, ok := existingSnippetsByKey[snippetLookupKey(norm.category, norm.name)]; ok {
					matchedID = id
				}
			}
		}

		if matchedID != "" {
			if conflict == BackupConflictSkip {
				summary.SnippetsSkipped++
				continue
			}
			if _, err := tx.ExecContext(ctx, `
				UPDATE command_snippets
				SET name = ?, category = ?, command = ?, description = ?, tags_json = ?,
				    send_enter = ?, pinned = ?, sort_order = ?, updated_at = ?
				WHERE id = ?
			`, norm.name, norm.category, norm.command, norm.description, tagsJSON,
				boolToInt(norm.sendEnter), boolToInt(norm.pinned), norm.sortOrder, now, matchedID); err != nil {
				return ImportSummary{}, classifySQLiteErr(err, ErrInvalid)
			}
			existingSnippetsByKey[snippetLookupKey(norm.category, norm.name)] = matchedID
			summary.SnippetsImported++
			continue
		}

		newID := chooseImportID(sn.ID, existingSnippetsByID)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO command_snippets (
				id, name, category, command, description, tags_json,
				send_enter, pinned, sort_order, use_count, last_used_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, newID, norm.name, norm.category, norm.command, norm.description, tagsJSON,
			boolToInt(norm.sendEnter), boolToInt(norm.pinned), norm.sortOrder,
			max(0, sn.UseCount), nullableString(sn.LastUsedAt), now, now); err != nil {
			return ImportSummary{}, classifySQLiteErr(err, ErrInvalid)
		}
		existingSnippetsByID[newID] = struct{}{}
		existingSnippetsByKey[snippetLookupKey(norm.category, norm.name)] = newID
		summary.SnippetsImported++
	}

	if err := tx.Commit(); err != nil {
		return ImportSummary{}, err
	}
	return summary, nil
}

func sortFoldersTopologically(folders []Folder) ([]Folder, error) {
	byID := make(map[string]Folder, len(folders))
	for _, f := range folders {
		if f.ID == "" {
			return nil, fmt.Errorf("%w: backup folder is missing id", ErrInvalid)
		}
		byID[f.ID] = f
	}

	state := make(map[string]int, len(folders)) // 0=unvisited, 1=visiting, 2=done
	ordered := make([]Folder, 0, len(folders))

	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case 1:
			return fmt.Errorf("%w: cycle detected in imported folders", ErrInvalid)
		case 2:
			return nil
		}
		state[id] = 1
		f := byID[id]
		if f.ParentID != nil && *f.ParentID != "" {
			if _, ok := byID[*f.ParentID]; ok {
				if err := visit(*f.ParentID); err != nil {
					return err
				}
			}
		}
		state[id] = 2
		ordered = append(ordered, f)
		return nil
	}

	for _, f := range folders {
		if err := visit(f.ID); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

func chooseImportID(preferred string, used map[string]struct{}) string {
	trimmed := strings.TrimSpace(preferred)
	if trimmed != "" {
		if _, taken := used[trimmed]; !taken {
			return trimmed
		}
	}
	return uuid.NewString()
}

func folderLookupKey(parentID *string, name string) string {
	p := ""
	if parentID != nil {
		p = *parentID
	}
	return p + "\x00" + name
}

func hostLookupKey(protocol HostProtocol, name, address string, port int, username string) string {
	return fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%s", defaultHostProtocol(protocol), name, address, port, username)
}

func snippetLookupKey(category, name string) string {
	return strings.ToLower(strings.TrimSpace(category)) + "\x00" + strings.ToLower(strings.TrimSpace(name))
}

func loadExistingSnippetsTx(ctx context.Context, tx *sql.Tx) (map[string]struct{}, map[string]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, category, name FROM command_snippets`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	byID := make(map[string]struct{})
	byKey := make(map[string]string)
	for rows.Next() {
		var id, category, name string
		if err := rows.Scan(&id, &category, &name); err != nil {
			return nil, nil, err
		}
		byID[id] = struct{}{}
		byKey[snippetLookupKey(category, name)] = id
	}
	return byID, byKey, rows.Err()
}

func loadExistingFoldersTx(ctx context.Context, tx *sql.Tx) (map[string]struct{}, map[string]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name, parent_id FROM folders`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	byID := make(map[string]struct{})
	byKey := make(map[string]string)
	for rows.Next() {
		var id, name string
		var parentID sql.NullString
		if err := rows.Scan(&id, &name, &parentID); err != nil {
			return nil, nil, err
		}
		byID[id] = struct{}{}
		var pPtr *string
		if parentID.Valid {
			p := parentID.String
			pPtr = &p
		}
		byKey[folderLookupKey(pPtr, name)] = id
	}
	return byID, byKey, rows.Err()
}

func loadExistingCredsTx(ctx context.Context, tx *sql.Tx) (map[string]struct{}, map[string]CredentialSecret, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, name, auth_type, secret_encrypted, key_file_path, passphrase_encrypted, totp_secret_encrypted
		FROM credentials
	`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	byID := make(map[string]struct{})
	byName := make(map[string]CredentialSecret)
	for rows.Next() {
		var cs CredentialSecret
		var keyPath sql.NullString
		if err := rows.Scan(
			&cs.ID, &cs.Name, &cs.AuthType, &cs.SecretEncrypted, &keyPath, &cs.PassphraseEncrypted, &cs.TOTPSecretEncrypted,
		); err != nil {
			return nil, nil, err
		}
		if keyPath.Valid {
			p := keyPath.String
			cs.KeyFilePath = &p
		}
		byID[cs.ID] = struct{}{}
		byName[cs.Name] = cs
	}
	return byID, byName, rows.Err()
}

func loadExistingHostsTx(ctx context.Context, tx *sql.Tx) (map[string]struct{}, map[string]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, protocol, name, address, port, username FROM ssh_hosts`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	byID := make(map[string]struct{})
	byKey := make(map[string]string)
	for rows.Next() {
		var id, proto, name, addr, user string
		var port int
		if err := rows.Scan(&id, &proto, &name, &addr, &port, &user); err != nil {
			return nil, nil, err
		}
		byID[id] = struct{}{}
		byKey[hostLookupKey(HostProtocol(proto), name, addr, port, user)] = id
	}
	if err := rows.Err(); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	return byID, byKey, nil
}

func listHostsTx(ctx context.Context, tx *sql.Tx) ([]SSHHost, error) {
	rows, err := tx.QueryContext(ctx, `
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

	jRows, err := tx.QueryContext(ctx, `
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
