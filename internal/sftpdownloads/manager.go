package sftpdownloads

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"testbench/internal/ssh"
)

const (
	saveTokenTTL           = 10 * time.Minute
	downloadEmitInterval   = 100 * time.Millisecond
	downloadCopyBufferSize = 64 * 1024
	maxConcurrentDownloads = 4
	maxDownloadHistory     = 200
	maxSaveTokens          = 128
)

var (
	ErrDownloadNotFound      = errors.New("download task not found")
	ErrDownloadInvalidState  = errors.New("download task is still running")
	ErrDownloadManagerClosed = errors.New("download manager is closed")
	ErrDownloadTargetInUse   = errors.New("target path is already used by an active download")
)

// SaveFilePicker prompts the desktop user to choose a local destination path.
type SaveFilePicker func(ctx context.Context, defaultName string, isDir bool) (targetPath string, canceled bool, err error)

// DirectoryPicker prompts the desktop user to choose a local destination folder for batch downloads.
type DirectoryPicker func(ctx context.Context, title string) (dirPath string, canceled bool, err error)

type DownloadTaskStatus string

const (
	DownloadStatusDownloading DownloadTaskStatus = "downloading"
	DownloadStatusDone        DownloadTaskStatus = "done"
	DownloadStatusCanceled    DownloadTaskStatus = "canceled"
	DownloadStatusError       DownloadTaskStatus = "error"
)

// DownloadTaskInfo is the JSON-serializable snapshot of a background SFTP download.
type DownloadTaskInfo struct {
	ID               string             `json:"id"`
	HostID           string             `json:"host_id"`
	RemotePath       string             `json:"remote_path"`
	FileName         string             `json:"file_name"`
	IsDir            bool               `json:"is_dir"`
	TotalBytes       int64              `json:"total_bytes"`
	TransferredBytes int64              `json:"transferred_bytes"`
	SpeedBps         float64            `json:"speed_bps"`
	Status           DownloadTaskStatus `json:"status"`
	Error            string             `json:"error,omitempty"`
	CreatedAt        string             `json:"created_at"`
	CompletedAt      string             `json:"completed_at,omitempty"`
}

// DownloadEvent is emitted as a Wails event ("sftp" topic) on task lifecycle changes.
type DownloadEvent struct {
	Type string           `json:"type"` // "added" | "progress" | "updated" | "removed"
	Task DownloadTaskInfo `json:"task"`
}

type downloadStream interface {
	Size() int64
	Stream(ctx context.Context, w io.Writer) error
	Close(opErr error) error
}

type downloadSource interface {
	Open(ctx context.Context, hostID, remotePath string, isDir bool) (downloadStream, error)
}

type sftpDownloadSource struct {
	mgr *ssh.SFTPManager
}

func (s sftpDownloadSource) Open(ctx context.Context, hostID, remotePath string, isDir bool) (downloadStream, error) {
	if s.mgr == nil {
		return nil, errors.New("sftp manager unavailable")
	}
	if isDir {
		arc, err := s.mgr.OpenZipDirectory(ctx, hostID, remotePath)
		if err != nil {
			return nil, err
		}
		return &dirArchiveDownloadStream{arc: arc}, nil
	}
	dl, err := s.mgr.OpenDownload(ctx, hostID, remotePath)
	if err != nil {
		return nil, err
	}
	return &fileDownloadStream{dl: dl}, nil
}

type fileDownloadStream struct {
	dl *ssh.SFTPDownload
}

func (f *fileDownloadStream) Size() int64 {
	return f.dl.Size
}

