package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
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
	if gotAuto.Protocol != ProtocolRDP || gotAuto.RDPOptions == nil || gotAuto.RDPOptions.Domain != "LAB" || gotAuto.RDPOptions.AudioMode != RDPAudioRemote {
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
