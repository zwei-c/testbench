package edit

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"testbench/internal/ssh"
	"testbench/internal/store"
)

const (
	DefaultMaxFileSize   = 20 * 1024 * 1024 // 20 MiB
	defaultPollInterval  = 400 * time.Millisecond
	defaultDebounceDelay = 350 * time.Millisecond
	defaultReadRetries   = 5
	defaultReadRetryWait = 150 * time.Millisecond
	defaultHandoffGrace  = 1500 * time.Millisecond
)

var (
	ErrUnsupportedPlatform = errors.New("external editor is only supported on Windows desktop")
	ErrSessionNotFound     = errors.New("edit session not found")
	ErrConflict            = errors.New("remote file modified since last sync")
	ErrFileTooLarge        = errors.New("file exceeds external edit size limit")
)

type Status string

const (
	StatusWatching Status = "watching"
	StatusPending  Status = "pending"
	StatusSyncing  Status = "syncing"
	StatusSynced   Status = "synced"
	StatusConflict Status = "conflict"
	StatusError    Status = "error"
)

// RemoteFS abstracts the SFTP operations required by the external editor manager.
type RemoteFS interface {
	Stat(ctx context.Context, hostID, remotePath string) (ssh.SFTPEntry, error)
	DownloadTo(ctx context.Context, hostID, remotePath string, w io.Writer, maxBytes int64) (ssh.SFTPEntry, error)
	WriteFileInPlace(ctx context.Context, hostID, remotePath string, r io.Reader, fallbackMode os.FileMode) (ssh.SFTPEntry, error)
}

// HostLookup resolves host display metadata for edit sessions.
type HostLookup interface {
	GetHost(ctx context.Context, id string) (store.SSHHost, error)
}

// OpenHandle describes process tracking capabilities for an opened external editor instance.
type OpenHandle struct {
	// Exited is closed when the launched editor process exits (nil if process handle is unavailable).
	Exited <-chan struct{}
	// WaitGuaranteed is true when Exited reliably tracks closing the opened document/window
	// (e.g. VS Code --wait, Sublime -w, gvim -f).
	WaitGuaranteed bool
}

// Opener launches a local temporary file in an external desktop editor.
type Opener interface {
	Open(localPath, editorCmd string) (OpenHandle, error)
}

// SessionInfo is the JSON-serializable snapshot of an active external edit session.
type SessionInfo struct {
	ID            string `json:"id"`
	HostID        string `json:"host_id"`
	HostName      string `json:"host_name"`
	RemotePath    string `json:"remote_path"`
	FileName      string `json:"file_name"`
	LocalPath     string `json:"local_path"`
	Status        Status `json:"status"`
	AutoSync      bool   `json:"auto_sync"`
	LocalSize     int64  `json:"local_size"`
	RemoteSize    int64  `json:"remote_size"`
	SyncCount     int    `json:"sync_count"`
	LastSyncedAt  string `json:"last_synced_at,omitempty"`
	LastError     string `json:"last_error,omitempty"`
	StartedAt     string `json:"started_at"`
	EditorClosed  bool   `json:"editor_closed,omitempty"`
	CloseTracking string `json:"close_tracking,omitempty"`
}

// Event is pushed as a Wails event whenever an external edit session changes state.
type Event struct {
	Type    string      `json:"type"`
	Session SessionInfo `json:"session"`
}

type session struct {
	id                    string
	hostID                string
	hostName              string
	remotePath            string
	fileName              string
	sessionDir            string
	localPath             string
	editorCmd             string
	remoteMode            os.FileMode
	lastSyncedRemoteMtime string
	lastSyncedRemoteSize  int64
	lastSyncedHash        [32]byte
	lastLocalMtime        time.Time
	lastLocalSize         int64
	status                Status
	autoSync              bool
	localSize             int64
	remoteSize            int64
	syncCount             int
	lastSyncedAt          time.Time
	lastError             string
	startedAt             time.Time
	editorClosed          bool
	closeTracking         string
	openGen               uint64

	opMu     sync.Mutex
	cancel   context.CancelFunc
	done     chan struct{}
	reopenCh chan reopenEvent
}

type reopenEvent struct {
	handle OpenHandle
	gen    uint64
}

type openInFlight struct {
	done chan struct{}
	err  error
}

