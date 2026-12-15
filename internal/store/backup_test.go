package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSQLiteDSNPragmasAndPathHandling(t *testing.T) {
	ctx := context.Background()

	// Verify DSN construction across path shapes (Windows, '?', 'file:', ':memory:').
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   ":memory:",
			want: ":memory:?" + sqliteDSNPragmas,
		},
		{
			in:   "file::memory:?cache=shared",
			want: "file::memory:?cache=shared&" + sqliteDSNPragmas,
		},
		{
			in:   `C:\Users\alice\AppData\Local\TestBench\testbench.db`,
			want: `C:\Users\alice\AppData\Local\TestBench\testbench.db?` + sqliteDSNPragmas,
		},
		{
			in:   "/tmp/dir?1/testbench.db",
			want: "file:///tmp/dir%3F1/testbench.db?" + sqliteDSNPragmas,
		},
	}
	for _, tc := range cases {
		if got := buildSQLiteDSN(tc.in); got != tc.want {
			t.Fatalf("buildSQLiteDSN(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Open :memory: store and verify PRAGMAs.
	memStore, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("Open :memory: failed: %v", err)
	}
	defer func() { _ = memStore.Close() }()

	var fk, busy int
	if err := memStore.db.QueryRowContext(ctx, "PRAGMA foreign_keys;").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("expected foreign_keys=1 on :memory:, got %d (err=%v)", fk, err)
	}
	if err := memStore.db.QueryRowContext(ctx, "PRAGMA busy_timeout;").Scan(&busy); err != nil || busy != 5000 {
		t.Fatalf("expected busy_timeout=5000 on :memory:, got %d (err=%v)", busy, err)
	}

	// Open file store whose path contains '?' and verify PRAGMAs survive connection recreation.
	qPath := filepath.Join(t.TempDir(), "db?special", "testbench.db")
	fileStore, err := Open(ctx, qPath)
	if err != nil {
		t.Fatalf("Open path with '?': %v", err)
	}
	defer func() { _ = fileStore.Close() }()

	var jm string
	var syncMode int
	if err := fileStore.db.QueryRowContext(ctx, "PRAGMA journal_mode;").Scan(&jm); err != nil || !strings.EqualFold(jm, "wal") {
		t.Fatalf("expected journal_mode=wal, got %q (err=%v)", jm, err)
	}
	if err := fileStore.db.QueryRowContext(ctx, "PRAGMA synchronous;").Scan(&syncMode); err != nil || syncMode != 1 {
		t.Fatalf("expected synchronous=1 (NORMAL), got %d (err=%v)", syncMode, err)
	}

	// Force database/sql to close idle connection and open a fresh one; DSN pragmas must remain active.
	fileStore.db.SetMaxIdleConns(0)
	var fkAfterReopen, busyAfterReopen int
	if err := fileStore.db.QueryRowContext(ctx, "PRAGMA foreign_keys;").Scan(&fkAfterReopen); err != nil || fkAfterReopen != 1 {
		t.Fatalf("expected foreign_keys=1 after conn reopen, got %d (err=%v)", fkAfterReopen, err)
	}
	if err := fileStore.db.QueryRowContext(ctx, "PRAGMA busy_timeout;").Scan(&busyAfterReopen); err != nil || busyAfterReopen != 5000 {
		t.Fatalf("expected busy_timeout=5000 after conn reopen, got %d (err=%v)", busyAfterReopen, err)
	}
}

