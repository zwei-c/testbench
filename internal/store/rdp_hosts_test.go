package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMigrateLegacyHostsNullableCredential(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	legacyDDL := `
PRAGMA foreign_keys = ON;
CREATE TABLE credentials (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    auth_type TEXT NOT NULL,
    secret_encrypted BLOB,
    key_file_path TEXT,
    passphrase_encrypted BLOB,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE folders (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    parent_id TEXT REFERENCES folders(id) ON DELETE CASCADE,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE ssh_hosts (
    id TEXT PRIMARY KEY,
    folder_id TEXT REFERENCES folders(id) ON DELETE SET NULL,
    name TEXT NOT NULL,
    address TEXT NOT NULL,
    port INTEGER NOT NULL DEFAULT 22,
    username TEXT NOT NULL,
    credential_id TEXT NOT NULL REFERENCES credentials(id) ON DELETE RESTRICT,
    keepalive_sec INTEGER NOT NULL DEFAULT 15,
    timeout_sec INTEGER NOT NULL DEFAULT 10,
    tags_json TEXT NOT NULL DEFAULT '[]',
    notes TEXT NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE ssh_host_jumps (
    host_id TEXT NOT NULL REFERENCES ssh_hosts(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    jump_host_id TEXT NOT NULL REFERENCES ssh_hosts(id) ON DELETE RESTRICT,
    PRIMARY KEY (host_id, seq)
);
CREATE TABLE folder_jumps (
    folder_id TEXT NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    jump_host_id TEXT NOT NULL REFERENCES ssh_hosts(id) ON DELETE RESTRICT,
    PRIMARY KEY (folder_id, seq)
);
INSERT INTO credentials (id, name, auth_type, secret_encrypted, created_at, updated_at)
VALUES ('cred-1', 'pw', 'password', X'0102', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO folders (id, name, sort_order, created_at, updated_at)
VALUES ('fld-1', 'lab', 0, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO ssh_hosts (id, folder_id, name, address, port, username, credential_id, created_at, updated_at)
VALUES
  ('jump-1', 'fld-1', 'bastion', '10.0.0.1', 22, 'ops', 'cred-1', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  ('host-1', 'fld-1', 'dut', '10.0.0.2', 22, 'root', 'cred-1', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO ssh_host_jumps (host_id, seq, jump_host_id) VALUES ('host-1', 0, 'jump-1');
INSERT INTO folder_jumps (folder_id, seq, jump_host_id) VALUES ('fld-1', 0, 'jump-1');
`
	if _, err := rawDB.ExecContext(ctx, legacyDDL); err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed legacy schema: %v", err)
	}
	_ = rawDB.Close()

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open Store with migration: %v", err)
	}
	defer func() { _ = st.Close() }()

	notNull, err := columnIsNotNull(ctx, st.db, "ssh_hosts", "credential_id")
	if err != nil {
		t.Fatalf("check credential_id nullability: %v", err)
	}
	if notNull {
		t.Fatalf("expected credential_id to become nullable after migration")
	}

	existing, err := st.GetHost(ctx, "host-1")
	if err != nil {
		t.Fatalf("get migrated host: %v", err)
	}
	if existing.Protocol != ProtocolSSH || existing.CredentialID != "cred-1" || !reflect.DeepEqual(existing.JumpHostIDs, []string{"jump-1"}) {
		t.Fatalf("unexpected migrated host: %+v", existing)
	}

	// Verify creating an RDP host without a credential works after migration.
	rdpHost, err := st.CreateHost(ctx, HostInput{
		Name:     "win-manual",
		Protocol: ProtocolRDP,
		Address:  "192.168.10.20",
	})
	if err != nil {
		t.Fatalf("create credential-less RDP host after migration: %v", err)
	}
	if rdpHost.Port != 3389 || rdpHost.CredentialID != "" || rdpHost.Protocol != ProtocolRDP {
		t.Fatalf("unexpected RDP host defaults: %+v", rdpHost)
	}
}

