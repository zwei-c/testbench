package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appSSH "testbench/internal/ssh"
	"testbench/internal/store"
)

func pickBatchSaveDirToken(t *testing.T, env *httpSFTPEnv, destDir string) string {
	t.Helper()
	env.srv.SetDirectoryPicker(func(_ context.Context, _ string) (string, bool, error) {
		return destDir, false, nil
	})
	pickReq := httptest.NewRequest(http.MethodPost, "/api/sftp/pick-save-dir", bytes.NewBufferString(`{"title":"select"}`))
	pickRec := httptest.NewRecorder()
	env.handler.ServeHTTP(pickRec, pickReq)
	if pickRec.Code != http.StatusOK {
		t.Fatalf("pick-save-dir status=%d body=%s", pickRec.Code, pickRec.Body.String())
	}
	var pickResp struct {
		Canceled     bool   `json:"canceled"`
		SaveDirToken string `json:"save_dir_token"`
	}
	if err := json.Unmarshal(pickRec.Body.Bytes(), &pickResp); err != nil {
		t.Fatalf("decode pickResp: %v", err)
	}
	if pickResp.Canceled || pickResp.SaveDirToken == "" {
		t.Fatalf("unexpected pickResp: %+v", pickResp)
	}
	return pickResp.SaveDirToken
}

