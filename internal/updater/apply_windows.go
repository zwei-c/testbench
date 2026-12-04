//go:build windows

package updater

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/windows"
)

const canSelfUpdatePlatform = true

// LaunchSelfReplace starts the staged executable in --apply-update mode so it waits for
// the current process PID to exit, overwrites targetExePath, and relaunches it.
func LaunchSelfReplace(stagedPath, targetExePath string, currentPID int) error {
	if stagedPath == "" || targetExePath == "" {
		return fmt.Errorf("staged and target executable paths are required")
	}
	if _, err := os.Stat(stagedPath); err != nil {
		return fmt.Errorf("staged update binary missing: %w", err)
	}

	cmd := exec.Command(
		stagedPath,
		"--apply-update",
		"--pid", strconv.Itoa(currentPID),
		"--target", targetExePath,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS,
		HideWindow:    true,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch self-update helper: %w", err)
	}
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
	return nil
}
