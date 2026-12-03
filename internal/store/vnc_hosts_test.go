package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestMigratePrePhase4HostsToVNCSchema(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "phase3.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open phase3 sqlite: %v", err)
	}
	phase3DDL := `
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
    protocol TEXT NOT NULL DEFAULT 'ssh' CHECK (protocol IN ('ssh', 'rdp')),
    address TEXT NOT NULL,
    port INTEGER NOT NULL DEFAULT 22,
    username TEXT NOT NULL DEFAULT '',
    credential_id TEXT REFERENCES credentials(id) ON DELETE RESTRICT,
    keepalive_sec INTEGER NOT NULL DEFAULT 15,
    timeout_sec INTEGER NOT NULL DEFAULT 10,
    tags_json TEXT NOT NULL DEFAULT '[]',
    notes TEXT NOT NULL DEFAULT '',
    disable_sftp INTEGER NOT NULL DEFAULT 0,
    ignore_folder_jumps INTEGER NOT NULL DEFAULT 0,
    rdp_options_json TEXT NOT NULL DEFAULT '{}',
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
  ('cred-vnc', 'vnc-pw', 'password', X'0304', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO folders (id, name, sort_order, created_at, updated_at)
VALUES ('fld-1', 'linux-lab', 0, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO ssh_hosts (id, folder_id, name, protocol, address, port, username, credential_id, created_at, updated_at)
VALUES
  ('jump-1', 'fld-1', 'bastion', 'ssh', '10.0.0.1', 22, 'ops', 'cred-ssh', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
  ('rdp-1', 'fld-1', 'win-box', 'rdp', '10.0.0.9', 3389, '', NULL, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
INSERT INTO ssh_host_jumps (host_id, seq, jump_host_id) VALUES ('rdp-1', 0, 'jump-1');
`
	if _, err := rawDB.ExecContext(ctx, phase3DDL); err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed phase3 schema: %v", err)
	}
	_ = rawDB.Close()

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open Store with phase4 migration: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Existing hosts and jumps must remain intact.
	rdpHost, err := st.GetHost(ctx, "rdp-1")
	if err != nil {
		t.Fatalf("get migrated rdp host: %v", err)
	}
	if rdpHost.Protocol != ProtocolRDP || !reflect.DeepEqual(rdpHost.JumpHostIDs, []string{"jump-1"}) {
		t.Fatalf("unexpected migrated rdp host: %+v", rdpHost)
	}

	// Creating a VNC host with VNC password FK must succeed after migration.
	vncHost, err := st.CreateHost(ctx, HostInput{
		Name:         "ubuntu-gui",
		Protocol:     ProtocolVNC,
		Address:      "10.0.0.50",
		Username:     "dev",
		CredentialID: "cred-ssh",
		VNCOptions: &VNCOptions{
			VNCCredentialID: "cred-vnc",
		},
	})
	if err != nil {
		t.Fatalf("create vnc host after migration: %v", err)
	}
	if vncHost.Port != 5901 || vncHost.EffectiveSSHPort() != 22 || !vncHost.EffectiveVNCTunnelViaSSH() {
		t.Fatalf("unexpected vnc host defaults: %+v", vncHost)
	}
	if vncHost.VNCOptions == nil || vncHost.VNCOptions.VNCCredentialID != "cred-vnc" {
		t.Fatalf("expected vnc_credential_id to round-trip: %+v", vncHost.VNCOptions)
	}

	// Deleting a credential referenced as vnc_credential_id must be blocked by FK RESTRICT.
	if err := st.DeleteCredential(ctx, "cred-vnc"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict when deleting credential referenced by vnc_credential_id, got %v", err)
	}
}

