package ssh

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"os"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"testbench/internal/store"
)

const (
	defaultSFTPIdleTTL   = 5 * time.Minute
	sftpReapInterval     = 30 * time.Second
	sftpCopyBufferSize   = 32 * 1024
	maxRecursiveDelDepth = 128
)

var (
	ErrSFTPInvalidPath = errors.New("invalid sftp path")
	ErrSFTPConflict    = errors.New("sftp target already exists or directory not empty")
	ErrSFTPConnect     = errors.New("sftp connection failed")
	ErrSFTPUnsupported = errors.New("sftp subsystem unsupported on remote host")
	ErrSFTPTooLarge    = errors.New("sftp file exceeds size limit")
)

// SFTPEntry describes a single remote directory entry returned by SFTP List.
type SFTPEntry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	Mode       string `json:"mode"`
	ModeOctal  string `json:"mode_octal"`
	ModTime    string `json:"mod_time"`
	IsDir      bool   `json:"is_dir"`
	IsSymlink  bool   `json:"is_symlink"`
	LinkTarget string `json:"link_target"`
	LinkIsDir  bool   `json:"link_is_dir"`
}

// SFTPListResult holds a resolved directory listing along with the remote home directory.
type SFTPListResult struct {
	Supported         bool        `json:"supported"`
	UnsupportedReason string      `json:"unsupported_reason,omitempty"`
	Path              string      `json:"path"`
	HomeDir           string      `json:"home_dir"`
	Entries           []SFTPEntry `json:"entries"`
}

// SFTPUploadResult summarizes a single streamed SFTP file upload.
type SFTPUploadResult struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// SFTPDownload holds an open remote file stream and releases the pooled SFTP handle on Close.
type SFTPDownload struct {
	File      *sftp.File
	Name      string
	Size      int64
	closeOnce sync.Once
	onClose   func(opErr error) error
}

// Close closes the remote SFTP file and releases the underlying pooled SFTP reference.
func (d *SFTPDownload) Close(opErr error) error {
	var err error
	d.closeOnce.Do(func() {
		var fileErr error
		if d.File != nil {
			fileErr = d.File.Close()
		}
		if opErr == nil && fileErr != nil {
			opErr = fileErr
		}
		if d.onClose != nil {
			if cbErr := d.onClose(opErr); err == nil {
				err = cbErr
			}
		}
		if err == nil {
			err = fileErr
		}
	})
	return err
}

// SFTPDirArchive streams a remote directory tree as a ZIP archive and releases the pooled SFTP handle on Close.
type SFTPDirArchive struct {
	ArchiveName string
	Stream      func(ctx context.Context, w io.Writer) error
	closeOnce   sync.Once
	onClose     func(opErr error) error
}

// Close releases the underlying pooled SFTP reference after streaming finishes or aborts.
func (a *SFTPDirArchive) Close(opErr error) error {
	var err error
	a.closeOnce.Do(func() {
		if a.onClose != nil {
			err = a.onClose(opErr)
		}
	})
	return err
}

type pooledSFTP struct {
	hostID    string
	chainIDs  []string
	handle    *TargetHandle
	client    *sftp.Client
	homeDir   string
	inUse     int
	lastUsed  time.Time
	dead      atomic.Bool
	closeOnce sync.Once
}

func (p *pooledSFTP) closeResources() {
	p.closeOnce.Do(func() {
		p.dead.Store(true)
		if p.client != nil {
			_ = p.client.Close()
		}
		if p.handle != nil {
			p.handle.Release()
		}
	})
}

type sftpOpenCall struct {
	done chan struct{}
	err  error
}

// SFTPManager pools per-host *sftp.Client instances backed by shared ConnectionManager TargetHandles.
type SFTPManager struct {
	connMgr *ConnectionManager
	idleTTL time.Duration
	logger  *slog.Logger

	mu          sync.Mutex
	closed      bool
	clients     map[string]*pooledSFTP
	inflight    map[string]*sftpOpenCall
	unsupported map[string]bool
	hostEpoch   map[string]uint64
	allEpoch    uint64

	stopCh        chan struct{}
	stopOnce      sync.Once
	wg            sync.WaitGroup
	activeClosers int
	closersDone   chan struct{}
}

func (m *SFTPManager) beginCloserLocked() {
	if m.activeClosers == 0 {
		m.closersDone = make(chan struct{})
	}
	m.activeClosers++
}

func (m *SFTPManager) finishCloser() {
	m.mu.Lock()
	m.activeClosers--
	if m.activeClosers == 0 && m.closersDone != nil {
		close(m.closersDone)
		m.closersDone = nil
	}
	m.mu.Unlock()
}

// NewSFTPManager creates an SFTPManager and starts its background idle reaper.
func NewSFTPManager(connMgr *ConnectionManager, idleTTL time.Duration, logger *slog.Logger) *SFTPManager {
	if idleTTL <= 0 {
		idleTTL = defaultSFTPIdleTTL
	}
	m := &SFTPManager{
		connMgr:     connMgr,
		idleTTL:     idleTTL,
		logger:      logger,
		clients:     make(map[string]*pooledSFTP),
		inflight:    make(map[string]*sftpOpenCall),
		unsupported: make(map[string]bool),
		hostEpoch:   make(map[string]uint64),
		stopCh:      make(chan struct{}),
	}
	m.wg.Add(1)
	go m.reapLoop()
	return m
}

