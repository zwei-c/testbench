package edit

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"testbench/internal/ssh"
	"testbench/internal/store"
)

type fakeRemoteFile struct {
	data    []byte
	modTime time.Time
	mode    os.FileMode
}

type fakeRemoteFS struct {
	mu    sync.Mutex
	files map[string]*fakeRemoteFile
}

func newFakeRemoteFS() *fakeRemoteFS {
	return &fakeRemoteFS{files: make(map[string]*fakeRemoteFile)}
}

func (f *fakeRemoteFS) put(hostID, remotePath string, data []byte, mode os.FileMode, modTime time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := append([]byte(nil), data...)
	f.files[hostID+":"+remotePath] = &fakeRemoteFile{data: cp, modTime: modTime, mode: mode}
}

func (f *fakeRemoteFS) get(hostID, remotePath string) ([]byte, os.FileMode) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rf := f.files[hostID+":"+remotePath]
	if rf == nil {
		return nil, 0
	}
	return append([]byte(nil), rf.data...), rf.mode
}

func (f *fakeRemoteFS) Stat(_ context.Context, hostID, remotePath string) (ssh.SFTPEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rf, ok := f.files[hostID+":"+remotePath]
	if !ok {
		return ssh.SFTPEntry{}, os.ErrNotExist
	}
	return ssh.SFTPEntry{
		Name:      path.Base(remotePath),
		Path:      remotePath,
		Size:      int64(len(rf.data)),
		ModeOctal: "0755",
		ModTime:   rf.modTime.UTC().Format(time.RFC3339),
	}, nil
}

func (f *fakeRemoteFS) DownloadTo(_ context.Context, hostID, remotePath string, w io.Writer, maxBytes int64) (ssh.SFTPEntry, error) {
	f.mu.Lock()
	rf, ok := f.files[hostID+":"+remotePath]
	if !ok {
		f.mu.Unlock()
		return ssh.SFTPEntry{}, os.ErrNotExist
	}
	data := append([]byte(nil), rf.data...)
	mt := rf.modTime
	f.mu.Unlock()

	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return ssh.SFTPEntry{}, ssh.ErrSFTPTooLarge
	}
	if _, err := w.Write(data); err != nil {
		return ssh.SFTPEntry{}, err
	}
	return ssh.SFTPEntry{
		Name:      path.Base(remotePath),
		Path:      remotePath,
		Size:      int64(len(data)),
		ModeOctal: "0755",
		ModTime:   mt.UTC().Format(time.RFC3339),
	}, nil
}

func (f *fakeRemoteFS) WriteFileInPlace(_ context.Context, hostID, remotePath string, r io.Reader, fallbackMode os.FileMode) (ssh.SFTPEntry, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return ssh.SFTPEntry{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	key := hostID + ":" + remotePath
	mode := fallbackMode
	if existing, ok := f.files[key]; ok {
		mode = existing.mode
	}
	now := time.Now().UTC().Add(time.Second)
	f.files[key] = &fakeRemoteFile{data: data, modTime: now, mode: mode}
	return ssh.SFTPEntry{
		Name:      path.Base(remotePath),
		Path:      remotePath,
		Size:      int64(len(data)),
		ModeOctal: "0755",
		ModTime:   now.Format(time.RFC3339),
	}, nil
}

type fakeHostLookup struct {
	names map[string]string
}

func (l fakeHostLookup) GetHost(_ context.Context, id string) (store.SSHHost, error) {
	return store.SSHHost{ID: id, Name: l.names[id]}, nil
}

type fakeOpener struct {
	mu       sync.Mutex
	calls    []string
	handleFn func(localPath, editorCmd string) OpenHandle
}

func (o *fakeOpener) Open(localPath, editorCmd string) (OpenHandle, error) {
	o.mu.Lock()
	o.calls = append(o.calls, editorCmd+"|"+localPath)
	fn := o.handleFn
	o.mu.Unlock()
	if fn != nil {
		return fn(localPath, editorCmd), nil
	}
	return OpenHandle{}, nil
}

func (o *fakeOpener) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.calls)
}

