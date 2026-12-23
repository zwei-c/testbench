//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	wailsupdater "github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"

	"testbench/frontend"
	"testbench/internal/app"
	"testbench/internal/config"
	"testbench/internal/desktop"
	"testbench/internal/popout"
	"testbench/internal/sftpdownloads"
	"testbench/internal/version"
)

const (
	maxLogFileSize = 5 * 1024 * 1024
	backupRepo     = "zwei-c/testbench"
)

func main() {
	// Wails v3 updater helper processes must perform the binary swap before
	// application.New touches application state.
	wailsupdater.HandleHelperMode()
	registerDesktopEvents()

	exePath, err := os.Executable()
	exeDir := "."
	if err == nil && exePath != "" {
		exeDir = filepath.Dir(exePath)
	}

	cfg, err := config.LoadDesktopWithArgs(exeDir, os.Args[1:])
	if err != nil {
		showFatalError("Testbench 設定錯誤", fmt.Sprintf("無法載入設定：%v", err), "")
		os.Exit(1)
	}

	logger, closeLog := setupDesktopLogger(cfg.LogFile)
	defer closeLog()
	slog.SetDefault(logger)
	closeCrash := setupCrashOutput(cfg.DataDir)
	defer closeCrash()

	distFS, err := fs.Sub(frontend.DistFS, "dist")
	if err != nil {
		showFatalError("Testbench 啟動失敗", fmt.Sprintf("找不到內嵌前端資源：%v", err), cfg.LogFile)
		os.Exit(1)
	}

	// application.New acquires the per-data-dir single-instance lock before any
	// Core/SQLite initialization. A second instance exits inside New and never
	// opens the database or starts background workers.
	var (
		core      *app.Core
		downloads *sftpdownloads.SFTPDownloadManager
		deps      *desktop.Deps
		services  *desktop.Services
		host      *desktop.WailsHost
	)
	var appRef atomic.Pointer[application.App]
	var pendingShow atomic.Bool
	var shuttingDown atomic.Bool
	var confirmingClose atomic.Bool

	wailsApp := application.New(application.Options{
		Name:        "Testbench",
		Description: "Testbench SSH, SFTP, RDP and VNC Workbench",
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(distFS),
		},
		Logger: logger,
		Windows: application.WindowsOptions{
			WebviewUserDataPath: cfg.WebViewDir,
			DisabledFeatures:    []string{"msSmartScreenProtection"},
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: singleInstanceID(cfg.DataDir),
			OnSecondInstanceLaunch: func(_ application.SecondInstanceData) {
				if app := appRef.Load(); app != nil {
					if w, ok := app.Window.GetByName("main"); ok {
						w.UnMinimise()
						w.Show()
						w.Focus()
						return
					}
				}
				// The app may still be initializing Core/services before the
				// main window exists; show it once it has been created.
				pendingShow.Store(true)
			},
		},
		MarshalError: desktop.MarshalError,
		ShouldQuit: func() bool {
			return true
		},
		OnShutdown: func() {
			shuttingDown.Store(true)
			if services != nil {
				desktop.StopEventService(services.EventsSvc)
			}
			if downloads != nil {
				downloads.CloseAll()
			}
			if deps != nil && deps.Popout != nil {
				deps.Popout.CloseAll()
			}
			if core != nil {
				core.Close()
			}
		},
	})
	appRef.Store(wailsApp)

	core, err = app.NewCore(context.Background(), app.CoreConfig{
		DBPath:       cfg.DBPath,
		KeyFile:      cfg.KeyFile,
		MasterKeyHex: cfg.MasterKeyHex,
		TempDir:      filepath.Join(cfg.DataDir, "tmp"),
		DetachTTL:    cfg.DetachTTL,
		SFTPIdleTTL:  cfg.SFTPIdleTTL,
	}, logger)
	if err != nil {
		showFatalError("Testbench 啟動失敗", fmt.Sprintf("初始化資料庫或核心服務失敗：%v", err), cfg.LogFile)
		os.Exit(1)
	}
	defer core.Close()

	downloads = sftpdownloads.NewSFTPDownloadManager(core.SFTPMgr, logger)
	deps = &desktop.Deps{
		Store:     core.Store,
		Cipher:    core.Cipher,
		SSH:       core.SSHMgr,
		Sessions:  core.SesMgr,
		LocalTerm: core.LocalTermMgr,
		SFTP:      core.SFTPMgr,
		Transfers: core.TransferMgr,
		Edit:      core.EditMgr,
		RDP:       core.EmbedRDPMgr,
		VNC:       core.VNCMgr,
		Downloads: downloads,
		Logger:    logger,
	}

	host = desktop.NewWailsHost(wailsApp, deps)
	host.RegisterTerminalStream()
	host.RegisterVNCStream()
	host.SetRestartBypass(func() func() {
		shuttingDown.Store(true)
		return func() { shuttingDown.Store(false) }
	})
	deps.Events = host
	deps.SavePathPicker = func(ctx context.Context, defaultName string, isDir bool) (string, bool, error) {
		title, display, pattern := "另存新檔", "所有檔案 (*.*)", "*.*"
		if isDir {
			title, display, pattern = "另存資料夾 ZIP", "ZIP 壓縮檔 (*.zip)", "*.zip"
		}
		path, err := host.PickSaveFile(ctx, title, defaultName, display, pattern)
		return path, path == "", err
	}
	deps.DirectoryPicker = func(ctx context.Context, title string) (string, bool, error) {
		path, err := host.PickDirectory(ctx, title)
		return path, path == "", err
	}

	runtimeConfig := desktop.RuntimeConfig{
		Version:    version.Version,
		DataDir:    cfg.DataDir,
		IsPortable: cfg.IsPortable,
	}
	services = desktop.NewServices(deps, runtimeConfig, host, host)

	for _, svc := range []application.Service{
		application.NewService(services.Runtime),
		application.NewService(services.Auth),
		application.NewService(services.Backup),
		application.NewService(services.Edit),
		application.NewService(services.Popout),
		application.NewService(services.EventsSvc),
		application.NewService(services.Hosts),
		application.NewService(services.Credentials),
		application.NewService(services.Folders),
		application.NewService(services.Desktop),
		application.NewService(services.Settings),
		application.NewService(services.SFTP),
		application.NewService(services.Updater),
		application.NewService(services.RDP),
		application.NewService(services.Sessions),
		application.NewService(services.VNC),
		application.NewService(services.Snippets),
	} {
		wailsApp.RegisterService(svc)
	}

	// Wails v3 updater: GitHub Releases with the existing SHA256SUMS.txt asset.
	if provider, err := github.New(github.Config{
		Repository:    backupRepo,
		ChecksumAsset: "SHA256SUMS.txt",
	}); err != nil {
		logger.Warn("init updater provider", "err", err)
	} else if err := wailsApp.Updater.Init(wailsupdater.Config{
		CurrentVersion: version.Version,
		Providers:      []wailsupdater.Provider{provider},
	}); err != nil {
		logger.Warn("init updater", "err", err)
	}

	popoutBackend := desktop.NewWailsPopoutBackend(wailsApp, deps)
	popoutBackend.SetShutdownCheck(func() bool { return shuttingDown.Load() })
	popoutMgr := popout.NewManagerWithBackend(popoutBackend, core.EmbedRDPMgr, logger)
	deps.Popout = popoutMgr

	mainWindow := wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:                       "main",
		Title:                      "Testbench",
		Width:                      1360,
		Height:                     860,
		MinWidth:                   960,
		MinHeight:                  620,
		Frameless:                  true,
		EnableFileDrop:             true,
		DefaultContextMenuDisabled: true,
		Permissions: map[application.PermissionType]application.Permission{
			application.PermissionClipboardRead: application.PermissionAllow,
		},
		BackgroundColour: application.NewRGB(14, 17, 22),
		Windows: application.WindowsWindow{
			Theme: application.Dark,
		},
	})
	mainWindow.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if shuttingDown.Load() {
			return
		}
		e.Cancel()
		if !confirmingClose.CompareAndSwap(false, true) {
			return
		}
		defer confirmingClose.Store(false)
		if !confirmCloseWithUnsavedEdits(wailsApp, mainWindow, deps) {
			return
		}
		shuttingDown.Store(true)
		go func() {
			if deps.Popout != nil {
				deps.Popout.CloseAll()
			}
			wailsApp.Quit()
		}()
	})
	var mainHWNDInjected atomic.Bool
	injectMainHWND := func(_ *application.WindowEvent) {
		if mainHWNDInjected.Load() {
			return
		}
		if hwnd := mainWindow.NativeWindow(); hwnd != nil {
			core.EmbedRDPMgr.SetMainWindowHWND(uintptr(hwnd))
			mainHWNDInjected.Store(true)
		}
	}
	for _, ev := range []events.WindowEventType{
		events.Common.WindowRuntimeReady,
		events.Common.WindowShow,
		events.Common.WindowDidMove,
	} {
		mainWindow.OnWindowEvent(ev, injectMainHWND)
	}
	mainWindow.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		desktop.EmitSFTFilesDropped(deps, e, mainWindow)
	})
	if pendingShow.Swap(false) {
		mainWindow.Show()
		mainWindow.Focus()
	}

	desktop.StartEventService(wailsApp.Context(), services.EventsSvc)

	if err := wailsApp.Run(); err != nil {
		logger.Error("wails runtime error", "err", err)
		// os.Exit skips defers; release the same resources as OnShutdown.
		desktop.StopEventService(services.EventsSvc)
		downloads.CloseAll()
		if deps.Popout != nil {
			deps.Popout.CloseAll()
		}
		core.Close()
		showFatalError("Testbench 視窗啟動失敗", fmt.Sprintf("無法啟動 WebView2 視窗（請確認系統已安裝 Microsoft Edge WebView2 Runtime）：\n%v", err), cfg.LogFile)
		os.Exit(1)
	}
}

