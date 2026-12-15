package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"testbench/internal/crypto"
	"testbench/internal/edit"
	"testbench/internal/rdp"
	"testbench/internal/ssh"
	"testbench/internal/store"
)

func newBackupTestServer(t *testing.T) (*Server, *store.Store, *crypto.Cipher) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	key := make([]byte, 32)
	_, _ = rand.Read(key)
	c, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}

	srv := New(st, c, nil, nil, nil, slog.New(slog.DiscardHandler))
	return srv, st, c
}

func TestBackupExportAndImportCrossInstance(t *testing.T) {
	ctx := context.Background()
	srcSrv, srcStore, srcCipher := newBackupTestServer(t)

	// Populate folders, credentials (with password + TOTP), and jump chain hosts.
	parentFolder, err := srcStore.CreateFolder(ctx, store.FolderInput{Name: "Infra", SortOrder: 1})
	if err != nil {
		t.Fatal(err)
	}
	childFolder, err := srcStore.CreateFolder(ctx, store.FolderInput{Name: "Prod", ParentID: &parentFolder.ID, SortOrder: 2})
	if err != nil {
		t.Fatal(err)
	}

	encPass, _ := srcCipher.Encrypt([]byte("bastion-pw"))
	encTOTP, _ := srcCipher.Encrypt([]byte("JBSWY3DPEHPK3PXP"))
	jumpCred, err := srcStore.CreateCredential(ctx, store.CredentialRecord{
		Name:                "bastion-cred",
		AuthType:            store.AuthPassword,
		SecretEncrypted:     encPass,
		TOTPSecretEncrypted: encTOTP,
	})
	if err != nil {
		t.Fatal(err)
	}

	jumpHost, err := srcStore.CreateHost(ctx, store.HostInput{
		FolderID:     &parentFolder.ID,
		Name:         "bastion-01",
		Address:      "10.0.0.1",
		Port:         22,
		Username:     "ops",
		CredentialID: jumpCred.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	targetHost, err := srcStore.CreateHost(ctx, store.HostInput{
		FolderID:     &childFolder.ID,
		Name:         "web-01",
		Address:      "10.0.1.10",
		Port:         2222,
		Username:     "deploy",
		CredentialID: jumpCred.ID,
		Tags:         []string{"prod", "web"},
		JumpHostIDs:  []string{jumpHost.ID},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Short passphrase rejected
	badExportReq := httptest.NewRequest(http.MethodPost, "/api/backup/export", bytes.NewBufferString(`{"include_secrets":true,"passphrase":"123"}`))
	badExportRec := httptest.NewRecorder()
	srcSrv.Handler().ServeHTTP(badExportRec, badExportReq)
	if badExportRec.Code != http.StatusBadRequest {
		t.Fatalf("short passphrase status = %d, want 400", badExportRec.Code)
	}

	// 2. Encrypted export
	expReq := httptest.NewRequest(http.MethodPost, "/api/backup/export", bytes.NewBufferString(`{"include_secrets":true,"passphrase":"strong-backup-pass"}`))
	expRec := httptest.NewRecorder()
	srcSrv.Handler().ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusOK {
		t.Fatalf("encrypted export status = %d, body=%s", expRec.Code, expRec.Body.String())
	}
	encryptedBackupRaw := expRec.Body.Bytes()

	// 3. Import into a completely separate DB + master key
	dstSrv, dstStore, dstCipher := newBackupTestServer(t)

	// Wrong passphrase fails
	wrongImportBody, _ := json.Marshal(backupImportRequest{
		Backup:     encryptedBackupRaw,
		Passphrase: "wrong-password",
		Mode:       store.BackupModeMerge,
		Conflict:   store.BackupConflictSkip,
	})
	wrongReq := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(wrongImportBody))
	wrongRec := httptest.NewRecorder()
	dstSrv.Handler().ServeHTTP(wrongRec, wrongReq)
	if wrongRec.Code != http.StatusBadRequest {
		t.Fatalf("wrong passphrase status = %d, want 400", wrongRec.Code)
	}

	// Correct passphrase succeeds
	goodImportBody, _ := json.Marshal(backupImportRequest{
		Backup:     encryptedBackupRaw,
		Passphrase: "strong-backup-pass",
		Mode:       store.BackupModeMerge,
		Conflict:   store.BackupConflictSkip,
	})
	goodReq := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(goodImportBody))
	goodRec := httptest.NewRecorder()
	dstSrv.Handler().ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("import failed status = %d, body=%s", goodRec.Code, goodRec.Body.String())
	}

	var sum store.ImportSummary
	if err := json.Unmarshal(goodRec.Body.Bytes(), &sum); err != nil {
		t.Fatal(err)
	}
	if sum.FoldersImported != 2 || sum.CredentialsImported != 1 || sum.HostsImported != 2 {
		t.Fatalf("unexpected import summary: %+v", sum)
	}

	// Verify decrypted secret and TOTP re-encrypted under dstCipher work!
	dstCreds, err := dstStore.ListCredentials(ctx)
	if err != nil || len(dstCreds) != 1 || !dstCreds[0].HasTOTP || !dstCreds[0].HasSecret {
		t.Fatalf("unexpected dst creds: %+v, err=%v", dstCreds, err)
	}
	cs, err := dstStore.GetCredentialSecret(ctx, dstCreds[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	pwPlain, err := dstCipher.Decrypt(cs.SecretEncrypted)
	if err != nil || string(pwPlain) != "bastion-pw" {
		t.Fatalf("decrypted password = %q, err=%v", string(pwPlain), err)
	}
	totpPlain, err := dstCipher.Decrypt(cs.TOTPSecretEncrypted)
	if err != nil || string(totpPlain) != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("decrypted TOTP = %q, err=%v", string(totpPlain), err)
	}

	// Verify jump chain preserved on targetHost
	dstTarget, err := dstStore.GetHost(ctx, targetHost.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(dstTarget.JumpHostIDs) != 1 || dstTarget.JumpHostIDs[0] != jumpHost.ID {
		t.Fatalf("dstTarget jump chain = %v, want [%s]", dstTarget.JumpHostIDs, jumpHost.ID)
	}

	// 4. Re-import with merge+skip skips duplicates
	skipReq := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(goodImportBody))
	skipRec := httptest.NewRecorder()
	dstSrv.Handler().ServeHTTP(skipRec, skipReq)
	if skipRec.Code != http.StatusOK {
		t.Fatalf("skip re-import status = %d", skipRec.Code)
	}
	var skipSum store.ImportSummary
	_ = json.Unmarshal(skipRec.Body.Bytes(), &skipSum)
	if skipSum.FoldersSkipped != 2 || skipSum.CredentialsSkipped != 1 || skipSum.HostsSkipped != 2 {
		t.Fatalf("expected all skipped on merge+skip, got %+v", skipSum)
	}

	// 5. Structural-only export & replace import on fresh store warns missing secret credentials
	structExpReq := httptest.NewRequest(http.MethodPost, "/api/backup/export", bytes.NewBufferString(`{"include_secrets":false}`))
	structExpRec := httptest.NewRecorder()
	srcSrv.Handler().ServeHTTP(structExpRec, structExpReq)
	if structExpRec.Code != http.StatusOK {
		t.Fatalf("structural export status = %d", structExpRec.Code)
	}

	plainSrv, _, _ := newBackupTestServer(t)
	structImportBody, _ := json.Marshal(backupImportRequest{
		Backup:   structExpRec.Body.Bytes(),
		Mode:     store.BackupModeReplace,
		Conflict: store.BackupConflictOverwrite,
	})
	structImpReq := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(structImportBody))
	structImpRec := httptest.NewRecorder()
	plainSrv.Handler().ServeHTTP(structImpRec, structImpReq)
	if structImpRec.Code != http.StatusOK {
		t.Fatalf("structural import status = %d, body=%s", structImpRec.Code, structImpRec.Body.String())
	}
	var structSum store.ImportSummary
	_ = json.Unmarshal(structImpRec.Body.Bytes(), &structSum)
	if len(structSum.MissingSecretCredentials) != 1 || structSum.MissingSecretCredentials[0] != "bastion-cred" {
		t.Fatalf("expected missing secret credential warning, got %+v", structSum.MissingSecretCredentials)
	}
}

func TestBackupStructuralImportIgnoresInjectedSecretsAndSnippets(t *testing.T) {
	srv, st, _ := newBackupTestServer(t)
	ctx := context.Background()

	payload := backupPlainPayload{
		Credentials: []backupCredentialRecord{
			{
				ID:         "cred-injected",
				Name:       "injected-cred",
				AuthType:   store.AuthPassword,
				Secret:     "evil-secret",
				Passphrase: "evil-passphrase",
				TOTPSecret: "JBSWY3DPEHPK3PXP",
			},
		},
		Snippets: []store.CommandSnippet{{ID: "snip-evil", Name: "evil", Command: "echo evil"}},
	}
	env := backupFileEnvelope{
		Format:         backupFormatName,
		Version:        backupVersion,
		IncludeSecrets: false,
		Data:           &payload,
	}
	raw, _ := json.Marshal(env)
	body, _ := json.Marshal(backupImportRequest{
		Backup:   raw,
		Mode:     store.BackupModeReplace,
		Conflict: store.BackupConflictOverwrite,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("structural import status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var sum store.ImportSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &sum); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	if sum.SnippetsImported != 0 || sum.SnippetsSkipped != 0 {
		t.Fatalf("structural import must ignore snippets, got %+v", sum)
	}

	creds, err := st.ListCredentials(ctx)
	if err != nil || len(creds) != 1 {
		t.Fatalf("expected one structural credential, got %+v err=%v", creds, err)
	}
	sec, err := st.GetCredentialSecret(ctx, creds[0].ID)
	if err != nil {
		t.Fatalf("GetCredentialSecret: %v", err)
	}
	if len(sec.SecretEncrypted) != 0 || len(sec.PassphraseEncrypted) != 0 || len(sec.TOTPSecretEncrypted) != 0 {
		t.Fatalf("structural import persisted injected secret material: %+v", sec)
	}
	snippets, err := st.ListSnippets(ctx)
	if err != nil || len(snippets) != 0 {
		t.Fatalf("expected no snippets, got %d err=%v", len(snippets), err)
	}
}

func TestBackupImportAbortsWhenTransferCleanupTimesOut(t *testing.T) {
	srv, st, _ := newBackupTestServer(t)
	ctx := context.Background()
	if _, err := st.CreateCredential(ctx, store.CredentialRecord{
		Name:            "keep-me",
		AuthType:        store.AuthPassword,
		SecretEncrypted: []byte("secret"),
	}); err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}

	resumed := false
	resetCalled := false
	srv.transferMaintenance = &fakeTransferMaintenance{
		pauseAndCancelAll: func() (func(), error) {
			return func() { resumed = true }, ssh.ErrTransferCleanupTimeout
		},
		reset: func() { resetCalled = true },
	}

	env := backupFileEnvelope{
		Format:         backupFormatName,
		Version:        backupVersion,
		IncludeSecrets: false,
		Data:           &backupPlainPayload{},
	}
	raw, _ := json.Marshal(env)
	body, _ := json.Marshal(backupImportRequest{
		Backup:   raw,
		Mode:     store.BackupModeReplace,
		Conflict: store.BackupConflictOverwrite,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("import status = %d, want 503, body=%s", rec.Code, rec.Body.String())
	}
	if !resumed {
		t.Fatal("expected maintenance resume to run after aborted import")
	}
	if resetCalled {
		t.Fatal("aborted import must not run success teardown")
	}
	creds, err := st.ListCredentials(ctx)
	if err != nil || len(creds) != 1 || creds[0].Name != "keep-me" {
		t.Fatalf("aborted import must leave store untouched, creds=%+v err=%v", creds, err)
	}
}

func TestBackupExportRuneCountImportKDFBoundsAndLIFOTeardown(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	key := make([]byte, 32)
	_, _ = rand.Read(key)
	cph, err := crypto.NewCipher(key)
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	logger := slog.New(slog.DiscardHandler)
	sshMgr := ssh.NewConnectionManager(st, cph, logger)
	sesMgr := ssh.NewSessionManager(st, sshMgr, time.Minute, logger)
	sftpMgr := ssh.NewSFTPManager(sshMgr, time.Minute, logger)
	editMgr := edit.NewManager(st, sftpMgr, t.TempDir(), logger)
	embedMgr := rdp.NewEmbedManager(st, cph, sshMgr, logger)
	t.Cleanup(func() {
		embedMgr.CloseAll()
		editMgr.CloseAll()
		sftpMgr.InvalidateAll()
		sesMgr.CloseAll()
		sshMgr.CloseAll()
	})

	srv := NewWithOptions(st, cph, sshMgr, sesMgr, sftpMgr, logger, Options{
		EditManager:     editMgr,
		EmbedRDPManager: embedMgr,
	})

	// 1. UTF-8 rune count enforcement: 5 Chinese chars (15 bytes) must fail, 6 Chinese chars must pass.
	req5 := httptest.NewRequest(http.MethodPost, "/api/backup/export", bytes.NewBufferString(`{"include_secrets":true,"passphrase":"密碼五個字"}`))
	rec5 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusBadRequest {
		t.Fatalf("5-rune UTF-8 passphrase status = %d, want 400 body=%s", rec5.Code, rec5.Body.String())
	}

	req6 := httptest.NewRequest(http.MethodPost, "/api/backup/export", bytes.NewBufferString(`{"include_secrets":true,"passphrase":"密碼長度六個"}`))
	rec6 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec6, req6)
	if rec6.Code != http.StatusOK {
		t.Fatalf("6-rune UTF-8 passphrase status = %d, want 200 body=%s", rec6.Code, rec6.Body.String())
	}

	// 2. KDF upper bounds rejected on import.
	for _, tc := range []struct {
		name string
		kdf  backupKDFParams
	}{
		{"threads>8", backupKDFParams{Algorithm: "argon2id", SaltB64: "MTIzNDU2Nzg=", Time: 3, MemoryKiB: 64 * 1024, Threads: 9}},
		{"time>10", backupKDFParams{Algorithm: "argon2id", SaltB64: "MTIzNDU2Nzg=", Time: 11, MemoryKiB: 64 * 1024, Threads: 4}},
		{"mem>256MiB", backupKDFParams{Algorithm: "argon2id", SaltB64: "MTIzNDU2Nzg=", Time: 3, MemoryKiB: 256*1024 + 1, Threads: 4}},
	} {
		envBytes, _ := json.Marshal(backupFileEnvelope{
			Format:         backupFormatName,
			Version:        backupVersion,
			IncludeSecrets: true,
			KDF:            &tc.kdf,
			CiphertextB64:  "YWJj",
		})
		impBody, _ := json.Marshal(backupImportRequest{
			Backup:     envBytes,
			Passphrase: "password123",
			Mode:       store.BackupModeMerge,
			Conflict:   store.BackupConflictSkip,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(impBody))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("case %s status = %d, want 400 body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// 3. Trailing JSON tokens rejected on import.
	impBody, _ := json.Marshal(backupImportRequest{
		Backup:   rec6.Body.Bytes(),
		Mode:     store.BackupModeReplace,
		Conflict: store.BackupConflictOverwrite,
	})
	trailingReq := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(append(impBody, []byte(`{"extra":1}`)...)))
	trailingRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(trailingRec, trailingReq)
	if trailingRec.Code != http.StatusBadRequest {
		t.Fatalf("trailing JSON status = %d, want 400", trailingRec.Code)
	}

	// 4. Replace import executes LIFO teardown across all subsystems cleanly.
	validBody, _ := json.Marshal(backupImportRequest{
		Backup:     rec6.Body.Bytes(),
		Passphrase: "密碼長度六個",
		Mode:       store.BackupModeReplace,
		Conflict:   store.BackupConflictOverwrite,
	})
	repReq := httptest.NewRequest(http.MethodPost, "/api/backup/import", bytes.NewReader(validBody))
	repRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(repRec, repReq)
	if repRec.Code != http.StatusOK {
		t.Fatalf("replace import status = %d, body=%s", repRec.Code, repRec.Body.String())
	}
}
