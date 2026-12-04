package updater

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
	"sync/atomic"
	"testing"
	"time"
)

func TestSemverAndSHA256SumsParsing(t *testing.T) {
	cases := []struct {
		cur  string
		cand string
		want bool
	}{
		{"0.2.1", "v0.3.0", true},
		{"0.2.1", "v0.2.2", true},
		{"0.2.1", "v0.2.1", false},
		{"0.2.1", "v0.2.0", false},
		{"1.0.0-rc.1", "v1.0.0", true},
		{"1.0.0", "v1.0.0-rc.1", false},
	}
	for _, tc := range cases {
		got, err := IsNewerVersion(tc.cur, tc.cand)
		if err != nil {
			t.Fatalf("IsNewerVersion(%q, %q) error: %v", tc.cur, tc.cand, err)
		}
		if got != tc.want {
			t.Fatalf("IsNewerVersion(%q, %q)=%v, want %v", tc.cur, tc.cand, got, tc.want)
		}
	}

	sums := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  other.txt\n" +
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef *./testbench.exe\n"
	got, ok := ParseSHA256Sums(sums, "testbench.exe")
	if !ok || got != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Fatalf("ParseSHA256Sums got=(%q, %v)", got, ok)
	}
}

func TestManagerCheckDownloadVerifyAndApply(t *testing.T) {
	dir := t.TempDir()
	currentExe := filepath.Join(dir, "testbench.exe")
	if err := os.WriteFile(currentExe, []byte("MZold"), 0o755); err != nil {
		t.Fatalf("write fake current exe: %v", err)
	}

	newBinary := append([]byte("MZ"), make([]byte, 4096)...)
	copy(newBinary[2:], "testbench-v0.3.0-payload")
	sumBytes := sha256.Sum256(newBinary)
	expectedHex := hex.EncodeToString(sumBytes[:])

	var serveBadHash atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/zwei-c/testbench/releases/latest":
			_ = json.NewEncoder(w).Encode(githubReleaseResponse{
				TagName:     "v0.3.0",
				Name:        "Testbench v0.3.0",
				Body:        "新增自動更新與自訂快捷鍵",
				HTMLURL:     srv.URL + "/releases/tag/v0.3.0",
				PublishedAt: "2026-12-04T06:00:00Z",
				Assets: []githubReleaseAsset{
					{Name: "testbench.exe", Size: int64(len(newBinary)), BrowserDownloadURL: srv.URL + "/download/testbench.exe"},
					{Name: "SHA256SUMS.txt", Size: 80, BrowserDownloadURL: srv.URL + "/download/SHA256SUMS.txt"},
				},
			})
		case "/download/SHA256SUMS.txt":
			digest := expectedHex
			if serveBadHash.Load() {
				digest = "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
			}
			_, _ = fmt.Fprintf(w, "%s  testbench.exe\n", digest)
		case "/download/testbench.exe":
			_, _ = w.Write(newBinary)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	canUpdate := true
	var appliedStaged, appliedTarget string
	mgr := NewManager(Config{
		CurrentVersion:         "0.2.1",
		APIBaseURL:             srv.URL,
		ExePath:                currentExe,
		AllowInsecureLocalhost: true,
		CanSelfUpdateOverride:  &canUpdate,
		ApplyHook: func(_ context.Context, stagedPath, targetExePath string) error {
			appliedStaged = stagedPath
			appliedTarget = targetExePath
			return nil
		},
	}, nil)
	defer mgr.Close()

	// 1. Check finds v0.3.0 available.
	st, err := mgr.Check(context.Background())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if st.State != StateAvailable || st.Latest == nil || st.Latest.Version != "0.3.0" {
		t.Fatalf("unexpected check status: %+v", st)
	}

	// 2. Download and verify succeeds.
	if _, err := mgr.StartDownload(); err != nil {
		t.Fatalf("StartDownload failed: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		cur := mgr.Status()
		if cur.State == StateReady {
			break
		}
		if cur.State == StateError {
			t.Fatalf("download failed: %s", cur.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	readyStatus := mgr.Status()
	if readyStatus.State != StateReady || readyStatus.StagedPath != currentExe+".new" {
		t.Fatalf("expected ready state with staged .new file, got %+v", readyStatus)
	}

	// 3. Apply triggers ApplyHook with verified staged path.
	appliedStatus, err := mgr.Apply(context.Background())
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if appliedStatus.State != StateApplying {
		t.Fatalf("expected applying state, got %s", appliedStatus.State)
	}
	if appliedStaged != currentExe+".new" || appliedTarget != currentExe {
		t.Fatalf("unexpected ApplyHook args: staged=%q target=%q", appliedStaged, appliedTarget)
	}

	// 4. Bad SHA-256 must fail verification and never stage .new.
	CleanupStaleUpdateFiles(currentExe)
	serveBadHash.Store(true)
	mgr2 := NewManager(Config{
		CurrentVersion:         "0.2.1",
		APIBaseURL:             srv.URL,
		ExePath:                currentExe,
		AllowInsecureLocalhost: true,
		CanSelfUpdateOverride:  &canUpdate,
	}, nil)
	defer mgr2.Close()

	if _, err := mgr2.Check(context.Background()); err != nil {
		t.Fatalf("Check for bad-hash test failed: %v", err)
	}
	if _, err := mgr2.StartDownload(); err != nil {
		t.Fatalf("StartDownload for bad-hash test failed: %v", err)
	}
	deadline2 := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline2) {
		cur := mgr2.Status()
		if cur.State == StateError || cur.State == StateReady {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	badStatus := mgr2.Status()
	if badStatus.State != StateError {
		t.Fatalf("expected StateError on SHA256 mismatch, got %+v", badStatus)
	}
	if _, statErr := os.Stat(currentExe + ".new"); !os.IsNotExist(statErr) {
		t.Fatalf("staged .new file must not exist after checksum failure")
	}
}

func TestManagerRejectsUntrustedHTTPSHost(t *testing.T) {
	mgr := NewManager(Config{CurrentVersion: "0.2.1"}, nil)
	defer mgr.Close()

	if err := mgr.validateDownloadURL("http://github.com/zwei-c/testbench/releases/download/v1.0.0/testbench.exe"); err == nil {
		t.Fatalf("expected error for non-HTTPS URL")
	}
	if err := mgr.validateDownloadURL("https://evil.example.com/testbench.exe"); err == nil {
		t.Fatalf("expected error for untrusted host")
	}
	if err := mgr.validateDownloadURL("https://objects.githubusercontent.com/some/path/testbench.exe"); err != nil {
		t.Fatalf("expected valid GitHub asset host, got %v", err)
	}
}