func (m *SFTPManager) reapLoop() {
	defer m.wg.Done()
	ticker := time.NewTicker(sftpReapInterval)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.reapIdle()
		}
	}
}

func (m *SFTPManager) reapIdle() {
	now := time.Now()
	var toClose []*pooledSFTP

	m.mu.Lock()
	for hostID, entry := range m.clients {
		if entry.inUse == 0 && (entry.dead.Load() || now.Sub(entry.lastUsed) >= m.idleTTL) {
			entry.dead.Store(true)
			delete(m.clients, hostID)
			toClose = append(toClose, entry)
		}
	}
	if len(toClose) > 0 {
		m.beginCloserLocked()
	}
	m.mu.Unlock()

	if len(toClose) > 0 {
		go func(entries []*pooledSFTP) {
			defer m.finishCloser()
			for _, entry := range entries {
				entry.closeResources()
			}
		}(toClose)
	}
}

// CloseAll stops the idle reaper and closes all pooled SFTP clients cleanly.
func (m *SFTPManager) CloseAll() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
	m.wg.Wait()

	m.mu.Lock()
	m.closed = true
	m.allEpoch++
	entries := make([]*pooledSFTP, 0, len(m.clients))
	for hostID, entry := range m.clients {
		entries = append(entries, entry)
		delete(m.clients, hostID)
	}
	clear(m.unsupported)
	m.mu.Unlock()

	for _, entry := range entries {
		entry.closeResources()
	}

	m.mu.Lock()
	done := m.closersDone
	m.mu.Unlock()
	if done != nil {
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
	}
}

// Disconnect closes any cached idle SFTP session for hostID (or marks active ones for eviction on release).
func (m *SFTPManager) Disconnect(hostID string) {
	m.InvalidateHost(hostID)
}

// InvalidateHost evicts any cached SFTP client for hostID or whose SSH jump chain uses hostID.
// Active transfers finish cleanly before closing.
func (m *SFTPManager) InvalidateHost(hostID string) {
	if hostID == "" {
		return
	}
	var toClose []*pooledSFTP
	m.mu.Lock()
	m.hostEpoch[hostID]++
	delete(m.unsupported, hostID)
	for k, entry := range m.clients {
		if k == hostID || slices.Contains(entry.chainIDs, hostID) {
			entry.dead.Store(true)
			delete(m.clients, k)
			delete(m.unsupported, k)
			if entry.inUse == 0 {
				toClose = append(toClose, entry)
			}
		}
	}
	if len(toClose) > 0 {
		m.beginCloserLocked()
	}
	m.mu.Unlock()

	if len(toClose) > 0 {
		go func(entries []*pooledSFTP) {
			defer m.finishCloser()
			for _, entry := range entries {
				entry.closeResources()
			}
		}(toClose)
	}
}

// InvalidateAll evicts all cached SFTP clients (e.g. after a credential update).
func (m *SFTPManager) InvalidateAll() {
	var toClose []*pooledSFTP
	m.mu.Lock()
	m.allEpoch++
	clear(m.unsupported)
	for hostID, entry := range m.clients {
		entry.dead.Store(true)
		delete(m.clients, hostID)
		if entry.inUse == 0 {
			toClose = append(toClose, entry)
		}
	}
	if len(toClose) > 0 {
		m.beginCloserLocked()
	}
	m.mu.Unlock()

	if len(toClose) > 0 {
		go func(entries []*pooledSFTP) {
			defer m.finishCloser()
			for _, entry := range entries {
				entry.closeResources()
			}
		}(toClose)
	}
}

func (m *SFTPManager) evictEntry(hostID string, entry *pooledSFTP) {
	var shouldClose bool
	m.mu.Lock()
	entry.dead.Store(true)
	if cur, ok := m.clients[hostID]; ok && cur == entry {
		delete(m.clients, hostID)
	}
	shouldClose = entry.inUse <= 0
	m.mu.Unlock()

	if shouldClose {
		entry.closeResources()
	}
}