func (f *fileDownloadStream) Stream(ctx context.Context, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	buf := make([]byte, downloadCopyBufferSize)
	_, err := io.CopyBuffer(w, f.dl.File, buf)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

func (f *fileDownloadStream) Close(opErr error) error {
	return f.dl.Close(opErr)
}

type dirArchiveDownloadStream struct {
	arc *ssh.SFTPDirArchive
}

func (d *dirArchiveDownloadStream) Size() int64 {
	return -1
}

func (d *dirArchiveDownloadStream) Stream(ctx context.Context, w io.Writer) error {
	return d.arc.Stream(ctx, w)
}

func (d *dirArchiveDownloadStream) Close(opErr error) error {
	return d.arc.Close(opErr)
}

type saveTokenEntry struct {
	targetPath string
	isDir      bool
	isSaveDir  bool
	createdAt  time.Time
}

type downloadTask struct {
	id          string
	hostID      string
	remotePath  string
	targetPath  string
	fileName    string
	isDir       bool
	totalBytes  int64
	transferred atomic.Int64
	speedBps    float64
	status      DownloadTaskStatus
	errMsg      string
	createdAt   time.Time
	completedAt time.Time

	cancel   context.CancelFunc
	canceled atomic.Bool
}

func (t *downloadTask) snapshot() DownloadTaskInfo {
	info := DownloadTaskInfo{
		ID:               t.id,
		HostID:           t.hostID,
		RemotePath:       t.remotePath,
		FileName:         t.fileName,
		IsDir:            t.isDir,
		TotalBytes:       t.totalBytes,
		TransferredBytes: t.transferred.Load(),
		SpeedBps:         t.speedBps,
		Status:           t.status,
		Error:            t.errMsg,
		CreatedAt:        t.createdAt.UTC().Format(time.RFC3339),
	}
	if !t.completedAt.IsZero() {
		info.CompletedAt = t.completedAt.UTC().Format(time.RFC3339)
	}
	return info
}

// SFTPDownloadManager coordinates background SFTP downloads, OS-verified save tokens,
// throttled progress events, and clean shutdown/cancellation.
type SFTPDownloadManager struct {
	source       downloadSource
	logger       *slog.Logger
	emitInterval time.Duration

	mu     sync.Mutex
	tasks  map[string]*downloadTask
	tokens map[string]saveTokenEntry
	closed bool

	sem chan struct{}

	subMu     sync.Mutex
	subs      map[uint64]chan DownloadEvent
	subID     uint64
	subClosed bool

	wg sync.WaitGroup
}

// NewSFTPDownloadManager creates a background download manager backed by sftpMgr.
func NewSFTPDownloadManager(sftpMgr *ssh.SFTPManager, logger *slog.Logger) *SFTPDownloadManager {
	if logger == nil {
		logger = slog.Default()
	}
	var src downloadSource
	if sftpMgr != nil {
		src = sftpDownloadSource{mgr: sftpMgr}
	}
	return &SFTPDownloadManager{
		source:       src,
		logger:       logger,
		emitInterval: downloadEmitInterval,
		tasks:        make(map[string]*downloadTask),
		tokens:       make(map[string]saveTokenEntry),
		sem:          make(chan struct{}, maxConcurrentDownloads),
		subs:         make(map[uint64]chan DownloadEvent),
	}
}

// HasSource reports whether the download manager has a live SFTP backend configured.
func (d *SFTPDownloadManager) HasSource() bool {
	return d != nil && d.source != nil
}

// Subscribe registers a listener for SFTP download lifecycle and progress events.
func (d *SFTPDownloadManager) Subscribe() (<-chan DownloadEvent, func()) {
	ch := make(chan DownloadEvent, 64)
	d.subMu.Lock()
	if d.subClosed {
		close(ch)
		d.subMu.Unlock()
		return ch, func() {}
	}
	d.subID++
	id := d.subID
	d.subs[id] = ch
	d.subMu.Unlock()

	return ch, func() {
		d.subMu.Lock()
		if existing, ok := d.subs[id]; ok {
			delete(d.subs, id)
			close(existing)
		}
		d.subMu.Unlock()
	}
}

func (d *SFTPDownloadManager) emit(evType string, info DownloadTaskInfo) {
	ev := DownloadEvent{Type: evType, Task: info}
	d.subMu.Lock()
	defer d.subMu.Unlock()
	for _, ch := range d.subs {
		select {
		case ch <- ev:
		default:
			// Progress events may coalesce under consumer backpressure; drop oldest for non-progress or newest for progress.
			if evType != "progress" {
				select {
				case <-ch:
				default:
				}
				select {
				case ch <- ev:
				default:
				}
			}
		}
	}
}

// RegisterSaveTarget mints a short-lived, single-use token binding an OS-dialog-chosen path.
func (d *SFTPDownloadManager) RegisterSaveTarget(targetPath string, isDir bool) string {
	token := randomHexID(16)
	now := time.Now()
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return ""
	}
	for k, v := range d.tokens {
		if now.Sub(v.createdAt) > saveTokenTTL {
			delete(d.tokens, k)
		}
	}
	for len(d.tokens) >= maxSaveTokens {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range d.tokens {
			if oldestKey == "" || v.createdAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.createdAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(d.tokens, oldestKey)
	}
	d.tokens[token] = saveTokenEntry{
		targetPath: targetPath,
		isDir:      isDir,
		createdAt:  now,
	}
	d.mu.Unlock()
	return token
}

// RegisterSaveDirTarget mints a short-lived, single-use token binding an OS-dialog-chosen folder.
func (d *SFTPDownloadManager) RegisterSaveDirTarget(dirPath string) string {
	token := randomHexID(16)
	now := time.Now()
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return ""
	}
	for k, v := range d.tokens {
		if now.Sub(v.createdAt) > saveTokenTTL {
			delete(d.tokens, k)
		}
	}
	for len(d.tokens) >= maxSaveTokens {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range d.tokens {
			if oldestKey == "" || v.createdAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.createdAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(d.tokens, oldestKey)
	}
	d.tokens[token] = saveTokenEntry{
		targetPath: dirPath,
		isSaveDir:  true,
		createdAt:  now,
	}
	d.mu.Unlock()
	return token
}

// ConsumeSaveTarget atomically consumes a previously registered save target token.
func (d *SFTPDownloadManager) ConsumeSaveTarget(token string) (targetPath string, isDir bool, ok bool) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return "", false, false
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, exists := d.tokens[trimmed]
	if !exists || entry.isSaveDir {
		return "", false, false
	}
	delete(d.tokens, trimmed)
	if now.Sub(entry.createdAt) > saveTokenTTL {
		return "", false, false
	}
	return entry.targetPath, entry.isDir, true
}