func (s *session) snapshot() SessionInfo {
	info := SessionInfo{
		ID:            s.id,
		HostID:        s.hostID,
		HostName:      s.hostName,
		RemotePath:    s.remotePath,
		FileName:      s.fileName,
		LocalPath:     s.localPath,
		Status:        s.status,
		AutoSync:      s.autoSync,
		LocalSize:     s.localSize,
		RemoteSize:    s.remoteSize,
		SyncCount:     s.syncCount,
		LastError:     s.lastError,
		StartedAt:     s.startedAt.UTC().Format(time.RFC3339),
		EditorClosed:  s.editorClosed,
		CloseTracking: s.closeTracking,
	}
	if !s.lastSyncedAt.IsZero() {
		info.LastSyncedAt = s.lastSyncedAt.UTC().Format(time.RFC3339)
	}
	return info
}

func closeTrackingMode(h OpenHandle) string {
	if h.Exited != nil {
		return "process"
	}
	return "manual"
}

// Manager tracks external desktop editor sessions and coordinates safe confirm-before-upload syncing.
type Manager struct {
	hosts       HostLookup
	fs          RemoteFS
	opener      Opener
	isFileInUse func(string) (bool, bool)
	editDir     string
	logger      *slog.Logger

	maxFileSize   int64
	pollInterval  time.Duration
	debounceDelay time.Duration
	readRetries   int
	readRetryWait time.Duration
	handoffGrace  time.Duration

	mu       sync.Mutex
	sessions map[string]*session
	byKey    map[string]string // hostID + "\x00" + remotePath -> sessionID
	inFlight map[string]*openInFlight
	closed   bool

	subMu sync.Mutex
	subs  map[uint64]chan Event
	subID uint64
}

// NewManager creates an external edit manager and cleans any stale temporary edit directories.
func NewManager(hosts HostLookup, fs RemoteFS, tempDir string, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	editDir := filepath.Join(os.TempDir(), "testbench-edit")
	if strings.TrimSpace(tempDir) != "" {
		editDir = filepath.Join(tempDir, "edit")
	}
	_ = os.RemoveAll(editDir)
	return &Manager{
		hosts:         hosts,
		fs:            fs,
		opener:        newPlatformOpener(),
		isFileInUse:   isFileInUse,
		editDir:       editDir,
		logger:        logger,
		maxFileSize:   DefaultMaxFileSize,
		pollInterval:  defaultPollInterval,
		debounceDelay: defaultDebounceDelay,
		readRetries:   defaultReadRetries,
		readRetryWait: defaultReadRetryWait,
		handoffGrace:  defaultHandoffGrace,
		sessions:      make(map[string]*session),
		byKey:         make(map[string]string),
		inFlight:      make(map[string]*openInFlight),
		subs:          make(map[uint64]chan Event),
	}
}

// Subscribe registers a listener for external edit lifecycle events.
func (m *Manager) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 32)
	m.subMu.Lock()
	m.subID++
	id := m.subID
	m.subs[id] = ch
	m.subMu.Unlock()

	cancel := func() {
		m.subMu.Lock()
		if existing, ok := m.subs[id]; ok {
			delete(m.subs, id)
			close(existing)
		}
		m.subMu.Unlock()
	}
	return ch, cancel
}

func (m *Manager) emit(eventType string, info SessionInfo) {
	ev := Event{Type: eventType, Session: info}
	m.subMu.Lock()
	for _, ch := range m.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	m.subMu.Unlock()
}

func sessionKey(hostID, remotePath string) string {
	return hostID + "\x00" + remotePath
}