func (m *SFTPManager) acquireClient(ctx context.Context, hostID string) (*pooledSFTP, error) {
	if m.connMgr != nil {
		disabled, err := m.connMgr.IsHostSFTPDisabled(ctx, hostID)
		if err != nil {
			return nil, err
		}
		if disabled {
			return nil, fmt.Errorf("%w: disabled in host settings", ErrSFTPUnsupported)
		}
	}

	for {
		var deadToClose *pooledSFTP

		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, errors.New("sftp manager closed")
		}
		if m.unsupported[hostID] {
			m.mu.Unlock()
			return nil, ErrSFTPUnsupported
		}
		if entry, ok := m.clients[hostID]; ok {
			if !entry.dead.Load() {
				entry.inUse++
				entry.lastUsed = time.Now()
				m.mu.Unlock()
				return entry, nil
			}
			delete(m.clients, hostID)
			if entry.inUse == 0 {
				deadToClose = entry
			}
		}

		if call, pending := m.inflight[hostID]; pending {
			m.mu.Unlock()
			if deadToClose != nil {
				deadToClose.closeResources()
			}
			select {
			case <-call.done:
				if call.err != nil {
					return nil, call.err
				}
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}

		call := &sftpOpenCall{done: make(chan struct{})}
		m.inflight[hostID] = call
		startAllEpoch := m.allEpoch
		startHostEpochs := maps.Clone(m.hostEpoch)
		m.mu.Unlock()

		if deadToClose != nil {
			deadToClose.closeResources()
		}

		var createdPtr atomic.Pointer[pooledSFTP]
		var (
			handle *TargetHandle
			client *sftp.Client
			err    error
		)
		for attempt := 0; attempt < 2; attempt++ {
			handle, err = m.connMgr.AcquireSFTPTarget(ctx, hostID, func(kaErr error) {
				if m.logger != nil {
					m.logger.Debug("sftp underlying ssh disconnected", "host_id", hostID, "err", kaErr)
				}
				if e := createdPtr.Load(); e != nil {
					m.evictEntry(hostID, e)
				}
			})
			if err != nil {
				wrappedErr := err
				if !errors.Is(err, store.ErrNotFound) && !errors.Is(err, ErrSFTPUnsupported) {
					wrappedErr = fmt.Errorf("%w: %v", ErrSFTPConnect, err)
				}
				m.mu.Lock()
				delete(m.inflight, hostID)
				m.mu.Unlock()
				call.err = wrappedErr
				close(call.done)
				return nil, wrappedErr
			}

			client, err = sftp.NewClient(handle.Client)
			if err == nil {
				break
			}

			lowMsg := strings.ToLower(err.Error())
			isEOF := errors.Is(err, io.EOF) ||
				errors.Is(err, io.ErrUnexpectedEOF) ||
				strings.Contains(lowMsg, "eof")
			var openErr *ssh.OpenChannelError
			isTransientOpenErr := errors.As(err, &openErr) && openErr.Reason == ssh.ResourceShortage
			isUnsupported := (errors.As(err, &openErr) && !isTransientOpenErr) ||
				strings.Contains(lowMsg, "subsystem request failed") ||
				(isEOF && isSSHHandleAlive(handle))

			transportErr := isSFTPTransportErr(err)
			if !isUnsupported && transportErr {
				m.connMgr.InvalidateHost(hostID)
			}
			handle.Release()

			if !isUnsupported && transportErr && attempt == 0 && ctx.Err() == nil {
				m.mu.Lock()
				closed := m.closed
				m.mu.Unlock()
				if !closed {
					continue
				}
			}

			var wrappedErr error
			if isUnsupported {
				m.mu.Lock()
				if !m.closed && m.allEpoch == startAllEpoch && m.hostEpoch[hostID] == startHostEpochs[hostID] {
					m.unsupported[hostID] = true
				}
				delete(m.inflight, hostID)
				m.mu.Unlock()
				if m.logger != nil {
					m.logger.Info("sftp unsupported on host, degrading gracefully",
						"host_id", hostID, "fresh", handle.Fresh, "shared", handle.Shared, "err", err)
				}
				// Format inner err with %v so io.EOF does not trigger transport retries.
				wrappedErr = fmt.Errorf("%w: %v", ErrSFTPUnsupported, err)
			} else {
				wrappedErr = fmt.Errorf("%w: open sftp subsystem: %w", ErrSFTPConnect, err)
				m.mu.Lock()
				delete(m.inflight, hostID)
				m.mu.Unlock()
			}
			call.err = wrappedErr
			close(call.done)
			return nil, wrappedErr
		}

		chainIDs := handle.ChainHostIDs()
		homeDir, wdErr := client.Getwd()
		if wdErr != nil || strings.TrimSpace(homeDir) == "" {
			homeDir = "/"
		} else {
			homeDir = path.Clean(homeDir)
		}

		created := &pooledSFTP{
			hostID:   hostID,
			chainIDs: chainIDs,
			handle:   handle,
			client:   client,
			homeDir:  homeDir,
			inUse:    1,
			lastUsed: time.Now(),
		}
		createdPtr.Store(created)

		m.mu.Lock()
		invalidated := m.closed || m.allEpoch != startAllEpoch || sftpChainEpochsChanged(m.hostEpoch, startHostEpochs, hostID, chainIDs)
		if invalidated {
			delete(m.inflight, hostID)
			m.mu.Unlock()
			_ = client.Close()
			handle.Release()
			call.err = fmt.Errorf("%w: sftp session invalidated during open", ErrSFTPConnect)
			close(call.done)
			return nil, call.err
		}
		m.clients[hostID] = created
		delete(m.inflight, hostID)
		m.mu.Unlock()

		close(call.done)
		return created, nil
	}
}

func sftpChainEpochsChanged(cur, start map[string]uint64, hostID string, chainIDs []string) bool {
	if cur[hostID] != start[hostID] {
		return true
	}
	for _, id := range chainIDs {
		if cur[id] != start[id] {
			return true
		}
	}
	return false
}

func (m *SFTPManager) releaseClient(entry *pooledSFTP, opErr error) {
	if entry == nil {
		return
	}
	var shouldClose bool

	m.mu.Lock()
	entry.inUse--
	if entry.inUse < 0 {
		entry.inUse = 0
	}
	entry.lastUsed = time.Now()
	if isSFTPTransportErr(opErr) {
		entry.dead.Store(true)
	}
	if entry.dead.Load() {
		if cur, ok := m.clients[entry.hostID]; ok && cur == entry {
			delete(m.clients, entry.hostID)
		}
		shouldClose = entry.inUse <= 0
	}
	m.mu.Unlock()

	if shouldClose {
		entry.closeResources()
	}
}