// ConsumeSaveDirTarget atomically consumes a previously registered save-directory token.
func (d *SFTPDownloadManager) ConsumeSaveDirTarget(token string) (dirPath string, ok bool) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return "", false
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, exists := d.tokens[trimmed]
	if !exists || !entry.isSaveDir {
		return "", false
	}
	delete(d.tokens, trimmed)
	if now.Sub(entry.createdAt) > saveTokenTTL {
		return "", false
	}
	return entry.targetPath, true
}

// List returns snapshots of all tracked download tasks ordered newest first.
func (d *SFTPDownloadManager) List() []DownloadTaskInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	list := make([]*downloadTask, 0, len(d.tasks))
	for _, t := range d.tasks {
		list = append(list, t)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].createdAt.Equal(list[j].createdAt) {
			return list[i].id > list[j].id
		}
		return list[i].createdAt.After(list[j].createdAt)
	})
	out := make([]DownloadTaskInfo, len(list))
	for i, t := range list {
		out[i] = t.snapshot()
	}
	return out
}

func downloadTargetKey(targetPath string) string {
	cleaned := filepath.Clean(targetPath)
	if runtime.GOOS == "windows" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}

// hasActiveTargetLocked reports whether another in-flight task already owns targetPath.
func (d *SFTPDownloadManager) hasActiveTargetLocked(targetPath, excludeTaskID string) bool {
	key := downloadTargetKey(targetPath)
	for id, task := range d.tasks {
		if id == excludeTaskID || task.status != DownloadStatusDownloading {
			continue
		}
		if downloadTargetKey(task.targetPath) == key {
			return true
		}
	}
	return false
}