// registerDesktopEvents gives the binding generator the concrete event payload
// type for every topic emitted through EventEnvelope.
func registerDesktopEvents() {
	application.RegisterEvent[desktop.EventEnvelope]("auth")
	application.RegisterEvent[desktop.EventEnvelope]("rdp")
	application.RegisterEvent[desktop.EventEnvelope]("edit")
	application.RegisterEvent[desktop.EventEnvelope]("popout")
	application.RegisterEvent[desktop.EventEnvelope]("updater")
	application.RegisterEvent[desktop.EventEnvelope]("sftp")
	application.RegisterEvent[desktop.EventEnvelope]("snippets")
}

// confirmCloseWithUnsavedEdits blocks on a native Wails confirmation dialog
// when external-edit sessions still have local changes that were not synced.
func confirmCloseWithUnsavedEdits(wailsApp *application.App, mainWindow *application.WebviewWindow, deps *desktop.Deps) bool {
	if wailsApp == nil || deps == nil || deps.Edit == nil {
		return true
	}
	unsaved := 0
	for _, session := range deps.Edit.List() {
		switch session.Status {
		case "pending", "syncing", "conflict", "error":
			unsaved++
		}
	}
	if unsaved == 0 {
		return true
	}
	confirmed := false
	dialog := wailsApp.Dialog.Question().
		SetTitle("未儲存的編輯").
		SetMessage(fmt.Sprintf("尚有 %d 個外部編輯工作階段尚未同步回遠端，確定要結束 Testbench？", unsaved))
	dialog.AddButton("取消").SetAsCancel()
	dialog.AddButton("仍要結束").OnClick(func() { confirmed = true })
	if mainWindow != nil {
		dialog.AttachToWindow(mainWindow)
	}
	dialog.Show()
	return confirmed
}