// List returns the sorted directory entries for rawPath (empty or "~" resolves to remote home).
// Transparently retries once on dead/stale SFTP transport errors.
func (m *SFTPManager) List(ctx context.Context, hostID, rawPath string) (SFTPListResult, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		res, err := m.listOnce(ctx, hostID, rawPath)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if attempt == 0 && isSFTPTransportErr(err) && ctx.Err() == nil {
			continue
		}
		return SFTPListResult{}, err
	}
	return SFTPListResult{}, lastErr
}

func (m *SFTPManager) listOnce(ctx context.Context, hostID, rawPath string) (SFTPListResult, error) {
	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return SFTPListResult{}, err
	}
	var opErr error
	defer func() {
		m.releaseClient(entry, opErr)
	}()

	resolvedPath, err := resolveListPath(rawPath, entry.homeDir)
	if err != nil {
		return SFTPListResult{}, err
	}

	infos, err := entry.client.ReadDir(resolvedPath)
	if err != nil {
		opErr = err
		return SFTPListResult{}, err
	}

	entries := make([]SFTPEntry, 0, len(infos))
	for _, fi := range infos {
		name := fi.Name()
		fullPath := path.Join(resolvedPath, name)
		isSymlink := fi.Mode()&os.ModeSymlink != 0
		isDir := fi.IsDir()
		var linkTarget string
		var linkIsDir bool

		if isSymlink {
			if lt, lErr := entry.client.ReadLink(fullPath); lErr == nil {
				linkTarget = lt
			}
			if targetInfo, sErr := entry.client.Stat(fullPath); sErr == nil {
				linkIsDir = targetInfo.IsDir()
			}
		}

		entries = append(entries, SFTPEntry{
			Name:       name,
			Path:       fullPath,
			Size:       fi.Size(),
			Mode:       fi.Mode().String(),
			ModeOctal:  fmt.Sprintf("%04o", fi.Mode().Perm()),
			ModTime:    fi.ModTime().UTC().Format(time.RFC3339),
			IsDir:      isDir,
			IsSymlink:  isSymlink,
			LinkTarget: linkTarget,
			LinkIsDir:  linkIsDir,
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		iDir := entries[i].IsDir || entries[i].LinkIsDir
		jDir := entries[j].IsDir || entries[j].LinkIsDir
		if iDir != jDir {
			return iDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	return SFTPListResult{
		Supported: true,
		Path:      resolvedPath,
		HomeDir:   entry.homeDir,
		Entries:   entries,
	}, nil
}

// OpenDownload opens a remote regular file for streaming download. Callers must call SFTPDownload.Close.
func (m *SFTPManager) OpenDownload(ctx context.Context, hostID, rawPath string) (*SFTPDownload, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		dl, err := m.openDownloadOnce(ctx, hostID, rawPath)
		if err == nil {
			return dl, nil
		}
		lastErr = err
		if attempt == 0 && isSFTPTransportErr(err) && ctx.Err() == nil {
			continue
		}
		return nil, err
	}
	return nil, lastErr
}

func (m *SFTPManager) openDownloadOnce(ctx context.Context, hostID, rawPath string) (*SFTPDownload, error) {
	cleanPath, err := CleanRemotePath(rawPath)
	if err != nil {
		return nil, err
	}

	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return nil, err
	}

	fi, err := entry.client.Stat(cleanPath)
	if err != nil {
		m.releaseClient(entry, err)
		return nil, err
	}
	if fi.IsDir() {
		m.releaseClient(entry, nil)
		return nil, fmt.Errorf("%w: cannot download directory %s", ErrSFTPInvalidPath, cleanPath)
	}

	f, err := entry.client.Open(cleanPath)
	if err != nil {
		m.releaseClient(entry, err)
		return nil, err
	}

	return &SFTPDownload{
		File: f,
		Name: path.Base(cleanPath),
		Size: fi.Size(),
		onClose: func(opErr error) error {
			m.releaseClient(entry, opErr)
			return nil
		},
	}, nil
}

// OpenZipDirectory validates rawPath as a non-root directory and returns a streaming ZIP archive handle.
// Callers must call SFTPDirArchive.Close after Stream completes or is canceled.
func (m *SFTPManager) OpenZipDirectory(ctx context.Context, hostID, rawPath string) (*SFTPDirArchive, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		arc, err := m.openZipDirectoryOnce(ctx, hostID, rawPath)
		if err == nil {
			return arc, nil
		}
		lastErr = err
		if attempt == 0 && isSFTPTransportErr(err) && ctx.Err() == nil {
			continue
		}
		return nil, err
	}
	return nil, lastErr
}

func (m *SFTPManager) openZipDirectoryOnce(ctx context.Context, hostID, rawPath string) (*SFTPDirArchive, error) {
	cleanPath, err := CleanRemotePath(rawPath)
	if err != nil {
		return nil, err
	}
	if cleanPath == "/" {
		return nil, fmt.Errorf("%w: refusing to archive root directory /", ErrSFTPInvalidPath)
	}

	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return nil, err
	}

	fi, err := entry.client.Stat(cleanPath)
	if err != nil {
		m.releaseClient(entry, err)
		return nil, err
	}
	if !fi.IsDir() {
		m.releaseClient(entry, nil)
		return nil, fmt.Errorf("%w: path is not a directory: %s", ErrSFTPInvalidPath, cleanPath)
	}

	baseName := path.Base(cleanPath)
	if baseName == "" || baseName == "/" || baseName == "." {
		baseName = "archive"
	}

	return &SFTPDirArchive{
		ArchiveName: baseName + ".zip",
		Stream: func(streamCtx context.Context, w io.Writer) error {
			return streamZipDirectory(streamCtx, entry.client, cleanPath, baseName, w)
		},
		onClose: func(opErr error) error {
			m.releaseClient(entry, opErr)
			return nil
		},
	}, nil
}

