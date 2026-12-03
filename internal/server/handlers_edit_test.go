package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"testbench/internal/edit"
)

func TestEditHandlers_BasicRoutesAndAuth(t *testing.T) {
	editMgr := edit.NewManager(nil, nil, t.TempDir(), nil)
	defer editMgr.CloseAll()

	srv := NewWithOptions(nil, nil, nil, nil, nil, nil, Options{
		AuthToken:   "secret-token",
		EditManager: editMgr,
	})
	h := srv.Handler()

	// GET /api/edit/sessions requires auth header.
	req := httptest.NewRequest(http.MethodGet, "/api/edit/sessions", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// GET /api/edit/sessions with token returns 200.
	req = httptest.NewRequest(http.MethodGet, "/api/edit/sessions", nil)
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with token, got %d: %s", rec.Code, rec.Body.String())
	}

	// DELETE unknown edit session returns 404.
	req = httptest.NewRequest(http.MethodDelete, "/api/edit/sessions/missing", nil)
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown session, got %d", rec.Code)
	}

	// PUT auto-sync on unknown session returns 404.
	req = httptest.NewRequest(http.MethodPut, "/api/edit/sessions/missing/auto-sync", bytes.NewBufferString(`{"auto_sync":true}`))
	req.Header.Set("X-Testbench-Token", "secret-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown auto-sync session, got %d", rec.Code)
	}

	// GET /api/edit/events allows query token.
	if !allowsQueryToken(httptest.NewRequest(http.MethodGet, "/api/edit/events?token=secret-token", nil)) {
		t.Fatalf("expected /api/edit/events to allow query token")
	}
}
