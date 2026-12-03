package store

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
)

func TestCredentialCRUDAndUpdateSemantics(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	// Validation on CreateCredential
	if _, err := st.CreateCredential(ctx, CredentialRecord{
		Name:     "   ",
		AuthType: AuthPassword,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for empty credential name, got %v", err)
	}
	if _, err := st.CreateCredential(ctx, CredentialRecord{
		Name:     "bad-type",
		AuthType: AuthType("kerberos"),
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for invalid auth_type, got %v", err)
	}

	pwCred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:                "ops-pw",
		AuthType:            AuthPassword,
		SecretEncrypted:     []byte("pw-v1"),
		TOTPSecretEncrypted: []byte("totp-v1"),
	})
	if err != nil {
		t.Fatalf("CreateCredential pw: %v", err)
	}
	if !pwCred.HasSecret || pwCred.HasPassphrase || !pwCred.HasTOTP {
		t.Fatalf("unexpected flags on created password cred: %+v", pwCred)
	}

	// Duplicate name -> ErrConflict
	if _, err := st.CreateCredential(ctx, CredentialRecord{
		Name:            "ops-pw",
		AuthType:        AuthPassword,
		SecretEncrypted: []byte("pw-dup"),
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate name, got %v", err)
	}

	// ListCredentials & GetCredential & GetCredentialSecret
	list, err := st.ListCredentials(ctx)
	if err != nil || len(list) != 1 || list[0].ID != pwCred.ID {
		t.Fatalf("ListCredentials mismatch: err=%v list=%+v", err, list)
	}
	if _, err := st.GetCredential(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing GetCredential, got %v", err)
	}
	if _, err := st.GetCredentialSecret(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing GetCredentialSecret, got %v", err)
	}

	// UpdateCredential: keep secret, clear TOTP
	updated, err := st.UpdateCredential(ctx, pwCred.ID, CredentialRecord{
		Name:       "ops-pw-renamed",
		AuthType:   AuthPassword,
		KeepSecret: true,
		ClearTOTP:  true,
	})
	if err != nil {
		t.Fatalf("UpdateCredential clear TOTP: %v", err)
	}
	if !updated.HasSecret || updated.HasTOTP || updated.Name != "ops-pw-renamed" {
		t.Fatalf("unexpected updated cred after ClearTOTP: %+v", updated)
	}
	sec, err := st.GetCredentialSecret(ctx, pwCred.ID)
	if err != nil {
		t.Fatalf("GetCredentialSecret: %v", err)
	}
	if !bytes.Equal(sec.SecretEncrypted, []byte("pw-v1")) || len(sec.TOTPSecretEncrypted) != 0 {
		t.Fatalf("unexpected secrets after ClearTOTP: %+v", sec)
	}

	// UpdateCredential: set new TOTP while keeping secret, then update secret while keeping TOTP
	updated, err = st.UpdateCredential(ctx, pwCred.ID, CredentialRecord{
		Name:                "ops-pw-renamed",
		AuthType:            AuthPassword,
		KeepSecret:          true,
		TOTPSecretEncrypted: []byte("totp-v2"),
	})
	if err != nil || !updated.HasTOTP || !updated.HasSecret {
		t.Fatalf("UpdateCredential set TOTP failed: err=%v cred=%+v", err, updated)
	}
	updated, err = st.UpdateCredential(ctx, pwCred.ID, CredentialRecord{
		Name:            "ops-pw-renamed",
		AuthType:        AuthPassword,
		SecretEncrypted: []byte("pw-v2"),
		KeepTOTP:        true,
	})
	if err != nil {
		t.Fatalf("UpdateCredential keep TOTP: %v", err)
	}
	sec, err = st.GetCredentialSecret(ctx, pwCred.ID)
	if err != nil {
		t.Fatalf("GetCredentialSecret after KeepTOTP: %v", err)
	}
	if !bytes.Equal(sec.SecretEncrypted, []byte("pw-v2")) || !bytes.Equal(sec.TOTPSecretEncrypted, []byte("totp-v2")) {
		t.Fatalf("unexpected secrets after KeepTOTP: secret=%q totp=%q", sec.SecretEncrypted, sec.TOTPSecretEncrypted)
	}

	// Switching auth_type with KeepSecret must be rejected for password/private_key
	if _, err := st.UpdateCredential(ctx, pwCred.ID, CredentialRecord{
		Name:       "ops-pw-renamed",
		AuthType:   AuthPrivateKey,
		KeepSecret: true,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid switching auth_type with KeepSecret, got %v", err)
	}

	// Switching from PrivateKey (with passphrase) -> Password clears passphrase
	keyCred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:                "ops-key",
		AuthType:            AuthPrivateKey,
		SecretEncrypted:     []byte("pem-v1"),
		PassphraseEncrypted: []byte("pass-v1"),
	})
	if err != nil || !keyCred.HasPassphrase {
		t.Fatalf("CreateCredential private_key failed: err=%v cred=%+v", err, keyCred)
	}
	keyAsPW, err := st.UpdateCredential(ctx, keyCred.ID, CredentialRecord{
		Name:            "ops-key",
		AuthType:        AuthPassword,
		SecretEncrypted: []byte("pw-now"),
		KeepPassphrase:  true, // must still be cleared because AuthPassword has no passphrase
	})
	if err != nil {
		t.Fatalf("UpdateCredential private_key -> password: %v", err)
	}
	if keyAsPW.HasPassphrase {
		t.Fatal("expected passphrase to be cleared when switching to AuthPassword")
	}

	// Switching to AuthKeyFile clears secret and stores key_file_path
	keyPath := "/home/ops/.ssh/id_ed25519"
	asKeyFile, err := st.UpdateCredential(ctx, keyCred.ID, CredentialRecord{
		Name:                "ops-key",
		AuthType:            AuthKeyFile,
		KeyFilePath:         &keyPath,
		PassphraseEncrypted: []byte("file-pass"),
	})
	if err != nil {
		t.Fatalf("UpdateCredential -> key_file: %v", err)
	}
	if asKeyFile.HasSecret || !asKeyFile.HasPassphrase || asKeyFile.KeyFilePath == nil || *asKeyFile.KeyFilePath != keyPath {
		t.Fatalf("unexpected key_file cred: %+v", asKeyFile)
	}
}