func setupCrashOutput(dataDir string) func() {
	if dataDir == "" {
		return func() {}
	}
	crashPath := filepath.Join(dataDir, "logs", "crash.log")
	if err := os.MkdirAll(filepath.Dir(crashPath), 0o755); err != nil {
		return func() {}
	}
	f, err := os.OpenFile(crashPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return func() {}
	}
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		_ = f.Close()
		return func() {}
	}
	return func() {
		_ = f.Close()
	}
}

func setupDesktopLogger(logPath string) (*slog.Logger, func()) {
	if logPath == "" {
		return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})), func() {}
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})), func() {}
	}
	if info, err := os.Stat(logPath); err == nil && info.Size() > maxLogFileSize {
		oldPath := logPath + ".old"
		_ = os.Remove(oldPath)
		_ = os.Rename(logPath, oldPath)
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})), func() {}
	}
	return slog.New(slog.NewTextHandler(f, &slog.HandlerOptions{Level: slog.LevelInfo})), func() {
		_ = f.Close()
	}
}

func singleInstanceID(dataDir string) string {
	norm := filepath.Clean(dataDir)
	if abs, err := filepath.Abs(norm); err == nil {
		norm = abs
	}
	sum := sha256.Sum256([]byte("testbench-desktop:" + strings.ToLower(norm)))
	h := hex.EncodeToString(sum[:16])
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}

func showFatalError(title, msg, logPath string) {
	if logPath != "" {
		msg = fmt.Sprintf("%s\n\n日誌檔案：%s", msg, logPath)
	}
	user32 := syscall.NewLazyDLL("user32.dll")
	proc := user32.NewProc("MessageBoxW")
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	msgPtr, err := syscall.UTF16PtrFromString(msg)
	if err != nil {
		return
	}
	const mbOKError = 0x00000010
	_, _, _ = proc.Call(
		0,
		uintptr(unsafe.Pointer(msgPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(mbOKError),
	)
}