func streamZipDirectory(ctx context.Context, client *sftp.Client, rootDir, rootPrefix string, w io.Writer) error {
	zw := zip.NewWriter(w)
	buf := make([]byte, sftpCopyBufferSize)

	var walk func(absDir, relPrefix string, depth int) error
	walk = func(absDir, relPrefix string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > maxRecursiveDelDepth {
			return fmt.Errorf("%w: directory nesting exceeds %d levels", ErrSFTPInvalidPath, maxRecursiveDelDepth)
		}

		items, err := client.ReadDir(absDir)
		if err != nil {
			return err
		}

		if len(items) == 0 {
			hdr := &zip.FileHeader{
				Name:   relPrefix + "/",
				Method: zip.Store,
			}
			hdr.SetMode(0o755 | os.ModeDir)
			_, err := zw.CreateHeader(hdr)
			return err
		}

		for _, fi := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			childAbs := path.Join(absDir, fi.Name())
			childRel := path.Join(relPrefix, fi.Name())

			// Lstat each child so symlinks are never traversed into external directories.
			lfi, lErr := client.Lstat(childAbs)
			if lErr != nil {
				if errors.Is(lErr, os.ErrNotExist) {
					continue
				}
				return lErr
			}
			if lfi.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if lfi.IsDir() {
				if err := walk(childAbs, childRel, depth+1); err != nil {
					return err
				}
				continue
			}
			if !lfi.Mode().IsRegular() {
				continue
			}

			hdr, err := zip.FileInfoHeader(lfi)
			if err != nil {
				return err
			}
			hdr.Name = childRel
			hdr.Method = zip.Deflate

			src, err := client.Open(childAbs)
			if err != nil {
				return err
			}
			fw, err := zw.CreateHeader(hdr)
			if err != nil {
				_ = src.Close()
				return err
			}
			_, copyErr := io.CopyBuffer(fw, &ctxReader{ctx: ctx, r: src}, buf)
			closeErr := src.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
		return nil
	}

	if err := walk(rootDir, rootPrefix, 0); err != nil {
		return err
	}
	return zw.Close()
}

// UploadStream streams r directly to a remote file inside rawDir without intermediate buffering.
func (m *SFTPManager) UploadStream(
	ctx context.Context,
	hostID, rawDir, rawFilename string,
	r io.Reader,
	overwrite bool,
) (SFTPUploadResult, error) {
	cleanDir, err := CleanRemotePath(rawDir)
	if err != nil {
		return SFTPUploadResult{}, err
	}
	filename, err := SanitizeUploadFilename(rawFilename)
	if err != nil {
		return SFTPUploadResult{}, err
	}

	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return SFTPUploadResult{}, err
	}
	var opErr error
	defer func() {
		m.releaseClient(entry, opErr)
	}()

	dstPath := path.Join(cleanDir, filename)

	_, statErr := entry.client.Lstat(dstPath)
	existedBefore := statErr == nil
	if existedBefore && !overwrite {
		return SFTPUploadResult{}, fmt.Errorf("%w: %s already exists", ErrSFTPConflict, dstPath)
	}

	// When overwriting an existing file, stream into a sibling temp file first and
	// atomically swap it into place so a mid-transfer failure does not corrupt the original.
	if overwrite && existedBefore {
		var randBuf [8]byte
		_, _ = rand.Read(randBuf[:])
		tmpPath := path.Join(cleanDir, ".testbench-upload-"+hex.EncodeToString(randBuf[:]))
		if tmpFile, tmpErr := entry.client.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL); tmpErr == nil {
			buf := make([]byte, sftpCopyBufferSize)
			written, copyErr := io.CopyBuffer(tmpFile, &ctxReader{ctx: ctx, r: r}, buf)
			closeErr := tmpFile.Close()
			if copyErr != nil || closeErr != nil {
				_ = entry.client.Remove(tmpPath)
				if copyErr != nil {
					opErr = copyErr
					return SFTPUploadResult{}, copyErr
				}
				opErr = closeErr
				return SFTPUploadResult{}, closeErr
			}
			if renErr := entry.client.PosixRename(tmpPath, dstPath); renErr != nil {
				// Fallback for SFTP servers without posix-rename@openssh.com extension.
				_ = entry.client.Remove(dstPath)
				if fallbackErr := entry.client.Rename(tmpPath, dstPath); fallbackErr != nil {
					_ = entry.client.Remove(tmpPath)
					opErr = fallbackErr
					return SFTPUploadResult{}, fallbackErr
				}
			}
			return SFTPUploadResult{
				Name: filename,
				Path: dstPath,
				Size: written,
			}, nil
		}
	}

	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if overwrite {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}

	dst, err := entry.client.OpenFile(dstPath, flags)
	if err != nil {
		if !overwrite && os.IsExist(err) {
			return SFTPUploadResult{}, fmt.Errorf("%w: %s already exists", ErrSFTPConflict, dstPath)
		}
		opErr = err
		return SFTPUploadResult{}, err
	}

	buf := make([]byte, sftpCopyBufferSize)
	written, copyErr := io.CopyBuffer(dst, &ctxReader{ctx: ctx, r: r}, buf)
	closeErr := dst.Close()

	if copyErr != nil || closeErr != nil {
		if !existedBefore {
			_ = entry.client.Remove(dstPath)
		}
		if copyErr != nil {
			opErr = copyErr
			return SFTPUploadResult{}, copyErr
		}
		opErr = closeErr
		return SFTPUploadResult{}, closeErr
	}

	return SFTPUploadResult{
		Name: filename,
		Path: dstPath,
		Size: written,
	}, nil
}

