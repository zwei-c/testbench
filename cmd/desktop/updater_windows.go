//go:build windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// handleUpdaterCLIArgs processes internal updater CLI modes before normal desktop startup.
// When handled == true, main must exit without starting Wails or SingleInstanceLock.
func handleUpdaterCLIArgs(args []string) (handled bool, cleanupPath string, remaining []string, err error) {
	isApplyMode := false
	for _, arg := range args {
		if arg == "--apply-update" || arg == "-apply-update" {
			isApplyMode = true
			break
		}
	}

	if isApplyMode {
		var (
			applyFlag bool
			pid       int
			target    string
		)
		fs := flag.NewFlagSet("testbench-updater", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.BoolVar(&applyFlag, "apply-update", false, "")
		fs.IntVar(&pid, "pid", 0, "")
		fs.StringVar(&target, "target", "", "")
		if parseErr := fs.Parse(args); parseErr != nil {
			return true, "", nil, fmt.Errorf("解析更新參數失敗：%w", parseErr)
		}
		if err := applyUpdateAsHelper(pid, target); err != nil {
			return true, "", nil, err
		}
		return true, "", nil, nil
	}

	cleanupPath, remaining = stripCleanupUpdaterFlag(args)
	return false, cleanupPath, remaining, nil
}

func stripCleanupUpdaterFlag(args []string) (string, []string) {
	var cleanupPath string
	remaining := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--cleanup-updater" || arg == "-cleanup-updater" {
			if i+1 < len(args) {
				cleanupPath = args[i+1]
				i++
			}
			continue
		}
		if v, ok := strings.CutPrefix(arg, "--cleanup-updater="); ok {
			cleanupPath = v
			continue
		}
		if v, ok := strings.CutPrefix(arg, "-cleanup-updater="); ok {
			cleanupPath = v
			continue
		}
		remaining = append(remaining, arg)
	}
	return cleanupPath, remaining
}

func applyUpdateAsHelper(oldPID int, targetExePath string) error {
	targetExePath = filepath.Clean(strings.TrimSpace(targetExePath))
	if targetExePath == "" {
		return errors.New("缺少目標執行檔路徑")
	}

	selfPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("無法取得目前更新檔路徑：%w", err)
	}
	selfPath = filepath.Clean(selfPath)
	if strings.EqualFold(selfPath, targetExePath) {
		return errors.New("更新檔來源與目標路徑不可相同")
	}

	if oldPID > 0 {
		waitForProcessExit(oldPID, 30*time.Second)
	}

	tmpPath, err := copyExecutableToTemp(selfPath, filepath.Dir(targetExePath))
	if err != nil {
		return err
	}

	var replaceErr error
	for attempt := 0; attempt < 25; attempt++ {
		replaceErr = os.Rename(tmpPath, targetExePath)
		if replaceErr == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if replaceErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("無法替換目標執行檔（請確認舊程式已關閉且目錄可寫入）：%w", replaceErr)
	}

	cmd := exec.Command(targetExePath, "--cleanup-updater", selfPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("已覆寫新版執行檔，但重新啟動失敗：%w", err)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}

func waitForProcessExit(pid int, timeout time.Duration) {
	if pid <= 0 {
		return
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// Process already exited or handle unavailable; fall back to brief settle delay.
		time.Sleep(300 * time.Millisecond)
		return
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	ms := uint32(timeout.Milliseconds())
	_, _ = windows.WaitForSingleObject(handle, ms)
}

func copyExecutableToTemp(srcPath, targetDir string) (string, error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return "", fmt.Errorf("無法讀取已下載的更新檔：%w", err)
	}
	defer in.Close()

	out, err := os.CreateTemp(targetDir, ".testbench-apply-*.tmp")
	if err != nil {
		return "", fmt.Errorf("無法於目標目錄建立暫存檔：%w", err)
	}
	tmpPath := out.Name()

	cleanup := true
	defer func() {
		if cleanup {
			_ = out.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(out, in); err != nil {
		return "", fmt.Errorf("複製更新檔失敗：%w", err)
	}
	if err := out.Sync(); err != nil {
		return "", fmt.Errorf("寫入更新檔同步失敗：%w", err)
	}
	if err := out.Close(); err != nil {
		return "", fmt.Errorf("關閉暫存更新檔失敗：%w", err)
	}
	cleanup = false
	return tmpPath, nil
}

func scheduleCleanupStaleFiles(exePath, cleanupPath string) {
	go func() {
		for attempt := 0; attempt < 20; attempt++ {
			if cleanupPath != "" {
				if err := os.Remove(cleanupPath); err == nil || os.IsNotExist(err) {
					cleanupPath = ""
				}
			}
			if exePath != "" {
				for _, suffix := range []string{".new", ".new.part", ".old"} {
					p := exePath + suffix
					if p != cleanupPath {
						_ = os.Remove(p)
					}
				}
			}
			if cleanupPath == "" {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
	}()
}
