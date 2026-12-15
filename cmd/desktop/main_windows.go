//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	wailsrt "github.com/wailsapp/wails/v2/pkg/runtime"

	"testbench/internal/app"
	"testbench/internal/config"
	"testbench/internal/edit"
	"testbench/internal/popout"
	"testbench/internal/server"
	"testbench/internal/updater"
	"testbench/internal/version"
	"testbench/web"
)

const (
	maxLogFileSize = 5 * 1024 * 1024
)

func main() {
	handled, cleanupPath, remainingArgs, updErr := handleUpdaterCLIArgs(os.Args[1:])
	if handled {
		if updErr != nil {
			showFatalError("Testbench 自動更新失敗", fmt.Sprintf("套用更新時發生錯誤：\n%v", updErr), "")
			os.Exit(1)
		}
		return
	}

	exePath, err := os.Executable()
	exeDir := "."
	if err == nil && exePath != "" {
		exeDir = filepath.Dir(exePath)
	}
	scheduleCleanupStaleFiles(exePath, cleanupPath)

	cfg, err := config.LoadDesktopWithArgs(exeDir, remainingArgs)
	if err != nil {
		showFatalError("Testbench 設定錯誤", fmt.Sprintf("無法載入設定：%v", err), "")
		os.Exit(1)
	}

	distFS, err := fs.Sub(web.DistFS, "dist")
	if err != nil {
		showFatalError("Testbench 啟動失敗", fmt.Sprintf("找不到內嵌前端資源：%v", err), cfg.LogFile)
		os.Exit(1)
	}

	desktopApp := newDesktopApp(cfg, version.Version)

	var (
		stateMu          sync.Mutex
		logger           *slog.Logger
		closeLog         = func() {}
		closeCrash       = func() {}
		core             *app.Core
		popoutMgr        *popout.Manager
		restoreGuard     *mainWindowRestoreGuard
		httpServer       *http.Server
		cancelServerBase context.CancelFunc
		shutdownOnce     sync.Once
		updatingQuit     atomic.Bool
	)

	shutdownRuntime := func() {
		shutdownOnce.Do(func() {
			stateMu.Lock()
			l := logger
			pm := popoutMgr
			rg := restoreGuard
			cs := cancelServerBase
			hs := httpServer
			c := core
			cl := closeLog
			cc := closeCrash
			stateMu.Unlock()

			if l != nil {
				l.Info("shutting down testbench desktop")
			}
			if rg != nil {
				rg.Stop()
			}
			if pm != nil {
				pm.CloseAll()
			}
			if cs != nil {
				cs()
			}
			if hs != nil {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := hs.Shutdown(shutdownCtx); err != nil {
					if l != nil {
						l.Warn("graceful loopback shutdown failed", "err", err)
					}
					_ = hs.Close()
				}
			}
			if c != nil {
				c.Close()
			}
			cl()
			cc()
		})
	}
	defer shutdownRuntime()

	runErr := wails.Run(&options.App{
		Title:            "Testbench",
		Width:            1360,
		Height:           860,
		MinWidth:         960,
		MinHeight:        620,
		Frameless:        true,
		BackgroundColour: &options.RGBA{R: 14, G: 17, B: 22, A: 255},
		AssetServer: &assetserver.Options{
			Assets: distFS,
		},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: singleInstanceID(cfg.DataDir),
			OnSecondInstanceLaunch: func(_ options.SecondInstanceData) {
				ctx, ok := desktopApp.context()
				if !ok {
					return
				}
				wailsrt.WindowUnminimise(ctx)
				wailsrt.WindowShow(ctx)
			},
		},
		Windows: &windows.Options{
			Theme:                windows.Dark,
			WebviewIsTransparent: false,
			WebviewUserDataPath:  cfg.WebViewDir,
		},
		OnStartup: func(ctx context.Context) {
			l, cl := setupDesktopLogger(cfg.LogFile)
			slog.SetDefault(l)
			cc := setupCrashOutput(cfg.DataDir)

			stateMu.Lock()
			logger = l
			closeLog = cl
			closeCrash = cc
			stateMu.Unlock()

			failStartup := func(msg string, err error) {
				l.Error(msg, "err", err)
				showFatalError("Testbench 啟動失敗", fmt.Sprintf("%s：%v", msg, err), cfg.LogFile)
				shutdownRuntime()
				os.Exit(1)
			}

			sessionToken, err := generateRandomToken(32)
			if err != nil {
				failStartup("無法建立安全權杖", err)
			}

			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				failStartup("無法啟動本機連接埠", err)
			}
			apiBaseURL := "http://" + ln.Addr().String()

			c, err := app.NewCore(context.Background(), app.CoreConfig{
				DBPath:       cfg.DBPath,
				KeyFile:      cfg.KeyFile,
				MasterKeyHex: cfg.MasterKeyHex,
				TempDir:      filepath.Join(cfg.DataDir, "tmp"),
				DetachTTL:    cfg.DetachTTL,
				SFTPIdleTTL:  cfg.SFTPIdleTTL,
				UpdaterConfig: updater.Config{
					CurrentVersion: version.Version,
					ExePath:        exePath,
					ApplyHook: func(_ context.Context, stagedPath, targetExePath string) error {
						if err := updater.LaunchSelfReplace(stagedPath, targetExePath, os.Getpid()); err != nil {
							return err
						}
						updatingQuit.Store(true)
						// Allow the loopback HTTP response to flush before terminating the Wails event loop.
						time.AfterFunc(150*time.Millisecond, func() {
							if wctx, ok := desktopApp.context(); ok {
								wailsrt.Quit(wctx)
							}
						})
						return nil
					},
				},
				ServerOptions: server.Options{
					AuthToken: sessionToken,
					AllowedOrigins: []string{
						"http://wails.localhost",
						"https://wails.localhost",
						"wails://wails.localhost",
						apiBaseURL,
					},
					ExtraWSOriginPatterns: []string{
						"wails.localhost",
						"wails.localhost:*",
					},
					StaticFS: distFS,
				},
			}, l)
			if err != nil {
				_ = ln.Close()
				failStartup("初始化資料庫或核心服務失敗", err)
			}

			pm := popout.NewManager(c.EmbedRDPMgr, popout.RuntimeInjectConfig{
				APIBaseURL: apiBaseURL,
				Token:      sessionToken,
				DataDir:    cfg.DataDir,
				IsPortable: cfg.IsPortable,
				Version:    version.Version,
				WebViewDir: cfg.WebViewDir,
			}, l)
			c.Server.SetPopoutManager(pm)

			serverBaseCtx, cancelBase := context.WithCancel(context.Background())
			hs := &http.Server{
				Handler:           c.Server.Handler(),
				ReadHeaderTimeout: 10 * time.Second,
				BaseContext: func(net.Listener) context.Context {
					return serverBaseCtx
				},
			}

			rg := startMainWindowRestoreGuard(l)

			stateMu.Lock()
			core = c
			popoutMgr = pm
			restoreGuard = rg
			httpServer = hs
			cancelServerBase = cancelBase
			stateMu.Unlock()

			desktopApp.setRuntime(ctx, c, apiBaseURL, sessionToken)
			desktopApp.setRestoreGuard(rg)
			saveDialogSem := make(chan struct{}, 1)
			c.Server.SetSaveFilePicker(func(pickerCtx context.Context, defaultName string, isDir bool) (string, bool, error) {
				select {
				case saveDialogSem <- struct{}{}:
					defer func() { <-saveDialogSem }()
				case <-pickerCtx.Done():
					return "", false, pickerCtx.Err()
				}
				if err := pickerCtx.Err(); err != nil {
					return "", false, err
				}
				wCtx, ok := desktopApp.context()
				if !ok {
					return "", false, errors.New("desktop runtime not ready")
				}
				opts := wailsrt.SaveDialogOptions{
					Title:           "另存新檔",
					DefaultFilename: defaultName,
				}
				if isDir {
					opts.Title = "另存資料夾 ZIP"
					opts.Filters = []wailsrt.FileFilter{
						{DisplayName: "ZIP 壓縮檔 (*.zip)", Pattern: "*.zip"},
					}
				}
				selected, err := wailsrt.SaveFileDialog(wCtx, opts)
				if err != nil {
					return "", false, err
				}
				// The native dialog is blocking and does not observe pickerCtx; re-check
				// after it returns so a cancelled request (WebView reload/abort) cannot
				// mint an orphan save token.
				if err := pickerCtx.Err(); err != nil {
					return "", false, err
				}
				if selected == "" {
					return "", true, nil
				}
				return selected, false, nil
			})
			c.Server.SetDirectoryPicker(func(pickerCtx context.Context, title string) (string, bool, error) {
				select {
				case saveDialogSem <- struct{}{}:
					defer func() { <-saveDialogSem }()
				case <-pickerCtx.Done():
					return "", false, pickerCtx.Err()
				}
				if err := pickerCtx.Err(); err != nil {
					return "", false, err
				}
				wCtx, ok := desktopApp.context()
				if !ok {
					return "", false, errors.New("desktop runtime not ready")
				}
				selected, err := wailsrt.OpenDirectoryDialog(wCtx, wailsrt.OpenDialogOptions{
					Title: title,
				})
				if err != nil {
					return "", false, err
				}
				// The native dialog is blocking and does not observe pickerCtx; re-check
				// after it returns so a cancelled request (WebView reload/abort) cannot
				// mint an orphan save-dir token.
				if err := pickerCtx.Err(); err != nil {
					return "", false, err
				}
				if selected == "" {
					return "", true, nil
				}
				return selected, false, nil
			})

			go func() {
				l.Info("desktop loopback server listening", "addr", apiBaseURL, "data_dir", cfg.DataDir, "portable", cfg.IsPortable, "version", version.Version)
				if serveErr := hs.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
					l.Error("desktop loopback server error", "err", serveErr)
				}
			}()
		},
		OnBeforeClose: func(ctx context.Context) bool {
			if updatingQuit.Load() {
				return false
			}
			stateMu.Lock()
			c := core
			l := logger
			stateMu.Unlock()
			if c == nil || c.EditMgr == nil {
				return false
			}
			var unsavedCount int
			for _, s := range c.EditMgr.List() {
				switch s.Status {
				case edit.StatusPending, edit.StatusSyncing, edit.StatusConflict, edit.StatusError:
					unsavedCount++
				}
			}
			if unsavedCount == 0 {
				return false
			}
			res, dialogErr := wailsrt.MessageDialog(ctx, wailsrt.MessageDialogOptions{
				Type:          wailsrt.QuestionDialog,
				Title:         "尚有未上傳的外部編輯變更",
				Message:       fmt.Sprintf("目前有 %d 個外部編輯工作階段尚未同步或發生錯誤，確定要放棄未上傳的變更並結束 Testbench 嗎？", unsavedCount),
				DefaultButton: "No",
			})
			if dialogErr != nil {
				if l != nil {
					l.Warn("confirm before close dialog failed", "err", dialogErr)
				}
				return true
			}
			return res != "Yes"
		},
		OnShutdown: func(_ context.Context) {
			shutdownRuntime()
		},
		Bind: []interface{}{
			desktopApp,
		},
	})
	if runErr != nil {
		stateMu.Lock()
		l := logger
		stateMu.Unlock()
		if l != nil {
			l.Error("wails runtime error", "err", runErr)
		}
		shutdownRuntime()
		showFatalError("Testbench 視窗啟動失敗", fmt.Sprintf("無法啟動 WebView2 視窗（請確認系統已安裝 Microsoft Edge WebView2 Runtime）：\n%v", runErr), cfg.LogFile)
		os.Exit(1)
	}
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

func generateRandomToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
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
