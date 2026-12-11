//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	wailsrt "github.com/wailsapp/wails/v2/pkg/runtime"

	"testbench/internal/app"
	"testbench/internal/config"
)

// RuntimeConfig exposes desktop loopback connection details to the SPA.
type RuntimeConfig struct {
	IsDesktop  bool   `json:"isDesktop"`
	APIBaseURL string `json:"apiBaseUrl"`
	Token      string `json:"token"`
	DataDir    string `json:"dataDir"`
	IsPortable bool   `json:"isPortable"`
	Version    string `json:"version"`
}

// SaveResult reports the outcome of a native SaveFileDialog SFTP export.
type SaveResult struct {
	Canceled bool   `json:"canceled"`
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
}

// OpenTextResult reports the content chosen from a native OpenFileDialog.
type OpenTextResult struct {
	Canceled bool   `json:"canceled"`
	Path     string `json:"path"`
	Content  string `json:"content"`
}

// DesktopApp holds Wails-bound methods exposed to window.go.main.DesktopApp.
type DesktopApp struct {
	mu           sync.RWMutex
	ctx          context.Context
	core         *app.Core
	cfg          config.DesktopConfig
	apiBaseURL   string
	token        string
	version      string
	restoreGuard *mainWindowRestoreGuard
}

func newDesktopApp(cfg config.DesktopConfig, version string) *DesktopApp {
	return &DesktopApp{
		cfg:     cfg,
		version: version,
	}
}

var errDesktopNotReady = errors.New("desktop runtime is not ready")

func (a *DesktopApp) setRuntime(ctx context.Context, core *app.Core, apiBaseURL, token string) {
	a.mu.Lock()
	a.ctx = ctx
	a.core = core
	a.apiBaseURL = apiBaseURL
	a.token = token
	a.mu.Unlock()
}

func (a *DesktopApp) setRestoreGuard(g *mainWindowRestoreGuard) {
	a.mu.Lock()
	a.restoreGuard = g
	a.mu.Unlock()
}

func (a *DesktopApp) context() (context.Context, bool) {
	a.mu.RLock()
	ctx := a.ctx
	a.mu.RUnlock()
	if ctx == nil {
		return nil, false
	}
	return ctx, true
}

func (a *DesktopApp) runtimeCore() (context.Context, *app.Core, bool) {
	a.mu.RLock()
	ctx := a.ctx
	core := a.core
	a.mu.RUnlock()
	if ctx == nil || core == nil {
		return nil, nil, false
	}
	return ctx, core, true
}

// GetRuntimeConfig returns loopback server settings for frontend API/WS requests.
func (a *DesktopApp) GetRuntimeConfig() RuntimeConfig {
	a.mu.RLock()
	apiBaseURL := a.apiBaseURL
	token := a.token
	version := a.version
	a.mu.RUnlock()
	return RuntimeConfig{
		IsDesktop:  true,
		APIBaseURL: apiBaseURL,
		Token:      token,
		DataDir:    a.cfg.DataDir,
		IsPortable: a.cfg.IsPortable,
		Version:    version,
	}
}

// SaveSFTPFile prompts with Windows SaveFileDialog and streams the remote file to disk.
func (a *DesktopApp) SaveSFTPFile(hostID, remotePath, defaultName string) (SaveResult, error) {
	ctx, core, ok := a.runtimeCore()
	if !ok {
		return SaveResult{}, errDesktopNotReady
	}
	if defaultName == "" {
		defaultName = filepath.Base(remotePath)
	}

	targetPath, err := wailsrt.SaveFileDialog(ctx, wailsrt.SaveDialogOptions{
		Title:           "另存新檔",
		DefaultFilename: defaultName,
	})
	if err != nil {
		return SaveResult{}, fmt.Errorf("open save dialog: %w", err)
	}
	if targetPath == "" {
		return SaveResult{Canceled: true}, nil
	}

	dl, err := core.SFTPMgr.OpenDownload(ctx, hostID, remotePath)
	if err != nil {
		return SaveResult{}, err
	}

	var copyErr error
	defer func() {
		_ = dl.Close(copyErr)
	}()

	outFile, err := os.CreateTemp(filepath.Dir(targetPath), ".testbench-dl-*")
	if err != nil {
		copyErr = err
		return SaveResult{}, fmt.Errorf("create temp local file: %w", err)
	}

	buf := make([]byte, 32*1024)
	written, dlErr := io.CopyBuffer(outFile, dl.File, buf)
	if err := finalizeTempDownload(outFile, targetPath, dlErr); err != nil {
		copyErr = err
		if dlErr != nil {
			return SaveResult{}, fmt.Errorf("download file: %w", err)
		}
		return SaveResult{}, err
	}

	return SaveResult{
		Canceled: false,
		Path:     targetPath,
		Bytes:    written,
	}, nil
}