// IsTargetActive reports whether an in-flight download already owns targetPath.
// Batch name reservation uses this together with on-disk checks so a second
// batch cannot pick a name that is still being written.
func (d *SFTPDownloadManager) IsTargetActive(targetPath string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.hasActiveTargetLocked(targetPath, "")
}

// StartDownload enqueues a background SFTP file or directory ZIP download to targetPath.
func (d *SFTPDownloadManager) StartDownload(hostID, remotePath, targetPath string, isDir bool) (DownloadTaskInfo, error) {
	if d.source == nil {
		return DownloadTaskInfo{}, errors.New("sftp manager unavailable")
	}
	if strings.TrimSpace(targetPath) == "" {
		return DownloadTaskInfo{}, errors.New("target path cannot be empty")
	}

	dlCtx, cancel := context.WithCancel(context.Background())
	task := &downloadTask{
		id:         randomHexID(8),
		hostID:     hostID,
		remotePath: remotePath,
		targetPath: targetPath,
		fileName:   filepath.Base(targetPath),
		isDir:      isDir,
		totalBytes: -1,
		status:     DownloadStatusDownloading,
		createdAt:  time.Now().UTC(),
		cancel:     cancel,
	}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		cancel()
		return DownloadTaskInfo{}, ErrDownloadManagerClosed
	}
	if d.hasActiveTargetLocked(targetPath, "") {
		d.mu.Unlock()
		cancel()
		return DownloadTaskInfo{}, ErrDownloadTargetInUse
	}
	d.tasks[task.id] = task
	d.pruneFinishedTasksLocked()
	snap := task.snapshot()
	d.wg.Add(1)
	d.emit("added", snap)
	d.mu.Unlock()

	go d.runTask(dlCtx, cancel, task)
	return snap, nil
}

// Cancel stops an active download and cleans up any temporary partial file.
func (d *SFTPDownloadManager) Cancel(taskID string) (DownloadTaskInfo, error) {
	d.mu.Lock()
	task, ok := d.tasks[taskID]
	if !ok {
		d.mu.Unlock()
		return DownloadTaskInfo{}, ErrDownloadNotFound
	}
	if task.status != DownloadStatusDownloading {
		snap := task.snapshot()
		d.mu.Unlock()
		return snap, nil
	}
	task.canceled.Store(true)
	cancel := task.cancel
	snap := task.snapshot()
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return snap, nil
}

// Retry restarts a previously errored, canceled, or completed download to the same target path.
func (d *SFTPDownloadManager) Retry(taskID string) (DownloadTaskInfo, error) {
	if d.source == nil {
		return DownloadTaskInfo{}, errors.New("sftp manager unavailable")
	}

	dlCtx, cancel := context.WithCancel(context.Background())

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		cancel()
		return DownloadTaskInfo{}, ErrDownloadManagerClosed
	}
	task, ok := d.tasks[taskID]
	if !ok {
		d.mu.Unlock()
		cancel()
		return DownloadTaskInfo{}, ErrDownloadNotFound
	}
	if task.status == DownloadStatusDownloading {
		d.mu.Unlock()
		cancel()
		return DownloadTaskInfo{}, ErrDownloadInvalidState
	}
	if d.hasActiveTargetLocked(task.targetPath, task.id) {
		d.mu.Unlock()
		cancel()
		return DownloadTaskInfo{}, ErrDownloadTargetInUse
	}
	task.canceled.Store(false)
	task.transferred.Store(0)
	task.totalBytes = -1
	task.speedBps = 0
	task.status = DownloadStatusDownloading
	task.errMsg = ""
	task.completedAt = time.Time{}
	task.cancel = cancel
	snap := task.snapshot()
	d.wg.Add(1)
	d.emit("updated", snap)
	d.mu.Unlock()

	go d.runTask(dlCtx, cancel, task)
	return snap, nil
}

// ClearCompleted removes all non-running tasks and emits "removed" events.
func (d *SFTPDownloadManager) ClearCompleted() {
	d.mu.Lock()
	for id, task := range d.tasks {
		if task.status != DownloadStatusDownloading {
			snap := task.snapshot()
			delete(d.tasks, id)
			d.emit("removed", snap)
		}
	}
	d.mu.Unlock()
}

