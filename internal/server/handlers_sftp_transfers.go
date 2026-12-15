package server

import (
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"testbench/internal/ssh"
	"testbench/internal/store"
)

type sftpPickSaveDirRequest struct {
	Title string `json:"title,omitempty"`
}

type sftpBatchDownloadItem struct {
	Path  string `json:"path"`
	Name  string `json:"name,omitempty"`
	IsDir bool   `json:"is_dir"`
}

type sftpBatchDownloadRequest struct {
	SaveDirToken string                  `json:"save_dir_token"`
	Items        []sftpBatchDownloadItem `json:"items"`
}

// reserveBatchDownloadName returns a collision-free final filename and records it
// in used. It accounts for names produced earlier in the same batch as well as
// files that already exist in dirPath, so neither batch entries nor pre-existing
// files can be silently overwritten.
func reserveBatchDownloadName(dirPath, safeName string, used map[string]struct{}) string {
	return reserveBatchDownloadNameWithInUse(dirPath, safeName, used, nil)
}

// reserveBatchDownloadNameWithInUse additionally treats paths owned by an
// in-flight download as unavailable. The final random fallback also checks
// used and the filesystem instead of blindly claiming a name.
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
	// Practically unreachable, but keep probing deterministically rather than
	// returning a name that is already used.
	for i := 10001; ; i++ {
		fallback := stem + "_" + strconv.Itoa(i) + ext
		if tryReserve(fallback) {
			return fallback
		}
	}
}

func (s *Server) handleSFTPPickSaveDir(w http.ResponseWriter, r *http.Request) {
	if !s.sftpDlMgr.HasSource() {
		writeError(w, http.StatusServiceUnavailable, "sftp download manager unavailable")
		return
	}
	picker := s.getDirectoryPicker()
	if picker == nil {
		writeError(w, http.StatusNotImplemented, "desktop directory dialog unavailable")
		return
	}

	var in sftpPickSaveDirRequest
	_ = decodeJSON(w, r, &in)
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "選擇下載目標資料夾"
	}

	dirPath, canceled, err := picker(r.Context(), title)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if canceled || strings.TrimSpace(dirPath) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"canceled": true})
		return
	}

	token := s.sftpDlMgr.RegisterSaveDirTarget(dirPath)
	if token == "" {
		writeError(w, http.StatusServiceUnavailable, errDownloadManagerClosed.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"canceled":       false,
		"save_dir_token": token,
		"dir_name":       filepath.Base(dirPath),
	})
}

func (s *Server) handleSFTPStartBatchDownload(w http.ResponseWriter, r *http.Request) {
	if !s.sftpDlMgr.HasSource() {
		writeError(w, http.StatusServiceUnavailable, "sftp download manager unavailable")
		return
	}
	hostID := r.PathValue("id")
	var in sftpBatchDownloadRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if len(in.Items) == 0 {
		writeError(w, http.StatusBadRequest, "at least one item is required")
		return
	}
	dirPath, ok := s.sftpDlMgr.ConsumeSaveDirTarget(in.SaveDirToken)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid or expired save directory token")
		return
	}

	// Serialize reservation + active registration across concurrent batches so
	// two requests cannot both claim the same final path.
	s.batchDownloadMu.Lock()
	defer s.batchDownloadMu.Unlock()

	usedNames := make(map[string]struct{}, len(in.Items))
	tasks := make([]DownloadTaskInfo, 0, len(in.Items))
	for _, item := range in.Items {
		if strings.TrimSpace(item.Path) == "" {
			continue
		}
		rawName := strings.TrimSpace(item.Name)
		if rawName == "" {
			rawName = path.Base(item.Path)
		}
		safeName := sanitizeDownloadFilename(rawName, item.IsDir)
		safeName = reserveBatchDownloadNameWithInUse(dirPath, safeName, usedNames, s.sftpDlMgr.IsTargetActive)

		targetPath := filepath.Join(dirPath, safeName)
		task, err := s.sftpDlMgr.StartDownload(hostID, item.Path, targetPath, item.IsDir)
		if err != nil {
			if errors.Is(err, errDownloadManagerClosed) {
				writeError(w, http.StatusServiceUnavailable, err.Error())
				return
			}
			writeSFTPError(w, err)
			return
		}
		tasks = append(tasks, task)
	}
	if len(tasks) == 0 {
		writeError(w, http.StatusBadRequest, "no valid items to download")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"tasks": tasks})
}

func (s *Server) handleSFTPPlanTransfer(w http.ResponseWriter, r *http.Request) {
	if s.transferMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "remote transfer manager unavailable")
		return
	}
	var in ssh.TransferRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	plan, err := s.transferMgr.PlanTransfer(r.Context(), in)
	if err != nil {
		writeTransferError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleSFTPTransferList(w http.ResponseWriter, r *http.Request) {
	if s.transferMgr == nil {
		writeJSON(w, http.StatusOK, []ssh.TransferTaskInfo{})
		return
	}
	writeJSON(w, http.StatusOK, s.transferMgr.List())
}

func (s *Server) handleSFTPStartTransfer(w http.ResponseWriter, r *http.Request) {
	if s.transferMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "remote transfer manager unavailable")
		return
	}
	var in ssh.TransferRequest
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	task, err := s.transferMgr.StartTransfer(r.Context(), in)
	if err != nil {
		writeTransferError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, task)
}

func (s *Server) handleSFTPCancelTransfer(w http.ResponseWriter, r *http.Request) {
	if s.transferMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "remote transfer manager unavailable")
		return
	}
	taskID := r.PathValue("taskId")
	task, err := s.transferMgr.Cancel(taskID)
	if err != nil {
		writeTransferError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleSFTPRetryTransfer(w http.ResponseWriter, r *http.Request) {
	if s.transferMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "remote transfer manager unavailable")
		return
	}
	taskID := r.PathValue("taskId")
	task, err := s.transferMgr.Retry(taskID)
	if err != nil {
		writeTransferError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, task)
}

func (s *Server) handleSFTPClearTransfers(w http.ResponseWriter, r *http.Request) {
	if s.transferMgr != nil {
		s.transferMgr.ClearCompleted()
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeTransferError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ssh.ErrTransferNotFound), errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ssh.ErrTransferManagerClosed):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, ssh.ErrTransferQueueFull):
		writeError(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, store.ErrInvalid), errors.Is(err, ssh.ErrSFTPInvalidPath):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ssh.ErrSFTPUnsupported):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	default:
		writeError(w, http.StatusBadGateway, err.Error())
	}
}