func TestVNCHostValidationJumpConstraintsAndBackup(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	pwCred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:            "vnc-pw",
		AuthType:        AuthPassword,
		SecretEncrypted: []byte("vncsecret"),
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
		Name:        "vnc-lab",
		JumpHostIDs: []string{sshJump.ID},
	})
	if err != nil {
		t.Fatalf("create folder: %v", err)
	}

	// Reject VNC host with default SSH tunnel / SFTP enabled but missing SSH credential.
	if _, err := st.CreateHost(ctx, HostInput{
		Name:     "missing-ssh-vnc",
		Protocol: ProtocolVNC,
		Address:  "10.1.0.5",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid when VNC host requires SSH but omits credentials, got %v", err)
	}

	// Reject non-password credential as VNC password.
	if _, err := st.CreateHost(ctx, HostInput{
		Name:         "bad-vnc-pw",
		Protocol:     ProtocolVNC,
		Address:      "10.1.0.5",
		Username:     "root",
		CredentialID: keyCred.ID,
		VNCOptions: &VNCOptions{
			VNCCredentialID: keyCred.ID,
		},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid when vnc_credential_id is not password auth, got %v", err)
	}

	// Allow direct VNC without SSH credentials when tunnel_via_ssh=false AND disable_sftp=true.
	tunnelFalse := false
	directVNC, err := st.CreateHost(ctx, HostInput{
		Name:        "kvm-direct",
		Protocol:    ProtocolVNC,
		Address:     "10.1.0.99",
		Port:        5900,
		DisableSFTP: true,
		VNCOptions: &VNCOptions{
			TunnelViaSSH:    &tunnelFalse,
			VNCCredentialID: pwCred.ID,
			ScaleMode:       VNCScaleActual,
			ViewOnly:        true,
		},
	})
	if err != nil {
		t.Fatalf("create direct credential-less SSH VNC host: %v", err)
	}
	if directVNC.SupportsSSH() || directVNC.EffectiveVNCTunnelViaSSH() {
		t.Fatalf("expected direct VNC without SSH creds to report SupportsSSH=false, got %+v", directVNC)
	}

	// Create full Linux VNC host with SSH key + VNC password + folder jump inheritance.
	sharedFalse := false
	linuxVNC, err := st.CreateHost(ctx, HostInput{
		FolderID:     &folder.ID,
		Name:         "linux-desktop",
		Protocol:     ProtocolVNC,
		Address:      "10.1.0.20",
		Port:         5902,
		Username:     "ubuntu",
		CredentialID: keyCred.ID,
		VNCOptions: &VNCOptions{
			SSHPort:         2222,
			VNCCredentialID: pwCred.ID,
			VNCUsername:     "vncuser",
			ScaleMode:       VNCScaleRemote,
			SharedSession:   &sharedFalse,
		},
	})
	if err != nil {
		t.Fatalf("create full linux VNC host: %v", err)
	}
	if !linuxVNC.SupportsSSH() || linuxVNC.EffectiveSSHPort() != 2222 || !linuxVNC.EffectiveVNCTunnelViaSSH() {
		t.Fatalf("unexpected linuxVNC effective properties: %+v", linuxVNC)
	}

	// Verify folder jump chain inheritance works for VNC host.
	chain, err := st.GetHostChain(ctx, linuxVNC.ID)
	if err != nil {
		t.Fatalf("get VNC host chain: %v", err)
	}
	if len(chain) != 2 || chain[0].ID != sshJump.ID || chain[1].ID != linuxVNC.ID {
		t.Fatalf("unexpected VNC host chain: %+v", chain)
	}

	// Reject using VNC host as a jump host.
	if _, err := st.CreateHost(ctx, HostInput{
		Name:         "jump-via-vnc",
		Protocol:     ProtocolSSH,
		Address:      "10.1.0.30",
		Username:     "root",
		CredentialID: keyCred.ID,
		JumpHostIDs:  []string{linuxVNC.ID},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid when jumping through a VNC host, got %v", err)
	}

	// Reject converting an in-use SSH jump host into VNC.
	if _, err := st.UpdateHost(ctx, sshJump.ID, HostInput{
		Name:         sshJump.Name,
		Protocol:     ProtocolVNC,
		Address:      sshJump.Address,
		Port:         5901,
		Username:     sshJump.Username,
		CredentialID: sshJump.CredentialID,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict when converting active jump host to VNC, got %v", err)
	}

	// Backup export -> import into fresh store must preserve VNCOptions and remap vnc_credential_id.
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
	summary, err := st2.ImportSnapshot(ctx, ImportSnapshotData{
		IncludeSecrets: true,
		Folders:        snap.Folders,
		Credentials:    importCreds,
		Hosts:          snap.Hosts,
	}, BackupModeReplace, BackupConflictOverwrite)
	if err != nil {
		t.Fatalf("import snapshot into fresh store: %v", err)
	}
	if summary.HostsImported != len(snap.Hosts) {
		t.Fatalf("expected %d hosts imported, got %d", len(snap.Hosts), summary.HostsImported)
	}
	imported, err := st2.GetHost(ctx, linuxVNC.ID)
	if err != nil {
		t.Fatalf("get imported VNC host: %v", err)
	}
	if imported.Protocol != ProtocolVNC || imported.Port != 5902 || imported.VNCOptions == nil ||
		imported.VNCOptions.SSHPort != 2222 || imported.VNCOptions.VNCCredentialID != pwCred.ID ||
		imported.VNCOptions.ScaleMode != VNCScaleRemote || imported.VNCOptions.SharedSession == nil || *imported.VNCOptions.SharedSession {
		t.Fatalf("imported VNC host mismatch: %+v (opts=%+v)", imported, imported.VNCOptions)
	}
}
