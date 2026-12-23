package desktop

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type SaveResult struct {
	Canceled bool   `json:"canceled"`
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
}

type OpenTextResult struct {
	Canceled bool   `json:"canceled"`
	Path     string `json:"path"`
	Content  string `json:"content"`
}

// LocalUploadEntry describes one local file selected through a Wails native
// dialog or native file drop. RelativeDir mirrors the browser folder-drop
// semantics: it is "folder/nested" for directory uploads and empty for a file.
type LocalUploadEntry struct {
	Path        string `json:"path"`
	Name        string `json:"name"`
	RelativeDir string `json:"relative_dir"`
	Size        int64  `json:"size"`
}

// DesktopService exposes OS integration that does not belong to a specific
// domain service: dialogs, clipboard, data directory and the default browser.
type DesktopService struct {
	Host    DesktopHost
	DataDir string
}

// PickUploadFiles opens a native multi-file dialog and returns local paths for
// SFTP upload. No browser File bytes cross the Wails bridge.
func (s *DesktopService) PickUploadFiles(ctx context.Context) ([]LocalUploadEntry, error) {
	paths, err := s.Host.PickLocalFiles(ctx, "選擇要上傳的檔案")
	if err != nil {
		return nil, NewError(http.StatusInternalServerError, fmt.Sprintf("open file dialog: %v", err))
	}
	if len(paths) == 0 {
		return []LocalUploadEntry{}, nil
	}
	return expandLocalUploadPaths(paths, false)
}

// PickUploadFolder opens a native directory dialog and walks the selected
// directory, preserving the folder name as the top-level relative directory.
func (s *DesktopService) PickUploadFolder(ctx context.Context) ([]LocalUploadEntry, error) {
	dir, err := s.Host.PickDirectory(ctx, "選擇要上傳的資料夾")
	if err != nil {
		return nil, NewError(http.StatusInternalServerError, fmt.Sprintf("open directory dialog: %v", err))
	}
	if dir == "" {
		return []LocalUploadEntry{}, nil
	}
	return expandLocalUploadPaths([]string{dir}, true)
}

// ExpandLocalUploadPaths expands native file-drop paths (files and directories)
// into per-file upload entries. Directories keep their root name in RelativeDir.
func (s *DesktopService) ExpandLocalUploadPaths(_ context.Context, paths []string) ([]LocalUploadEntry, error) {
	if len(paths) == 0 {
		return []LocalUploadEntry{}, nil
	}
	return expandLocalUploadPaths(paths, true)
}

func expandLocalUploadPaths(paths []string, includeDirRoot bool) ([]LocalUploadEntry, error) {
	entries := make([]LocalUploadEntry, 0, len(paths))
	for _, raw := range paths {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return nil, NewError(http.StatusBadRequest, fmt.Sprintf("resolve local path: %v", err))
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, NewError(http.StatusBadRequest, fmt.Sprintf("stat local path: %v", err))
		}
		if !info.IsDir() {
			entries = append(entries, LocalUploadEntry{
				Path: abs,
				Name: info.Name(),
				Size: info.Size(),
			})
			continue
		}
		rootName := filepath.Base(abs)
		walkErr := filepath.WalkDir(abs, func(current string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(abs, current)
			if err != nil {
				return err
			}
			relDir := filepath.ToSlash(filepath.Dir(rel))
			if relDir == "." {
				relDir = ""
			}
			if includeDirRoot {
				if relDir == "" {
					relDir = rootName
				} else {
					relDir = rootName + "/" + relDir
				}
			}
			fileInfo, err := d.Info()
			if err != nil {
				return err
			}
			entries = append(entries, LocalUploadEntry{
				Path:        current,
				Name:        d.Name(),
				RelativeDir: relDir,
				Size:        fileInfo.Size(),
			})
			return nil
		})
		if walkErr != nil {
			return nil, NewError(http.StatusBadRequest, fmt.Sprintf("walk local directory: %v", walkErr))
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].RelativeDir != entries[j].RelativeDir {
			return entries[i].RelativeDir < entries[j].RelativeDir
		}
		return entries[i].Path < entries[j].Path
	})
	return entries, nil
}

// OpenDataDir opens the active Testbench data directory in the system file manager.
func (s *DesktopService) OpenDataDir() error {
	if s.DataDir == "" {
		return NewError(http.StatusInternalServerError, "data directory is not configured")
	}
	if err := os.MkdirAll(s.DataDir, 0o755); err != nil {
		return NewError(http.StatusInternalServerError, fmt.Sprintf("ensure data directory: %v", err))
	}
	if err := s.Host.OpenFileManager(s.DataDir); err != nil {
		return NewError(http.StatusInternalServerError, err.Error())
	}
	return nil
}