// Mkdir creates a remote directory. Returns ErrSFTPConflict if target already exists.
func (m *SFTPManager) Mkdir(ctx context.Context, hostID, rawPath string, recursive bool) (string, error) {
	cleanPath, err := CleanRemotePath(rawPath)
	if err != nil {
		return "", err
	}
	if cleanPath == "/" {
		return "", fmt.Errorf("%w: cannot create root directory", ErrSFTPInvalidPath)
	}

	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return "", err
	}
	var opErr error
	defer func() {
		m.releaseClient(entry, opErr)
	}()

	if _, statErr := entry.client.Lstat(cleanPath); statErr == nil {
		return "", fmt.Errorf("%w: %s already exists", ErrSFTPConflict, cleanPath)
	}

	if recursive {
		err = entry.client.MkdirAll(cleanPath)
	} else {
		err = entry.client.Mkdir(cleanPath)
	}
	if err != nil {
		opErr = err
		return "", err
	}
	return cleanPath, nil
}

// Rename moves or renames a remote file or directory.
func (m *SFTPManager) Rename(ctx context.Context, hostID, oldRaw, newRaw string) (string, string, error) {
	oldPath, err := CleanRemotePath(oldRaw)
	if err != nil {
		return "", "", err
	}
	newPath, err := CleanRemotePath(newRaw)
	if err != nil {
		return "", "", err
	}
	if oldPath == "/" || newPath == "/" {
		return "", "", fmt.Errorf("%w: cannot rename root directory", ErrSFTPInvalidPath)
	}
	if oldPath == newPath {
		return oldPath, newPath, nil
	}

	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return "", "", err
	}
	var opErr error
	defer func() {
		m.releaseClient(entry, opErr)
	}()

	if _, statErr := entry.client.Lstat(newPath); statErr == nil {
		return "", "", fmt.Errorf("%w: %s already exists", ErrSFTPConflict, newPath)
	}

	if err := entry.client.Rename(oldPath, newPath); err != nil {
		opErr = err
		return "", "", err
	}
	return oldPath, newPath, nil
}

// Remove deletes a remote file, symlink, or directory (safely unlinking symlinks without traversal).
func (m *SFTPManager) Remove(ctx context.Context, hostID, rawPath string, recursive bool) error {
	cleanPath, err := CleanRemotePath(rawPath)
	if err != nil {
		return err
	}
	if cleanPath == "/" {
		return fmt.Errorf("%w: refusing to delete root directory /", ErrSFTPInvalidPath)
	}

	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return err
	}
	var opErr error
	defer func() {
		m.releaseClient(entry, opErr)
	}()

	fi, err := entry.client.Lstat(cleanPath)
	if err != nil {
		opErr = err
		return err
	}

	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		if err := entry.client.Remove(cleanPath); err != nil {
			opErr = err
			return err
		}
		return nil
	}

	if !recursive {
		items, readErr := entry.client.ReadDir(cleanPath)
		if readErr == nil && len(items) > 0 {
			return fmt.Errorf("%w: directory %s is not empty", ErrSFTPConflict, cleanPath)
		}
		if err := entry.client.RemoveDirectory(cleanPath); err != nil {
			opErr = err
			return err
		}
		return nil
	}

	if err := removeDirRecursive(ctx, entry.client, cleanPath, 0); err != nil {
		opErr = err
		return err
	}
	return nil
}

func removeDirRecursive(ctx context.Context, client *sftp.Client, dir string, depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > maxRecursiveDelDepth {
		return fmt.Errorf("%w: directory nesting exceeds %d levels", ErrSFTPInvalidPath, maxRecursiveDelDepth)
	}

	items, err := client.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, fi := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		child := path.Join(dir, fi.Name())
		// Lstat each child so symlinks to external directories are unlinked rather than traversed.
		lfi, lErr := client.Lstat(child)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				continue
			}
			return lErr
		}
		if lfi.Mode()&os.ModeSymlink != 0 || !lfi.IsDir() {
			if err := client.Remove(child); err != nil {
				return err
			}
			continue
		}
		if err := removeDirRecursive(ctx, client, child, depth+1); err != nil {
			return err
		}
	}
	return client.RemoveDirectory(dir)
}