func startBatchDownload(t *testing.T, env *httpSFTPEnv, token string, items []map[string]any) []DownloadTaskInfo {
	t.Helper()
	payload, _ := json.Marshal(map[string]any{
		"save_dir_token": token,
		"items":          items,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/hosts/"+env.hostID+"/sftp/downloads/batch", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("batch download status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Tasks []DownloadTaskInfo `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode batchResp: %v", err)
	}
	return resp.Tasks
}

func waitForFiles(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		allOK := true
		for name, content := range want {
			got, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || string(got) != content {
				allOK = false
				break
			}
		}
		if allOK {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	entries, _ := os.ReadDir(dir)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	t.Fatalf("downloaded files did not converge; dir=%v", names)
}

func TestSFTPBatchDownloadAPI(t *testing.T) {
	env := setupHTTPTestServer(t)

	if err := os.WriteFile(filepath.Join(env.sftpRoot, "a.txt"), []byte("AAA"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.sftpRoot, "b.txt"), []byte("BBB"), 0o644); err != nil {
		t.Fatalf("write b.txt: %v", err)
	}

	destDir := filepath.Join(t.TempDir(), "batch-out")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatalf("mkdir destDir: %v", err)
	}
	env.srv.SetDirectoryPicker(func(_ context.Context, _ string) (string, bool, error) {
		return destDir, false, nil
	})

	// 1. Pick directory token.
	pickReq := httptest.NewRequest(http.MethodPost, "/api/sftp/pick-save-dir", bytes.NewBufferString(`{"title":"select"}`))
	pickRec := httptest.NewRecorder()
	env.handler.ServeHTTP(pickRec, pickReq)
	if pickRec.Code != http.StatusOK {
		t.Fatalf("pick-save-dir status=%d body=%s", pickRec.Code, pickRec.Body.String())
	}
	var pickResp struct {
		Canceled     bool   `json:"canceled"`
		SaveDirToken string `json:"save_dir_token"`
		DirName      string `json:"dir_name"`
	}
	if err := json.Unmarshal(pickRec.Body.Bytes(), &pickResp); err != nil {
		t.Fatalf("decode pickResp: %v", err)
	}
	if pickResp.Canceled || pickResp.SaveDirToken == "" {
		t.Fatalf("unexpected pickResp: %+v", pickResp)
	}

	// 2. Start batch download.
	payload, _ := json.Marshal(map[string]any{
		"save_dir_token": pickResp.SaveDirToken,
		"items": []map[string]any{
			{"path": path.Join(filepath.ToSlash(env.sftpRoot), "a.txt"), "name": "a.txt", "is_dir": false},
			{"path": path.Join(filepath.ToSlash(env.sftpRoot), "b.txt"), "name": "b.txt", "is_dir": false},
		},
	})
	batchReq := httptest.NewRequest(http.MethodPost, "/api/hosts/"+env.hostID+"/sftp/downloads/batch", bytes.NewReader(payload))
	batchRec := httptest.NewRecorder()
	env.handler.ServeHTTP(batchRec, batchReq)
	if batchRec.Code != http.StatusAccepted {
		t.Fatalf("batch download status=%d body=%s", batchRec.Code, batchRec.Body.String())
	}
	var batchResp struct {
		Tasks []DownloadTaskInfo `json:"tasks"`
	}
	if err := json.Unmarshal(batchRec.Body.Bytes(), &batchResp); err != nil {
		t.Fatalf("decode batchResp: %v", err)
	}
	if len(batchResp.Tasks) != 2 {
		t.Fatalf("got %d tasks, want 2", len(batchResp.Tasks))
	}

	// 3. Reusing the same save_dir_token must fail.
	replayReq := httptest.NewRequest(http.MethodPost, "/api/hosts/"+env.hostID+"/sftp/downloads/batch", bytes.NewReader(payload))
	replayRec := httptest.NewRecorder()
	env.handler.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusBadRequest {
		t.Fatalf("reused token status=%d, want 400", replayRec.Code)
	}

	// 4. Wait for both files to land on disk.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		aBytes, errA := os.ReadFile(filepath.Join(destDir, "a.txt"))
		bBytes, errB := os.ReadFile(filepath.Join(destDir, "b.txt"))
		if errA == nil && errB == nil && string(aBytes) == "AAA" && string(bBytes) == "BBB" {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("batch downloaded files did not complete in time; tasks=%+v", env.srv.sftpDlMgr.List())
}

func TestSFTPBatchDownloadDuplicateNamesDoNotOverwrite(t *testing.T) {
	env := setupHTTPTestServer(t)

	if err := os.WriteFile(filepath.Join(env.sftpRoot, "a.txt"), []byte("AAA"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.sftpRoot, "a_1.txt"), []byte("A1"), 0o644); err != nil {
		t.Fatalf("write a_1.txt: %v", err)
	}

	destDir := filepath.Join(t.TempDir(), "batch-dupes")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatalf("mkdir destDir: %v", err)
	}
	token := pickBatchSaveDirToken(t, env, destDir)

	remote := func(name string) string { return path.Join(filepath.ToSlash(env.sftpRoot), name) }
	tasks := startBatchDownload(t, env, token, []map[string]any{
		{"path": remote("a.txt"), "name": "a.txt", "is_dir": false},
		{"path": remote("a_1.txt"), "name": "a_1.txt", "is_dir": false},
		{"path": remote("a.txt"), "name": "a.txt", "is_dir": false},
	})
	if len(tasks) != 3 {
		t.Fatalf("got %d tasks, want 3", len(tasks))
	}

	// The colliding third item must receive a fresh name (a_2.txt) rather than
	// overwriting either earlier download.
	waitForFiles(t, destDir, map[string]string{
		"a.txt":   "AAA",
		"a_1.txt": "A1",
		"a_2.txt": "AAA",
	})
	if _, err := os.Stat(filepath.Join(destDir, "a_3.txt")); !os.IsNotExist(err) {
		t.Fatalf("unexpected extra file a_3.txt, err=%v", err)
	}
}

func TestSFTPBatchDownloadExistingFileIsRenamed(t *testing.T) {
	env := setupHTTPTestServer(t)

	if err := os.WriteFile(filepath.Join(env.sftpRoot, "a.txt"), []byte("NEW"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}

	destDir := filepath.Join(t.TempDir(), "batch-existing")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatalf("mkdir destDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(destDir, "a.txt"), []byte("KEEP"), 0o644); err != nil {
		t.Fatalf("seed existing a.txt: %v", err)
	}
	token := pickBatchSaveDirToken(t, env, destDir)

	tasks := startBatchDownload(t, env, token, []map[string]any{
		{"path": path.Join(filepath.ToSlash(env.sftpRoot), "a.txt"), "name": "a.txt", "is_dir": false},
	})
	if len(tasks) != 1 {
		t.Fatalf("got %d tasks, want 1", len(tasks))
	}

	waitForFiles(t, destDir, map[string]string{
		"a.txt":   "KEEP",
		"a_1.txt": "NEW",
	})
}

func startBatchDownloadResult(env *httpSFTPEnv, token string, items []map[string]any) ([]DownloadTaskInfo, int, error) {
	payload, _ := json.Marshal(map[string]any{
		"save_dir_token": token,
		"items":          items,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/hosts/"+env.hostID+"/sftp/downloads/batch", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		return nil, rec.Code, fmt.Errorf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Tasks []DownloadTaskInfo `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		return nil, rec.Code, err
	}
	return resp.Tasks, rec.Code, nil
}

func TestSFTPBatchDownloadConcurrentSameName(t *testing.T) {
	env := setupHTTPTestServer(t)
	if err := os.WriteFile(filepath.Join(env.sftpRoot, "a.txt"), []byte("AAA"), 0o644); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(env.sftpRoot, "b.txt"), []byte("BBB"), 0o644); err != nil {
		t.Fatalf("write b.txt: %v", err)
	}

	destDir := filepath.Join(t.TempDir(), "batch-concurrent")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatalf("mkdir destDir: %v", err)
	}
	tokenA := pickBatchSaveDirToken(t, env, destDir)
	tokenB := pickBatchSaveDirToken(t, env, destDir)

	type result struct {
		tasks []DownloadTaskInfo
		code  int
		err   error
	}
	results := make([]result, 2)
	specs := []struct {
		token  string
		remote string
	}{
		{token: tokenA, remote: path.Join(filepath.ToSlash(env.sftpRoot), "a.txt")},
		{token: tokenB, remote: path.Join(filepath.ToSlash(env.sftpRoot), "b.txt")},
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range specs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			tasks, code, err := startBatchDownloadResult(env, specs[i].token, []map[string]any{
				{"path": specs[i].remote, "name": "same.txt", "is_dir": false},
			})
			results[i] = result{tasks: tasks, code: code, err: err}
		}(i)
	}
	close(start)
	wg.Wait()

	for i, res := range results {
		if res.err != nil {
			t.Fatalf("batch %d failed: code=%d err=%v", i, res.code, res.err)
		}
		if len(res.tasks) != 1 {
			t.Fatalf("batch %d returned %d tasks, want 1", i, len(res.tasks))
		}
	}
	nameA := results[0].tasks[0].FileName
	nameB := results[1].tasks[0].FileName
	if nameA == nameB {
		t.Fatalf("concurrent batches received duplicate filename %q", nameA)
	}
	waitForFiles(t, destDir, map[string]string{nameA: "AAA"})
	waitForFiles(t, destDir, map[string]string{nameB: "BBB"})
}