func (d *SFTPDownloadManager) pruneFinishedTasksLocked() {
	if len(d.tasks) <= maxDownloadHistory {
		return
	}
	finished := make([]*downloadTask, 0, len(d.tasks))
	for _, t := range d.tasks {
		if t.status != DownloadStatusDownloading {
			finished = append(finished, t)
		}
	}
	sort.Slice(finished, func(i, j int) bool {
		if finished[i].createdAt.Equal(finished[j].createdAt) {
			return finished[i].id < finished[j].id
		}
		return finished[i].createdAt.Before(finished[j].createdAt)
	})
	for _, t := range finished {
		if len(d.tasks) <= maxDownloadHistory {
			break
		}
		snap := t.snapshot()
		delete(d.tasks, t.id)
		d.emit("removed", snap)
	}
}

// CancelHost cancels any active downloads targeting hostID and removes all tasks for that host.
func (d *SFTPDownloadManager) CancelHost(hostID string) {
	d.mu.Lock()
	var cancels []context.CancelFunc
	for id, task := range d.tasks {
		if task.hostID != hostID {
			continue
		}
		if task.status == DownloadStatusDownloading {
			task.canceled.Store(true)
			if task.cancel != nil {
				cancels = append(cancels, task.cancel)
			}
		}
		snap := task.snapshot()
		delete(d.tasks, id)
		d.emit("removed", snap)
	}
	d.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
}

// Reset cancels active downloads, clears save tokens and removes all tasks without closing the manager.
func (d *SFTPDownloadManager) Reset() {
	d.mu.Lock()
	var cancels []context.CancelFunc
	for id, task := range d.tasks {
		if task.status == DownloadStatusDownloading {
			task.canceled.Store(true)
			if task.cancel != nil {
				cancels = append(cancels, task.cancel)
			}
		}
		snap := task.snapshot()
		delete(d.tasks, id)
		d.emit("removed", snap)
	}
	d.tokens = make(map[string]saveTokenEntry)
	d.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
}

// CancelAndMarkClosed marks the manager closed and cancels all active downloads without waiting for goroutines.
func (d *SFTPDownloadManager) CancelAndMarkClosed() {
	d.mu.Lock()
	d.closed = true
	var cancels []context.CancelFunc
	for _, task := range d.tasks {
		if task.status == DownloadStatusDownloading {
			task.canceled.Store(true)
			if task.cancel != nil {
				cancels = append(cancels, task.cancel)
			}
		}
	}
	d.tokens = make(map[string]saveTokenEntry)
	d.mu.Unlock()

	d.subMu.Lock()
	d.subClosed = true
	for id, ch := range d.subs {
		delete(d.subs, id)
		close(ch)
	}
	d.subMu.Unlock()

	for _, fn := range cancels {
		fn()
	}
}

// Wait blocks until all active download goroutines have exited.
func (d *SFTPDownloadManager) Wait() {
	d.wg.Wait()
}

// CloseAll cancels all active downloads and waits for goroutines to finish cleanup.
func (d *SFTPDownloadManager) CloseAll() {
	d.CancelAndMarkClosed()
	d.Wait()
}