func newTestManager(t *testing.T, fs RemoteFS) (*Manager, *fakeOpener, string) {
	t.Helper()
	tmpDir := t.TempDir()
	mgr := NewManager(fakeHostLookup{names: map[string]string{"h1": "prod-01"}}, fs, tmpDir, nil)
	opener := &fakeOpener{}
	mgr.opener = opener
	mgr.pollInterval = 20 * time.Millisecond
	mgr.debounceDelay = 30 * time.Millisecond
	mgr.readRetryWait = 10 * time.Millisecond
	mgr.handoffGrace = 80 * time.Millisecond
	t.Cleanup(mgr.CloseAll)
	return mgr, opener, tmpDir
}

func waitForEvent(t *testing.T, ch <-chan Event, wantType string) Event {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type == wantType {
				return ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for event %q", wantType)
		}
	}
}

func TestManager_ConfirmFlowAndAutoSync(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/app.conf", []byte("port=8080\n"), 0o755, t0)

	mgr, opener, _ := newTestManager(t, fs)
	events, cancel := mgr.Subscribe()
	defer cancel()

	// Open downloads file and launches editor.
	info, alreadyOpen, err := mgr.Open(context.Background(), "h1", "/etc/app.conf", "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if alreadyOpen || info.Status != StatusWatching || info.AutoSync || info.HostName != "prod-01" {
		t.Fatalf("unexpected open info: %+v alreadyOpen=%v", info, alreadyOpen)
	}

	// Re-opening same host+path reuses session and re-invokes opener.
	info2, alreadyOpen2, err := mgr.Open(context.Background(), "h1", "/etc/app.conf", "")
	if err != nil || !alreadyOpen2 || info2.ID != info.ID || opener.count() != 2 {
		t.Fatalf("expected deduplicated reopen: info2=%+v alreadyOpen=%v opens=%d err=%v", info2, alreadyOpen2, opener.count(), err)
	}

	// Local save in default safe mode transitions to pending (does NOT overwrite remote).
	// Advance time slightly so same-length writes get a distinct filesystem mtime tick.
	time.Sleep(25 * time.Millisecond)
	if err := os.WriteFile(info.LocalPath, []byte("port=9090\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ev := waitForEvent(t, events, "pending")
	if ev.Session.Status != StatusPending {
		t.Fatalf("expected pending status, got %s", ev.Session.Status)
	}
	remoteData, _ := fs.get("h1", "/etc/app.conf")
	if string(remoteData) != "port=8080\n" {
		t.Fatalf("remote should NOT be overwritten before confirm; got %q", string(remoteData))
	}

	// Explicit confirm uploads and preserves mode.
	synced, err := mgr.SyncNow(context.Background(), info.ID, false)
	if err != nil {
		t.Fatalf("SyncNow: %v", err)
	}
	if synced.Status != StatusSynced || synced.SyncCount != 1 {
		t.Fatalf("unexpected synced info: %+v", synced)
	}
	remoteData, mode := fs.get("h1", "/etc/app.conf")
	if string(remoteData) != "port=9090\n" || mode != 0o755 {
		t.Fatalf("unexpected remote state: data=%q mode=%o", string(remoteData), mode)
	}

	// Enable auto-sync for this session -> subsequent local save uploads automatically.
	if _, err := mgr.SetAutoSync(info.ID, true); err != nil {
		t.Fatalf("SetAutoSync: %v", err)
	}
	// Drain any earlier synced event from SyncNow before writing again.
	waitForEvent(t, events, "synced")
	time.Sleep(30 * time.Millisecond)
	if err := os.WriteFile(info.LocalPath, []byte("port=9091\n"), 0o600); err != nil {
		t.Fatalf("WriteFile 2: %v", err)
	}
	waitForEvent(t, events, "synced")
	remoteData, _ = fs.get("h1", "/etc/app.conf")
	if string(remoteData) != "port=9091\n" {
		t.Fatalf("expected auto-synced content, got %q", string(remoteData))
	}
}

func TestManager_ConflictAndReloadAndCleanup(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/nginx.conf", []byte("v1"), 0o644, t0)

	mgr, _, _ := newTestManager(t, fs)
	events, cancel := mgr.Subscribe()
	defer cancel()

	info, _, err := mgr.Open(context.Background(), "h1", "/etc/nginx.conf", "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Simulate external remote modification.
	fs.put("h1", "/etc/nginx.conf", []byte("remote-v2"), 0o644, t0.Add(5*time.Minute))

	// Local save detects remote conflict.
	if err := os.WriteFile(info.LocalPath, []byte("local-v2"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ev := waitForEvent(t, events, "conflict")
	if ev.Session.Status != StatusConflict {
		t.Fatalf("expected conflict, got %s", ev.Session.Status)
	}

	// SyncNow without force returns ErrConflict.
	if _, err := mgr.SyncNow(context.Background(), info.ID, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}

	// ReloadRemote discards local edits and refreshes temp file.
	reloaded, err := mgr.ReloadRemote(context.Background(), info.ID)
	if err != nil {
		t.Fatalf("ReloadRemote: %v", err)
	}
	if reloaded.Status != StatusWatching {
		t.Fatalf("expected watching after reload, got %s", reloaded.Status)
	}
	localBytes, err := os.ReadFile(info.LocalPath)
	if err != nil || string(localBytes) != "remote-v2" {
		t.Fatalf("expected local temp file reloaded to remote-v2, got %q err=%v", string(localBytes), err)
	}

	// Close deletes temp directory.
	sessionDir := filepath.Dir(info.LocalPath)
	if err := mgr.Close(info.ID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(sessionDir); !os.IsNotExist(err) {
		t.Fatalf("expected temp session dir removed, stat err=%v", err)
	}
}

type blockingDownloadRemoteFS struct {
	*fakeRemoteFS
	downloadStarted chan struct{}
	releaseDownload chan struct{}
	mu              sync.Mutex
	downloadCount   int
}

func (b *blockingDownloadRemoteFS) DownloadTo(ctx context.Context, hostID, remotePath string, w io.Writer, maxBytes int64) (ssh.SFTPEntry, error) {
	b.mu.Lock()
	b.downloadCount++
	first := b.downloadCount == 1
	b.mu.Unlock()
	if first {
		close(b.downloadStarted)
		<-b.releaseDownload
	}
	return b.fakeRemoteFS.DownloadTo(ctx, hostID, remotePath, w, maxBytes)
}

func TestManager_ConcurrentOpenDeduplication(t *testing.T) {
	baseFS := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	baseFS.put("h1", "/etc/concurrent.conf", []byte("hello=world\n"), 0o644, t0)

	bfs := &blockingDownloadRemoteFS{
		fakeRemoteFS:    baseFS,
		downloadStarted: make(chan struct{}),
		releaseDownload: make(chan struct{}),
	}
	mgr, opener, _ := newTestManager(t, bfs)

	type openResult struct {
		info        SessionInfo
		alreadyOpen bool
		err         error
	}
	resCh := make(chan openResult, 2)
	go func() {
		info, already, err := mgr.Open(context.Background(), "h1", "/etc/concurrent.conf", "")
		resCh <- openResult{info, already, err}
	}()

	<-bfs.downloadStarted

	go func() {
		info, already, err := mgr.Open(context.Background(), "h1", "/etc/concurrent.conf", "")
		resCh <- openResult{info, already, err}
	}()

	time.Sleep(30 * time.Millisecond)
	close(bfs.releaseDownload)

	r1 := <-resCh
	r2 := <-resCh
	if r1.err != nil || r2.err != nil {
		t.Fatalf("unexpected open errors: r1=%v r2=%v", r1.err, r2.err)
	}
	if r1.info.ID != r2.info.ID {
		t.Fatalf("expected deduplicated session IDs, got %q and %q", r1.info.ID, r2.info.ID)
	}
	if r1.alreadyOpen == r2.alreadyOpen {
		t.Fatalf("expected one fresh open and one alreadyOpen, got r1=%v r2=%v", r1.alreadyOpen, r2.alreadyOpen)
	}
	bfs.mu.Lock()
	downloads := bfs.downloadCount
	bfs.mu.Unlock()
	if downloads != 1 {
		t.Fatalf("expected exactly 1 DownloadTo call, got %d", downloads)
	}
	if len(mgr.List()) != 1 {
		t.Fatalf("expected 1 active session, got %d", len(mgr.List()))
	}
	if opener.count() != 2 {
		t.Fatalf("expected opener called twice, got %d", opener.count())
	}
}

func TestManager_MaxFileSizeEnforcement(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/big.conf", []byte("12345678901"), 0o644, t0)
	fs.put("h1", "/etc/small.conf", []byte("ok"), 0o644, t0)

	mgr, _, _ := newTestManager(t, fs)
	mgr.maxFileSize = 10
	events, cancel := mgr.Subscribe()
	defer cancel()

	// Open rejects oversized remote file.
	if _, _, err := mgr.Open(context.Background(), "h1", "/etc/big.conf", ""); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge on Open, got %v", err)
	}

	// Local growth past maxFileSize triggers error status in watcher and SyncNow.
	info, _, err := mgr.Open(context.Background(), "h1", "/etc/small.conf", "")
	if err != nil {
		t.Fatalf("Open small: %v", err)
	}
	time.Sleep(25 * time.Millisecond)
	if err := os.WriteFile(info.LocalPath, []byte("0123456789abcdef"), 0o600); err != nil {
		t.Fatalf("WriteFile oversized: %v", err)
	}
	ev := waitForEvent(t, events, "error")
	if ev.Session.Status != StatusError {
		t.Fatalf("expected StatusError, got %s", ev.Session.Status)
	}
	if _, err := mgr.SyncNow(context.Background(), info.ID, false); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge on SyncNow, got %v", err)
	}
}

func TestManager_ReloadRemoteSerializationNoBogusReupload(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/reload.conf", []byte("v1"), 0o644, t0)

	mgr, _, _ := newTestManager(t, fs)
	events, cancel := mgr.Subscribe()
	defer cancel()

	info, _, err := mgr.Open(context.Background(), "h1", "/etc/reload.conf", "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := mgr.SetAutoSync(info.ID, true); err != nil {
		t.Fatalf("SetAutoSync: %v", err)
	}

	// Update remote, then reload while watcher is running with autoSync=true.
	fs.put("h1", "/etc/reload.conf", []byte("remote-reloaded-v2"), 0o644, t0.Add(time.Minute))
	time.Sleep(25 * time.Millisecond)
	reloaded, err := mgr.ReloadRemote(context.Background(), info.ID)
	if err != nil {
		t.Fatalf("ReloadRemote: %v", err)
	}
	if reloaded.Status != StatusWatching || reloaded.SyncCount != 0 {
		t.Fatalf("unexpected reloaded info: %+v", reloaded)
	}

	// Wait longer than pollInterval + debounceDelay and ensure no pending/synced event fires.
	deadline := time.After(150 * time.Millisecond)
	for {
		select {
		case ev := <-events:
			if ev.Type == "pending" || ev.Type == "synced" || ev.Type == "syncing" {
				t.Fatalf("unexpected re-upload event %q after ReloadRemote", ev.Type)
			}
		case <-deadline:
			return
		}
	}
}

func TestManager_WindowsTempFilenameSanitization(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "foo:bar.service", want: "foo_bar.service"},
		{in: "nul.txt", want: "_nul.txt"},
		{in: "CON", want: "_CON"},
		{in: "com1.log", want: "_com1.log"},
		{in: "LPT9.tar.gz", want: "_LPT9.tar.gz"},
		{in: `bad*?"<>|name.txt.. `, want: "bad______name.txt"},
		{in: "...", want: "file"},
		{in: ".bashrc", want: ".bashrc"},
	}
	for _, tc := range cases {
		if got := sanitizeLocalTempFilename(tc.in); got != tc.want {
			t.Fatalf("sanitizeLocalTempFilename(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/systemd/foo:bar.service", []byte("[Unit]\n"), 0o644, t0)
	fs.put("h1", "/etc/nul.txt", []byte("null\n"), 0o644, t0)

	mgr, _, _ := newTestManager(t, fs)
	info1, _, err := mgr.Open(context.Background(), "h1", "/etc/systemd/foo:bar.service", "")
	if err != nil {
		t.Fatalf("Open foo:bar.service: %v", err)
	}
	if info1.FileName != "foo:bar.service" || filepath.Base(info1.LocalPath) != "foo_bar.service" {
		t.Fatalf("unexpected filename sanitization: FileName=%q LocalPath=%q", info1.FileName, info1.LocalPath)
	}

	info2, _, err := mgr.Open(context.Background(), "h1", "/etc/nul.txt", "")
	if err != nil {
		t.Fatalf("Open nul.txt: %v", err)
	}
	if info2.FileName != "nul.txt" || filepath.Base(info2.LocalPath) != "_nul.txt" {
		t.Fatalf("unexpected reserved name sanitization: FileName=%q LocalPath=%q", info2.FileName, info2.LocalPath)
	}
}

func TestManager_SameSecondRemoteSizeConflict(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/same-sec.conf", []byte("12345"), 0o644, t0)

	mgr, _, _ := newTestManager(t, fs)
	events, cancel := mgr.Subscribe()
	defer cancel()

	info, _, err := mgr.Open(context.Background(), "h1", "/etc/same-sec.conf", "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Remote changes size within the exact same timestamp second.
	fs.put("h1", "/etc/same-sec.conf", []byte("1234567890"), 0o644, t0)

	time.Sleep(25 * time.Millisecond)
	if err := os.WriteFile(info.LocalPath, []byte("abc"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ev := waitForEvent(t, events, "conflict")
	if ev.Session.Status != StatusConflict || ev.Session.RemoteSize != 10 {
		t.Fatalf("expected conflict with RemoteSize=10, got %+v", ev.Session)
	}
	if _, err := mgr.SyncNow(context.Background(), info.ID, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on SyncNow, got %v", err)
	}
}

func TestManager_CloseHostAndCloseAllCleanup(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/a.conf", []byte("a"), 0o644, t0)
	fs.put("h1", "/etc/b.conf", []byte("b"), 0o644, t0)
	fs.put("h2", "/etc/c.conf", []byte("c"), 0o644, t0)

	mgr, _, tmpDir := newTestManager(t, fs)
	s1, _, err := mgr.Open(context.Background(), "h1", "/etc/a.conf", "")
	if err != nil {
		t.Fatalf("Open h1/a: %v", err)
	}
	s2, _, err := mgr.Open(context.Background(), "h1", "/etc/b.conf", "")
	if err != nil {
		t.Fatalf("Open h1/b: %v", err)
	}
	s3, _, err := mgr.Open(context.Background(), "h2", "/etc/c.conf", "")
	if err != nil {
		t.Fatalf("Open h2/c: %v", err)
	}

	mgr.CloseHost("h1")
	list := mgr.List()
	if len(list) != 1 || list[0].ID != s3.ID {
		t.Fatalf("expected only h2 session remaining, got %+v", list)
	}
	for _, removed := range []string{filepath.Dir(s1.LocalPath), filepath.Dir(s2.LocalPath)} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected %q removed after CloseHost", removed)
		}
	}
	if _, err := os.Stat(s3.LocalPath); err != nil {
		t.Fatalf("expected h2 local file intact: %v", err)
	}

	mgr.CloseAll()
	if len(mgr.List()) != 0 {
		t.Fatalf("expected 0 sessions after CloseAll, got %d", len(mgr.List()))
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "edit")); !os.IsNotExist(err) {
		t.Fatalf("expected edit dir removed after CloseAll, stat err=%v", err)
	}
	if _, _, err := mgr.Open(context.Background(), "h2", "/etc/c.conf", ""); err == nil {
		t.Fatalf("expected Open on closed manager to fail")
	}
}

func TestManager_DefaultTempDirSweep(t *testing.T) {
	staleDir := filepath.Join(os.TempDir(), "testbench-edit", "stale-session")
	if err := os.MkdirAll(staleDir, 0o700); err != nil {
		t.Fatalf("MkdirAll stale: %v", err)
	}

	mgr := NewManager(nil, newFakeRemoteFS(), "", nil)
	if _, err := os.Stat(filepath.Join(os.TempDir(), "testbench-edit")); !os.IsNotExist(err) {
		t.Fatalf("expected startup sweep of default editDir, stat err=%v", err)
	}

	mgr.CloseAll()
	if _, err := os.Stat(filepath.Join(os.TempDir(), "testbench-edit")); !os.IsNotExist(err) {
		t.Fatalf("expected CloseAll sweep of default editDir, stat err=%v", err)
	}
}

func TestManager_EditorCloseAutoCleanupWhenClean(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/clean.conf", []byte("unchanged"), 0o644, t0)

	mgr, opener, _ := newTestManager(t, fs)
	exitCh := make(chan struct{})
	opener.handleFn = func(_, _ string) OpenHandle {
		return OpenHandle{Exited: exitCh, WaitGuaranteed: true}
	}

	events, unsub := mgr.Subscribe()
	defer unsub()

	info, _, err := mgr.Open(context.Background(), "h1", "/etc/clean.conf", `C:\Tools\Code.exe`)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if info.CloseTracking != "process" {
		t.Fatalf("CloseTracking = %q, want process", info.CloseTracking)
	}

	close(exitCh)
	ev := waitForEvent(t, events, "closed")
	if ev.Session.ID != info.ID {
		t.Fatalf("closed session id = %q, want %q", ev.Session.ID, info.ID)
	}
	if _, err := os.Stat(filepath.Dir(info.LocalPath)); !os.IsNotExist(err) {
		t.Fatalf("expected temp session dir cleaned up, stat err=%v", err)
	}
}

func TestManager_EditorClosePreservesPendingUntilSynced(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/pending.conf", []byte("before"), 0o644, t0)

	mgr, opener, _ := newTestManager(t, fs)
	exitCh := make(chan struct{})
	opener.handleFn = func(_, _ string) OpenHandle {
		return OpenHandle{Exited: exitCh, WaitGuaranteed: true}
	}

	events, unsub := mgr.Subscribe()
	defer unsub()

	info, _, err := mgr.Open(context.Background(), "h1", "/etc/pending.conf", `C:\Tools\Code.exe`)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Write a local edit and close the editor immediately (testing flush inside handleEditorClosed too).
	time.Sleep(25 * time.Millisecond)
	if err := os.WriteFile(info.LocalPath, []byte("after"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	close(exitCh)

	ev := waitForEvent(t, events, "updated")
	if ev.Session.Status != StatusPending || !ev.Session.EditorClosed {
		t.Fatalf("expected StatusPending with EditorClosed=true, got %+v", ev.Session)
	}
	if _, err := os.Stat(info.LocalPath); err != nil {
		t.Fatalf("expected temp file preserved while pending: %v", err)
	}

	// SyncNow should upload and then auto-close because editor is already closed.
	synced, err := mgr.SyncNow(context.Background(), info.ID, false)
	if err != nil {
		t.Fatalf("SyncNow: %v", err)
	}
	if !synced.EditorClosed {
		t.Fatalf("expected synced snapshot to report EditorClosed=true")
	}
	_ = waitForEvent(t, events, "closed")
	fs.mu.Lock()
	got := string(fs.files["h1:/etc/pending.conf"].data)
	fs.mu.Unlock()
	if got != "after" {
		t.Fatalf("remote content = %q, want after", got)
	}
	if len(mgr.List()) != 0 {
		t.Fatalf("expected session removed after final sync, got %d", len(mgr.List()))
	}
}

func TestManager_FastExitHandoffManualVsFileLock(t *testing.T) {
	t.Run("no_lock_marks_manual", func(t *testing.T) {
		fs := newFakeRemoteFS()
		t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		fs.put("h1", "/etc/manual.conf", []byte("x"), 0o644, t0)

		mgr, opener, _ := newTestManager(t, fs)
		exitCh := make(chan struct{})
		opener.handleFn = func(_, _ string) OpenHandle {
			return OpenHandle{Exited: exitCh, WaitGuaranteed: false}
		}
		mgr.isFileInUse = func(string) (bool, bool) {
			return false, true
		}

		events, unsub := mgr.Subscribe()
		defer unsub()

		info, _, err := mgr.Open(context.Background(), "h1", "/etc/manual.conf", `C:\Tools\npp.exe`)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		close(exitCh) // Fast exit before handoffGrace (80ms)

		ev := waitForEvent(t, events, "updated")
		if ev.Session.CloseTracking != "manual" {
			t.Fatalf("CloseTracking = %q, want manual", ev.Session.CloseTracking)
		}
		if len(mgr.List()) != 1 {
			t.Fatalf("expected session kept active in manual mode")
		}
		_ = info
	})

	t.Run("locked_tracks_until_unlocked", func(t *testing.T) {
		fs := newFakeRemoteFS()
		t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		fs.put("h1", "/etc/locked.conf", []byte("x"), 0o644, t0)

		mgr, opener, _ := newTestManager(t, fs)
		exitCh := make(chan struct{})
		opener.handleFn = func(_, _ string) OpenHandle {
			return OpenHandle{Exited: exitCh, WaitGuaranteed: false}
		}

		var lockMu sync.Mutex
		locked := true
		mgr.isFileInUse = func(string) (bool, bool) {
			lockMu.Lock()
			defer lockMu.Unlock()
			return locked, true
		}

		events, unsub := mgr.Subscribe()
		defer unsub()

		info, _, err := mgr.Open(context.Background(), "h1", "/etc/locked.conf", `C:\Tools\wordpad.exe`)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		close(exitCh)

		time.Sleep(60 * time.Millisecond)
		if len(mgr.List()) != 1 {
			t.Fatalf("expected session kept alive while file lock held")
		}

		lockMu.Lock()
		locked = false
		lockMu.Unlock()

		ev := waitForEvent(t, events, "closed")
		if ev.Session.ID != info.ID {
			t.Fatalf("closed id = %q, want %q", ev.Session.ID, info.ID)
		}
	})
}

func TestManager_ReloadRemoteAutoClosesWhenEditorClosedAndRevertClearsPending(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/reload.conf", []byte("orig"), 0o644, t0)

	mgr, opener, _ := newTestManager(t, fs)
	exitCh := make(chan struct{})
	opener.handleFn = func(_, _ string) OpenHandle {
		return OpenHandle{Exited: exitCh, WaitGuaranteed: true}
	}

	events, unsub := mgr.Subscribe()
	defer unsub()

	info, _, err := mgr.Open(context.Background(), "h1", "/etc/reload.conf", `C:\Tools\subl.exe`)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Edit -> pending, then revert back -> watching cleanly.
	time.Sleep(25 * time.Millisecond)
	if err := os.WriteFile(info.LocalPath, []byte("modified"), 0o600); err != nil {
		t.Fatalf("WriteFile modified: %v", err)
	}
	_ = waitForEvent(t, events, string(StatusPending))

	time.Sleep(25 * time.Millisecond)
	if err := os.WriteFile(info.LocalPath, []byte("orig"), 0o600); err != nil {
		t.Fatalf("WriteFile revert: %v", err)
	}
	reverted := waitForEvent(t, events, "updated")
	if reverted.Session.Status != StatusWatching {
		t.Fatalf("expected StatusWatching after revert, got %s", reverted.Session.Status)
	}

	// Now edit again and close editor -> pending with editorClosed=true.
	time.Sleep(25 * time.Millisecond)
	if err := os.WriteFile(info.LocalPath, []byte("unsaved"), 0o600); err != nil {
		t.Fatalf("WriteFile unsaved: %v", err)
	}
	close(exitCh)
	upd := waitForEvent(t, events, "updated")
	if upd.Session.Status != StatusPending || !upd.Session.EditorClosed {
		t.Fatalf("expected StatusPending with EditorClosed=true, got %+v", upd.Session)
	}

	// ReloadRemote discards edits -> since editor already closed, session auto-closes.
	if _, err := mgr.ReloadRemote(context.Background(), info.ID); err != nil {
		t.Fatalf("ReloadRemote: %v", err)
	}
	_ = waitForEvent(t, events, "closed")
	if len(mgr.List()) != 0 {
		t.Fatalf("expected session auto-closed after ReloadRemote, got %+v", mgr.List())
	}
}

func TestManager_ReopenOverridesStaleExitAndStatusSyncingPreservedOnClose(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/sync.conf", []byte("v1"), 0o644, t0)

	mgr, opener, _ := newTestManager(t, fs)
	exit1 := make(chan struct{})
	exit2 := make(chan struct{})
	var callNum int
	opener.handleFn = func(_, _ string) OpenHandle {
		callNum++
		if callNum == 1 {
			return OpenHandle{Exited: exit1, WaitGuaranteed: true}
		}
		return OpenHandle{Exited: exit2, WaitGuaranteed: true}
	}

	events, unsub := mgr.Subscribe()
	defer unsub()

	info, _, err := mgr.Open(context.Background(), "h1", "/etc/sync.conf", `C:\Tools\subl.exe`)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}

	// Reopen before exit1 fires -> stale exit1 must not close the session.
	info2, reused, err := mgr.Open(context.Background(), "h1", "/etc/sync.conf", `C:\Tools\subl.exe`)
	if err != nil || !reused || info2.ID != info.ID {
		t.Fatalf("Open reopen: reused=%v id=%q err=%v", reused, info2.ID, err)
	}
	close(exit1)
	time.Sleep(40 * time.Millisecond)
	if len(mgr.List()) != 1 {
		t.Fatalf("stale exit1 unexpectedly closed reopened session")
	}

	// Simulate editor closed during StatusSyncing -> session must stay open and mark editorClosed=true.
	mgr.mu.Lock()
	sess := mgr.sessions[info.ID]
	sess.status = StatusSyncing
	gen := sess.openGen
	mgr.mu.Unlock()

	if closed := mgr.handleEditorClosed(context.Background(), sess, gen); closed {
		t.Fatalf("handleEditorClosed deleted session while StatusSyncing")
	}
	if list := mgr.List(); len(list) != 1 || !list[0].EditorClosed {
		t.Fatalf("expected session preserved with EditorClosed=true, got %+v", list)
	}
	_ = events
	close(exit2)
}

func TestManager_NonGuaranteedSlowHandoffFallsBackToFileLock(t *testing.T) {
	fs := newFakeRemoteFS()
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	fs.put("h1", "/etc/handoff.conf", []byte("orig"), 0o644, t0)

	mgr, opener, _ := newTestManager(t, fs)
	mgr.handoffGrace = 20 * time.Millisecond
	var locked atomic.Bool
	locked.Store(true)
	mgr.isFileInUse = func(_ string) (bool, bool) {
		return locked.Load(), true
	}

	exitCh := make(chan struct{})
	opener.handleFn = func(_, _ string) OpenHandle {
		return OpenHandle{Exited: exitCh, WaitGuaranteed: false}
	}

	events, unsub := mgr.Subscribe()
	defer unsub()

	info, _, err := mgr.Open(context.Background(), "h1", "/etc/handoff.conf", "")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Simulate launcher exiting AFTER handoffGrace while the handed-off app still locks the file.
	time.Sleep(35 * time.Millisecond)
	close(exitCh)
	time.Sleep(50 * time.Millisecond)

	if list := mgr.List(); len(list) != 1 || list[0].ID != info.ID {
		t.Fatalf("expected session kept alive via file lock tracking after slow handoff, got %+v", list)
	}

	// Once lock is released, watchLoop should detect closure and clean up.
	locked.Store(false)
	_ = waitForEvent(t, events, "closed")
	if list := mgr.List(); len(list) != 0 {
		t.Fatalf("expected session auto-closed after lock release, got %+v", list)
	}
}
