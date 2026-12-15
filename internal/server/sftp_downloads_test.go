package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type fakeDownloadSource struct {
	openFn func(ctx context.Context, hostID, remotePath string, isDir bool) (downloadStream, error)
}

func (f fakeDownloadSource) Open(ctx context.Context, hostID, remotePath string, isDir bool) (downloadStream, error) {
	return f.openFn(ctx, hostID, remotePath, isDir)
}

type fakeDownloadStream struct {
	size   int64
	chunks [][]byte
	delay  time.Duration
	onRead chan struct{}
	closed bool
}

func (s *fakeDownloadStream) Size() int64 {
	return s.size
}

func (s *fakeDownloadStream) Stream(ctx context.Context, w io.Writer) error {
	for _, chunk := range s.chunks {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.delay > 0 {
			select {
			case <-time.After(s.delay):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if _, err := w.Write(chunk); err != nil {
			return err
		}
		if s.onRead != nil {
			select {
			case s.onRead <- struct{}{}:
			default:
			}
		}
	}
	return nil
}

func (s *fakeDownloadStream) Close(error) error {
	s.closed = true
	return nil
}

func TestSFTPDownloadManager_SaveTokenSingleUse(t *testing.T) {
	mgr := NewSFTPDownloadManager(nil, nil)
	defer mgr.CloseAll()

	token := mgr.RegisterSaveTarget(`C:\downloads\app.log`, false)
	if token == "" {
		t.Fatalf("expected non-empty token")
	}

	target, isDir, ok := mgr.ConsumeSaveTarget(token)
	if !ok || isDir || target != `C:\downloads\app.log` {
		t.Fatalf("ConsumeSaveTarget = (%q, %v, %v), want valid token", target, isDir, ok)
	}

	if _, _, ok := mgr.ConsumeSaveTarget(token); ok {
		t.Fatalf("expected second ConsumeSaveTarget call to fail")
	}
}

func TestSFTPDownloadManager_ProgressCompletionAndRetry(t *testing.T) {
	payload := bytes.Repeat([]byte("abcde12345"), 40)
	mgr := NewSFTPDownloadManager(nil, nil)
	mgr.emitInterval = 5 * time.Millisecond
	mgr.source = fakeDownloadSource{
		openFn: func(_ context.Context, _, _ string, _ bool) (downloadStream, error) {
			return &fakeDownloadStream{
				size:   int64(len(payload)),
				chunks: [][]byte{payload[:150], payload[150:300], payload[300:]},
				delay:  12 * time.Millisecond,
			}, nil
		},
	}
	defer mgr.CloseAll()

	events, unsub := mgr.Subscribe()
	defer unsub()

	target := filepath.Join(t.TempDir(), "nested", "dump.bin")
	task, err := mgr.StartDownload("h1", "/var/log/dump.bin", target, false)
	if err != nil {
		t.Fatalf("StartDownload: %v", err)
	}
	if task.FileName != "dump.bin" || task.Status != DownloadStatusDownloading {
		t.Fatalf("unexpected initial task: %+v", task)
	}

	var sawProgress, sawDone bool
	deadline := time.After(3 * time.Second)
	for !sawDone {
		select {
		case ev := <-events:
			if ev.Task.ID != task.ID {
				continue
			}
			if ev.Type == "progress" && ev.Task.TransferredBytes > 0 {
				sawProgress = true
			}
			if ev.Type == "updated" && ev.Task.Status == DownloadStatusDone {
				sawDone = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for download completion")
		}
	}
	if !sawProgress {
		t.Fatalf("expected at least one throttled progress event")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile target: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("downloaded bytes mismatch: got %d want %d", len(got), len(payload))
	}

	// Retry completed task into same authorized target.
	retried, err := mgr.Retry(task.ID)
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if retried.Status != DownloadStatusDownloading {
		t.Fatalf("retried status = %s, want downloading", retried.Status)
	}
	mgr.CloseAll()
}

func TestSFTPDownloadManager_CancelCleansTempFile(t *testing.T) {
	readTick := make(chan struct{}, 4)
	mgr := NewSFTPDownloadManager(nil, nil)
	mgr.source = fakeDownloadSource{
		openFn: func(_ context.Context, _, _ string, _ bool) (downloadStream, error) {
			return &fakeDownloadStream{
				size:   1000,
				chunks: [][]byte{[]byte("chunk1"), []byte("chunk2"), []byte("chunk3")},
				delay:  250 * time.Millisecond,
				onRead: readTick,
			}, nil
		},
	}
	defer mgr.CloseAll()

	events, unsub := mgr.Subscribe()
	defer unsub()

	dir := t.TempDir()
	target := filepath.Join(dir, "cancel.bin")
	task, err := mgr.StartDownload("h1", "/tmp/cancel.bin", target, false)
	if err != nil {
		t.Fatalf("StartDownload: %v", err)
	}

	select {
	case <-readTick:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for first chunk")
	}

	if _, err := mgr.Cancel(task.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-events:
			if ev.Task.ID == task.ID && ev.Type == "updated" && ev.Task.Status == DownloadStatusCanceled {
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatalf("ReadDir: %v", err)
				}
				if len(entries) != 0 {
					t.Fatalf("expected temp file cleaned up after cancel, got %d entries", len(entries))
				}
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for canceled status")
		}
	}
}

func TestSFTPDownloadHTTPAndWSEvents(t *testing.T) {
	srv := NewWithOptions(nil, nil, nil, nil, nil, nil, Options{AuthToken: "dl-secret"})
	defer srv.Close()

	dir := t.TempDir()
	saveTarget := filepath.Join(dir, "bundle.zip")

	srv.sftpDlMgr.source = fakeDownloadSource{
		openFn: func(_ context.Context, _, _ string, isDir bool) (downloadStream, error) {
			if !isDir {
				return &fakeDownloadStream{size: 4, chunks: [][]byte{[]byte("test")}}, nil
			}
			return &fakeDownloadStream{size: -1, chunks: [][]byte{[]byte("zip-bytes")}}, nil
		},
	}
	srv.SetSaveFilePicker(func(_ context.Context, _ string, isDir bool) (string, bool, error) {
		if !isDir {
			t.Fatalf("expected isDir=true")
		}
		return saveTarget, false, nil
	})

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	wsURL := strings.Replace(ts.URL, "http://", "ws://", 1) + "/ws/events?token=dl-secret&topics=sftp"
	dialCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, wsURL, nil)
	if err != nil {
		t.Fatalf("Dial /ws/events: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	// Initial snapshot frame for sftp topic.
	_, snapRaw, err := conn.Read(dialCtx)
	if err != nil {
		t.Fatalf("Read snapshot: %v", err)
	}
	var snapEnv eventEnvelope
	if err := json.Unmarshal(snapRaw, &snapEnv); err != nil {
		t.Fatalf("Unmarshal snapshot: %v", err)
	}
	if snapEnv.Topic != "sftp" || snapEnv.Type != "snapshot" {
		t.Fatalf("unexpected initial frame: %+v", snapEnv)
	}

	// Pick save path.
	pickReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/sftp/pick-save-path", strings.NewReader(`{"default_name":"logs.zip","is_dir":true}`))
	pickReq.Header.Set("X-Testbench-Token", "dl-secret")
	pickResp, err := http.DefaultClient.Do(pickReq)
	if err != nil {
		t.Fatalf("pick-save-path: %v", err)
	}
	var picked struct {
		Canceled  bool   `json:"canceled"`
		SaveToken string `json:"save_token"`
		FileName  string `json:"file_name"`
	}
	if err := json.NewDecoder(pickResp.Body).Decode(&picked); err != nil {
		t.Fatalf("decode pick response: %v", err)
	}
	_ = pickResp.Body.Close()
	if picked.Canceled || picked.SaveToken == "" || picked.FileName != "bundle.zip" {
		t.Fatalf("unexpected pick response: %+v", picked)
	}

	// Start download.
	startBody, _ := json.Marshal(map[string]string{
		"path":       "/var/log",
		"save_token": picked.SaveToken,
	})
	startReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/hosts/h1/sftp/downloads", bytes.NewReader(startBody))
	startReq.Header.Set("X-Testbench-Token", "dl-secret")
	startResp, err := http.DefaultClient.Do(startReq)
	if err != nil {
		t.Fatalf("start download: %v", err)
	}
	_ = startResp.Body.Close()
	if startResp.StatusCode != http.StatusAccepted {
		t.Fatalf("start download status = %d, want 202", startResp.StatusCode)
	}

	// Consume WS events until done.
	for i := 0; i < 6; i++ {
		_, msg, err := conn.Read(dialCtx)
		if err != nil {
			t.Fatalf("ws Read: %v", err)
		}
		var env struct {
			Topic string        `json:"topic"`
			Type  string        `json:"type"`
			Data  DownloadEvent `json:"data"`
		}
		if err := json.Unmarshal(msg, &env); err == nil && env.Data.Task.Status == DownloadStatusDone {
			if _, err := os.Stat(saveTarget); err != nil {
				t.Fatalf("expected downloaded file at %q: %v", saveTarget, err)
			}
			// Clear completed tasks.
			clrReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/sftp/downloads/clear", nil)
			clrReq.Header.Set("X-Testbench-Token", "dl-secret")
			clrResp, err := http.DefaultClient.Do(clrReq)
			if err != nil {
				t.Fatalf("clear downloads: %v", err)
			}
			_ = clrResp.Body.Close()
			if clrResp.StatusCode != http.StatusNoContent {
				t.Fatalf("clear status = %d, want 204", clrResp.StatusCode)
			}
			return
		}
	}
	t.Fatalf("did not observe download done event over /ws/events")
}

// writerToOnlyStream simulates *sftp.File.WriteTo where cancel only aborts when w.Write returns ctx.Err().
type writerToOnlyStream struct {
	started chan struct{}
	once    sync.Once
}

func (s *writerToOnlyStream) Size() int64 { return 1024 }

func (s *writerToOnlyStream) Stream(_ context.Context, w io.Writer) error {
	s.once.Do(func() { close(s.started) })
	chunk := make([]byte, 4096)
	for {
		if _, err := w.Write(chunk); err != nil {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (s *writerToOnlyStream) Close(_ error) error { return nil }

func TestSFTPDownloadProgressWriterAbortAndReset(t *testing.T) {
	dir := t.TempDir()
	mgr := NewSFTPDownloadManager(nil, nil)
	defer mgr.CloseAll()

	started := make(chan struct{})
	mgr.source = fakeDownloadSource{
		openFn: func(_ context.Context, _, _ string, _ bool) (downloadStream, error) {
			return &writerToOnlyStream{started: started}, nil
		},
	}

	target := filepath.Join(dir, "huge.bin")
	task, err := mgr.StartDownload("h1", "/huge.bin", target, false)
	if err != nil {
		t.Fatalf("StartDownload: %v", err)
	}
	<-started

	if _, err := mgr.Cancel(task.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	deadline := time.After(2 * time.Second)
	for {
		list := mgr.List()
		if len(list) == 1 && list[0].Status == DownloadStatusCanceled {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("download did not abort via downloadProgressWriter ctx check in time: %+v", list)
		case <-time.After(10 * time.Millisecond):
		}
	}

	mgr.Reset()
	if got := mgr.List(); len(got) != 0 {
		t.Fatalf("expected Reset to clear finished tasks, got %+v", got)
	}
	// Reset keeps the manager usable for new downloads.
	mgr.source = fakeDownloadSource{
		openFn: func(_ context.Context, _, _ string, _ bool) (downloadStream, error) {
			return &fakeDownloadStream{size: 2, chunks: [][]byte{[]byte("ok")}}, nil
		},
	}
	next, err := mgr.StartDownload("h2", "/ok.txt", filepath.Join(dir, "ok.txt"), false)
	if err != nil || next.ID == "" {
		t.Fatalf("StartDownload after Reset failed: %v", err)
	}
}

type ctxBlockingDownloadStream struct {
	started chan struct{}
	once    sync.Once
}

func (s *ctxBlockingDownloadStream) Size() int64 { return -1 }

func (s *ctxBlockingDownloadStream) Stream(ctx context.Context, _ io.Writer) error {
	s.once.Do(func() { close(s.started) })
	<-ctx.Done()
	return ctx.Err()
}

func (s *ctxBlockingDownloadStream) Close(error) error { return nil }

func TestSFTPDownloadManager_RejectsDuplicateActiveTarget(t *testing.T) {
	dir := t.TempDir()
	mgr := NewSFTPDownloadManager(nil, nil)
	started := make(chan struct{})
	mgr.source = fakeDownloadSource{
		openFn: func(_ context.Context, _, _ string, _ bool) (downloadStream, error) {
			return &ctxBlockingDownloadStream{started: started}, nil
		},
	}
	defer mgr.CloseAll()

	target := filepath.Join(dir, "same.bin")
	task, err := mgr.StartDownload("h1", "/a.bin", target, false)
	if err != nil {
		t.Fatalf("first StartDownload: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatalf("first download did not start")
	}

	if _, err := mgr.StartDownload("h2", "/b.bin", target, false); !errors.Is(err, errDownloadTargetInUse) {
		t.Fatalf("second StartDownload err = %v, want errDownloadTargetInUse", err)
	}

	if _, err := mgr.Cancel(task.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	deadline := time.After(2 * time.Second)
	for {
		list := mgr.List()
		if len(list) == 1 && list[0].Status == DownloadStatusCanceled {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("first download did not cancel: %+v", list)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestSFTPDownloadManager_ResetAndCancelHostRemoveActiveTasks(t *testing.T) {
	dir := t.TempDir()
	mgr := NewSFTPDownloadManager(nil, nil)
	defer mgr.CloseAll()

	started1 := make(chan struct{})
	started2 := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	mgr.source = fakeDownloadSource{
		openFn: func(_ context.Context, _, _ string, _ bool) (downloadStream, error) {
			mu.Lock()
			calls++
			idx := calls
			mu.Unlock()
			if idx == 1 {
				return &writerToOnlyStream{started: started1}, nil
			}
			return &writerToOnlyStream{started: started2}, nil
		},
	}

	task1, err := mgr.StartDownload("h1", "/a.bin", filepath.Join(dir, "a.bin"), false)
	if err != nil {
		t.Fatalf("StartDownload h1: %v", err)
	}
	<-started1

	mgr.CancelHost("h1")
	if got := mgr.List(); len(got) != 0 {
		t.Fatalf("expected CancelHost to remove h1 task immediately, got %+v", got)
	}
	time.Sleep(40 * time.Millisecond)
	if got := mgr.List(); len(got) != 0 {
		t.Fatalf("expected canceled h1 task not to reappear, got %+v", got)
	}
	if _, err := mgr.Retry(task1.ID); err == nil {
		t.Fatalf("expected Retry of CancelHost-removed task to fail")
	}

	task2, err := mgr.StartDownload("h2", "/b.bin", filepath.Join(dir, "b.bin"), false)
	if err != nil {
		t.Fatalf("StartDownload h2: %v", err)
	}
	<-started2

	mgr.Reset()
	if got := mgr.List(); len(got) != 0 {
		t.Fatalf("expected Reset to remove active task immediately, got %+v", got)
	}
	time.Sleep(40 * time.Millisecond)
	if got := mgr.List(); len(got) != 0 {
		t.Fatalf("expected Reset-removed active task not to reappear, got %+v", got)
	}
	if _, err := mgr.Retry(task2.ID); err == nil {
		t.Fatalf("expected Retry of Reset-removed task to fail")
	}
}

func TestSanitizeDownloadFilename_ReservedNamesAndControlChars(t *testing.T) {
	if got := sanitizeDownloadFilename("CON", false); got != "_CON" {
		t.Fatalf("CON -> %q, want _CON", got)
	}
	if got := sanitizeDownloadFilename("nul.txt", false); got != "_nul.txt" {
		t.Fatalf("nul.txt -> %q, want _nul.txt", got)
	}
	if got := sanitizeDownloadFilename("log\x7f.txt", false); got != "log.txt" {
		t.Fatalf("DEL char -> %q, want log.txt", got)
	}
}
