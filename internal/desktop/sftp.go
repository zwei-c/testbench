package desktop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	pkgSftp "github.com/pkg/sftp"

	"testbench/internal/sftpdownloads"
	"testbench/internal/ssh"
	"testbench/internal/store"
)

// SFTP path/result models used by the frontend service facade.
type SFTPMkdirResult struct {
	Path string `json:"path"`
}

type SFTPRenameResult struct {
	OldPath string `json:"old_path"`
	NewPath string `json:"new_path"`
}

type SFTPChmodResult struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
}

type PickSavePathResult struct {
	Canceled  bool   `json:"canceled"`
	SaveToken string `json:"save_token,omitempty"`
	FileName  string `json:"file_name,omitempty"`
}

type PickSaveDirResult struct {
	Canceled     bool   `json:"canceled"`
	SaveDirToken string `json:"save_dir_token,omitempty"`
	DirName      string `json:"dir_name,omitempty"`
}

type BatchDownloadItem struct {
	Path  string `json:"path"`
	Name  string `json:"name,omitempty"`
	IsDir bool   `json:"is_dir"`
}

// SFTPService exposes file operations, background downloads and host-to-host transfers.
type SFTPService struct {
	deps *Deps
}

func NewSFTPService(deps *Deps) *SFTPService {
	return &SFTPService{deps: deps}
}

func (s *SFTPService) List(ctx context.Context, hostID, rawPath string) (ssh.SFTPListResult, error) {
	if s.deps.SFTP == nil {
		return ssh.SFTPListResult{}, NewError(http.StatusServiceUnavailable, "sftp manager unavailable")
	}
	res, err := s.deps.SFTP.List(ctx, hostID, rawPath)
	if err != nil {
		if errors.Is(err, ssh.ErrSFTPUnsupported) {
			return ssh.SFTPListResult{
				Supported:         false,
				UnsupportedReason: s.unsupportedReason(ctx, hostID),
				Path:              "",
				HomeDir:           "",
				Entries:           []ssh.SFTPEntry{},
			}, nil
		}
		return ssh.SFTPListResult{}, SFTPError(err)
	}
	return res, nil
}

func (s *SFTPService) unsupportedReason(ctx context.Context, hostID string) string {
	const defaultReason = "此主機未啟用 SFTP 子系統，僅支援終端機連線"
	if s.deps.Store == nil {
		return defaultReason
	}
	h, err := s.deps.Store.GetHost(ctx, hostID)
	if err != nil {
		return defaultReason
	}
	if h.DisableSFTP {
		return "此主機已停用 SFTP"
	}
	switch h.Protocol {
	case store.ProtocolRDP:
		if h.RDPOptions != nil && h.RDPOptions.ServerType == store.RDPServerXRDP {
			return "此 xRDP 主機尚未設定 SSH / SFTP 認證"
		}
		return "Windows RDP 主機不支援 SFTP"
	case store.ProtocolVNC:
		if !h.SupportsSSH() {
			return "此 VNC 主機尚未設定 SSH / SFTP 認證"
		}
	}
	return defaultReason
}

func (s *SFTPService) Mkdir(ctx context.Context, hostID, remotePath string, recursive bool) (SFTPMkdirResult, error) {
	if s.deps.SFTP == nil {
		return SFTPMkdirResult{}, NewError(http.StatusServiceUnavailable, "sftp manager unavailable")
	}
	created, err := s.deps.SFTP.Mkdir(ctx, hostID, remotePath, recursive)
	if err != nil {
		return SFTPMkdirResult{}, SFTPError(err)
	}
	return SFTPMkdirResult{Path: created}, nil
}

func (s *SFTPService) Touch(ctx context.Context, hostID, remotePath string) (ssh.SFTPEntry, error) {
	if s.deps.SFTP == nil {
		return ssh.SFTPEntry{}, NewError(http.StatusServiceUnavailable, "sftp manager unavailable")
	}
	entry, err := s.deps.SFTP.CreateEmptyFile(ctx, hostID, remotePath)
	if err != nil {
		return ssh.SFTPEntry{}, SFTPError(err)
	}
	return entry, nil
}