func (d *SFTPDownloadManager) runTask(ctx context.Context, cancel context.CancelFunc, task *downloadTask) {
	defer d.wg.Done()
	defer cancel()

	if d.sem != nil {
		select {
		case d.sem <- struct{}{}:
			defer func() { <-d.sem }()
		case <-ctx.Done():
			d.finishTask(task, ctx.Err())
			return
		}
	}

	stream, err := d.source.Open(ctx, task.hostID, task.remotePath, task.isDir)
	if err != nil {
		d.finishTask(task, err)
		return
	}

	var closeStreamErr error
	defer func() {
		_ = stream.Close(closeStreamErr)
	}()

	totalSize := stream.Size()
	if totalSize >= 0 {
		d.mu.Lock()
		if d.tasks[task.id] == task {
			task.totalBytes = totalSize
			snap := task.snapshot()
			d.emit("updated", snap)
		}
		d.mu.Unlock()
	}

	if err := os.MkdirAll(filepath.Dir(task.targetPath), 0o755); err != nil {
		d.finishTask(task, fmt.Errorf("prepare download directory: %w", err))
		return
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(task.targetPath), ".testbench-dl-*.tmp")
	if err != nil {
		d.finishTask(task, fmt.Errorf("create temp download file: %w", err))
		return
	}

	prog := &downloadProgressWriter{
		ctx:      ctx,
		mgr:      d,
		task:     task,
		lastTime: time.Now(),
	}
	streamErr := stream.Stream(ctx, io.MultiWriter(prog, tmpFile))
	closeStreamErr = streamErr
	finalErr := d.finalizeTaskDownload(task, tmpFile, streamErr)
	d.finishTask(task, finalErr)
}

// finalizeTaskDownload refuses to replace a target owned by another active
// task in this manager, then atomically moves the temp file into place.
func (d *SFTPDownloadManager) finalizeTaskDownload(task *downloadTask, tmpFile *os.File, streamErr error) error {
	d.mu.Lock()
	conflict := d.hasActiveTargetLocked(task.targetPath, task.id)
	d.mu.Unlock()
	if conflict {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
		return ErrDownloadTargetInUse
	}
	return finalizeDownloadTempFile(tmpFile, task.targetPath, streamErr)
}

func (d *SFTPDownloadManager) finishTask(task *downloadTask, opErr error) {
	now := time.Now().UTC()

	d.mu.Lock()
	if d.tasks[task.id] != task {
		d.mu.Unlock()
		return
	}
	task.speedBps = 0
	task.completedAt = now
	if opErr == nil {
		task.status = DownloadStatusDone
		task.errMsg = ""
		if task.totalBytes < 0 {
			task.totalBytes = task.transferred.Load()
		}
	} else if task.canceled.Load() || errors.Is(opErr, context.Canceled) {
		task.status = DownloadStatusCanceled
		task.errMsg = ""
	} else {
		task.status = DownloadStatusError
		task.errMsg = opErr.Error()
		d.logger.Warn("sftp background download failed", "task_id", task.id, "host_id", task.hostID, "path", task.remotePath, "err", opErr)
	}
	snap := task.snapshot()
	d.emit("updated", snap)
	d.pruneFinishedTasksLocked()
	d.mu.Unlock()
}

func (d *SFTPDownloadManager) updateProgress(task *downloadTask, transferred int64, speedBps float64) {
	d.mu.Lock()
	if d.tasks[task.id] != task || task.status != DownloadStatusDownloading {
		d.mu.Unlock()
		return
	}
	task.speedBps = speedBps
	snap := task.snapshot()
	snap.TransferredBytes = transferred
	d.emit("progress", snap)
	d.mu.Unlock()
}

type downloadProgressWriter struct {
	ctx       context.Context
	mgr       *SFTPDownloadManager
	task      *downloadTask
	lastTime  time.Time
	lastBytes int64
}

func (w *downloadProgressWriter) Write(p []byte) (int, error) {
	if w.ctx != nil {
		if err := w.ctx.Err(); err != nil {
			return 0, err
		}
	}
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	total := w.task.transferred.Add(int64(n))
	now := time.Now()
	dt := now.Sub(w.lastTime)
	if dt >= w.mgr.emitInterval {
		delta := total - w.lastBytes
		speed := float64(delta) / dt.Seconds()
		w.lastTime = now
		w.lastBytes = total
		w.mgr.updateProgress(w.task, total, speed)
	}
	return n, nil
}

func finalizeDownloadTempFile(outFile *os.File, targetPath string, streamErr error) error {
	tmpPath := outFile.Name()
	closeErr := outFile.Close()
	if streamErr != nil {
		_ = os.Remove(tmpPath)
		return streamErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("flush download file: %w", closeErr)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace target file: %w", err)
	}
	return nil
}

func randomHexID(numBytes int) string {
	b := make([]byte, numBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