// Chmod updates POSIX permissions on rawPath using an octal mode string (e.g. "0755" or "755").
func (m *SFTPManager) Chmod(ctx context.Context, hostID, rawPath, modeStr string) (string, error) {
	cleanPath, err := CleanRemotePath(rawPath)
	if err != nil {
		return "", err
	}
	mode, canonical, err := ParseOctalMode(modeStr)
	if err != nil {
		return "", err
	}

	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return "", err
	}
	var opErr error
	defer func() {
		m.releaseClient(entry, opErr)
	}()

	if err := entry.client.Chmod(cleanPath, mode); err != nil {
		opErr = err
		return "", err
	}
	return canonical, nil
}

func sftpEntryFromFileInfo(cleanPath string, fi os.FileInfo) SFTPEntry {
	return SFTPEntry{
		Name:      path.Base(cleanPath),
		Path:      cleanPath,
		Size:      fi.Size(),
		Mode:      fi.Mode().String(),
		ModeOctal: fmt.Sprintf("%04o", fi.Mode().Perm()),
		ModTime:   fi.ModTime().UTC().Format(time.RFC3339),
		IsDir:     fi.IsDir(),
		IsSymlink: fi.Mode()&os.ModeSymlink != 0,
	}
}

// Stat returns metadata for a single remote path (following symlinks).
func (m *SFTPManager) Stat(ctx context.Context, hostID, rawPath string) (SFTPEntry, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		res, err := m.statOnce(ctx, hostID, rawPath)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if attempt == 0 && isSFTPTransportErr(err) && ctx.Err() == nil {
			continue
		}
		return SFTPEntry{}, err
	}
	return SFTPEntry{}, lastErr
}

func (m *SFTPManager) statOnce(ctx context.Context, hostID, rawPath string) (SFTPEntry, error) {
	cleanPath, err := CleanRemotePath(rawPath)
	if err != nil {
		return SFTPEntry{}, err
	}

	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return SFTPEntry{}, err
	}
	var opErr error
	defer func() {
		m.releaseClient(entry, opErr)
	}()

	fi, err := entry.client.Stat(cleanPath)
	if err != nil {
		opErr = err
		return SFTPEntry{}, err
	}
	return sftpEntryFromFileInfo(cleanPath, fi), nil
}

// DownloadTo streams a remote regular file into w while enforcing maxBytes (if > 0).
func (m *SFTPManager) DownloadTo(ctx context.Context, hostID, rawPath string, w io.Writer, maxBytes int64) (SFTPEntry, error) {
	meta, err := m.Stat(ctx, hostID, rawPath)
	if err != nil {
		return SFTPEntry{}, err
	}
	if meta.IsDir {
		return SFTPEntry{}, fmt.Errorf("%w: cannot edit directory %s", ErrSFTPInvalidPath, meta.Path)
	}
	if maxBytes > 0 && meta.Size > maxBytes {
		return SFTPEntry{}, fmt.Errorf("%w: %s is %d bytes (limit %d)", ErrSFTPTooLarge, meta.Path, meta.Size, maxBytes)
	}

	dl, err := m.OpenDownload(ctx, hostID, meta.Path)
	if err != nil {
		return SFTPEntry{}, err
	}
	var copyErr error
	defer func() {
		_ = dl.Close(copyErr)
	}()

	var src io.Reader = &ctxReader{ctx: ctx, r: dl.File}
	if maxBytes > 0 {
		src = io.LimitReader(src, maxBytes+1)
	}
	buf := make([]byte, sftpCopyBufferSize)
	written, err := io.CopyBuffer(w, src, buf)
	if err != nil {
		copyErr = err
		return SFTPEntry{}, err
	}
	if maxBytes > 0 && written > maxBytes {
		copyErr = ErrSFTPTooLarge
		return SFTPEntry{}, fmt.Errorf("%w: %s exceeds %d bytes", ErrSFTPTooLarge, meta.Path, maxBytes)
	}
	meta.Size = written
	return meta, nil
}

// WriteFileInPlace overwrites an existing remote regular file in place (preserving inode and permissions).
// If the remote file was deleted externally, it recreates the file and applies fallbackMode (when non-zero).
func (m *SFTPManager) WriteFileInPlace(
	ctx context.Context,
	hostID, rawPath string,
	r io.Reader,
	fallbackMode os.FileMode,
) (SFTPEntry, error) {
	cleanPath, err := CleanRemotePath(rawPath)
	if err != nil {
		return SFTPEntry{}, err
	}
	if cleanPath == "/" {
		return SFTPEntry{}, fmt.Errorf("%w: cannot overwrite root directory", ErrSFTPInvalidPath)
	}

	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return SFTPEntry{}, err
	}
	var opErr error
	defer func() {
		m.releaseClient(entry, opErr)
	}()

	_, statErr := entry.client.Stat(cleanPath)
	existedBefore := statErr == nil

	dst, err := entry.client.OpenFile(cleanPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		opErr = err
		return SFTPEntry{}, err
	}

	buf := make([]byte, sftpCopyBufferSize)
	_, copyErr := io.CopyBuffer(dst, &ctxReader{ctx: ctx, r: r}, buf)
	closeErr := dst.Close()
	if copyErr != nil {
		opErr = copyErr
		return SFTPEntry{}, copyErr
	}
	if closeErr != nil {
		opErr = closeErr
		return SFTPEntry{}, closeErr
	}

	if !existedBefore && fallbackMode.Perm() != 0 {
		_ = entry.client.Chmod(cleanPath, fallbackMode.Perm())
	}

	fi, err := entry.client.Stat(cleanPath)
	if err != nil {
		opErr = err
		return SFTPEntry{}, err
	}
	return sftpEntryFromFileInfo(cleanPath, fi), nil
}

