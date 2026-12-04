package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"testbench/internal/store"
)

func TestSettingsEndpointsAndLoopbackAuth(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := NewWithOptions(st, failingCipher{}, nil, nil, nil, nil, Options{
		AuthToken: "secret-token",
	})

	// Unauthorized request must fail with 401.
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	recUnauth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET /api/settings=%d, want 401", recUnauth.Code)
	}

	// Query token must NOT be accepted for general REST API.
	reqQuery := httptest.NewRequest(http.MethodGet, "/api/settings?token=secret-token", nil)
	recQuery := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recQuery, reqQuery)
	if recQuery.Code != http.StatusUnauthorized {
		t.Fatalf("query token GET /api/settings=%d, want 401", recQuery.Code)
	}

	// Valid PUT updates and returns persisted settings.
	putBody := `{"settings":{"autoCheckUpdates":false,"externalEditor":{"editorCmd":"code.exe","doubleClickToEdit":true}}}`
	reqPut := httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewBufferString(putBody))
	reqPut.Header.Set("X-Testbench-Token", "secret-token")
	reqPut.Header.Set("Content-Type", "application/json")
	recPut := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recPut, reqPut)
	if recPut.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings=%d body=%s", recPut.Code, recPut.Body.String())
	}

	// GET returns the saved entries.
	reqGet := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	reqGet.Header.Set("X-Testbench-Token", "secret-token")
	recGet := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET /api/settings=%d body=%s", recGet.Code, recGet.Body.String())
	}
	var resp settingsPayload
	if err := json.Unmarshal(recGet.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode GET response: %v", err)
	}
	if string(resp.Settings["autoCheckUpdates"]) != "false" {
		t.Fatalf("unexpected autoCheckUpdates=%s", resp.Settings["autoCheckUpdates"])
	}

	// Unknown fields or missing settings must return 400.
	for _, badBody := range []string{`{}`, `{"settings":{},"extra":1}`, `{"settings":{"":{"bad":1}}}`} {
		reqBad := httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewBufferString(badBody))
		reqBad.Header.Set("X-Testbench-Token", "secret-token")
		recBad := httptest.NewRecorder()
		srv.Handler().ServeHTTP(recBad, reqBad)
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("PUT %s status=%d, want 400", badBody, recBad.Code)
		}
	}
}