// Open downloads a remote file to a session-isolated temp directory, launches the external editor,
// and starts watching for local saves. If already open, it re-invokes the editor on the same temp file.
// Returns (info, alreadyOpen, error).
func (m *Manager) Open(ctx context.Context, hostID, rawRemotePath, editorCmd string) (SessionInfo, bool, error) {
	cleanPath, err := ssh.CleanRemotePath(rawRemotePath)
	if err != nil {
		return SessionInfo{}, false, err
	}
	if cleanPath == "/" {
		return SessionInfo{}, false, fmt.Errorf("%w: cannot edit root directory", ssh.ErrSFTPInvalidPath)
	}
	fileName, err := ssh.SanitizeUploadFilename(path.Base(cleanPath))
	if err != nil {
		return SessionInfo{}, false, err
	}
	localFileName := sanitizeLocalTempFilename(fileName)

	key := sessionKey(hostID, cleanPath)
	var flight *openInFlight
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return SessionInfo{}, false, errors.New("edit manager is closed")
		}
		if existingID, ok := m.byKey[key]; ok {
			if existing, ok2 := m.sessions[existingID]; ok2 {
				localPath := existing.localPath
				trimmedCmd := strings.TrimSpace(editorCmd)
				cmdToUse := trimmedCmd
				if cmdToUse == "" {
					cmdToUse = existing.editorCmd
				}
				m.mu.Unlock()
				handle, err := m.opener.Open(localPath, cmdToUse)
				if err != nil {
					return SessionInfo{}, true, err
				}
				m.mu.Lock()
				cur, stillExists := m.sessions[existingID]
				if !stillExists || cur != existing {
					m.mu.Unlock()
					continue
				}
				if trimmedCmd != "" {
					cur.editorCmd = trimmedCmd
				}
				cur.editorClosed = false
				cur.closeTracking = closeTrackingMode(handle)
				cur.openGen++
				nextGen := cur.openGen
				select {
				case <-cur.reopenCh:
				default:
				}
				cur.reopenCh <- reopenEvent{handle: handle, gen: nextGen}
				snap := cur.snapshot()
				m.mu.Unlock()
				m.emit("updated", snap)
				return snap, true, nil
			}
		}
		if existingFlight, ok := m.inFlight[key]; ok {
			m.mu.Unlock()
			select {
			case <-existingFlight.done:
			case <-ctx.Done():
				return SessionInfo{}, false, ctx.Err()
			}
			if existingFlight.err != nil {
				return SessionInfo{}, false, existingFlight.err
			}
			continue
		}
		flight = &openInFlight{done: make(chan struct{})}
		m.inFlight[key] = flight
		m.mu.Unlock()
		break
	}

	flightDone := false
	finishFlightErr := func(opErr error) (SessionInfo, bool, error) {
		m.mu.Lock()
		if cur, ok := m.inFlight[key]; ok && cur == flight {
			delete(m.inFlight, key)
		}
		flight.err = opErr
		if !flightDone {
			flightDone = true
			close(flight.done)
		}
		m.mu.Unlock()
		return SessionInfo{}, false, opErr
	}
	defer func() {
		if !flightDone {
			m.mu.Lock()
			if cur, ok := m.inFlight[key]; ok && cur == flight {
				delete(m.inFlight, key)
			}
			if flight.err == nil {
				flight.err = errors.New("external edit open aborted")
			}
			flightDone = true
			close(flight.done)
			m.mu.Unlock()
		}
	}()

	hostName := hostID
	if m.hosts != nil {
		if h, err := m.hosts.GetHost(ctx, hostID); err == nil && strings.TrimSpace(h.Name) != "" {
			hostName = h.Name
		}
	}

	baseDir := m.editDir
	if baseDir == "" {
		baseDir = filepath.Join(os.TempDir(), "testbench-edit")
	}
	id := newSessionID()
	sessionDir := filepath.Join(baseDir, id)
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		return finishFlightErr(fmt.Errorf("create temp edit dir: %w", err))
	}
	localPath := filepath.Join(sessionDir, localFileName)

	tmpFile, err := os.OpenFile(localPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.RemoveAll(sessionDir)
		return finishFlightErr(fmt.Errorf("create temp edit file: %w", err))
	}

	hasher := sha256.New()
	meta, dlErr := m.fs.DownloadTo(ctx, hostID, cleanPath, io.MultiWriter(tmpFile, hasher), m.maxFileSize)
	closeErr := tmpFile.Close()
	if dlErr != nil {
		_ = os.RemoveAll(sessionDir)
		if errors.Is(dlErr, ssh.ErrSFTPTooLarge) {
			return finishFlightErr(fmt.Errorf("%w: %v", ErrFileTooLarge, dlErr))
		}
		return finishFlightErr(dlErr)
	}
	if closeErr != nil {
		_ = os.RemoveAll(sessionDir)
		return finishFlightErr(fmt.Errorf("flush temp edit file: %w", closeErr))
	}

	localStat, err := os.Stat(localPath)
	if err != nil {
		_ = os.RemoveAll(sessionDir)
		return finishFlightErr(fmt.Errorf("stat temp edit file: %w", err))
	}

	handle, err := m.opener.Open(localPath, strings.TrimSpace(editorCmd))
	if err != nil {
		_ = os.RemoveAll(sessionDir)
		return finishFlightErr(err)
	}

	var initialHash [32]byte
	copy(initialHash[:], hasher.Sum(nil))

	watchCtx, cancel := context.WithCancel(context.Background())
	sess := &session{
		id:                    id,
		hostID:                hostID,
		hostName:              hostName,
		remotePath:            cleanPath,
		fileName:              fileName,
		sessionDir:            sessionDir,
		localPath:             localPath,
		editorCmd:             strings.TrimSpace(editorCmd),
		remoteMode:            parseOctalModeOrDefault(meta.ModeOctal),
		lastSyncedRemoteMtime: meta.ModTime,
		lastSyncedRemoteSize:  meta.Size,
		lastSyncedHash:        initialHash,
		lastLocalMtime:        localStat.ModTime(),
		lastLocalSize:         localStat.Size(),
		status:                StatusWatching,
		autoSync:              false,
		localSize:             localStat.Size(),
		remoteSize:            meta.Size,
		startedAt:             time.Now().UTC(),
		closeTracking:         closeTrackingMode(handle),
		openGen:               1,
		cancel:                cancel,
		done:                  make(chan struct{}),
		reopenCh:              make(chan reopenEvent, 1),
	}

	m.mu.Lock()
	if m.closed {
		if cur, ok := m.inFlight[key]; ok && cur == flight {
			delete(m.inFlight, key)
		}
		flight.err = errors.New("edit manager is closed")
		flightDone = true
		close(flight.done)
		m.mu.Unlock()
		cancel()
		_ = os.RemoveAll(sessionDir)
		return SessionInfo{}, false, flight.err
	}
	m.sessions[id] = sess
	m.byKey[key] = id
	if cur, ok := m.inFlight[key]; ok && cur == flight {
		delete(m.inFlight, key)
	}
	flightDone = true
	close(flight.done)
	snap := sess.snapshot()
	m.mu.Unlock()

	go m.watchLoop(watchCtx, sess, handle)
	m.emit("opened", snap)
	return snap, false, nil
}

