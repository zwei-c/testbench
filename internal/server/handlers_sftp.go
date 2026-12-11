package server

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	pkgSftp "github.com/pkg/sftp"

	"testbench/internal/ssh"
	"testbench/internal/store"
)

type sftpMkdirRequest struct {
	Path      string `json:"path"`
	Recursive bool   `json:"recursive"`
}

type sftpTouchRequest struct {
	Path string `json:"path"`
}

type sftpRenameRequest struct {
	OldPath string `json:"old_path"`
	NewPath string `json:"new_path"`
}

type sftpChmodRequest struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
}

type sftpPickSavePathRequest struct {
	DefaultName string `json:"default_name"`
	IsDir       bool   `json:"is_dir"`
}

type sftpStartDownloadRequest struct {
	Path      string `json:"path"`
	SaveToken string `json:"save_token"`
}

func (s *Server) handleSFTPList(w http.ResponseWriter, r *http.Request) {
	if s.sftpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "sftp manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	rawPath := r.URL.Query().Get("path")

	res, err := s.sftpMgr.List(r.Context(), hostID, rawPath)
	if err != nil {
		if errors.Is(err, ssh.ErrSFTPUnsupported) {
			writeJSON(w, http.StatusOK, ssh.SFTPListResult{
				Supported:         false,
				UnsupportedReason: s.sftpUnsupportedReason(r.Context(), hostID),
				Path:              "",
				HomeDir:           "",
				Entries:           []ssh.SFTPEntry{},
			})
			return
		}
		writeSFTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) sftpUnsupportedReason(ctx context.Context, hostID string) string {
	const defaultReason = "此主機未啟用 SFTP 子系統，僅支援終端機連線"
	if s.store == nil {
		return defaultReason
	}
	h, err := s.store.GetHost(ctx, hostID)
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

func (s *Server) handleSFTPDownload(w http.ResponseWriter, r *http.Request) {
	if s.sftpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "sftp manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	rawPath := r.URL.Query().Get("path")

	dl, err := s.sftpMgr.OpenDownload(r.Context(), hostID, rawPath)
	if err != nil {
		writeSFTPError(w, err)
		return
	}

	var copyErr error
	defer func() {
		_ = dl.Close(copyErr)
	}()

	disp := mime.FormatMediaType("attachment", map[string]string{"filename": dl.Name})
	if disp == "" {
		disp = "attachment"
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if dl.Size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(dl.Size, 10))
	}
	w.Header().Set("Content-Disposition", disp)
	w.WriteHeader(http.StatusOK)

	buf := make([]byte, 32*1024)
	_, copyErr = io.CopyBuffer(w, dl.File, buf)
}

func (s *Server) handleSFTPDownloadZip(w http.ResponseWriter, r *http.Request) {
	if s.sftpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "sftp manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	rawPath := r.URL.Query().Get("path")

	arc, err := s.sftpMgr.OpenZipDirectory(r.Context(), hostID, rawPath)
	if err != nil {
		writeSFTPError(w, err)
		return
	}

	var streamErr error
	defer func() {
		_ = arc.Close(streamErr)
	}()

	disp := mime.FormatMediaType("attachment", map[string]string{"filename": arc.ArchiveName})
	if disp == "" {
		disp = "attachment"
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", disp)
	w.WriteHeader(http.StatusOK)

	streamErr = arc.Stream(r.Context(), w)
	if streamErr != nil && s.logger != nil {
		s.logger.Debug("sftp zip stream interrupted", "host_id", hostID, "path", rawPath, "err", streamErr)
	}
}

func (s *Server) handleSFTPUpload(w http.ResponseWriter, r *http.Request) {
	if s.sftpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "sftp manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	dir := r.URL.Query().Get("dir")
	overwrite := r.URL.Query().Get("overwrite") == "true"

	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart upload: "+err.Error())
		return
	}

	uploaded := make([]ssh.SFTPUploadResult, 0, 1)
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "read multipart stream: "+err.Error())
			return
		}
		filename := part.FileName()
		if filename == "" {
			_ = part.Close()
			continue
		}

		res, upErr := s.sftpMgr.UploadStream(r.Context(), hostID, dir, filename, part, overwrite)
		_ = part.Close()
		if upErr != nil {
			writeSFTPError(w, upErr)
			return
		}
		uploaded = append(uploaded, res)
	}

	if len(uploaded) == 0 {
		writeError(w, http.StatusBadRequest, "no files provided in multipart upload")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"uploaded": uploaded})
}

func (s *Server) handleSFTPMkdir(w http.ResponseWriter, r *http.Request) {
	if s.sftpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "sftp manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	var in sftpMkdirRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	createdPath, err := s.sftpMgr.Mkdir(r.Context(), hostID, in.Path, in.Recursive)
	if err != nil {
		writeSFTPError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"path": createdPath})
}

func (s *Server) handleSFTPTouch(w http.ResponseWriter, r *http.Request) {
	if s.sftpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "sftp manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	var in sftpTouchRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	entry, err := s.sftpMgr.CreateEmptyFile(r.Context(), hostID, in.Path)
	if err != nil {
		writeSFTPError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, entry)
}