func TestRDPHostValidationJumpConstraintsAndBackup(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	pwCred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:            "win-pw",
		AuthType:        AuthPassword,
		SecretEncrypted: []byte("pw"),
	})
	if err != nil {
		t.Fatalf("create pw cred: %v", err)
	}
	keyCred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:            "ssh-key",
		AuthType:        AuthPrivateKey,
		SecretEncrypted: []byte("key"),
	})
	if err != nil {
		t.Fatalf("create key cred: %v", err)
	}

	sshJump := createTestCredAndHost(t, st, keyCred.ID, nil, "bastion", "10.0.0.1", nil, false)
	folder, err := st.CreateFolder(ctx, FolderInput{
		Name:        "rdp-lab",
		JumpHostIDs: []string{sshJump.ID},
	})
	if err != nil {
		t.Fatalf("create folder: %v", err)
	}

	// Reject private key credential on RDP host.
	if _, err := st.CreateHost(ctx, HostInput{
		Name:         "bad-cred-rdp",
		Protocol:     ProtocolRDP,
		Address:      "10.1.0.5",
		Username:     "Administrator",
		CredentialID: keyCred.ID,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for private_key cred on RDP host, got %v", err)
	}

	// Reject binding credential without username on RDP host.
	if _, err := st.CreateHost(ctx, HostInput{
		Name:         "bad-no-user-rdp",
		Protocol:     ProtocolRDP,
		Address:      "10.1.0.6",
		CredentialID: pwCred.ID,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for RDP cred without username, got %v", err)
	}

	// Reject control character injection in RDP options/address.
	if _, err := st.CreateHost(ctx, HostInput{
		Name:     "bad-domain",
		Protocol: ProtocolRDP,
		Address:  "10.1.0.7",
		RDPOptions: &RDPOptions{
			Domain: "CORP\r\nshell:s:evil",
		},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for CR/LF injection in RDP domain, got %v", err)
	}

	// Create RDP host with folder jump inheritance + custom windowed options.
	rdpAuto, err := st.CreateHost(ctx, HostInput{
		FolderID:     &folder.ID,
		Name:         "win-dut-auto",
		Protocol:     ProtocolRDP,
		Address:      "10.1.0.10",
		Username:     "Administrator",
		CredentialID: pwCred.ID,
		RDPOptions: &RDPOptions{
			Domain:    "LAB",
			AudioMode: RDPAudioRemote,
		},
	})
	if err != nil {
		t.Fatalf("create RDP host: %v", err)
	}

	rdpManual, err := st.CreateHost(ctx, HostInput{
		Name:     "win-dut-manual",
		Protocol: ProtocolRDP,
		Address:  "10.1.0.11",
	})
	if err != nil {
		t.Fatalf("create credential-less RDP host: %v", err)
	}

	// RDP host inherits folder jump chain.
	chain, err := st.GetHostChain(ctx, rdpAuto.ID)
	if err != nil {
		t.Fatalf("GetHostChain rdpAuto: %v", err)
	}
	if !reflect.DeepEqual(chainIDs(chain), []string{sshJump.ID, rdpAuto.ID}) {
		t.Fatalf("expected RDP chain [%s %s], got %v", sshJump.ID, rdpAuto.ID, chainIDs(chain))
	}

	// Reject using RDP host as jump host on host or folder.
	if _, err := st.CreateHost(ctx, HostInput{
		Name:         "via-rdp-bad",
		Protocol:     ProtocolSSH,
		Address:      "10.1.0.12",
		Username:     "root",
		CredentialID: keyCred.ID,
		JumpHostIDs:  []string{rdpAuto.ID},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid when using RDP host as jump hop, got %v", err)
	}
	if _, err := st.CreateFolder(ctx, FolderInput{
		Name:        "bad-rdp-folder-jump",
		JumpHostIDs: []string{rdpAuto.ID},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid when using RDP host as folder jump, got %v", err)
	}

	// Reject switching an SSH jump host to RDP while referenced.
	if _, err := st.UpdateHost(ctx, sshJump.ID, HostInput{
		Name:         sshJump.Name,
		Protocol:     ProtocolRDP,
		Address:      sshJump.Address,
		Port:         3389,
		Username:     sshJump.Username,
		CredentialID: pwCred.ID,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict converting active jump host to RDP, got %v", err)
	}

	// Export and replace-import round-trip preserves RDP fields, options, and nullable credentials.
	snap, err := st.ExportSnapshot(ctx)
	if err != nil {
		t.Fatalf("export snapshot: %v", err)
	}

	st2 := openTestStore(t)
	importCreds := make([]ImportCredentialItem, 0, len(snap.Credentials))
	for _, c := range snap.Credentials {
		importCreds = append(importCreds, ImportCredentialItem{
			ID:                  c.ID,
			Name:                c.Name,
			AuthType:            c.AuthType,
			SecretEncrypted:     c.SecretEncrypted,
			KeyFilePath:         c.KeyFilePath,
			PassphraseEncrypted: c.PassphraseEncrypted,
			TOTPSecretEncrypted: c.TOTPSecretEncrypted,
			HasSecretMaterial:   true,
		})
	}
	// Verify legacy host payload with empty Protocol imports as SSH too.
	hostsWithLegacy := append([]SSHHost{}, snap.Hosts...)
	hostsWithLegacy = append(hostsWithLegacy, SSHHost{
		ID:           "legacy-ssh-id",
		Name:         "legacy-ssh",
		Address:      "10.2.0.1",
		Port:         22,
		Username:     "root",
		CredentialID: keyCred.ID,
	})

	if _, err := st2.ImportSnapshot(ctx, ImportSnapshotData{
		IncludeSecrets: true,
		Folders:        snap.Folders,
		Credentials:    importCreds,
		Hosts:          hostsWithLegacy,
	}, BackupModeReplace, BackupConflictOverwrite); err != nil {
		t.Fatalf("import snapshot: %v", err)
	}

	gotAuto, err := st2.GetHost(ctx, rdpAuto.ID)
	if err != nil {
		t.Fatalf("get imported rdpAuto: %v", err)
	}
	if gotAuto.Protocol != ProtocolRDP || gotAuto.RDPOptions == nil || gotAuto.RDPOptions.Domain != "LAB" || gotAuto.RDPOptions.AudioMode != RDPAudioRemote || gotAuto.RDPOptions.KeyboardHookMode != RDPKeyboardRemote {
		t.Fatalf("imported rdpAuto mismatch: %+v", gotAuto)
	}
	gotManual, err := st2.GetHost(ctx, rdpManual.ID)
	if err != nil {
		t.Fatalf("get imported rdpManual: %v", err)
	}
	if gotManual.Protocol != ProtocolRDP || gotManual.CredentialID != "" {
		t.Fatalf("imported rdpManual mismatch: %+v", gotManual)
	}
	gotLegacy, err := st2.GetHost(ctx, "legacy-ssh-id")
	if err != nil {
		t.Fatalf("get imported legacy-ssh: %v", err)
	}
	if gotLegacy.Protocol != ProtocolSSH {
		t.Fatalf("expected legacy empty protocol to import as ssh, got %q", gotLegacy.Protocol)
	}
}

func TestRDPOptionsUnmarshalLegacyAndUnknownKeys(t *testing.T) {
	legacyPayload := `{
		"domain": "CORP",
		"screen_mode": "windowed",
		"width": 1600,
		"height": 900,
		"smart_sizing": true,
		"multi_mon": true,
		"redirect_clipboard": false,
		"redirect_drives": true,
		"admin_session": true,
		"ignore_cert_warning": false,
		"audio_mode": "remote"
	}`

	var opts RDPOptions
	dec := json.NewDecoder(bytes.NewBufferString(legacyPayload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&opts); err != nil {
		t.Fatalf("expected legacy 5 keys to be ignored, got error: %v", err)
	}
	if opts.Domain != "CORP" ||
		opts.RedirectClipboard == nil || *opts.RedirectClipboard != false ||
		!opts.RedirectDrives ||
		!opts.AdminSession ||
		opts.IgnoreCertWarning == nil || *opts.IgnoreCertWarning != false ||
		opts.AudioMode != RDPAudioRemote {
		t.Fatalf("unexpected decoded RDPOptions: %+v", opts)
	}

	// Unknown keys must still be rejected.
	unknownPayload := `{"domain":"CORP","unknown_option":true}`
	var bad RDPOptions
	if err := json.Unmarshal([]byte(unknownPayload), &bad); err == nil {
		t.Fatal("expected error for unknown key in RDPOptions, got nil")
	}
	decBad := json.NewDecoder(bytes.NewBufferString(unknownPayload))
	decBad.DisallowUnknownFields()
	if err := decBad.Decode(&bad); err == nil {
		t.Fatal("expected DisallowUnknownFields decoder to reject unknown key in RDPOptions, got nil")
	}
}

func TestMigratePhase4HostsToXRDPSSHSchema(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "phase4.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open phase4 sqlite: %v", err)
	}
	phase4DDL := `
PRAGMA foreign_keys = ON;
CREATE TABLE credentials (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    auth_type TEXT NOT NULL CHECK (auth_type IN ('password', 'private_key', 'key_file')),
    secret_encrypted BLOB,
    key_file_path TEXT,
    passphrase_encrypted BLOB,
    totp_secret_encrypted BLOB,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE folders (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    parent_id TEXT REFERENCES folders(id) ON DELETE CASCADE,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE ssh_hosts (
    id TEXT PRIMARY KEY,
    folder_id TEXT REFERENCES folders(id) ON DELETE SET NULL,
    name TEXT NOT NULL,
    protocol TEXT NOT NULL DEFAULT 'ssh' CHECK (protocol IN ('ssh', 'rdp', 'vnc')),
    address TEXT NOT NULL,
    port INTEGER NOT NULL DEFAULT 22,
    username TEXT NOT NULL DEFAULT '',
    credential_id TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
    vnc_credential_id TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
    keepalive_sec INTEGER NOT NULL DEFAULT 15,
    timeout_sec INTEGER NOT NULL DEFAULT 10,
    tags_json TEXT NOT NULL DEFAULT '[]',
    notes TEXT NOT NULL DEFAULT '',
    disable_sftp INTEGER NOT NULL DEFAULT 0,
    ignore_folder_jumps INTEGER NOT NULL DEFAULT 0,
    rdp_options_json TEXT NOT NULL DEFAULT '{}',
    vnc_options_json TEXT NOT NULL DEFAULT '{}',
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE folder_jumps (
    folder_id TEXT NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    jump_host_id TEXT NOT NULL REFERENCES ssh_hosts(id) ON DELETE RESTRICT,
    PRIMARY KEY (folder_id, seq)
);
CREATE TABLE ssh_host_jumps (
    host_id TEXT NOT NULL REFERENCES ssh_hosts(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    jump_host_id TEXT NOT NULL REFERENCES ssh_hosts(id) ON DELETE RESTRICT,
    PRIMARY KEY (host_id, seq),
    CHECK (host_id != jump_host_id)
);
INSERT INTO credentials (id, name, auth_type, secret_encrypted, created_at, updated_at)
VALUES
  ('cred-ssh', 'ssh-key', 'private_key', X'0102', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  ('cred-rdp', 'rdp-pw', 'password', X'0304', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO ssh_hosts (id, name, protocol, address, port, username, credential_id, rdp_options_json, created_at, updated_at)
VALUES
  ('jump-1', 'bastion', 'ssh', '10.0.0.1', 22, 'ops', 'cred-ssh', '{}', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  ('xrdp-legacy', 'ubuntu-xrdp', 'rdp', '10.0.0.8', 3389, 'ubuntu', 'cred-rdp', '{"server_type":"xrdp"}', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO ssh_host_jumps (host_id, seq, jump_host_id) VALUES ('xrdp-legacy', 0, 'jump-1');
`
	if _, err := rawDB.ExecContext(ctx, phase4DDL); err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed phase4 schema: %v", err)
	}
	_ = rawDB.Close()

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open Store with xRDP SSH migration: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Idempotent re-open must also succeed.
	_ = st.Close()
	st, err = Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("re-open Store after xRDP SSH migration: %v", err)
	}

	hasCol, err := hasColumn(ctx, st.db, "ssh_hosts", "rdp_ssh_credential_id")
	if err != nil || !hasCol {
		t.Fatalf("expected rdp_ssh_credential_id column after migration (hasCol=%v, err=%v)", hasCol, err)
	}
	var idxName string
	if err := st.db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='index' AND name='idx_ssh_hosts_rdp_ssh_cred'`).Scan(&idxName); err != nil {
		t.Fatalf("expected idx_ssh_hosts_rdp_ssh_cred index after migration: %v", err)
	}

	migrated, err := st.GetHost(ctx, "xrdp-legacy")
	if err != nil {
		t.Fatalf("get migrated xrdp host: %v", err)
	}
	if !migrated.SupportsSFTP() || migrated.EffectiveSSHPort() != 22 || migrated.EffectiveSFTPUsername() != "ubuntu" || migrated.EffectiveSFTPCredentialID() != "cred-rdp" {
		t.Fatalf("unexpected migrated xrdp host effective SFTP: %+v (opts=%+v)", migrated, migrated.RDPOptions)
	}
	if !reflect.DeepEqual(migrated.JumpHostIDs, []string{"jump-1"}) {
		t.Fatalf("expected migrated jump chain preserved, got %v", migrated.JumpHostIDs)
	}

	// Creating an xRDP host referencing ssh_credential_id enforces ON DELETE RESTRICT.
	xrdpNew, err := st.CreateHost(ctx, HostInput{
		Name:     "xrdp-with-key",
		Protocol: ProtocolRDP,
		Address:  "10.0.0.9",
		RDPOptions: &RDPOptions{
			ServerType:      RDPServerXRDP,
			SSHPort:         2222,
			SSHUsername:     "dev",
			SSHCredentialID: "cred-ssh",
		},
	})
	if err != nil {
		t.Fatalf("create xrdp host after migration: %v", err)
	}
	if xrdpNew.EffectiveSSHPort() != 2222 || xrdpNew.EffectiveSFTPUsername() != "dev" || xrdpNew.EffectiveSFTPCredentialID() != "cred-ssh" {
		t.Fatalf("unexpected xrdpNew effective SFTP fields: %+v", xrdpNew.RDPOptions)
	}
	if err := st.DeleteCredential(ctx, "cred-ssh"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict deleting credential referenced by rdp_ssh_credential_id, got %v", err)
	}
}

func TestXRDPOptionsValidationFKClearingAndHelpers(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	pwCred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:            "rdp-pw",
		AuthType:        AuthPassword,
		SecretEncrypted: []byte("pw"),
	})
	if err != nil {
		t.Fatalf("create pw cred: %v", err)
	}
	keyCred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:            "ssh-privkey",
		AuthType:        AuthPrivateKey,
		SecretEncrypted: []byte("pem"),
	})
	if err != nil {
		t.Fatalf("create key cred: %v", err)
	}
	keyFilePath := "/home/user/.ssh/id_ed25519"
	keyFileCred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:        "ssh-keyfile",
		AuthType:    AuthKeyFile,
		KeyFilePath: &keyFilePath,
	})
	if err != nil {
		t.Fatalf("create key_file cred: %v", err)
	}

	// Reject invalid ssh_port and control chars in ssh_username.
	for _, badPort := range []int{-1, 65536} {
		if _, err := st.CreateHost(ctx, HostInput{
			Name:     "bad-xrdp-port",
			Protocol: ProtocolRDP,
			Address:  "10.1.0.1",
			RDPOptions: &RDPOptions{
				ServerType: RDPServerXRDP,
				SSHPort:    badPort,
			},
		}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for xRDP ssh_port=%d, got %v", badPort, err)
		}
	}
	if _, err := st.CreateHost(ctx, HostInput{
		Name:     "bad-xrdp-user",
		Protocol: ProtocolRDP,
		Address:  "10.1.0.1",
		RDPOptions: &RDPOptions{
			ServerType:  RDPServerXRDP,
			SSHUsername: "ops\nbad",
		},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for xRDP ssh_username control char, got %v", err)
	}
	if _, err := st.CreateHost(ctx, HostInput{
		Name:     "missing-xrdp-cred",
		Protocol: ProtocolRDP,
		Address:  "10.1.0.1",
		RDPOptions: &RDPOptions{
			ServerType:      RDPServerXRDP,
			SSHUsername:     "ops",
			SSHCredentialID: "non-existent",
		},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for missing rdp_ssh_credential_id, got %v", err)
	}

	// Windows RDP always reports SupportsSFTP=false and empty SFTP helpers even with Username+CredentialID.
	winHost, err := st.CreateHost(ctx, HostInput{
		Name:         "win-box",
		Protocol:     ProtocolRDP,
		Address:      "10.1.0.2",
		Username:     "Administrator",
		CredentialID: pwCred.ID,
		RDPOptions: &RDPOptions{
			ServerType:      RDPServerWindows,
			SSHPort:         2222,
			SSHUsername:     "ignored",
			SSHCredentialID: keyCred.ID,
		},
	})
	if err != nil {
		t.Fatalf("create windows RDP host: %v", err)
	}
	if winHost.SupportsSFTP() || winHost.EffectiveSFTPUsername() != "" || winHost.EffectiveSFTPCredentialID() != "" || winHost.EffectiveSSHPort() != 22 {
		t.Fatalf("expected Windows RDP to clear/disable SFTP helpers: host=%+v opts=%+v", winHost, winHost.RDPOptions)
	}
	if winHost.RDPOptions.SSHPort != 0 || winHost.RDPOptions.SSHUsername != "" || winHost.RDPOptions.SSHCredentialID != "" {
		t.Fatalf("expected Windows RDP creation to strip xRDP SSH options, got %+v", winHost.RDPOptions)
	}

	// xRDP supports password, private_key, and key_file for ssh_credential_id; FK stored in column, not JSON.
	xrdpKeyFile, err := st.CreateHost(ctx, HostInput{
		Name:         "xrdp-keyfile",
		Protocol:     ProtocolRDP,
		Address:      "10.1.0.3",
		Username:     "rdpuser",
		CredentialID: pwCred.ID,
		RDPOptions: &RDPOptions{
			ServerType:      RDPServerXRDP,
			SSHPort:         2200,
			SSHUsername:     "sshuser",
			SSHCredentialID: keyFileCred.ID,
		},
	})
	if err != nil {
		t.Fatalf("create xrdp host with key_file ssh_credential_id: %v", err)
	}
	if !xrdpKeyFile.SupportsSFTP() || xrdpKeyFile.EffectiveSSHPort() != 2200 ||
		xrdpKeyFile.EffectiveSFTPUsername() != "sshuser" || xrdpKeyFile.EffectiveSFTPCredentialID() != keyFileCred.ID ||
		xrdpKeyFile.SupportsSSH() {
		t.Fatalf("unexpected xrdpKeyFile properties: host=%+v opts=%+v", xrdpKeyFile, xrdpKeyFile.RDPOptions)
	}

	var rawOptsJSON string
	var colSSHCredID sql.NullString
	if err := st.db.QueryRowContext(ctx, `SELECT rdp_options_json, rdp_ssh_credential_id FROM ssh_hosts WHERE id = ?`, xrdpKeyFile.ID).Scan(&rawOptsJSON, &colSSHCredID); err != nil {
		t.Fatalf("query raw xrdp columns: %v", err)
	}
	if strings.Contains(rawOptsJSON, "ssh_credential_id") {
		t.Fatalf("rdp_options_json must not duplicate ssh_credential_id, got %s", rawOptsJSON)
	}
	if !colSSHCredID.Valid || colSSHCredID.String != keyFileCred.ID {
		t.Fatalf("expected rdp_ssh_credential_id=%q, got %+v", keyFileCred.ID, colSSHCredID)
	}

	// Fallback when ssh_username/ssh_credential_id are omitted on xRDP.
	xrdpFallback, err := st.CreateHost(ctx, HostInput{
		Name:         "xrdp-fallback",
		Protocol:     ProtocolRDP,
		Address:      "10.1.0.4",
		Username:     "ubuntu",
		CredentialID: pwCred.ID,
		RDPOptions: &RDPOptions{
			ServerType: RDPServerXRDP,
		},
	})
	if err != nil {
		t.Fatalf("create xrdp fallback host: %v", err)
	}
	if !xrdpFallback.SupportsSFTP() || xrdpFallback.EffectiveSSHPort() != 22 ||
		xrdpFallback.EffectiveSFTPUsername() != "ubuntu" || xrdpFallback.EffectiveSFTPCredentialID() != pwCred.ID {
		t.Fatalf("unexpected xrdpFallback properties: %+v opts=%+v", xrdpFallback, xrdpFallback.RDPOptions)
	}

	// DisableSFTP=true disables SupportsSFTP and returns empty SFTP helpers.
	xrdpDisabled, err := st.UpdateHost(ctx, xrdpFallback.ID, HostInput{
		Name:         xrdpFallback.Name,
		Protocol:     ProtocolRDP,
		Address:      xrdpFallback.Address,
		Username:     xrdpFallback.Username,
		CredentialID: xrdpFallback.CredentialID,
		DisableSFTP:  true,
		RDPOptions:   xrdpFallback.RDPOptions,
	})
	if err != nil {
		t.Fatalf("disable sftp on xrdp: %v", err)
	}
	if xrdpDisabled.SupportsSFTP() || xrdpDisabled.EffectiveSFTPUsername() != "" || xrdpDisabled.EffectiveSFTPCredentialID() != "" {
		t.Fatalf("expected disabled xRDP SFTP helpers to be false/empty: %+v", xrdpDisabled)
	}

	// Switching xrdpKeyFile back to Windows clears rdp_ssh_credential_id, ssh_port, ssh_username and unlocks keyFileCred.
	if err := st.DeleteCredential(ctx, keyFileCred.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict deleting active rdp_ssh_credential_id, got %v", err)
	}
	switchedWin, err := st.UpdateHost(ctx, xrdpKeyFile.ID, HostInput{
		Name:         xrdpKeyFile.Name,
		Protocol:     ProtocolRDP,
		Address:      xrdpKeyFile.Address,
		Username:     xrdpKeyFile.Username,
		CredentialID: xrdpKeyFile.CredentialID,
		RDPOptions: &RDPOptions{
			ServerType:      RDPServerWindows,
			SSHPort:         2200,
			SSHUsername:     "sshuser",
			SSHCredentialID: keyFileCred.ID,
		},
	})
	if err != nil {
		t.Fatalf("switch xRDP to Windows: %v", err)
	}
	if switchedWin.RDPOptions.SSHPort != 0 || switchedWin.RDPOptions.SSHUsername != "" || switchedWin.RDPOptions.SSHCredentialID != "" {
		t.Fatalf("expected cleared xRDP SSH options after switch to Windows, got %+v", switchedWin.RDPOptions)
	}
	if err := st.DeleteCredential(ctx, keyFileCred.ID); err != nil {
		t.Fatalf("expected keyFileCred delete to succeed after switching to Windows, got %v", err)
	}

	// Switching an xRDP host to SSH also clears rdp_ssh_credential_id FK and unlocks keyCred.
	xrdpToSSH, err := st.CreateHost(ctx, HostInput{
		Name:     "xrdp-to-ssh",
		Protocol: ProtocolRDP,
		Address:  "10.1.0.5",
		RDPOptions: &RDPOptions{
			ServerType:      RDPServerXRDP,
			SSHPort:         2222,
			SSHUsername:     "ops",
			SSHCredentialID: keyCred.ID,
		},
	})
	if err != nil {
		t.Fatalf("create xrdp-to-ssh: %v", err)
	}
	if _, err := st.UpdateHost(ctx, xrdpToSSH.ID, HostInput{
		Name:         xrdpToSSH.Name,
		Protocol:     ProtocolSSH,
		Address:      xrdpToSSH.Address,
		Port:         22,
		Username:     "ops",
		CredentialID: pwCred.ID,
	}); err != nil {
		t.Fatalf("switch xRDP to SSH: %v", err)
	}
	if err := st.DeleteCredential(ctx, keyCred.ID); err != nil {
		t.Fatalf("expected keyCred delete to succeed after switching protocol to SSH, got %v", err)
	}
}