// List returns all active external edit sessions sorted by start time descending.
func (m *Manager) List() []SessionInfo {
	m.mu.Lock()
	out := make([]SessionInfo, 0, len(m.sessions))
	for _, s := range m.sessions {
		out = append(out, s.snapshot())
	}
	m.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		return out[i].StartedAt > out[j].StartedAt
	})
	return out
}

// SetAutoSync toggles whether future local saves on a single session auto-upload without confirmation.
func (m *Manager) SetAutoSync(id string, enabled bool) (SessionInfo, error) {
	m.mu.Lock()
	sess, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
	}
	sess.autoSync = enabled
	snap := sess.snapshot()
	m.mu.Unlock()

	m.emit("updated", snap)
	return snap, nil
}

// SyncNow uploads the current local temp file back to the remote host.
// When force is false, it checks remote mtime and size against the last synced baseline and returns ErrConflict on mismatch.
func (m *Manager) SyncNow(ctx context.Context, id string, force bool) (SessionInfo, error) {
	m.mu.Lock()
	sess, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
	}
	m.mu.Unlock()

	sess.opMu.Lock()
	snap, err := m.syncNowLocked(ctx, sess, force)
	sess.opMu.Unlock()

	if err == nil {
		m.closeIfStillEditorClosed(sess)
	}
	return snap, err
}

func (m *Manager) syncNowLocked(ctx context.Context, sess *session, force bool) (SessionInfo, error) {
	m.mu.Lock()
	cur, ok := m.sessions[sess.id]
	if !ok || cur != sess {
		m.mu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
	}
	localPath := cur.localPath
	hostID := cur.hostID
	remotePath := cur.remotePath
	expectedMtime := cur.lastSyncedRemoteMtime
	expectedSize := cur.lastSyncedRemoteSize
	fallbackMode := cur.remoteMode
	cur.status = StatusSyncing
	cur.lastError = ""
	syncingSnap := cur.snapshot()
	m.mu.Unlock()

	m.emit("syncing", syncingSnap)

	data, localStat, err := m.readFileWithRetry(localPath)
	if err != nil {
		if errors.Is(err, ErrFileTooLarge) {
			return m.markError(sess.id, err), err
		}
		return m.markError(sess.id, fmt.Errorf("read local temp file: %w", err)), err
	}

	if !force && (expectedMtime != "" || expectedSize >= 0) {
		remoteStat, statErr := m.fs.Stat(ctx, hostID, remotePath)
		if statErr == nil && remoteChanged(remoteStat, expectedMtime, expectedSize) {
			m.mu.Lock()
			if cur, exists := m.sessions[sess.id]; exists && cur == sess {
				cur.status = StatusConflict
				cur.localSize = int64(len(data))
				cur.remoteSize = remoteStat.Size
				cur.lastLocalMtime = localStat.ModTime()
				cur.lastLocalSize = localStat.Size()
				cur.lastError = "遠端檔案已被其他程序修改，請確認是否覆蓋或重載"
				snap := cur.snapshot()
				m.mu.Unlock()
				m.emit("conflict", snap)
				return snap, ErrConflict
			}
			m.mu.Unlock()
			return SessionInfo{}, ErrSessionNotFound
		}
	}

	updatedMeta, writeErr := m.fs.WriteFileInPlace(ctx, hostID, remotePath, bytes.NewReader(data), fallbackMode)
	if writeErr != nil {
		return m.markError(sess.id, writeErr), writeErr
	}

	newHash := sha256.Sum256(data)
	m.mu.Lock()
	cur, exists := m.sessions[sess.id]
	if !exists || cur != sess {
		m.mu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
	}
	cur.lastSyncedHash = newHash
	cur.lastSyncedRemoteMtime = updatedMeta.ModTime
	cur.lastSyncedRemoteSize = updatedMeta.Size
	cur.lastLocalMtime = localStat.ModTime()
	cur.lastLocalSize = localStat.Size()
	cur.localSize = int64(len(data))
	cur.remoteSize = updatedMeta.Size
	cur.status = StatusSynced
	cur.syncCount++
	cur.lastSyncedAt = time.Now().UTC()
	cur.lastError = ""
	snap := cur.snapshot()
	m.mu.Unlock()

	m.emit("synced", snap)
	return snap, nil
}