// SaveSFTPDirectoryZip prompts with Windows SaveFileDialog and streams a directory archive as .zip.
func (a *DesktopApp) SaveSFTPDirectoryZip(hostID, remotePath, defaultZipName string) (SaveResult, error) {
	ctx, core, ok := a.runtimeCore()
	if !ok {
		return SaveResult{}, errDesktopNotReady
	}
	if defaultZipName == "" {
		defaultZipName = "archive.zip"
	}

	targetPath, err := wailsrt.SaveFileDialog(ctx, wailsrt.SaveDialogOptions{
		Title:           "另存目錄壓縮檔",
		DefaultFilename: defaultZipName,
		Filters: []wailsrt.FileFilter{
			{DisplayName: "ZIP 壓縮檔 (*.zip)", Pattern: "*.zip"},
		},
	})
	if err != nil {
		return SaveResult{}, fmt.Errorf("open save dialog: %w", err)
	}
	if targetPath == "" {
		return SaveResult{Canceled: true}, nil
	}

	arc, err := core.SFTPMgr.OpenZipDirectory(ctx, hostID, remotePath)
	if err != nil {
		return SaveResult{}, err
	}

	var streamErr error
	defer func() {
		_ = arc.Close(streamErr)
	}()

	outFile, err := os.CreateTemp(filepath.Dir(targetPath), ".testbench-dl-*")
	if err != nil {
		streamErr = err
		return SaveResult{}, fmt.Errorf("create temp local zip file: %w", err)
	}

	cw := &countingWriter{w: outFile}
	zipErr := arc.Stream(ctx, cw)
	if err := finalizeTempDownload(outFile, targetPath, zipErr); err != nil {
		streamErr = err
		if zipErr != nil {
			return SaveResult{}, fmt.Errorf("download zip archive: %w", err)
		}
		return SaveResult{}, err
	}

	return SaveResult{
		Canceled: false,
		Path:     targetPath,
		Bytes:    cw.n,
	}, nil
}