func TestCredentialRDPRestrictionAndDeleteFKConflict(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	pwCred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:            "rdp-pw",
		AuthType:        AuthPassword,
		SecretEncrypted: []byte("pw"),
	})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}

	rdpHost, err := st.CreateHost(ctx, HostInput{
		Name:         "win-box",
		Protocol:     ProtocolRDP,
		Address:      "10.0.0.50",
		Username:     "Administrator",
		CredentialID: pwCred.ID,
	})
	if err != nil {
		t.Fatalf("CreateHost RDP: %v", err)
	}

	// Cannot switch password credential referenced by an RDP host to private_key or key_file
	if _, err := st.UpdateCredential(ctx, pwCred.ID, CredentialRecord{
		Name:            "rdp-pw",
		AuthType:        AuthPrivateKey,
		SecretEncrypted: []byte("pem"),
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid switching RDP-referenced cred to private_key, got %v", err)
	}
	keyPath := "/tmp/id_rsa"
	if _, err := st.UpdateCredential(ctx, pwCred.ID, CredentialRecord{
		Name:        "rdp-pw",
		AuthType:    AuthKeyFile,
		KeyFilePath: &keyPath,
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid switching RDP-referenced cred to key_file, got %v", err)
	}

	// Updating password/TOTP while keeping AuthPassword on RDP-referenced credential succeeds
	if _, err := st.UpdateCredential(ctx, pwCred.ID, CredentialRecord{
		Name:                "rdp-pw",
		AuthType:            AuthPassword,
		SecretEncrypted:     []byte("pw-rotated"),
		TOTPSecretEncrypted: []byte("totp"),
	}); err != nil {
		t.Fatalf("expected password update on RDP-referenced cred to succeed, got %v", err)
	}

	// DeleteCredential fails with ErrConflict while referenced by host
	if err := st.DeleteCredential(ctx, pwCred.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict deleting referenced credential, got %v", err)
	}

	// Deleting missing credential returns ErrNotFound
	if err := st.DeleteCredential(ctx, "no-such-cred"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting missing credential, got %v", err)
	}

	// Once host is deleted, DeleteCredential succeeds
	if err := st.DeleteHost(ctx, rdpHost.ID); err != nil {
		t.Fatalf("DeleteHost: %v", err)
	}
	if err := st.DeleteCredential(ctx, pwCred.ID); err != nil {
		t.Fatalf("expected DeleteCredential to succeed after host removal, got %v", err)
	}
}

func TestUpdateCredentialConcurrentTx(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	cred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:                "concurrent-cred",
		AuthType:            AuthPassword,
		SecretEncrypted:     []byte("init-pw"),
		TOTPSecretEncrypted: []byte("init-totp"),
	})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				_, errs[idx] = st.UpdateCredential(ctx, cred.ID, CredentialRecord{
					Name:            "concurrent-cred",
					AuthType:        AuthPassword,
					SecretEncrypted: []byte("pw-updated"),
					KeepTOTP:        true,
				})
			} else {
				_, errs[idx] = st.UpdateCredential(ctx, cred.ID, CredentialRecord{
					Name:                "concurrent-cred",
					AuthType:            AuthPassword,
					KeepSecret:          true,
					TOTPSecretEncrypted: []byte("totp-updated"),
				})
			}
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent update %d failed: %v", i, err)
		}
	}

	sec, err := st.GetCredentialSecret(ctx, cred.ID)
	if err != nil {
		t.Fatalf("GetCredentialSecret: %v", err)
	}
	if len(sec.SecretEncrypted) == 0 || len(sec.TOTPSecretEncrypted) == 0 {
		t.Fatalf("expected both secret and totp preserved after concurrent updates, got secret=%d totp=%d",
			len(sec.SecretEncrypted), len(sec.TOTPSecretEncrypted))
	}
}