func TestReserveBatchDownloadNameFallbackAvoidsUsedNames(t *testing.T) {
	dir := t.TempDir()
	used := map[string]struct{}{"a.txt": {}}
	for i := 1; i <= 10000; i++ {
		used[strings.ToLower(fmt.Sprintf("a_%d.txt", i))] = struct{}{}
	}
	preExisting := make(map[string]struct{}, len(used))
	for name := range used {
		preExisting[name] = struct{}{}
	}
	got := reserveBatchDownloadName(dir, "a.txt", used)
	if _, exists := preExisting[strings.ToLower(got)]; exists {
		t.Fatalf("fallback name %q is already in used set", got)
	}
	if _, recorded := used[strings.ToLower(got)]; !recorded {
		t.Fatalf("fallback name %q was not recorded in used set", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, got)); !os.IsNotExist(err) {
		t.Fatalf("fallback name %q collides with an on-disk file, err=%v", got, err)
	}
}

func TestReserveBatchDownloadNameChecksActiveTarget(t *testing.T) {
	dir := t.TempDir()
	used := make(map[string]struct{})
	inUse := func(fullPath string) bool {
		return filepath.Base(fullPath) == "a.txt"
	}
	if got := reserveBatchDownloadNameWithInUse(dir, "a.txt", used, inUse); got != "a_1.txt" {
		t.Fatalf("active target was not skipped, got %q", got)
	}
}