// OpenDataDir opens the active Testbench data directory in Windows Explorer.
func (a *DesktopApp) OpenDataDir() error {
	if a.cfg.DataDir == "" {
		return errors.New("data directory is not configured")
	}
	if err := os.MkdirAll(a.cfg.DataDir, 0o755); err != nil {
		return fmt.Errorf("ensure data directory: %w", err)
	}
	cmd := exec.Command("explorer.exe", a.cfg.DataDir)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

// ReadClipboardText provides a native clipboard read fallback for WebView2 paste actions.
func (a *DesktopApp) ReadClipboardText() (string, error) {
	ctx, ok := a.context()
	if !ok {
		return "", errDesktopNotReady
	}
	return wailsrt.ClipboardGetText(ctx)
}

// SaveBackupFile opens a native SaveFileDialog and writes JSON backup content to disk.
func (a *DesktopApp) SaveBackupFile(defaultName, content string) (SaveResult, error) {
	ctx, ok := a.context()
	if !ok {
		return SaveResult{}, errDesktopNotReady
	}
	if defaultName == "" {
		defaultName = "testbench-backup.json"
	}

	targetPath, err := wailsrt.SaveFileDialog(ctx, wailsrt.SaveDialogOptions{
		Title:           "匯出設定備份",
		DefaultFilename: defaultName,
		Filters: []wailsrt.FileFilter{
			{DisplayName: "JSON 備份檔 (*.json)", Pattern: "*.json"},
		},
	})
	if err != nil {
		return SaveResult{}, fmt.Errorf("open save dialog: %w", err)
	}
	if targetPath == "" {
		return SaveResult{Canceled: true}, nil
	}

	data := []byte(content)
	outFile, err := os.CreateTemp(filepath.Dir(targetPath), ".testbench-backup-*")
	if err != nil {
		return SaveResult{}, fmt.Errorf("create temp backup file: %w", err)
	}
	_, writeErr := outFile.Write(data)
	if err := finalizeTempDownload(outFile, targetPath, writeErr); err != nil {
		return SaveResult{}, fmt.Errorf("write backup file: %w", err)
	}
	return SaveResult{
		Canceled: false,
		Path:     targetPath,
		Bytes:    int64(len(data)),
	}, nil
}

// OpenBackupFile opens a native OpenFileDialog to read a JSON backup file (up to 10 MiB).
func (a *DesktopApp) OpenBackupFile() (OpenTextResult, error) {
	ctx, ok := a.context()
	if !ok {
		return OpenTextResult{}, errDesktopNotReady
	}
	selectedPath, err := wailsrt.OpenFileDialog(ctx, wailsrt.OpenDialogOptions{
		Title: "選擇設定備份檔",
		Filters: []wailsrt.FileFilter{
			{DisplayName: "JSON 備份檔 (*.json)", Pattern: "*.json"},
		},
	})
	if err != nil {
		return OpenTextResult{}, fmt.Errorf("open file dialog: %w", err)
	}
	if selectedPath == "" {
		return OpenTextResult{Canceled: true}, nil
	}

	const maxBackupSize = 10 * 1024 * 1024
	f, err := os.Open(selectedPath)
	if err != nil {
		return OpenTextResult{}, fmt.Errorf("open backup file: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return OpenTextResult{}, fmt.Errorf("stat backup file: %w", err)
	}
	if info.IsDir() {
		return OpenTextResult{}, errors.New("選擇的路徑是目錄而非備份檔")
	}
	if info.Size() > maxBackupSize {
		return OpenTextResult{}, fmt.Errorf("備份檔過大 (%d bytes)，上限為 10 MiB", info.Size())
	}

	raw, err := io.ReadAll(io.LimitReader(f, maxBackupSize+1))
	if err != nil {
		return OpenTextResult{}, fmt.Errorf("read backup file: %w", err)
	}
	if len(raw) > maxBackupSize {
		return OpenTextResult{}, errors.New("備份檔過大，上限為 10 MiB")
	}
	return OpenTextResult{
		Canceled: false,
		Path:     selectedPath,
		Content:  string(raw),
	}, nil
}

// PickExternalEditor opens a native Windows OpenFileDialog to select an external editor executable.
func (a *DesktopApp) PickExternalEditor() (string, error) {
	ctx, ok := a.context()
	if !ok {
		return "", errDesktopNotReady
	}
	selectedPath, err := wailsrt.OpenFileDialog(ctx, wailsrt.OpenDialogOptions{
		Title: "選擇外部編輯器執行檔（僅支援 .exe）",
		Filters: []wailsrt.FileFilter{
			{DisplayName: "Windows 執行檔 (*.exe)", Pattern: "*.exe"},
		},
	})
	if err != nil {
		return "", fmt.Errorf("open editor picker: %w", err)
	}
	return selectedPath, nil
}

// WindowMinimise minimizes the main desktop window.
func (a *DesktopApp) WindowMinimise() error {
	a.mu.RLock()
	ctx := a.ctx
	rg := a.restoreGuard
	a.mu.RUnlock()
	if ctx == nil {
		return errDesktopNotReady
	}
	if rg != nil {
		rg.MarkMinimized()
	}
	wailsrt.WindowMinimise(ctx)
	return nil
}

// WindowToggleMaximise toggles maximized state on the main desktop window and returns the new state.
func (a *DesktopApp) WindowToggleMaximise() (bool, error) {
	ctx, ok := a.context()
	if !ok {
		return false, errDesktopNotReady
	}
	wailsrt.WindowToggleMaximise(ctx)
	return wailsrt.WindowIsMaximised(ctx), nil
}

// WindowIsMaximised reports whether the main desktop window is currently maximized.
func (a *DesktopApp) WindowIsMaximised() (bool, error) {
	ctx, ok := a.context()
	if !ok {
		return false, errDesktopNotReady
	}
	return wailsrt.WindowIsMaximised(ctx), nil
}

// WindowClose closes the main desktop window (triggering OnBeforeClose checks).
func (a *DesktopApp) WindowClose() error {
	ctx, ok := a.context()
	if !ok {
		return errDesktopNotReady
	}
	wailsrt.Quit(ctx)
	return nil
}

// OpenExternalURL opens a validated HTTP/HTTPS URL in the user's default browser.
func (a *DesktopApp) OpenExternalURL(rawURL string) error {
	ctx, ok := a.context()
	if !ok {
		return errDesktopNotReady
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("無效的網址：%w", err)
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return fmt.Errorf("僅允許開啟 http/https 網址")
	}
	wailsrt.BrowserOpenURL(ctx, parsed.String())
	return nil
}

func finalizeTempDownload(outFile *os.File, targetPath string, streamErr error) error {
	tmpPath := outFile.Name()
	closeErr := outFile.Close()
	if streamErr != nil {
		_ = os.Remove(tmpPath)
		return streamErr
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

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