func (s *SFTPService) Rename(ctx context.Context, hostID, oldPath, newPath string) (SFTPRenameResult, error) {
	if s.deps.SFTP == nil {
		return SFTPRenameResult{}, NewError(http.StatusServiceUnavailable, "sftp manager unavailable")
	}
	oldClean, newClean, err := s.deps.SFTP.Rename(ctx, hostID, oldPath, newPath)
	if err != nil {
		return SFTPRenameResult{}, SFTPError(err)
	}
	return SFTPRenameResult{OldPath: oldClean, NewPath: newClean}, nil
}

func (s *SFTPService) Remove(ctx context.Context, hostID, remotePath string, recursive bool) error {
	if s.deps.SFTP == nil {
		return NewError(http.StatusServiceUnavailable, "sftp manager unavailable")
	}
	if err := s.deps.SFTP.Remove(ctx, hostID, remotePath, recursive); err != nil {
		return SFTPError(err)
	}
	return nil
}

func (s *SFTPService) Chmod(ctx context.Context, hostID, remotePath, mode string) (SFTPChmodResult, error) {
	if s.deps.SFTP == nil {
		return SFTPChmodResult{}, NewError(http.StatusServiceUnavailable, "sftp manager unavailable")
	}
	canon, err := s.deps.SFTP.Chmod(ctx, hostID, remotePath, mode)
	if err != nil {
		return SFTPChmodResult{}, SFTPError(err)
	}
	return SFTPChmodResult{Path: remotePath, Mode: canon}, nil
}

func (s *SFTPService) Disconnect(hostID string) error {
	if s.deps.SFTP != nil {
		s.deps.SFTP.Disconnect(hostID)
	}
	return nil
}

type uploadProgressReader struct {
	reader   io.Reader
	loaded   int64
	total    int64
	lastEmit time.Time
	onUpdate func(loaded, total int64)
}

func (r *uploadProgressReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.loaded += int64(n)
		now := time.Now()
		if r.onUpdate != nil && (now.Sub(r.lastEmit) >= 100*time.Millisecond || r.loaded == r.total) {
			r.lastEmit = now
			r.onUpdate(r.loaded, r.total)
		}
	}
	return n, err
}

// UploadLocalFile streams one native local path to the remote directory and
// emits throttled sftp/upload_progress events carrying the frontend task id.
func (s *SFTPService) UploadLocalFile(ctx context.Context, taskID, hostID, dir, localPath string, overwrite bool) (ssh.SFTPUploadResult, error) {
	if s.deps.SFTP == nil {
		return ssh.SFTPUploadResult{}, NewError(http.StatusServiceUnavailable, "sftp manager unavailable")
	}
	file, err := os.Open(localPath)
	if err != nil {
		return ssh.SFTPUploadResult{}, NewError(http.StatusBadRequest, err.Error())
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ssh.SFTPUploadResult{}, NewError(http.StatusBadRequest, err.Error())
	}
	if info.IsDir() {
		return ssh.SFTPUploadResult{}, NewError(http.StatusBadRequest, "local upload path is a directory")
	}
	reader := &uploadProgressReader{
		reader: file,
		total:  info.Size(),
		onUpdate: func(loaded, total int64) {
			s.deps.emit("sftp", "upload_progress", map[string]any{
				"task_id": taskID,
				"loaded":  loaded,
				"total":   total,
			})
		},
	}
	res, err := s.deps.SFTP.UploadStream(ctx, hostID, dir, filepath.Base(localPath), reader, overwrite)
	if err != nil {
		return ssh.SFTPUploadResult{}, SFTPError(err)
	}
	if reader.onUpdate != nil {
		reader.onUpdate(info.Size(), info.Size())
	}
	return res, nil
}

func (s *SFTPService) PickSavePath(ctx context.Context, defaultName string, isDir bool) (PickSavePathResult, error) {
	if s.deps.Downloads == nil || !s.deps.Downloads.HasSource() {
		return PickSavePathResult{}, NewError(http.StatusServiceUnavailable, "sftp download manager unavailable")
	}
	if s.deps.SavePathPicker == nil {
		return PickSavePathResult{}, NewError(http.StatusNotImplemented, "desktop save dialog unavailable")
	}
	defaultName = sanitizeDownloadFilename(defaultName, isDir)
	targetPath, canceled, err := s.deps.SavePathPicker(ctx, defaultName, isDir)
	if err != nil {
		return PickSavePathResult{}, NewError(http.StatusInternalServerError, err.Error())
	}
	if canceled || strings.TrimSpace(targetPath) == "" {
		return PickSavePathResult{Canceled: true}, nil
	}
	token := s.deps.Downloads.RegisterSaveTarget(targetPath, isDir)
	if token == "" {
		return PickSavePathResult{}, NewError(http.StatusServiceUnavailable, sftpdownloads.ErrDownloadManagerClosed.Error())
	}
	return PickSavePathResult{Canceled: false, SaveToken: token, FileName: filepath.Base(targetPath)}, nil
}