// ReadClipboardText reads the native clipboard as a fallback for paste actions.
func (s *DesktopService) ReadClipboardText() (string, error) {
	text, ok := s.Host.ClipboardText()
	if !ok {
		return "", NewError(http.StatusInternalServerError, "clipboard is unavailable")
	}
	return text, nil
}

// SaveBackupFile opens a native save dialog and atomically writes JSON backup content.
func (s *DesktopService) SaveBackupFile(ctx context.Context, defaultName, content string) (SaveResult, error) {
	if defaultName == "" {
		defaultName = "testbench-backup.json"
	}
	targetPath, err := s.Host.PickSaveFile(ctx, "匯出設定備份", defaultName, "JSON 備份檔 (*.json)", "*.json")
	if err != nil {
		return SaveResult{}, NewError(http.StatusInternalServerError, fmt.Sprintf("open save dialog: %v", err))
	}
	if targetPath == "" {
		return SaveResult{Canceled: true}, nil
	}
	data := []byte(content)
	outFile, err := os.CreateTemp(filepath.Dir(targetPath), ".testbench-backup-*")
	if err != nil {
		return SaveResult{}, NewError(http.StatusInternalServerError, fmt.Sprintf("create temp backup file: %v", err))
	}
	_, writeErr := outFile.Write(data)
	if err := finalizeTempFile(outFile, targetPath, writeErr); err != nil {
		return SaveResult{}, NewError(http.StatusInternalServerError, fmt.Sprintf("write backup file: %v", err))
	}
	return SaveResult{Canceled: false, Path: targetPath, Bytes: int64(len(data))}, nil
}

// OpenBackupFile opens a native open dialog and reads a JSON backup (max 10 MiB).
func (s *DesktopService) OpenBackupFile(ctx context.Context) (OpenTextResult, error) {
	selectedPath, err := s.Host.PickOpenFile(ctx, "選擇設定備份檔", "JSON 備份檔 (*.json)", "*.json")
	if err != nil {
		return OpenTextResult{}, NewError(http.StatusInternalServerError, fmt.Sprintf("open file dialog: %v", err))
	}
	if selectedPath == "" {
		return OpenTextResult{Canceled: true}, nil
	}
	const maxBackupSize = 10 * 1024 * 1024
	f, err := os.Open(selectedPath)
	if err != nil {
		return OpenTextResult{}, NewError(http.StatusInternalServerError, fmt.Sprintf("open backup file: %v", err))
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return OpenTextResult{}, NewError(http.StatusInternalServerError, fmt.Sprintf("stat backup file: %v", err))
	}
	if info.IsDir() {
		return OpenTextResult{}, NewError(http.StatusBadRequest, "選擇的路徑是目錄而非備份檔")
	}
	if info.Size() > maxBackupSize {
		return OpenTextResult{}, NewError(http.StatusBadRequest, fmt.Sprintf("備份檔過大 (%d bytes)，上限為 10 MiB", info.Size()))
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBackupSize+1))
	if err != nil {
		return OpenTextResult{}, NewError(http.StatusInternalServerError, fmt.Sprintf("read backup file: %v", err))
	}
	if len(raw) > maxBackupSize {
		return OpenTextResult{}, NewError(http.StatusBadRequest, "備份檔過大，上限為 10 MiB")
	}
	return OpenTextResult{Canceled: false, Path: selectedPath, Content: string(raw)}, nil
}

// PickExternalEditor opens a native file dialog for selecting an editor executable.
func (s *DesktopService) PickExternalEditor(ctx context.Context) (string, error) {
	selectedPath, err := s.Host.PickOpenFile(ctx, "選擇外部編輯器執行檔（僅支援 .exe）", "Windows 執行檔 (*.exe)", "*.exe")
	if err != nil {
		return "", NewError(http.StatusInternalServerError, fmt.Sprintf("open editor picker: %v", err))
	}
	return selectedPath, nil
}

// OpenExternalURL opens a validated HTTP/HTTPS URL in the default browser.
func (s *DesktopService) OpenExternalURL(rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return NewError(http.StatusBadRequest, fmt.Sprintf("無效的網址：%v", err))
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return NewError(http.StatusBadRequest, "僅允許開啟 http/https 網址")
	}
	if err := s.Host.OpenURL(parsed.String()); err != nil {
		return NewError(http.StatusInternalServerError, err.Error())
	}
	return nil
}

func finalizeTempFile(outFile *os.File, targetPath string, writeErr error) error {
	tmpPath := outFile.Name()
	closeErr := outFile.Close()
	if writeErr != nil {
		_ = os.Remove(tmpPath)
		return writeErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("flush local file: %w", closeErr)
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace target file: %w", err)
	}
	return nil
}
