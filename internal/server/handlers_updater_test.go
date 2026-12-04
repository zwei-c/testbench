package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"testbench/internal/store"
	"testbench/internal/updater"
)

func TestUpdaterEndpointsAndAuth(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	dir := t.TempDir()
	exePath := filepath.Join(dir, "testbench.exe")
	if err := os.WriteFile(exePath, []byte("MZold"), 0o755); err != nil {
		t.Fatalf("write exe: %v", err)
	}

	payload := append([]byte("MZ"), []byte("new-release-payload")...)
	sum := sha256.Sum256(payload)
	sumHex := hex.EncodeToString(sum[:])

	var ghSrv *httptest.Server
	ghSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/zwei-c/testbench/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v0.9.0",
				"name":         "v0.9.0",
				"body":         "release notes",
				"html_url":     ghSrv.URL + "/releases/v0.9.0",
				"published_at": "2026-12-04T00:00:00Z",
				"assets": []map[string]any{
					{"name": "testbench.exe", "size": len(payload), "browser_download_url": ghSrv.URL + "/testbench.exe"},
					{"name": "SHA256SUMS.txt", "size": 78, "browser_download_url": ghSrv.URL + "/SHA256SUMS.txt"},
				},
			})
		case "/SHA256SUMS.txt":
			_, _ = fmt.Fprintf(w, "%s  testbench.exe\n", sumHex)
		case "/testbench.exe":
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	canUpdate := true
	applied := false
	updMgr := updater.NewManager(updater.Config{
		CurrentVersion:         "0.2.1",
		APIBaseURL:             ghSrv.URL,
		ExePath:                exePath,
		AllowInsecureLocalhost: true,
		CanSelfUpdateOverride:  &canUpdate,
		ApplyHook: func(_ context.Context, _, _ string) error {
			applied = true
			return nil
		},
	}, nil)
	defer updMgr.Close()

	srv := NewWithOptions(st, failingCipher{}, nil, nil, nil, nil, Options{
		AuthToken:      "tok123",
		UpdaterManager: updMgr,
	})

	// Unauthorized status request fails.
	recUnauth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recUnauth, httptest.NewRequest(http.MethodGet, "/api/updater/status", nil))
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d, want 401", recUnauth.Code)
	}

	// Check endpoint discovers v0.9.0.
	reqCheck := httptest.NewRequest(http.MethodPost, "/api/updater/check", nil)
	reqCheck.Header.Set("X-Testbench-Token", "tok123")
	recCheck := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recCheck, reqCheck)
	if recCheck.Code != http.StatusOK {
		t.Fatalf("POST /api/updater/check=%d body=%s", recCheck.Code, recCheck.Body.String())
	}

	// Download starts and finishes.
	reqDL := httptest.NewRequest(http.MethodPost, "/api/updater/download", nil)
	reqDL.Header.Set("X-Testbench-Token", "tok123")
	recDL := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recDL, reqDL)
	if recDL.Code != http.StatusAccepted && recDL.Code != http.StatusOK {
		t.Fatalf("POST /api/updater/download=%d body=%s", recDL.Code, recDL.Body.String())
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if updMgr.Status().State == updater.StateReady {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if updMgr.Status().State != updater.StateReady {
		t.Fatalf("expected ready state, got %+v", updMgr.Status())
	}

	// Apply triggers hook.
	reqApply := httptest.NewRequest(http.MethodPost, "/api/updater/apply", nil)
	reqApply.Header.Set("X-Testbench-Token", "tok123")
	recApply := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recApply, reqApply)
	if recApply.Code != http.StatusOK || !applied {
		t.Fatalf("POST /api/updater/apply=%d applied=%v body=%s", recApply.Code, applied, recApply.Body.String())
	}
}