// ReloadRemote discards local edits by re-downloading the remote file over the local temp file.
func (m *Manager) ReloadRemote(ctx context.Context, id string) (SessionInfo, error) {
	m.mu.Lock()
	sess, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
	}
	m.mu.Unlock()

	sess.opMu.Lock()

	m.mu.Lock()
	cur, ok := m.sessions[id]
	if !ok || cur != sess {
		m.mu.Unlock()
		sess.opMu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
	}
	hostID := cur.hostID
	remotePath := cur.remotePath
	localPath := cur.localPath
	m.mu.Unlock()

	var buf bytes.Buffer
	meta, err := m.fs.DownloadTo(ctx, hostID, remotePath, &buf, m.maxFileSize)
	if err != nil {
		sess.opMu.Unlock()
		if errors.Is(err, ssh.ErrSFTPTooLarge) {
			err = fmt.Errorf("%w: %v", ErrFileTooLarge, err)
		}
		return m.markError(id, err), err
	}
	if err := os.WriteFile(localPath, buf.Bytes(), 0o600); err != nil {
		sess.opMu.Unlock()
		return m.markError(id, fmt.Errorf("rewrite local temp file: %w", err)), err
	}
	localStat, err := os.Stat(localPath)
	if err != nil {
		sess.opMu.Unlock()
		return m.markError(id, err), err
	}

	newHash := sha256.Sum256(buf.Bytes())
	m.mu.Lock()
	cur, exists := m.sessions[id]
	if !exists || cur != sess {
		m.mu.Unlock()
		sess.opMu.Unlock()
		return SessionInfo{}, ErrSessionNotFound
	}
	cur.lastSyncedHash = newHash
	cur.lastSyncedRemoteMtime = meta.ModTime
	cur.lastSyncedRemoteSize = meta.Size
	cur.lastLocalMtime = localStat.ModTime()
	cur.lastLocalSize = localStat.Size()
	cur.localSize = localStat.Size()
	cur.remoteSize = meta.Size
	cur.status = StatusWatching
	cur.lastError = ""
	snap := cur.snapshot()
	m.mu.Unlock()
	sess.opMu.Unlock()

	m.emit("updated", snap)
	m.closeIfStillEditorClosed(sess)
	return snap, nil
}

func (m *Manager) closeIfStillEditorClosed(sess *session) {
	m.mu.Lock()
	cur, ok := m.sessions[sess.id]
	shouldClose := ok && cur == sess && cur.editorClosed && (cur.status == StatusSynced || cur.status == StatusWatching)
	m.mu.Unlock()
	if shouldClose {
		_ = m.Close(sess.id)
	}
}

// Close stops watching an external edit session and deletes its temporary directory.
func (m *Manager) Close(id string) error {
	m.mu.Lock()
	sess, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return ErrSessionNotFound
	}
	delete(m.sessions, id)
	delete(m.byKey, sessionKey(sess.hostID, sess.remotePath))
	snap := sess.snapshot()
	m.mu.Unlock()

	sess.cancel()
	<-sess.done
	_ = os.RemoveAll(sess.sessionDir)
	m.emit("closed", snap)
	return nil
}