func TestMigrateHostsNullableCredentialRollbackOnFKViolation(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "corrupt-legacy.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	corruptLegacyDDL := `
PRAGMA foreign_keys = OFF;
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
-- Orphan credential_id reference that must trigger PRAGMA foreign_key_check inside the tx
INSERT INTO ssh_hosts (id, name, address, port, username, credential_id, created_at, updated_at)
VALUES ('orphan-host', 'bad', '10.0.0.9', 22, 'ops', 'missing-cred', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
`
	if _, err := rawDB.ExecContext(ctx, corruptLegacyDDL); err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed corrupt legacy db: %v", err)
	}
	_ = rawDB.Close()

	// Open must fail due to foreign_key_check inside migration tx.
	if _, err := Open(ctx, dbPath); err == nil {
		t.Fatal("expected Open to fail when legacy ssh_hosts has broken FK")
	}

	// Verify the migration rolled back completely (credential_id is still NOT NULL, ssh_hosts_new does not remain).
	verifyDB, err := sql.Open("sqlite", buildSQLiteDSN(dbPath))
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer func() { _ = verifyDB.Close() }()
	verifyDB.SetMaxOpenConns(1)

	notNull, err := columnIsNotNull(ctx, verifyDB, "ssh_hosts", "credential_id")
	if err != nil {
		t.Fatalf("columnIsNotNull: %v", err)
	}
	if !notNull {
		t.Fatal("expected ssh_hosts.credential_id to remain NOT NULL after rolled-back migration")
	}

	// Running migrateHostsNullableCredential directly must also restore PRAGMA foreign_keys = ON on failure.
	if err := migrateHostsNullableCredential(ctx, verifyDB); err == nil {
		t.Fatal("expected migrateHostsNullableCredential to fail on broken FK")
	}
	var fk int
	if err := verifyDB.QueryRowContext(ctx, "PRAGMA foreign_keys;").Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("expected foreign_keys=1 restored after rollback, got %d (err=%v)", fk, err)
	}
}

func TestImportSnapshotStructuralIgnoresInjectedSecretsAndSnippets(t *testing.T) {
	ctx := context.Background()

	t.Run("merge overwrite preserves local secrets and skips snippets", func(t *testing.T) {
		st := openTestStore(t)
		cred, err := st.CreateCredential(ctx, CredentialRecord{
			Name:                "local-cred",
			AuthType:            AuthPassword,
			SecretEncrypted:     []byte("local-secret"),
			TOTPSecretEncrypted: []byte("local-totp"),
		})
		if err != nil {
			t.Fatalf("CreateCredential: %v", err)
		}

		sum, err := st.ImportSnapshot(ctx, ImportSnapshotData{
			IncludeSecrets: false,
			Credentials: []ImportCredentialItem{
				{
					ID:                  cred.ID,
					Name:                cred.Name,
					AuthType:            AuthPassword,
					SecretEncrypted:     []byte("evil-secret"),
					PassphraseEncrypted: []byte("evil-passphrase"),
					TOTPSecretEncrypted: []byte("evil-totp"),
					HasSecretMaterial:   true,
				},
			},
			Snippets: []CommandSnippet{{ID: "snip-evil", Name: "evil", Command: "echo evil"}},
		}, BackupModeMerge, BackupConflictOverwrite)
		if err != nil {
			t.Fatalf("ImportSnapshot: %v", err)
		}
		if sum.SnippetsImported != 0 || sum.SnippetsSkipped != 0 {
			t.Fatalf("structural import must ignore snippets, got %+v", sum)
		}

		sec, err := st.GetCredentialSecret(ctx, cred.ID)
		if err != nil {
			t.Fatalf("GetCredentialSecret: %v", err)
		}
		if !bytes.Equal(sec.SecretEncrypted, []byte("local-secret")) {
			t.Fatalf("local secret overwritten by structural payload: %x", sec.SecretEncrypted)
		}
		if !bytes.Equal(sec.TOTPSecretEncrypted, []byte("local-totp")) {
			t.Fatalf("local TOTP overwritten by structural payload: %x", sec.TOTPSecretEncrypted)
		}
		snippets, err := st.ListSnippets(ctx)
		if err != nil || len(snippets) != 0 {
			t.Fatalf("expected no snippets, got %d err=%v", len(snippets), err)
		}
	})

	t.Run("replace does not persist injected secrets or snippets", func(t *testing.T) {
		st := openTestStore(t)
		_, err := st.ImportSnapshot(ctx, ImportSnapshotData{
			IncludeSecrets: false,
			Credentials: []ImportCredentialItem{
				{
					ID:                  "cred-evil",
					Name:                "evil-cred",
					AuthType:            AuthPassword,
					SecretEncrypted:     []byte("evil-secret"),
					PassphraseEncrypted: []byte("evil-passphrase"),
					TOTPSecretEncrypted: []byte("evil-totp"),
					HasSecretMaterial:   true,
				},
			},
			Snippets: []CommandSnippet{{ID: "snip-evil", Name: "evil", Command: "echo evil"}},
		}, BackupModeReplace, BackupConflictOverwrite)
		if err != nil {
			t.Fatalf("ImportSnapshot: %v", err)
		}

		sec, err := st.GetCredentialSecret(ctx, "cred-evil")
		if err != nil {
			t.Fatalf("GetCredentialSecret: %v", err)
		}
		if len(sec.SecretEncrypted) != 0 || len(sec.PassphraseEncrypted) != 0 || len(sec.TOTPSecretEncrypted) != 0 {
			t.Fatalf("structural import persisted secret material: %+v", sec)
		}
		snippets, err := st.ListSnippets(ctx)
		if err != nil || len(snippets) != 0 {
			t.Fatalf("expected no snippets, got %d err=%v", len(snippets), err)
		}
	})
}

func TestImportSnapshotEdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects empty or blank key_file_path on AuthKeyFile", func(t *testing.T) {
		st := openTestStore(t)
		blank := "   "
		for _, kp := range []*string{nil, &blank} {
			_, err := st.ImportSnapshot(ctx, ImportSnapshotData{
				IncludeSecrets: true,
				Credentials: []ImportCredentialItem{
					{
						ID:          "cred-kf",
						Name:        "kf",
						AuthType:    AuthKeyFile,
						KeyFilePath: kp,
					},
				},
			}, BackupModeMerge, BackupConflictOverwrite)
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected ErrInvalid for blank key_file_path (%v), got %v", kp, err)
			}
		}
	})

	t.Run("clears stale passphrase on secretless merge-overwrite to AuthPassword", func(t *testing.T) {
		st := openTestStore(t)
		cred, err := st.CreateCredential(ctx, CredentialRecord{
			Name:                "app-cred",
			AuthType:            AuthPrivateKey,
			SecretEncrypted:     []byte("old-pem"),
			PassphraseEncrypted: []byte("old-passphrase"),
			TOTPSecretEncrypted: []byte("keep-totp"),
		})
		if err != nil {
			t.Fatalf("CreateCredential: %v", err)
		}

		sum, err := st.ImportSnapshot(ctx, ImportSnapshotData{
			IncludeSecrets: false,
			Credentials: []ImportCredentialItem{
				{
					ID:                cred.ID,
					Name:              cred.Name,
					AuthType:          AuthPassword,
					HasSecretMaterial: false,
				},
			},
		}, BackupModeMerge, BackupConflictOverwrite)
		if err != nil {
			t.Fatalf("ImportSnapshot: %v", err)
		}
		if len(sum.MissingSecretCredentials) != 1 || sum.MissingSecretCredentials[0] != cred.Name {
			t.Fatalf("expected missing secret notice for %q, got %v", cred.Name, sum.MissingSecretCredentials)
		}

		sec, err := st.GetCredentialSecret(ctx, cred.ID)
		if err != nil {
			t.Fatalf("GetCredentialSecret: %v", err)
		}
		if sec.AuthType != AuthPassword {
			t.Fatalf("expected auth_type password, got %q", sec.AuthType)
		}
		if len(sec.PassphraseEncrypted) != 0 {
			t.Fatalf("expected stale PassphraseEncrypted to be cleared, got %x", sec.PassphraseEncrypted)
		}
		if len(sec.SecretEncrypted) != 0 {
			t.Fatalf("expected old private_key secret not carried over to password, got %x", sec.SecretEncrypted)
		}
		if !bytes.Equal(sec.TOTPSecretEncrypted, []byte("keep-totp")) {
			t.Fatalf("expected existing TOTP secret preserved, got %x", sec.TOTPSecretEncrypted)
		}
	})

	t.Run("blocks overwriting jump host with RDP protocol", func(t *testing.T) {
		st := openTestStore(t)
		cred, err := st.CreateCredential(ctx, CredentialRecord{
			Name:            "pw",
			AuthType:        AuthPassword,
			SecretEncrypted: []byte("pw"),
		})
		if err != nil {
			t.Fatalf("CreateCredential: %v", err)
		}
		jump := createTestCredAndHost(t, st, cred.ID, nil, "bastion", "10.0.0.1", nil, false)
		_ = createTestCredAndHost(t, st, cred.ID, nil, "app", "10.0.0.2", []string{jump.ID}, false)

		_, err = st.ImportSnapshot(ctx, ImportSnapshotData{
			IncludeSecrets: true,
			Credentials: []ImportCredentialItem{
				{
					ID:                cred.ID,
					Name:              cred.Name,
					AuthType:          AuthPassword,
					SecretEncrypted:   []byte("pw"),
					HasSecretMaterial: true,
				},
			},
			Hosts: []SSHHost{
				{
					ID:           jump.ID,
					Name:         jump.Name,
					Protocol:     ProtocolRDP,
					Address:      jump.Address,
					Port:         3389,
					Username:     jump.Username,
					CredentialID: cred.ID,
				},
			},
		}, BackupModeMerge, BackupConflictOverwrite)
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("expected ErrConflict overwriting host-jump with RDP, got %v", err)
		}

		// Also block when referenced by folder_jumps.
		st2 := openTestStore(t)
		cred2, err := st2.CreateCredential(ctx, CredentialRecord{
			Name:            "pw2",
			AuthType:        AuthPassword,
			SecretEncrypted: []byte("pw"),
		})
		if err != nil {
			t.Fatalf("CreateCredential 2: %v", err)
		}
		jump2 := createTestCredAndHost(t, st2, cred2.ID, nil, "bastion2", "10.0.0.1", nil, false)
		if _, err := st2.CreateFolder(ctx, FolderInput{
			Name:        "Prod",
			JumpHostIDs: []string{jump2.ID},
		}); err != nil {
			t.Fatalf("CreateFolder: %v", err)
		}
		_, err = st2.ImportSnapshot(ctx, ImportSnapshotData{
			IncludeSecrets: true,
			Credentials: []ImportCredentialItem{
				{
					ID:                cred2.ID,
					Name:              cred2.Name,
					AuthType:          AuthPassword,
					SecretEncrypted:   []byte("pw"),
					HasSecretMaterial: true,
				},
			},
			Hosts: []SSHHost{
				{
					ID:           jump2.ID,
					Name:         jump2.Name,
					Protocol:     ProtocolRDP,
					Address:      jump2.Address,
					Port:         3389,
					Username:     jump2.Username,
					CredentialID: cred2.ID,
				},
			},
		}, BackupModeMerge, BackupConflictOverwrite)
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("expected ErrConflict overwriting folder-jump with RDP, got %v", err)
		}
	})

	t.Run("rejects duplicate, self, and blank host jump IDs", func(t *testing.T) {
		baseCred := ImportCredentialItem{
			ID:                "c1",
			Name:              "c1",
			AuthType:          AuthPassword,
			SecretEncrypted:   []byte("pw"),
			HasSecretMaterial: true,
		}
		jumpHost := SSHHost{
			ID:           "j1",
			Name:         "j1",
			Protocol:     ProtocolSSH,
			Address:      "10.0.0.1",
			Port:         22,
			Username:     "ops",
			CredentialID: "c1",
		}

		badCases := []struct {
			name  string
			jumps []string
		}{
			{name: "duplicate jump", jumps: []string{"j1", "j1"}},
			{name: "duplicate jump with whitespace", jumps: []string{"j1", " j1 "}},
			{name: "blank jump", jumps: []string{"   "}},
			{name: "self jump", jumps: []string{"h1"}},
		}

		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				st := openTestStore(t)
				_, err := st.ImportSnapshot(ctx, ImportSnapshotData{
					IncludeSecrets: true,
					Credentials:    []ImportCredentialItem{baseCred},
					Hosts: []SSHHost{
						jumpHost,
						{
							ID:           "h1",
							Name:         "h1",
							Protocol:     ProtocolSSH,
							Address:      "10.0.0.2",
							Port:         22,
							Username:     "ops",
							CredentialID: "c1",
							JumpHostIDs:  tc.jumps,
						},
					},
				}, BackupModeReplace, BackupConflictOverwrite)
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("%s: expected ErrInvalid, got %v", tc.name, err)
				}
			})
		}
	})

	t.Run("ExportSnapshot atomic snapshot and skip conflict", func(t *testing.T) {
		st := openTestStore(t)
		cred, err := st.CreateCredential(ctx, CredentialRecord{
			Name:            "c1",
			AuthType:        AuthPassword,
			SecretEncrypted: []byte("pw"),
		})
		if err != nil {
			t.Fatalf("CreateCredential: %v", err)
		}
		fld, err := st.CreateFolder(ctx, FolderInput{Name: "Lab"})
		if err != nil {
			t.Fatalf("CreateFolder: %v", err)
		}
		_ = createTestCredAndHost(t, st, cred.ID, &fld.ID, "node1", "10.0.0.5", nil, false)

		snap, err := st.ExportSnapshot(ctx)
		if err != nil {
			t.Fatalf("ExportSnapshot: %v", err)
		}
		if len(snap.Folders) != 1 || len(snap.Credentials) != 1 || len(snap.Hosts) != 1 {
			t.Fatalf("unexpected snapshot counts: %+v", snap)
		}

		// Merge + Skip preserves existing records without error.
		sum, err := st.ImportSnapshot(ctx, ImportSnapshotData{
			IncludeSecrets: true,
			Folders:        snap.Folders,
			Credentials: []ImportCredentialItem{
				{
					ID:                cred.ID,
					Name:              cred.Name,
					AuthType:          cred.AuthType,
					SecretEncrypted:   []byte("new-pw"),
					HasSecretMaterial: true,
				},
			},
			Hosts: snap.Hosts,
		}, BackupModeMerge, BackupConflictSkip)
		if err != nil {
			t.Fatalf("ImportSnapshot skip: %v", err)
		}
		if sum.FoldersSkipped != 1 || sum.CredentialsSkipped != 1 || sum.HostsSkipped != 1 {
			t.Fatalf("expected all skipped, got %+v", sum)
		}
	})

	t.Run("xRDP backup export, import credential remap, and legacy compatibility", func(t *testing.T) {
		st1 := openTestStore(t)
		rdpCred, err := st1.CreateCredential(ctx, CredentialRecord{
			Name:            "rdp-pw-cred",
			AuthType:        AuthPassword,
			SecretEncrypted: []byte("rdp-pw"),
		})
		if err != nil {
			t.Fatalf("CreateCredential rdp: %v", err)
		}
		sshCred, err := st1.CreateCredential(ctx, CredentialRecord{
			Name:            "xrdp-ssh-key",
			AuthType:        AuthPrivateKey,
			SecretEncrypted: []byte("pem"),
		})
		if err != nil {
			t.Fatalf("CreateCredential ssh: %v", err)
		}

		xrdpHost, err := st1.CreateHost(ctx, HostInput{
			Name:         "ubuntu-xrdp",
			Protocol:     ProtocolRDP,
			Address:      "10.10.1.5",
			Username:     "rdpuser",
			CredentialID: rdpCred.ID,
			RDPOptions: &RDPOptions{
				ServerType:      RDPServerXRDP,
				SSHPort:         2222,
				SSHUsername:     "sshops",
				SSHCredentialID: sshCred.ID,
			},
		})
		if err != nil {
			t.Fatalf("CreateHost xrdp: %v", err)
		}

		snap, err := st1.ExportSnapshot(ctx)
		if err != nil {
			t.Fatalf("ExportSnapshot: %v", err)
		}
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

		// Merge into a store where credentials already exist with the same names but DIFFERENT IDs -> must remap rdp_ssh_credential_id!
		st2 := openTestStore(t)
		localRDPCred, err := st2.CreateCredential(ctx, CredentialRecord{
			Name:            "rdp-pw-cred",
			AuthType:        AuthPassword,
			SecretEncrypted: []byte("local-rdp-pw"),
		})
		if err != nil {
			t.Fatalf("CreateCredential local rdp: %v", err)
		}
		localSSHCred, err := st2.CreateCredential(ctx, CredentialRecord{
			Name:            "xrdp-ssh-key",
			AuthType:        AuthPrivateKey,
			SecretEncrypted: []byte("local-pem"),
		})
		if err != nil {
			t.Fatalf("CreateCredential local ssh: %v", err)
		}

		// Also include a legacy RDP host lacking server_type / ssh_* fields.
		hosts := append([]SSHHost{}, snap.Hosts...)
		hosts = append(hosts, SSHHost{
			ID:       "legacy-rdp-host",
			Name:     "legacy-win-rdp",
			Protocol: ProtocolRDP,
			Address:  "10.10.1.99",
			Port:     3389,
		})

		if _, err := st2.ImportSnapshot(ctx, ImportSnapshotData{
			IncludeSecrets: true,
			Folders:        snap.Folders,
			Credentials:    importCreds,
			Hosts:          hosts,
		}, BackupModeMerge, BackupConflictSkip); err != nil {
			t.Fatalf("ImportSnapshot merge: %v", err)
		}

		gotXRDP, err := st2.GetHost(ctx, xrdpHost.ID)
		if err != nil {
			t.Fatalf("GetHost xrdp: %v", err)
		}
		if gotXRDP.CredentialID != localRDPCred.ID {
			t.Fatalf("expected remapped RDP credential_id %q, got %q", localRDPCred.ID, gotXRDP.CredentialID)
		}
		if gotXRDP.RDPOptions == nil || gotXRDP.RDPOptions.ServerType != RDPServerXRDP ||
			gotXRDP.RDPOptions.SSHPort != 2222 || gotXRDP.RDPOptions.SSHUsername != "sshops" ||
			gotXRDP.RDPOptions.SSHCredentialID != localSSHCred.ID {
			t.Fatalf("expected remapped xRDP SSH options, got %+v", gotXRDP.RDPOptions)
		}
		if err := st2.DeleteCredential(ctx, localSSHCred.ID); !errors.Is(err, ErrConflict) {
			t.Fatalf("expected ErrConflict deleting remapped rdp_ssh_credential_id, got %v", err)
		}

		gotLegacy, err := st2.GetHost(ctx, "legacy-rdp-host")
		if err != nil {
			t.Fatalf("GetHost legacy-rdp-host: %v", err)
		}
		if gotLegacy.RDPOptions == nil || gotLegacy.RDPOptions.ServerType != RDPServerWindows || gotLegacy.SupportsSFTP() {
			t.Fatalf("expected legacy RDP host to import as windows without SFTP, got %+v", gotLegacy.RDPOptions)
		}

		// Replace import also preserves xRDP options, and missing ssh_credential_id is rejected.
		st3 := openTestStore(t)
		if _, err := st3.ImportSnapshot(ctx, ImportSnapshotData{
			IncludeSecrets: true,
			Folders:        snap.Folders,
			Credentials:    importCreds,
			Hosts:          snap.Hosts,
		}, BackupModeReplace, BackupConflictOverwrite); err != nil {
			t.Fatalf("ImportSnapshot replace: %v", err)
		}
		replaced, err := st3.GetHost(ctx, xrdpHost.ID)
		if err != nil {
			t.Fatalf("GetHost replaced xrdp: %v", err)
		}
		if replaced.RDPOptions == nil || replaced.RDPOptions.SSHCredentialID != sshCred.ID || replaced.RDPOptions.SSHPort != 2222 {
			t.Fatalf("unexpected replaced xrdp options: %+v", replaced.RDPOptions)
		}

		if _, err := st3.ImportSnapshot(ctx, ImportSnapshotData{
			IncludeSecrets: true,
			Hosts: []SSHHost{
				{
					ID:       "bad-xrdp-import",
					Name:     "bad-xrdp",
					Protocol: ProtocolRDP,
					Address:  "10.10.1.8",
					Port:     3389,
					RDPOptions: &RDPOptions{
						ServerType:      RDPServerXRDP,
						SSHUsername:     "ops",
						SSHCredentialID: "missing-cred",
					},
				},
			},
		}, BackupModeReplace, BackupConflictOverwrite); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid importing xRDP host with missing ssh_credential_id, got %v", err)
		}
	})
}