func (s *SFTPService) PickSaveDir(ctx context.Context, title string) (PickSaveDirResult, error) {
	if s.deps.Downloads == nil || !s.deps.Downloads.HasSource() {
		return PickSaveDirResult{}, NewError(http.StatusServiceUnavailable, "sftp download manager unavailable")
	}
	if s.deps.DirectoryPicker == nil {
		return PickSaveDirResult{}, NewError(http.StatusNotImplemented, "desktop directory dialog unavailable")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "選擇下載目標資料夾"
	}
	dirPath, canceled, err := s.deps.DirectoryPicker(ctx, title)
	if err != nil {
		return PickSaveDirResult{}, NewError(http.StatusInternalServerError, err.Error())
	}
	if canceled || strings.TrimSpace(dirPath) == "" {
		return PickSaveDirResult{Canceled: true}, nil
	}
	token := s.deps.Downloads.RegisterSaveDirTarget(dirPath)
	if token == "" {
		return PickSaveDirResult{}, NewError(http.StatusServiceUnavailable, sftpdownloads.ErrDownloadManagerClosed.Error())
	}
	return PickSaveDirResult{Canceled: false, SaveDirToken: token, DirName: filepath.Base(dirPath)}, nil
}

func (s *SFTPService) ListDownloads() ([]sftpdownloads.DownloadTaskInfo, error) {
	if s.deps.Downloads == nil {
		return []sftpdownloads.DownloadTaskInfo{}, nil
	}
	list := s.deps.Downloads.List()
	if list == nil {
		list = []sftpdownloads.DownloadTaskInfo{}
	}
	return list, nil
}

func (s *SFTPService) StartDownload(hostID, remotePath, saveToken string) (sftpdownloads.DownloadTaskInfo, error) {
	if s.deps.Downloads == nil || !s.deps.Downloads.HasSource() {
		return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusServiceUnavailable, "sftp download manager unavailable")
	}
	if strings.TrimSpace(remotePath) == "" {
		return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusBadRequest, "remote path is required")
	}
	targetPath, isDir, ok := s.deps.Downloads.ConsumeSaveTarget(saveToken)
	if !ok {
		return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusBadRequest, "invalid or expired save token")
	}
	task, err := s.deps.Downloads.StartDownload(hostID, remotePath, targetPath, isDir)
	if err != nil {
		if errors.Is(err, sftpdownloads.ErrDownloadManagerClosed) {
			return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusServiceUnavailable, err.Error())
		}
		return sftpdownloads.DownloadTaskInfo{}, SFTPError(err)
	}
	return task, nil
}

func (s *SFTPService) StartBatchDownload(ctx context.Context, hostID, saveDirToken string, items []BatchDownloadItem) ([]sftpdownloads.DownloadTaskInfo, error) {
	if s.deps.Downloads == nil || !s.deps.Downloads.HasSource() {
		return nil, NewError(http.StatusServiceUnavailable, "sftp download manager unavailable")
	}
	if len(items) == 0 {
		return nil, NewError(http.StatusBadRequest, "at least one item is required")
	}
	dirPath, ok := s.deps.Downloads.ConsumeSaveDirTarget(saveDirToken)
	if !ok {
		return nil, NewError(http.StatusBadRequest, "invalid or expired save directory token")
	}
	// Context is not used by the current file manager; keep the API future-proof.
	_ = ctx
	tasks := make([]sftpdownloads.DownloadTaskInfo, 0, len(items))
	usedNames := make(map[string]struct{}, len(items))
	for _, item := range items {
		if strings.TrimSpace(item.Path) == "" {
			continue
		}
		rawName := strings.TrimSpace(item.Name)
		if rawName == "" {
			rawName = path.Base(item.Path)
		}
		safeName := sanitizeDownloadFilename(rawName, item.IsDir)
		safeName = reserveBatchDownloadNameWithInUse(dirPath, safeName, usedNames, s.deps.Downloads.IsTargetActive)
		targetPath := filepath.Join(dirPath, safeName)
		task, err := s.deps.Downloads.StartDownload(hostID, item.Path, targetPath, item.IsDir)
		if err != nil {
			if errors.Is(err, sftpdownloads.ErrDownloadManagerClosed) {
				return nil, NewError(http.StatusServiceUnavailable, err.Error())
			}
			return nil, SFTPError(err)
		}
		tasks = append(tasks, task)
	}
	if len(tasks) == 0 {
		return nil, NewError(http.StatusBadRequest, "no valid items to download")
	}
	return tasks, nil
}