// CloseHost closes all external edit sessions associated with a host.
func (m *Manager) CloseHost(hostID string) {
	m.mu.Lock()
	var ids []string
	for id, sess := range m.sessions {
		if sess.hostID == hostID {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()

	for _, id := range ids {
		_ = m.Close(id)
	}
}

// CloseAllSessions stops all active watchers and removes their temporary directories
// without permanently closing the Manager, so external editing remains usable afterward.
func (m *Manager) CloseAllSessions() {
	m.mu.Lock()
	list := make([]*session, 0, len(m.sessions))
	snaps := make([]SessionInfo, 0, len(m.sessions))
	for _, sess := range m.sessions {
		list = append(list, sess)
		snaps = append(snaps, sess.snapshot())
	}
	m.sessions = make(map[string]*session)
	m.byKey = make(map[string]string)
	m.mu.Unlock()

	for i, sess := range list {
		sess.cancel()
		<-sess.done
		_ = os.RemoveAll(sess.sessionDir)
		m.emit("closed", snaps[i])
	}
}

// CloseAll stops all watchers and removes all temporary edit directories.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	m.closed = true
	list := make([]*session, 0, len(m.sessions))
	for _, sess := range m.sessions {
		list = append(list, sess)
	}
	m.sessions = make(map[string]*session)
	m.byKey = make(map[string]string)
	m.mu.Unlock()

	for _, sess := range list {
		sess.cancel()
		<-sess.done
		_ = os.RemoveAll(sess.sessionDir)
	}
	if m.editDir != "" {
		_ = os.RemoveAll(m.editDir)
	}
}

func (m *Manager) markError(id string, opErr error) SessionInfo {
	m.mu.Lock()
	cur, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return SessionInfo{ID: id, Status: StatusError, LastError: opErr.Error()}
	}
	cur.status = StatusError
	cur.lastError = opErr.Error()
	snap := cur.snapshot()
	m.mu.Unlock()

	m.emit("error", snap)
	return snap
}

func (m *Manager) watchLoop(ctx context.Context, sess *session, initialHandle OpenHandle) {
	defer close(sess.done)

	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()

	var (
		dirty        bool
		lastObserved time.Time
		obsMtime     time.Time
		obsSize      int64
	)

	exitedCh := initialHandle.Exited
	waitGuaranteed := initialHandle.WaitGuaranteed
	currentGen := uint64(1)
	launchedAt := time.Now()
	lockWatching := false
	unlockedStreak := 0
	var lastLockCheck time.Time
	lockCheckInterval := 1500 * time.Millisecond
	if m.pollInterval < 100*time.Millisecond {
		lockCheckInterval = m.pollInterval
	}

	if exitedCh == nil && m.isFileInUse != nil {
		if locked, supported := m.isFileInUse(sess.localPath); supported && locked {
			lockWatching = true
			lastLockCheck = time.Now()
			m.setCloseTracking(sess, currentGen, "process")
		}
	}

	adoptReopen := func(ev reopenEvent) {
		exitedCh = ev.handle.Exited
		waitGuaranteed = ev.handle.WaitGuaranteed
		currentGen = ev.gen
		launchedAt = time.Now()
		lockWatching = false
		unlockedStreak = 0
		if exitedCh == nil && m.isFileInUse != nil {
			if locked, supported := m.isFileInUse(sess.localPath); supported && locked {
				lockWatching = true
				lastLockCheck = time.Now()
				m.setCloseTracking(sess, currentGen, "process")
			}
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case nextEv := <-sess.reopenCh:
			adoptReopen(nextEv)
		case <-exitedCh:
			exitedCh = nil
			select {
			case nextEv := <-sess.reopenCh:
				adoptReopen(nextEv)
				continue
			default:
			}
			if ctx.Err() != nil {
				return
			}
			if waitGuaranteed {
				if m.handleEditorClosed(ctx, sess, currentGen) {
					return
				}
				continue
			}
			if m.isFileInUse != nil {
				if locked, supported := m.isFileInUse(sess.localPath); supported && locked {
					lockWatching = true
					unlockedStreak = 0
					lastLockCheck = time.Now()
					continue
				}
			}
			if time.Since(launchedAt) >= m.handoffGrace {
				if m.handleEditorClosed(ctx, sess, currentGen) {
					return
				}
				continue
			}
			m.setCloseTracking(sess, currentGen, "manual")
		case <-ticker.C:
			fi, err := os.Stat(sess.localPath)
			if err == nil {
				m.mu.Lock()
				knownMtime := sess.lastLocalMtime
				knownSize := sess.lastLocalSize
				m.mu.Unlock()

				if !fi.ModTime().Equal(knownMtime) || fi.Size() != knownSize {
					if !dirty || !fi.ModTime().Equal(obsMtime) || fi.Size() != obsSize {
						dirty = true
						obsMtime = fi.ModTime()
						obsSize = fi.Size()
						lastObserved = time.Now()
						continue
					}
					if time.Since(lastObserved) < m.debounceDelay {
						continue
					}
					dirty = false
					m.handleLocalChange(ctx, sess, fi)
				}
			}

			if lockWatching && m.isFileInUse != nil && time.Since(lastLockCheck) >= lockCheckInterval {
				lastLockCheck = time.Now()
				if locked, supported := m.isFileInUse(sess.localPath); supported {
					if locked {
						unlockedStreak = 0
					} else {
						unlockedStreak++
						if unlockedStreak >= 2 {
							lockWatching = false
							unlockedStreak = 0
							if m.handleEditorClosed(ctx, sess, currentGen) {
								return
							}
						}
					}
				}
			}
		}
	}
}

