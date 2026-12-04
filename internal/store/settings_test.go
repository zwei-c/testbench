package store

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
)

func TestAppSettingsRoundTripAndValidation(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "settings.db")

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	initial, err := st.GetAppSettings(ctx)
	if err != nil {
		t.Fatalf("get initial settings: %v", err)
	}
	if len(initial) != 0 {
		t.Fatalf("expected empty initial settings, got %v", initial)
	}

	err = st.UpsertAppSettings(ctx, map[string]json.RawMessage{
		"autoCheckUpdates": json.RawMessage(`false`),
		"keybindings":      json.RawMessage(`{"reconnectSession":"F5"}`),
	})
	if err != nil {
		t.Fatalf("upsert settings: %v", err)
	}

	if err := st.UpsertAppSettings(ctx, map[string]json.RawMessage{
		"autoCheckUpdates": json.RawMessage(`true`),
	}); err != nil {
		t.Fatalf("update existing setting: %v", err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	st2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer func() { _ = st2.Close() }()

	got, err := st2.GetAppSettings(ctx)
	if err != nil {
		t.Fatalf("get persisted settings: %v", err)
	}
	if string(got["autoCheckUpdates"]) != "true" {
		t.Fatalf("autoCheckUpdates=%s, want true", got["autoCheckUpdates"])
	}
	if string(got["keybindings"]) != `{"reconnectSession":"F5"}` {
		t.Fatalf("keybindings=%s, want compact JSON", got["keybindings"])
	}

	for _, invalid := range []map[string]json.RawMessage{
		{"": json.RawMessage(`true`)},
		{"bad": json.RawMessage(`{invalid`)},
		{"empty": json.RawMessage(``)},
	} {
		if err := st2.UpsertAppSettings(ctx, invalid); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for %v, got %v", invalid, err)
		}
	}
}
