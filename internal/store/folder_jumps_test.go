package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "testbench.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func createTestCredAndHost(t *testing.T, st *Store, credID string, folderID *string, name, addr string, jumpIDs []string, ignoreFolder bool) SSHHost {
	t.Helper()
	ctx := context.Background()
	h, err := st.CreateHost(ctx, HostInput{
		FolderID:          folderID,
		Name:              name,
		Address:           addr,
		Port:              22,
		Username:          "ops",
		CredentialID:      credID,
		JumpHostIDs:       jumpIDs,
		IgnoreFolderJumps: ignoreFolder,
	})
	if err != nil {
		t.Fatalf("create host %s: %v", name, err)
	}
	return h
}

func chainIDs(chain []SSHHost) []string {
	ids := make([]string, len(chain))
	for i, h := range chain {
		ids[i] = h.ID
	}
	return ids
}

func TestFolderJumpCRUDValidationAndEffectiveChain(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	cred, err := st.CreateCredential(ctx, CredentialRecord{
		Name:            "default-cred",
		AuthType:        AuthPassword,
		SecretEncrypted: []byte("enc"),
	})
	if err != nil {
		t.Fatalf("create credential: %v", err)
	}

	j1 := createTestCredAndHost(t, st, cred.ID, nil, "J1", "10.0.0.1", nil, false)
	j2 := createTestCredAndHost(t, st, cred.ID, nil, "J2", "10.0.0.2", nil, false)
	j3 := createTestCredAndHost(t, st, cred.ID, nil, "J3", "10.0.0.3", nil, false)
	j4 := createTestCredAndHost(t, st, cred.ID, nil, "J4", "10.0.0.4", nil, false)
	j5 := createTestCredAndHost(t, st, cred.ID, nil, "J5", "10.0.0.5", nil, false)
	j6 := createTestCredAndHost(t, st, cred.ID, nil, "J6", "10.0.0.6", nil, false)

	// Validation: unknown jump host, duplicates, >MaxJumpHops
	if _, err := st.CreateFolder(ctx, FolderInput{
		Name:        "bad-missing",
		JumpHostIDs: []string{"non-existent"},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for unknown jump host, got %v", err)
	}
	if _, err := st.CreateFolder(ctx, FolderInput{
		Name:        "bad-dup",
		JumpHostIDs: []string{j1.ID, j1.ID},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for duplicate jump hosts, got %v", err)
	}
	if _, err := st.CreateFolder(ctx, FolderInput{
		Name:        "bad-max",
		JumpHostIDs: []string{j1.ID, j2.ID, j3.ID, j4.ID, j5.ID, j6.ID},
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for >MaxJumpHops, got %v", err)
	}

	// Create root folder F1 with [J1, J2]
	f1, err := st.CreateFolder(ctx, FolderInput{
		Name:        "QC3",
		JumpHostIDs: []string{j1.ID, j2.ID},
	})
	if err != nil {
		t.Fatalf("create f1: %v", err)
	}
	if !reflect.DeepEqual(f1.JumpHostIDs, []string{j1.ID, j2.ID}) {
		t.Fatalf("f1 jumps = %v, want [%s %s]", f1.JumpHostIDs, j1.ID, j2.ID)
	}

	// Child folder F2 inherits F1 and appends J3
	f2, err := st.CreateFolder(ctx, FolderInput{
		Name:        "QC3-Prod",
		ParentID:    &f1.ID,
		JumpHostIDs: []string{j3.ID},
	})
	if err != nil {
		t.Fatalf("create f2: %v", err)
	}

	// Empty folder F3 inherits F2 (and F1)
	f3, err := st.CreateFolder(ctx, FolderInput{
		Name:     "QC3-Prod-DB",
		ParentID: &f2.ID,
	})
	if err != nil {
		t.Fatalf("create f3: %v", err)
	}

	// Put J2 inside F1 and verify self-hop truncation: F1[J1, J2] -> J2 becomes [J1, J2]
	j2Updated, err := st.UpdateHost(ctx, j2.ID, HostInput{
		FolderID:     &f1.ID,
		Name:         j2.Name,
		Address:      j2.Address,
		Port:         j2.Port,
		Username:     j2.Username,
		CredentialID: cred.ID,
	})
	if err != nil {
		t.Fatalf("move j2 into f1: %v", err)
	}
	if chain, err := st.GetHostChain(ctx, j2Updated.ID); err != nil {
		t.Fatalf("GetHostChain j2: %v", err)
	} else if !reflect.DeepEqual(chainIDs(chain), []string{j1.ID, j2.ID}) {
		t.Fatalf("j2 chain = %v, want [%s %s]", chainIDs(chain), j1.ID, j2.ID)
	}

	// Put J1 inside F1: F1[J1, J2] -> J1 truncates before J1 => direct [J1]
	j1Updated, err := st.UpdateHost(ctx, j1.ID, HostInput{
		FolderID:     &f1.ID,
		Name:         j1.Name,
		Address:      j1.Address,
		Port:         j1.Port,
		Username:     j1.Username,
		CredentialID: cred.ID,
	})
	if err != nil {
		t.Fatalf("move j1 into f1: %v", err)
	}
	if chain, err := st.GetHostChain(ctx, j1Updated.ID); err != nil {
		t.Fatalf("GetHostChain j1: %v", err)
	} else if !reflect.DeepEqual(chainIDs(chain), []string{j1.ID}) {
		t.Fatalf("j1 chain = %v, want [%s]", chainIDs(chain), j1.ID)
	}

	// Host in F1 with no jumps => [J1, J2, H1]
	h1 := createTestCredAndHost(t, st, cred.ID, &f1.ID, "H1", "10.1.0.1", nil, false)
	if chain, err := st.GetHostChain(ctx, h1.ID); err != nil {
		t.Fatalf("GetHostChain h1: %v", err)
	} else if !reflect.DeepEqual(chainIDs(chain), []string{j1.ID, j2.ID, h1.ID}) {
		t.Fatalf("h1 chain = %v, want [%s %s %s]", chainIDs(chain), j1.ID, j2.ID, h1.ID)
	}

	// Host in F3 with duplicate J2 and extra J4 => [J1, J2, J3, J4, H3]
	h3 := createTestCredAndHost(t, st, cred.ID, &f3.ID, "H3", "10.1.0.3", []string{j2.ID, j4.ID}, false)
	if chain, err := st.GetHostChain(ctx, h3.ID); err != nil {
		t.Fatalf("GetHostChain h3: %v", err)
	} else if !reflect.DeepEqual(chainIDs(chain), []string{j1.ID, j2.ID, j3.ID, j4.ID, h3.ID}) {
		t.Fatalf("h3 chain = %v, want [%s %s %s %s %s]", chainIDs(chain), j1.ID, j2.ID, j3.ID, j4.ID, h3.ID)
	}

	// Host in F3 with ignore_folder_jumps=true and host jump J5 => [J5, H4]
	h4 := createTestCredAndHost(t, st, cred.ID, &f3.ID, "H4", "10.1.0.4", []string{j5.ID}, true)
	if chain, err := st.GetHostChain(ctx, h4.ID); err != nil {
		t.Fatalf("GetHostChain h4: %v", err)
	} else if !reflect.DeepEqual(chainIDs(chain), []string{j5.ID, h4.ID}) {
		t.Fatalf("h4 chain = %v, want [%s %s]", chainIDs(chain), j5.ID, h4.ID)
	}

	// Host exceeding MaxJumpHops combined (3 folder jumps + 3 host jumps = 6 > 5)
	hTooDeep := createTestCredAndHost(t, st, cred.ID, &f3.ID, "HTooDeep", "10.1.0.99", []string{j4.ID, j5.ID, j6.ID}, false)
	if _, err := st.GetHostChain(ctx, hTooDeep.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid when combined jumps > MaxJumpHops, got %v", err)
	}

	// DeleteHost must return ErrConflict if referenced in folder_jumps
	if err := st.DeleteHost(ctx, j3.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict deleting folder jump host j3, got %v", err)
	}

	// ListHostIDsInFolderSubtree across F1 -> F2 -> F3
	subtree, err := st.ListHostIDsInFolderSubtree(ctx, f1.ID)
	if err != nil {
		t.Fatalf("ListHostIDsInFolderSubtree: %v", err)
	}
	sort.Strings(subtree)
	wantSubtree := []string{j1.ID, j2.ID, h1.ID, h3.ID, h4.ID, hTooDeep.ID}
	sort.Strings(wantSubtree)
	if !reflect.DeepEqual(subtree, wantSubtree) {
		t.Fatalf("subtree = %v, want %v", subtree, wantSubtree)
	}

	// UpdateFolder clears jumps
	if f2Updated, err := st.UpdateFolder(ctx, f2.ID, FolderInput{
		Name:        "QC3-Prod",
		ParentID:    &f1.ID,
		JumpHostIDs: []string{},
	}); err != nil {
		t.Fatalf("clear f2 jumps: %v", err)
	} else if len(f2Updated.JumpHostIDs) != 0 {
		t.Fatalf("expected f2 jumps cleared, got %v", f2Updated.JumpHostIDs)
	}

	// Now j3 is no longer referenced by any folder or host, so DeleteHost succeeds
	if err := st.DeleteHost(ctx, j3.ID); err != nil {
		t.Fatalf("expected DeleteHost j3 to succeed after removing from folder, got %v", err)
	}
}

func TestFolderCycleDetectionAndCRUD(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	if _, err := st.CreateFolder(ctx, FolderInput{Name: "   "}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for blank folder name, got %v", err)
	}
	missing := "missing-parent"
	if _, err := st.CreateFolder(ctx, FolderInput{Name: "orphan", ParentID: &missing}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing parent folder, got %v", err)
	}

	a, err := st.CreateFolder(ctx, FolderInput{Name: "A"})
	if err != nil {
		t.Fatalf("create A: %v", err)
	}
	b, err := st.CreateFolder(ctx, FolderInput{Name: "B", ParentID: &a.ID})
	if err != nil {
		t.Fatalf("create B: %v", err)
	}
	c, err := st.CreateFolder(ctx, FolderInput{Name: "C", ParentID: &b.ID})
	if err != nil {
		t.Fatalf("create C: %v", err)
	}

	// Self-parent cycle
	if _, err := st.UpdateFolder(ctx, a.ID, FolderInput{Name: "A", ParentID: &a.ID}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for self-parent cycle, got %v", err)
	}
	// 2-node cycle: A -> B -> A
	if _, err := st.UpdateFolder(ctx, a.ID, FolderInput{Name: "A", ParentID: &b.ID}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for 2-node cycle, got %v", err)
	}
	// 3-node cycle: A -> C -> B -> A
	if _, err := st.UpdateFolder(ctx, a.ID, FolderInput{Name: "A", ParentID: &c.ID}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for 3-node cycle, got %v", err)
	}

	// Updating missing folder returns ErrNotFound
	if _, err := st.UpdateFolder(ctx, "no-such-folder", FolderInput{Name: "X"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound updating missing folder, got %v", err)
	}
	if err := st.DeleteFolder(ctx, "no-such-folder"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting missing folder, got %v", err)
	}
	if err := st.DeleteFolder(ctx, a.ID); err != nil {
		t.Fatalf("DeleteFolder A: %v", err)
	}
	folders, err := st.ListFolders(ctx)
	if err != nil || len(folders) != 0 {
		t.Fatalf("expected cascading delete of B and C, got err=%v len=%d", err, len(folders))
	}
}

func TestFolderJumpsBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	src := openTestStore(t)

	cred, err := src.CreateCredential(ctx, CredentialRecord{
		Name:            "backup-cred",
		AuthType:        AuthPassword,
		SecretEncrypted: []byte("secret-blob"),
	})
	if err != nil {
		t.Fatalf("create credential: %v", err)
	}

	bastion := createTestCredAndHost(t, src, cred.ID, nil, "bastion", "10.0.0.1", nil, false)
	folder, err := src.CreateFolder(ctx, FolderInput{
		Name:        "Prod",
		JumpHostIDs: []string{bastion.ID},
	})
	if err != nil {
		t.Fatalf("create folder: %v", err)
	}
	appHost := createTestCredAndHost(t, src, cred.ID, &folder.ID, "app", "10.0.1.2", nil, false)
	directHost := createTestCredAndHost(t, src, cred.ID, &folder.ID, "direct", "10.0.1.3", nil, true)

	snap, err := src.ExportSnapshot(ctx)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}

	// 1. Replace mode on fresh store restores folder_jumps and ignore_folder_jumps
	dst := openTestStore(t)
	sum, err := dst.ImportSnapshot(ctx, ImportSnapshotData{
		IncludeSecrets: true,
		Folders:        snap.Folders,
		Credentials: []ImportCredentialItem{
			{
				ID:                cred.ID,
				Name:              cred.Name,
				AuthType:          cred.AuthType,
				SecretEncrypted:   []byte("secret-blob"),
				HasSecretMaterial: true,
			},
		},
		Hosts: snap.Hosts,
	}, BackupModeReplace, BackupConflictOverwrite)
	if err != nil {
		t.Fatalf("ImportSnapshot replace: %v", err)
	}
	if sum.FoldersImported != 1 || sum.HostsImported != 3 {
		t.Fatalf("unexpected import summary: %+v", sum)
	}

	folders, err := dst.ListFolders(ctx)
	if err != nil || len(folders) != 1 {
		t.Fatalf("ListFolders: %v len=%d", err, len(folders))
	}
	if !reflect.DeepEqual(folders[0].JumpHostIDs, []string{bastion.ID}) {
		t.Fatalf("restored folder jumps = %v, want [%s]", folders[0].JumpHostIDs, bastion.ID)
	}

	appChain, err := dst.GetHostChain(ctx, appHost.ID)
	if err != nil {
		t.Fatalf("GetHostChain app: %v", err)
	}
	if !reflect.DeepEqual(chainIDs(appChain), []string{bastion.ID, appHost.ID}) {
		t.Fatalf("app chain = %v, want [%s %s]", chainIDs(appChain), bastion.ID, appHost.ID)
	}

	directChain, err := dst.GetHostChain(ctx, directHost.ID)
	if err != nil {
		t.Fatalf("GetHostChain direct: %v", err)
	}
	if !reflect.DeepEqual(chainIDs(directChain), []string{directHost.ID}) {
		t.Fatalf("direct chain = %v, want [%s]", chainIDs(directChain), directHost.ID)
	}

	// 2. Merge + overwrite mode updates folder jumps even if local folder already exists with same name
	if _, err := dst.UpdateFolder(ctx, folders[0].ID, FolderInput{
		Name:        "Prod",
		JumpHostIDs: []string{},
	}); err != nil {
		t.Fatalf("clear local folder jumps: %v", err)
	}
	if _, err := dst.ImportSnapshot(ctx, ImportSnapshotData{
		IncludeSecrets: true,
		Folders:        snap.Folders,
		Credentials: []ImportCredentialItem{
			{
				ID:                cred.ID,
				Name:              cred.Name,
				AuthType:          cred.AuthType,
				SecretEncrypted:   []byte("secret-blob"),
				HasSecretMaterial: true,
			},
		},
		Hosts: snap.Hosts,
	}, BackupModeMerge, BackupConflictOverwrite); err != nil {
		t.Fatalf("ImportSnapshot merge overwrite: %v", err)
	}
	foldersAfterMerge, err := dst.ListFolders(ctx)
	if err != nil {
		t.Fatalf("ListFolders after merge: %v", err)
	}
	if !reflect.DeepEqual(foldersAfterMerge[0].JumpHostIDs, []string{bastion.ID}) {
		t.Fatalf("after merge overwrite folder jumps = %v, want [%s]", foldersAfterMerge[0].JumpHostIDs, bastion.ID)
	}
}
