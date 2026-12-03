//go:build windows

package edit

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modShell32        = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW = modShell32.NewProc("ShellExecuteW")
)

type windowsOpener struct{}

func newPlatformOpener() Opener {
	return windowsOpener{}
}

func (windowsOpener) Open(localPath, editorCmd string) error {
	if strings.ContainsAny(editorCmd, "\r\n\x00") {
		return errors.New("custom editor path contains control characters")
	}

	if custom := strings.TrimSpace(editorCmd); custom != "" {
		exePath, err := validateCustomEditorCmd(custom)
		if err != nil {
			return err
		}
		info, err := os.Stat(exePath)
		if err != nil {
			return fmt.Errorf("stat external editor %q: %w", exePath, err)
		}
		if info.IsDir() {
			return fmt.Errorf("external editor %q is a directory", exePath)
		}
		return startAndReapEditor(exePath, localPath)
	}

	if isDangerousEditExtension(localPath) {
		return startAndReapEditor(windowsNotepadPath(), localPath)
	}

	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	filePtr, err := windows.UTF16PtrFromString(localPath)
	if err != nil {
		return err
	}
	r, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(filePtr)),
		0,
		0,
		uintptr(windows.SW_SHOWNORMAL),
	)
	if r <= 32 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return fmt.Errorf("ShellExecuteW open failed (code %d): %w", r, callErr)
		}
		return fmt.Errorf("ShellExecuteW open failed (code %d)", r)
	}
	return nil
}

func startAndReapEditor(exePath, localPath string) error {
	cmd := exec.Command(exePath, localPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch external editor %q: %w", exePath, err)
	}
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}