func TestSFTPTransferPlanAPIWithJumpHost(t *testing.T) {
	env := setupHTTPTestServer(t)

	// Create a jump host and two hosts behind it.
	ctx := context.Background()
	creds, err := env.srv.store.ListCredentials(ctx)
	if err != nil || len(creds) == 0 {
		t.Fatalf("list creds: %v", err)
	}
	credID := creds[0].ID

	jump, err := env.srv.store.CreateHost(ctx, store.HostInput{
		Name:         "lab-gw",
		Protocol:     store.ProtocolSSH,
		Address:      "10.0.0.1",
		Port:         22,
		Username:     "ops",
		CredentialID: credID,
	})
	if err != nil {
		t.Fatalf("create jump: %v", err)
	}
	nodeA, err := env.srv.store.CreateHost(ctx, store.HostInput{
		Name:         "gpu-01",
		Protocol:     store.ProtocolSSH,
		Address:      "10.0.1.10",
		Port:         22,
		Username:     "alice",
		CredentialID: credID,
		JumpHostIDs:  []string{jump.ID},
	})
	if err != nil {
		t.Fatalf("create nodeA: %v", err)
	}
	nodeB, err := env.srv.store.CreateHost(ctx, store.HostInput{
		Name:         "gpu-02",
		Protocol:     store.ProtocolSSH,
		Address:      "10.0.1.20",
		Port:         22,
		Username:     "alice",
		CredentialID: credID,
		JumpHostIDs:  []string{jump.ID},
	})
	if err != nil {
		t.Fatalf("create nodeB: %v", err)
	}

	// Plan nodeA -> nodeB (common jump lab-gw).
	body, _ := json.Marshal(appSSH.TransferRequest{
		SourceHostID: nodeA.ID,
		DestHostID:   nodeB.ID,
		Mode:         appSSH.TransferModeAuto,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/sftp/transfers/plan", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("plan status=%d body=%s", rec.Code, rec.Body.String())
	}
	var plan appSSH.TransferPlan
	if err := json.Unmarshal(rec.Body.Bytes(), &plan); err != nil {
		t.Fatalf("decode plan: %v", err)
	}
	if plan.CommonJumpID != jump.ID {
		t.Fatalf("CommonJumpID=%q, want %q", plan.CommonJumpID, jump.ID)
	}
	if plan.Recommended.Kind != appSSH.TransferRouteDirect || len(plan.Candidates) != 3 {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	// Plan nodeA -> jump (must recommend jump-pull from lab-gw!).
	body2, _ := json.Marshal(appSSH.TransferRequest{
		SourceHostID: nodeA.ID,
		DestHostID:   jump.ID,
		Mode:         appSSH.TransferModeAuto,
	})
	req2 := httptest.NewRequest(http.MethodPost, "/api/sftp/transfers/plan", bytes.NewReader(body2))
	rec2 := httptest.NewRecorder()
	env.handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("plan2 status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var plan2 appSSH.TransferPlan
	if err := json.Unmarshal(rec2.Body.Bytes(), &plan2); err != nil {
		t.Fatalf("decode plan2: %v", err)
	}
	if plan2.Recommended.Kind != appSSH.TransferRouteJumpPull {
		t.Fatalf("nodeA->jump recommended=%s, want jump-pull", plan2.Recommended.Kind)
	}
}
