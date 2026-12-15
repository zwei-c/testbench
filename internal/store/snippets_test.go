package store

import (
	"context"
	"errors"
	"testing"
)

func boolPtr(v bool) *bool { return &v }

func TestCommandSnippetCRUDAndUsage(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Validation errors.
	if _, err := st.CreateSnippet(ctx, SnippetInput{Name: "   ", Command: "ls"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for blank name, got %v", err)
	}
	if _, err := st.CreateSnippet(ctx, SnippetInput{Name: "Empty", Command: "  \n "}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for blank command, got %v", err)
	}

	// Create two snippets: one default send_enter=true, one pinned with send_enter=false.
	s1, err := st.CreateSnippet(ctx, SnippetInput{
		Name:        "Check Disk",
		Category:    "System",
		Command:     "df -h\r\nlsblk",
		Description: "Disk overview",
		Tags:        []string{"disk", "DISK", "  storage  ", ""},
	})
	if err != nil {
		t.Fatalf("create s1: %v", err)
	}
	if !s1.SendEnter {
		t.Fatalf("expected default SendEnter=true")
	}
	if s1.Command != "df -h\nlsblk" {
		t.Fatalf("expected CRLF normalized to LF, got %q", s1.Command)
	}
	if len(s1.Tags) != 2 || s1.Tags[0] != "disk" || s1.Tags[1] != "storage" {
		t.Fatalf("unexpected normalized tags: %#v", s1.Tags)
	}

	s2, err := st.CreateSnippet(ctx, SnippetInput{
		Name:      "Restart Service",
		Category:  "Systemd",
		Command:   "sudo systemctl restart {{service:nginx}}",
		SendEnter: boolPtr(false),
		Pinned:    true,
	})
	if err != nil {
		t.Fatalf("create s2: %v", err)
	}
	if s2.SendEnter {
		t.Fatalf("expected SendEnter=false")
	}
	if !s2.Pinned {
		t.Fatalf("expected Pinned=true")
	}

	// Pinned should sort first.
	list, err := st.ListSnippets(ctx)
	if err != nil {
		t.Fatalf("list snippets: %v", err)
	}
	if len(list) != 2 || list[0].ID != s2.ID || list[1].ID != s1.ID {
		t.Fatalf("unexpected snippet ordering: %#v", list)
	}

	// Update s1.
	updated, err := st.UpdateSnippet(ctx, s1.ID, SnippetInput{
		Name:        "Check Disk Space",
		Category:    "Storage",
		Command:     "df -hT",
		Description: "Updated",
		Tags:        []string{"ops"},
		SendEnter:   boolPtr(true),
		Pinned:      true,
		SortOrder:   -1,
	})
	if err != nil {
		t.Fatalf("update s1: %v", err)
	}
	if updated.Name != "Check Disk Space" || !updated.Pinned || updated.SortOrder != -1 {
		t.Fatalf("unexpected updated snippet: %#v", updated)
	}

	// Touch usage.
	used, err := st.TouchSnippetUsage(ctx, s1.ID)
	if err != nil {
		t.Fatalf("touch usage: %v", err)
	}
	if used.UseCount != 1 || used.LastUsedAt == nil || *used.LastUsedAt == "" {
		t.Fatalf("expected use_count=1 and last_used_at set, got %#v", used)
	}

	// Delete.
	if err := st.DeleteSnippet(ctx, s2.ID); err != nil {
		t.Fatalf("delete s2: %v", err)
	}
	if _, err := st.GetSnippet(ctx, s2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestBackupSnapshotIncludesSnippetsAndLegacyCompat(t *testing.T) {
	ctx := context.Background()
	src, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open src: %v", err)
	}
	defer src.Close()

	sn, err := src.CreateSnippet(ctx, SnippetInput{
		Name:      "Tail Logs",
		Category:  "Docker",
		Command:   "docker logs -f --tail {{lines:200}} {{container}}",
		SendEnter: boolPtr(true),
		Pinned:    true,
		Tags:      []string{"docker", "logs"},
	})
	if err != nil {
		t.Fatalf("create snippet: %v", err)
	}

	snap, err := src.ExportSnapshot(ctx)
	if err != nil {
		t.Fatalf("export snapshot: %v", err)
	}
	if len(snap.Snippets) != 1 || snap.Snippets[0].ID != sn.ID {
		t.Fatalf("expected exported snippet, got %#v", snap.Snippets)
	}

	dst, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open dst: %v", err)
	}
	defer dst.Close()

	// Import into empty store.
	sum, err := dst.ImportSnapshot(ctx, ImportSnapshotData{
		IncludeSecrets: true,
		Snippets:       snap.Snippets,
	}, BackupModeMerge, BackupConflictSkip)
	if err != nil {
		t.Fatalf("import snippets: %v", err)
	}
	if sum.SnippetsImported != 1 || sum.SnippetsSkipped != 0 {
		t.Fatalf("unexpected summary: %#v", sum)
	}

	// Re-import with skip.
	sumSkip, err := dst.ImportSnapshot(ctx, ImportSnapshotData{
		IncludeSecrets: true,
		Snippets:       snap.Snippets,
	}, BackupModeMerge, BackupConflictSkip)
	if err != nil {
		t.Fatalf("import skip: %v", err)
	}
	if sumSkip.SnippetsImported != 0 || sumSkip.SnippetsSkipped != 1 {
		t.Fatalf("expected skip=1, got %#v", sumSkip)
	}

	// Re-import with overwrite modifying command.
	modified := snap.Snippets[0]
	modified.Command = "docker logs -f {{container}}"
	sumOv, err := dst.ImportSnapshot(ctx, ImportSnapshotData{
		IncludeSecrets: true,
		Snippets:       []CommandSnippet{modified},
	}, BackupModeMerge, BackupConflictOverwrite)
	if err != nil {
		t.Fatalf("import overwrite: %v", err)
	}
	if sumOv.SnippetsImported != 1 {
		t.Fatalf("expected overwrite imported=1, got %#v", sumOv)
	}
	got, err := dst.GetSnippet(ctx, sn.ID)
	if err != nil {
		t.Fatalf("get overwritten snippet: %v", err)
	}
	if got.Command != "docker logs -f {{container}}" {
		t.Fatalf("unexpected overwritten command: %q", got.Command)
	}

	// Legacy backup without Snippets field in merge mode must keep existing snippets intact.
	sumLegacy, err := dst.ImportSnapshot(ctx, ImportSnapshotData{}, BackupModeMerge, BackupConflictSkip)
	if err != nil {
		t.Fatalf("legacy merge import: %v", err)
	}
	if sumLegacy.SnippetsImported != 0 || sumLegacy.SnippetsSkipped != 0 {
		t.Fatalf("unexpected legacy summary: %#v", sumLegacy)
	}
	list, err := dst.ListSnippets(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected existing snippet preserved on legacy merge, got len=%d err=%v", len(list), err)
	}
}