// CreateEmptyFile creates a new 0-byte remote file using O_EXCL. Returns ErrSFTPConflict if it already exists.
func (m *SFTPManager) CreateEmptyFile(ctx context.Context, hostID, rawPath string) (SFTPEntry, error) {
	cleanPath, err := CleanRemotePath(rawPath)
	if err != nil {
		return SFTPEntry{}, err
	}
	if cleanPath == "/" {
		return SFTPEntry{}, fmt.Errorf("%w: cannot create file at root", ErrSFTPInvalidPath)
	}
	if _, err := SanitizeUploadFilename(path.Base(cleanPath)); err != nil {
		return SFTPEntry{}, err
	}

	entry, err := m.acquireClient(ctx, hostID)
	if err != nil {
		return SFTPEntry{}, err
	}
	var opErr error
	defer func() {
		m.releaseClient(entry, opErr)
	}()

	if _, statErr := entry.client.Lstat(cleanPath); statErr == nil {
		return SFTPEntry{}, fmt.Errorf("%w: %s already exists", ErrSFTPConflict, cleanPath)
	}

	f, err := entry.client.OpenFile(cleanPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		if os.IsExist(err) {
			return SFTPEntry{}, fmt.Errorf("%w: %s already exists", ErrSFTPConflict, cleanPath)
		}
		opErr = err
		return SFTPEntry{}, err
	}
	if err := f.Close(); err != nil {
		opErr = err
		return SFTPEntry{}, err
	}

	fi, err := entry.client.Stat(cleanPath)
	if err != nil {
		opErr = err
		return SFTPEntry{}, err
	}
	return sftpEntryFromFileInfo(cleanPath, fi), nil
}

// CleanRemotePath validates and cleans an absolute POSIX remote path.
func CleanRemotePath(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: path is empty or contains NUL byte", ErrSFTPInvalidPath)
	}
	if !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("%w: remote path must be absolute: %q", ErrSFTPInvalidPath, raw)
	}
	return path.Clean(raw), nil
}

func resolveListPath(raw, homeDir string) (string, error) {
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: path contains NUL byte", ErrSFTPInvalidPath)
	}
	if raw == "" || raw == "~" {
		if homeDir == "" {
			return "/", nil
		}
		return path.Clean(homeDir), nil
	}
	if strings.HasPrefix(raw, "~/") {
		base := homeDir
		if base == "" {
			base = "/"
		}
		return path.Clean(path.Join(base, raw[2:])), nil
	}
	if !strings.HasPrefix(raw, "/") {
		base := homeDir
		if base == "" {
			base = "/"
		}
		return path.Clean(path.Join(base, raw)), nil
	}
	return path.Clean(raw), nil
}

// SanitizeUploadFilename strips any client-supplied directory components and rejects unsafe names.
func SanitizeUploadFilename(raw string) (string, error) {
	if raw == "" || strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("%w: invalid upload filename", ErrSFTPInvalidPath)
	}
	normalized := strings.ReplaceAll(raw, "\\", "/")
	base := path.Base(normalized)
	if base == "" || base == "." || base == ".." || base == "/" || strings.ContainsRune(base, '\x00') {
		return "", fmt.Errorf("%w: unsafe upload filename %q", ErrSFTPInvalidPath, raw)
	}
	return base, nil
}

// ParseOctalMode parses a 3- or 4-digit POSIX permission octal string (0000..0777).
func ParseOctalMode(raw string) (os.FileMode, string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 3 || len(trimmed) > 4 {
		return 0, "", fmt.Errorf("%w: mode must be 3 or 4 octal digits", ErrSFTPInvalidPath)
	}
	for _, ch := range trimmed {
		if ch < '0' || ch > '7' {
			return 0, "", fmt.Errorf("%w: invalid octal digit in mode %q", ErrSFTPInvalidPath, raw)
		}
	}
	val, err := strconv.ParseUint(trimmed, 8, 32)
	if err != nil || val > 0o777 {
		return 0, "", fmt.Errorf("%w: mode out of range 0000-0777: %q", ErrSFTPInvalidPath, raw)
	}
	mode := os.FileMode(val)
	return mode, fmt.Sprintf("%04o", val), nil
}

func isSSHHandleAlive(handle *TargetHandle) bool {
	if handle == nil || handle.Client == nil || handle.IsConnClosed() {
		return false
	}
	errCh := make(chan error, 1)
	go func() {
		_, _, err := handle.Client.SendRequest("keepalive@openssh.com", true, nil)
		errCh <- err
	}()

	wait := 2 * time.Second
	if handle.Fresh || handle.Shared {
		wait = 50 * time.Millisecond
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()

	var closedCh <-chan struct{}
	if handle.conn != nil {
		closedCh = handle.conn.connClosed
	}

	select {
	case err := <-errCh:
		return err == nil
	case <-closedCh:
		return false
	case <-timer.C:
		return (handle.Fresh || handle.Shared) && !handle.IsConnClosed()
	}
}

func isSFTPTransportErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, sftp.ErrSSHFxConnectionLost) ||
		errors.Is(err, sftp.ErrSSHFxNoConnection) ||
		errors.Is(err, net.ErrClosed) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "connection lost") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "connection reset")
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
