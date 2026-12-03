package server

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestLoopbackAuthMiddleware(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)

	t.Run("disabled when AuthToken is empty", func(t *testing.T) {
		srv := NewWithOptions(nil, nil, nil, nil, nil, logger, Options{})
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("got status %d, want 200", rec.Code)
		}
	})

	const token = "0123456789abcdef0123456789abcdef"
	desktopSrv := NewWithOptions(nil, nil, nil, nil, nil, logger, Options{
		AuthToken:             token,
		AllowedOrigins:        []string{"http://wails.localhost", "https://wails.localhost"},
		ExtraWSOriginPatterns: []string{"wails.localhost", "wails.localhost:*"},
	})
	handler := desktopSrv.Handler()

	t.Run("missing or wrong header returns 401", func(t *testing.T) {
		for _, hdr := range []string{"", "wrong-token"} {
			req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
			if hdr != "" {
				req.Header.Set("X-Testbench-Token", hdr)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("hdr=%q: got status %d, want 401", hdr, rec.Code)
			}
		}
	})

	t.Run("valid header succeeds", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.Header.Set("X-Testbench-Token", token)
		req.Header.Set("Origin", "http://wails.localhost")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("got status %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://wails.localhost" {
			t.Fatalf("got ACAO %q, want http://wails.localhost", got)
		}
	})

	t.Run("general api rejects query token", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/health?token="+token, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("got status %d, want 401", rec.Code)
		}
	})

	t.Run("disallowed origin returns 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.Header.Set("Origin", "https://evil.example")
		req.Header.Set("X-Testbench-Token", token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("got status %d, want 403", rec.Code)
		}
	})

	t.Run("preflight OPTIONS succeeds without token for allowed origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api/hosts", nil)
		req.Header.Set("Origin", "http://wails.localhost")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("got status %d, want 204", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://wails.localhost" {
			t.Fatalf("got ACAO %q, want http://wails.localhost", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Headers"); got == "" {
			t.Fatalf("missing Access-Control-Allow-Headers")
		}
	})

	t.Run("download, download-zip, and ws allow query token while rejecting wrong token", func(t *testing.T) {
		allowedPaths := []string{
			"/ws/sessions/abc-123",
			"/api/auth-challenges/stream",
			"/api/hosts/host-1/sftp/download?path=%2Fetc%2Fhosts",
			"/api/hosts/host-1/sftp/download-zip?path=%2Fetc",
		}
		for _, p := range allowedPaths {
			sep := "?"
			if p == allowedPaths[2] || p == allowedPaths[3] {
				sep = "&"
			}
			// Wrong query token -> 401
			badReq := httptest.NewRequest(http.MethodGet, p+sep+"token=bad", nil)
			badRec := httptest.NewRecorder()
			handler.ServeHTTP(badRec, badReq)
			if badRec.Code != http.StatusUnauthorized {
				t.Fatalf("path %q with bad token: got %d, want 401", p, badRec.Code)
			}

			// Valid query token -> passes auth middleware (reaches handler, which returns 404/400/500 due to nil stores)
			goodReq := httptest.NewRequest(http.MethodGet, p+sep+"token="+token, nil)
			if !allowsQueryToken(goodReq) {
				t.Fatalf("allowsQueryToken(%q) = false, want true", p)
			}
		}

		// POST to download-zip must NOT allow query token
		postReq := httptest.NewRequest(http.MethodPost, "/api/hosts/host-1/sftp/download-zip?token="+token, nil)
		postRec := httptest.NewRecorder()
		handler.ServeHTTP(postRec, postReq)
		if postRec.Code != http.StatusUnauthorized {
			t.Fatalf("POST download-zip with query token: got %d, want 401", postRec.Code)
		}
	})

	t.Run("wsOriginPatterns merges extra desktop patterns", func(t *testing.T) {
		patterns := desktopSrv.wsOriginPatterns()
		for _, want := range []string{"localhost:*", "127.0.0.1:*", "[::1]:*", "wails.localhost", "wails.localhost:*"} {
			if !slices.Contains(patterns, want) {
				t.Fatalf("missing ws pattern %q in %v", want, patterns)
			}
		}
	})
}