func (s *SFTPService) CancelDownload(taskID string) (sftpdownloads.DownloadTaskInfo, error) {
	if s.deps.Downloads == nil {
		return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusServiceUnavailable, "sftp download manager unavailable")
	}
	task, err := s.deps.Downloads.Cancel(taskID)
	if err != nil {
		if errors.Is(err, sftpdownloads.ErrDownloadNotFound) {
			return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusNotFound, err.Error())
		}
		return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusInternalServerError, err.Error())
	}
	return task, nil
}

func (s *SFTPService) RetryDownload(taskID string) (sftpdownloads.DownloadTaskInfo, error) {
	if s.deps.Downloads == nil || !s.deps.Downloads.HasSource() {
		return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusServiceUnavailable, "sftp download manager unavailable")
	}
	task, err := s.deps.Downloads.Retry(taskID)
	if err != nil {
		switch {
		case errors.Is(err, sftpdownloads.ErrDownloadNotFound):
			return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusNotFound, err.Error())
		case errors.Is(err, sftpdownloads.ErrDownloadInvalidState):
			return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusConflict, err.Error())
		case errors.Is(err, sftpdownloads.ErrDownloadManagerClosed):
			return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusServiceUnavailable, err.Error())
		default:
			return sftpdownloads.DownloadTaskInfo{}, NewError(http.StatusInternalServerError, err.Error())
		}
	}
	return task, nil
}

func (s *SFTPService) ClearDownloads() error {
	if s.deps.Downloads != nil {
		s.deps.Downloads.ClearCompleted()
	}
	return nil
}

func (s *SFTPService) PlanTransfer(ctx context.Context, req ssh.TransferRequest) (ssh.TransferPlan, error) {
	if s.deps.Transfers == nil {
		return ssh.TransferPlan{}, NewError(http.StatusServiceUnavailable, "remote transfer manager unavailable")
	}
	plan, err := s.deps.Transfers.PlanTransfer(ctx, req)
	if err != nil {
		return ssh.TransferPlan{}, TransferError(err)
	}
	return plan, nil
}

func (s *SFTPService) ListTransfers() ([]ssh.TransferTaskInfo, error) {
	if s.deps.Transfers == nil {
		return []ssh.TransferTaskInfo{}, nil
	}
	list := s.deps.Transfers.List()
	if list == nil {
		list = []ssh.TransferTaskInfo{}
	}
	return list, nil
}

func (s *SFTPService) StartTransfer(ctx context.Context, req ssh.TransferRequest) (ssh.TransferTaskInfo, error) {
	if s.deps.Transfers == nil {
		return ssh.TransferTaskInfo{}, NewError(http.StatusServiceUnavailable, "remote transfer manager unavailable")
	}
	task, err := s.deps.Transfers.StartTransfer(ctx, req)
	if err != nil {
		return ssh.TransferTaskInfo{}, TransferError(err)
	}
	return task, nil
}

func (s *SFTPService) CancelTransfer(taskID string) (ssh.TransferTaskInfo, error) {
	if s.deps.Transfers == nil {
		return ssh.TransferTaskInfo{}, NewError(http.StatusServiceUnavailable, "remote transfer manager unavailable")
	}
	task, err := s.deps.Transfers.Cancel(taskID)
	if err != nil {
		return ssh.TransferTaskInfo{}, TransferError(err)
	}
	return task, nil
}

func (s *SFTPService) RetryTransfer(taskID string) (ssh.TransferTaskInfo, error) {
	if s.deps.Transfers == nil {
		return ssh.TransferTaskInfo{}, NewError(http.StatusServiceUnavailable, "remote transfer manager unavailable")
	}
	task, err := s.deps.Transfers.Retry(taskID)
	if err != nil {
		return ssh.TransferTaskInfo{}, TransferError(err)
	}
	return task, nil
}