func (m *Manager) setCloseTracking(sess *session, expectedGen uint64, mode string) {
	m.mu.Lock()
	cur, exists := m.sessions[sess.id]
	if !exists || cur != sess || cur.openGen != expectedGen || cur.closeTracking == mode {
		m.mu.Unlock()
		return
	}
	cur.closeTracking = mode
	snap := cur.snapshot()
	m.mu.Unlock()

	m.emit("updated", snap)
}

func (m *Manager) handleEditorClosed(ctx context.Context, sess *session, expectedGen uint64) bool {
	if ctx.Err() != nil {
		return false
	}

	sess.opMu.Lock()

	m.mu.Lock()
	cur, exists := m.sessions[sess.id]
	if !exists || cur != sess || cur.openGen != expectedGen || ctx.Err() != nil {
		m.mu.Unlock()
		sess.opMu.Unlock()
		return false
	}
	m.mu.Unlock()

	if _, err := os.Stat(sess.localPath); err == nil {
		m.handleLocalChangeLocked(ctx, sess, true)
	}

	m.mu.Lock()
	cur, exists = m.sessions[sess.id]
	if !exists || cur != sess || cur.openGen != expectedGen || ctx.Err() != nil {
		m.mu.Unlock()
		sess.opMu.Unlock()
		return false
	}
	switch cur.status {
	case StatusPending, StatusConflict, StatusError, StatusSyncing:
		cur.editorClosed = true
		snap := cur.snapshot()
		m.mu.Unlock()
		sess.opMu.Unlock()
		m.emit("updated", snap)
		return false
	}
	delete(m.sessions, sess.id)
	delete(m.byKey, sessionKey(sess.hostID, sess.remotePath))
	snap := cur.snapshot()
	m.mu.Unlock()
	sess.opMu.Unlock()

	_ = os.RemoveAll(sess.sessionDir)
	m.emit("closed", snap)
	return true
}

func (m *Manager) handleLocalChange(ctx context.Context, sess *session, _ os.FileInfo) {
	sess.opMu.Lock()
	defer sess.opMu.Unlock()
	m.handleLocalChangeLocked(ctx, sess, false)
}