func (s *Server) handleSFTPRename(w http.ResponseWriter, r *http.Request) {
	if s.sftpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "sftp manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	var in sftpRenameRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	oldPath, newPath, err := s.sftpMgr.Rename(r.Context(), hostID, in.OldPath, in.NewPath)
	if err != nil {
		writeSFTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"old_path": oldPath,
		"new_path": newPath,
	})
}

func (s *Server) handleSFTPRemove(w http.ResponseWriter, r *http.Request) {
	if s.sftpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "sftp manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	rawPath := r.URL.Query().Get("path")
	recursive := r.URL.Query().Get("recursive") == "true"

	if err := s.sftpMgr.Remove(r.Context(), hostID, rawPath, recursive); err != nil {
		writeSFTPError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSFTPChmod(w http.ResponseWriter, r *http.Request) {
	if s.sftpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "sftp manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	var in sftpChmodRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	canonMode, err := s.sftpMgr.Chmod(r.Context(), hostID, in.Path, in.Mode)
	if err != nil {
		writeSFTPError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"path": in.Path,
		"mode": canonMode,
	})
}

func (s *Server) handleSFTPDisconnect(w http.ResponseWriter, r *http.Request) {
	if s.sftpMgr == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	hostID := r.PathValue("id")
	s.sftpMgr.Disconnect(hostID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSFTPPickSavePath(w http.ResponseWriter, r *http.Request) {
	if !s.sftpDlMgr.HasSource() {
		writeError(w, http.StatusServiceUnavailable, "sftp download manager unavailable")
		return
	}
	picker := s.getSaveFilePicker()
	if picker == nil {
		writeError(w, http.StatusNotImplemented, "desktop save dialog unavailable")
		return
	}

	var in sftpPickSavePathRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	defaultName := sanitizeDownloadFilename(in.DefaultName, in.IsDir)

	targetPath, canceled, err := picker(r.Context(), defaultName, in.IsDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if canceled || strings.TrimSpace(targetPath) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"canceled": true})
		return
	}

	token := s.sftpDlMgr.RegisterSaveTarget(targetPath, in.IsDir)
	if token == "" {
		writeError(w, http.StatusServiceUnavailable, errDownloadManagerClosed.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"canceled":   false,
		"save_token": token,
		"file_name":  filepath.Base(targetPath),
	})
}

func (s *Server) handleSFTPDownloadList(w http.ResponseWriter, r *http.Request) {
	if s.sftpDlMgr == nil {
		writeJSON(w, http.StatusOK, []DownloadTaskInfo{})
		return
	}
	writeJSON(w, http.StatusOK, s.sftpDlMgr.List())
}

func (s *Server) handleSFTPStartDownload(w http.ResponseWriter, r *http.Request) {
	if !s.sftpDlMgr.HasSource() {
		writeError(w, http.StatusServiceUnavailable, "sftp download manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	var in sftpStartDownloadRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if strings.TrimSpace(in.Path) == "" {
		writeError(w, http.StatusBadRequest, "remote path is required")
		return
	}
	targetPath, isDir, ok := s.sftpDlMgr.ConsumeSaveTarget(in.SaveToken)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid or expired save token")
		return
	}

	task, err := s.sftpDlMgr.StartDownload(hostID, in.Path, targetPath, isDir)
	if err != nil {
		if errors.Is(err, errDownloadManagerClosed) {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		writeSFTPError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, task)
}

func (s *Server) handleSFTPCancelDownload(w http.ResponseWriter, r *http.Request) {
	if s.sftpDlMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "sftp download manager unavailable")
		return
	}
	taskID := r.PathValue("taskId")
	task, err := s.sftpDlMgr.Cancel(taskID)
	if err != nil {
		if errors.Is(err, errDownloadNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleSFTPRetryDownload(w http.ResponseWriter, r *http.Request) {
	if !s.sftpDlMgr.HasSource() {
		writeError(w, http.StatusServiceUnavailable, "sftp download manager unavailable")
		return
	}
	taskID := r.PathValue("taskId")
	task, err := s.sftpDlMgr.Retry(taskID)
	if err != nil {
		switch {
		case errors.Is(err, errDownloadNotFound):
			writeError(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errDownloadInvalidState):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, errDownloadManagerClosed):
			writeError(w, http.StatusServiceUnavailable, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusAccepted, task)
}

func (s *Server) handleSFTPClearDownloads(w http.ResponseWriter, _ *http.Request) {
	if s.sftpDlMgr != nil {
		s.sftpDlMgr.ClearCompleted()
	}
	w.WriteHeader(http.StatusNoContent)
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

func writeSFTPError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, os.ErrNotExist), errors.Is(err, pkgSftp.ErrSSHFxNoSuchFile):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, os.ErrPermission), errors.Is(err, pkgSftp.ErrSSHFxPermissionDenied):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ssh.ErrSFTPInvalidPath), errors.Is(err, store.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ssh.ErrSFTPConflict), errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ssh.ErrSFTPTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, ssh.ErrSFTPUnsupported):
		writeError(w, http.StatusNotImplemented, err.Error())
	case errors.Is(err, ssh.ErrSFTPConnect):
		writeError(w, http.StatusBadGateway, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