func (s *SFTPService) ClearTransfers() error {
	if s.deps.Transfers != nil {
		s.deps.Transfers.ClearCompleted()
	}
	return nil
}

func SFTPError(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, os.ErrNotExist), errors.Is(err, pkgSftp.ErrSSHFxNoSuchFile):
		return NewError(http.StatusNotFound, err.Error())
	case errors.Is(err, os.ErrPermission), errors.Is(err, pkgSftp.ErrSSHFxPermissionDenied):
		return NewError(http.StatusForbidden, err.Error())
	case errors.Is(err, ssh.ErrSFTPInvalidPath), errors.Is(err, store.ErrInvalid):
		return NewError(http.StatusBadRequest, err.Error())
	case errors.Is(err, ssh.ErrSFTPConflict), errors.Is(err, store.ErrConflict):
		return NewError(http.StatusConflict, err.Error())
	case errors.Is(err, ssh.ErrSFTPTooLarge):
		return NewError(http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, ssh.ErrSFTPUnsupported):
		return NewError(http.StatusNotImplemented, err.Error())
	case errors.Is(err, ssh.ErrSFTPConnect):
		return NewError(http.StatusBadGateway, err.Error())
	default:
		return NewError(http.StatusInternalServerError, err.Error())
	}
}

func TransferError(err error) error {
	switch {
	case errors.Is(err, ssh.ErrTransferNotFound), errors.Is(err, store.ErrNotFound):
		return NewError(http.StatusNotFound, err.Error())
	case errors.Is(err, ssh.ErrTransferManagerClosed):
		return NewError(http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ssh.ErrTransferQueueFull):
		return NewError(http.StatusTooManyRequests, err.Error())
	case errors.Is(err, store.ErrInvalid), errors.Is(err, ssh.ErrSFTPInvalidPath):
		return NewError(http.StatusBadRequest, err.Error())
	case errors.Is(err, ssh.ErrSFTPUnsupported):
		return NewError(http.StatusUnprocessableEntity, err.Error())
	default:
		return NewError(http.StatusBadGateway, err.Error())
	}
}

func sanitizeDownloadFilename(raw string, isDir bool) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(raw), `\`, "/")
	base := path.Base(normalized)
	if base == "" || base == "." || base == ".." || base == "/" {
		if isDir {
			return "archive.zip"
		}
		return "download"
	}
	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		if r < 0x20 || r == 0x7f {
			continue
		}
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.TrimRight(b.String(), ". ")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		if isDir {
			return "archive.zip"
		}
		return "download"
	}
	if isWindowsReservedDeviceName(cleaned) {
		cleaned = "_" + cleaned
	}
	return cleaned
}

func isWindowsReservedDeviceName(name string) bool {
	stem := name
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	switch strings.ToUpper(strings.TrimRight(stem, " ")) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func reserveBatchDownloadNameWithInUse(dirPath, safeName string, used map[string]struct{}, inUse func(string) bool) string {
	ext := filepath.Ext(safeName)
	stem := strings.TrimSuffix(safeName, ext)
	tryReserve := func(candidate string) bool {
		key := strings.ToLower(candidate)
		if _, alreadyUsed := used[key]; alreadyUsed {
			return false
		}
		fullPath := filepath.Join(dirPath, candidate)
		if inUse != nil && inUse(fullPath) {
			return false
		}
		if _, statErr := os.Lstat(fullPath); !os.IsNotExist(statErr) {
			return false
		}
		used[key] = struct{}{}
		return true
	}
	if tryReserve(safeName) {
		return safeName
	}
	for i := 1; i <= 10000; i++ {
		candidate := stem + "_" + strconv.Itoa(i) + ext
		if tryReserve(candidate) {
			return candidate
		}
	}
	for i := 0; i < 1000; i++ {
		fallback := stem + "_" + randomHexID(4) + ext
		if tryReserve(fallback) {
			return fallback
		}
	}
	for i := 10001; ; i++ {
		fallback := stem + "_" + strconv.Itoa(i) + ext
		if tryReserve(fallback) {
			return fallback
		}
	}
}

func randomHexID(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return strconv.FormatInt(int64(os.Getpid()), 16)
	}
	return hex.EncodeToString(buf)
}