func (m *Manager) handleLocalChangeLocked(ctx context.Context, sess *session, forceErrorOnReadFail bool) {
	if ctx.Err() != nil {
		return
	}

	data, latestStat, err := m.readFileWithRetry(sess.localPath)
	if err != nil {
		if errors.Is(err, ErrFileTooLarge) {
			if latestStat != nil {
				m.mu.Lock()
				if cur, exists := m.sessions[sess.id]; exists && cur == sess {
					cur.lastLocalMtime = latestStat.ModTime()
					cur.lastLocalSize = latestStat.Size()
					cur.localSize = latestStat.Size()
				}
				m.mu.Unlock()
			}
			m.markError(sess.id, err)
			return
		}
		if forceErrorOnReadFail {
			m.markError(sess.id, fmt.Errorf("read local temp file: %w", err))
			return
		}
		m.logger.Debug("external edit temp read failed", "id", sess.id, "err", err)
		return
	}

	hash := sha256.Sum256(data)
	m.mu.Lock()
	cur, exists := m.sessions[sess.id]
	if !exists || cur != sess {
		m.mu.Unlock()
		return
	}
	cur.lastLocalMtime = latestStat.ModTime()
	cur.lastLocalSize = latestStat.Size()
	cur.localSize = int64(len(data))
	if hash == cur.lastSyncedHash {
		if cur.status == StatusPending {
			cur.status = StatusWatching
			cur.lastError = ""
			snap := cur.snapshot()
			m.mu.Unlock()
			m.emit("updated", snap)
			return
		}
		m.mu.Unlock()
		return
	}
	autoSync := cur.autoSync
	expectedMtime := cur.lastSyncedRemoteMtime
	expectedSize := cur.lastSyncedRemoteSize
	hostID := cur.hostID
	remotePath := cur.remotePath
	m.mu.Unlock()

	if autoSync {
		syncCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, _ = m.syncNowLocked(syncCtx, sess, false)
		cancel()
		return
	}

	// Default safe mode: check if remote changed, then mark pending (or conflict) for explicit user confirmation.
	nextStatus := StatusPending
	nextErr := ""
	remoteSize := int64(-1)
	if expectedMtime != "" || expectedSize >= 0 {
		statCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		remoteStat, statErr := m.fs.Stat(statCtx, hostID, remotePath)
		cancel()
		if statErr == nil {
			remoteSize = remoteStat.Size
			if remoteChanged(remoteStat, expectedMtime, expectedSize) {
				nextStatus = StatusConflict
				nextErr = "遠端檔案已被其他程序修改，請確認是否覆蓋或重載"
			}
		}
	}

	m.mu.Lock()
	cur, exists = m.sessions[sess.id]
	if !exists || cur != sess {
		m.mu.Unlock()
		return
	}
	cur.status = nextStatus
	cur.lastError = nextErr
	if remoteSize >= 0 {
		cur.remoteSize = remoteSize
	}
	snap := cur.snapshot()
	m.mu.Unlock()

	m.emit(string(nextStatus), snap)
}

func remoteChanged(remoteStat ssh.SFTPEntry, expectedMtime string, expectedSize int64) bool {
	if expectedMtime != "" && remoteStat.ModTime != "" && remoteStat.ModTime != expectedMtime {
		return true
	}
	if expectedSize >= 0 && remoteStat.Size >= 0 && remoteStat.Size != expectedSize {
		return true
	}
	return false
}

func (m *Manager) readFileWithRetry(localPath string) ([]byte, os.FileInfo, error) {
	var lastErr error
	var lastStat os.FileInfo
	for attempt := 0; attempt < m.readRetries; attempt++ {
		data, fi, err := m.readFileOnce(localPath)
		if err == nil {
			return data, fi, nil
		}
		lastErr = err
		lastStat = fi
		if errors.Is(err, ErrFileTooLarge) {
			return nil, lastStat, err
		}
		if attempt+1 < m.readRetries {
			time.Sleep(m.readRetryWait)
		}
	}
	return nil, lastStat, lastErr
}

func (m *Manager) readFileOnce(localPath string) ([]byte, os.FileInfo, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if m.maxFileSize > 0 && fi.Size() > m.maxFileSize {
		return nil, fi, fmt.Errorf("%w: file exceeds %d bytes", ErrFileTooLarge, m.maxFileSize)
	}

	var r io.Reader = f
	if m.maxFileSize > 0 {
		r = io.LimitReader(f, m.maxFileSize+1)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, nil, err
	}
	if m.maxFileSize > 0 && int64(len(data)) > m.maxFileSize {
		return nil, fi, fmt.Errorf("%w: file exceeds %d bytes", ErrFileTooLarge, m.maxFileSize)
	}
	return data, fi, nil
}

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

func sanitizeLocalTempFilename(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch r {
		case ':', '*', '?', '"', '<', '>', '|', '/', '\\':
			b.WriteByte('_')
		default:
			if r < 0x20 || r == 0x7f {
				b.WriteByte('_')
			} else {
				b.WriteRune(r)
			}
		}
	}
	name := strings.TrimRight(b.String(), ". ")
	if name == "" || name == "." || name == ".." {
		return "file"
	}

	stem := name
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	stem = strings.TrimRight(stem, " ")
	if _, reserved := windowsReservedNames[strings.ToUpper(stem)]; reserved {
		return "_" + name
	}
	return name
}

func parseOctalModeOrDefault(octal string) os.FileMode {
	if octal == "" {
		return 0o644
	}
	v, err := strconv.ParseUint(strings.TrimSpace(octal), 8, 32)
	if err != nil {
		return 0o644
	}
	return os.FileMode(v).Perm()
}

func newSessionID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
