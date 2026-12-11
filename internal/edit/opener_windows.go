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
	modShell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = modShell32.NewProc("ShellExecuteExW")

	modRstrtMgr             = windows.NewLazySystemDLL("rstrtmgr.dll")
	procRmStartSession      = modRstrtMgr.NewProc("RmStartSession")
	procRmRegisterResources = modRstrtMgr.NewProc("RmRegisterResources")
	procRmGetList           = modRstrtMgr.NewProc("RmGetList")
	procRmEndSession        = modRstrtMgr.NewProc("RmEndSession")
)

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskNoAsync        = 0x00000100
)

// shellExecuteInfoW mirrors Win32 SHELLEXECUTEINFOW for 64-bit Windows.
type shellExecuteInfoW struct {
	cbSize         uint32
	fMask          uint32
	hwnd           windows.Handle
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       windows.Handle
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      windows.Handle
	dwHotKey       uint32
	hIconOrMonitor windows.Handle
	hProcess       windows.Handle
}

type windowsOpener struct{}

func newPlatformOpener() Opener {
	return windowsOpener{}
}

func (windowsOpener) Open(localPath, editorCmd string) (OpenHandle, error) {
	if strings.ContainsAny(editorCmd, "\r\n\x00") {
		return OpenHandle{}, errors.New("custom editor path contains control characters")
	}

	if custom := strings.TrimSpace(editorCmd); custom != "" {
		exePath, err := validateCustomEditorCmd(custom)
		if err != nil {
			return OpenHandle{}, err
		}
		info, err := os.Stat(exePath)
		if err != nil {
			return OpenHandle{}, fmt.Errorf("stat external editor %q: %w", exePath, err)
		}
		if info.IsDir() {
			return OpenHandle{}, fmt.Errorf("external editor %q is a directory", exePath)
		}
		return startAndWatchEditor(exePath, localPath)
	}

	if isDangerousEditExtension(localPath) {
		return startAndWatchEditor(windowsNotepadPath(), localPath)
	}

	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return OpenHandle{}, err
	}
	filePtr, err := windows.UTF16PtrFromString(localPath)
	if err != nil {
		return OpenHandle{}, err
	}

	sei := shellExecuteInfoW{
		fMask:  seeMaskNoCloseProcess | seeMaskNoAsync,
		lpVerb: verbPtr,
		lpFile: filePtr,
		nShow:  windows.SW_SHOWNORMAL,
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))

	r, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r == 0 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return OpenHandle{}, fmt.Errorf("ShellExecuteExW open failed: %w", callErr)
		}
		return OpenHandle{}, errors.New("ShellExecuteExW open failed")
	}
	if sei.hProcess == 0 || sei.hProcess == windows.InvalidHandle {
		return OpenHandle{}, nil
	}

	exited := make(chan struct{})
	hProc := sei.hProcess
	go func() {
		defer close(exited)
		defer windows.CloseHandle(hProc)
		_, _ = windows.WaitForSingleObject(hProc, windows.INFINITE)
	}()
	return OpenHandle{Exited: exited, WaitGuaranteed: false}, nil
}

func startAndWatchEditor(exePath, localPath string) (OpenHandle, error) {
	args, waitGuaranteed := resolveEditorLaunchArgs(exePath, localPath)
	cmd := exec.Command(exePath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return OpenHandle{}, fmt.Errorf("launch external editor %q: %w", exePath, err)
	}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		_ = cmd.Wait()
	}()
	return OpenHandle{Exited: exited, WaitGuaranteed: waitGuaranteed}, nil
}

// isFileInUse queries Windows Restart Manager to check whether any running process
// currently holds an open handle to localPath.
func isFileInUse(localPath string) (locked bool, supported bool) {
	if err := modRstrtMgr.Load(); err != nil {
		return false, false
	}
	filePtr, err := windows.UTF16PtrFromString(localPath)
	if err != nil {
		return false, false
	}

	var sessionHandle uint32
	var sessionKey [33]uint16 // CCH_RM_SESSION_KEY + 1
	r, _, _ := procRmStartSession.Call(
		uintptr(unsafe.Pointer(&sessionHandle)),
		0,
		uintptr(unsafe.Pointer(&sessionKey[0])),
	)
	if r != 0 {
		return false, false
	}
	defer procRmEndSession.Call(uintptr(sessionHandle))

	files := [1]*uint16{filePtr}
	r, _, _ = procRmRegisterResources.Call(
		uintptr(sessionHandle),
		1,
		uintptr(unsafe.Pointer(&files[0])),
		0,
		0,
		0,
		0,
	)
	if r != 0 {
		return false, false
	}

	type rmUniqueProcess struct {
		ProcessID        uint32
		ProcessStartTime windows.Filetime
	}
	type rmProcessInfo struct {
		Process          rmUniqueProcess
		AppName          [256]uint16
		ServiceShortName [64]uint16
		ApplicationType  uint32
		AppStatus        uint32
		TSSessionID      uint32
		Restartable      int32
	}
	var _ [668]byte = [unsafe.Sizeof(rmProcessInfo{})]byte{}

	var needed uint32
	var count uint32
	var rebootReasons uint32
	r, _, _ = procRmGetList.Call(
		uintptr(sessionHandle),
		uintptr(unsafe.Pointer(&needed)),
		uintptr(unsafe.Pointer(&count)),
		0,
		uintptr(unsafe.Pointer(&rebootReasons)),
	)
	const errMoreData = uintptr(windows.ERROR_MORE_DATA)
	if r == errMoreData {
		if needed == 0 {
			return false, true
		}
		buf := make([]rmProcessInfo, needed)
		count = needed
		r2, _, _ := procRmGetList.Call(
			uintptr(sessionHandle),
			uintptr(unsafe.Pointer(&needed)),
			uintptr(unsafe.Pointer(&count)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&rebootReasons)),
		)
		if r2 == errMoreData {
			return true, true
		}
		if r2 != 0 {
			return false, false
		}
		selfPID := uint32(os.Getpid())
		limit := int(count)
		if limit > len(buf) {
			limit = len(buf)
		}
		for i := 0; i < limit; i++ {
			if buf[i].Process.ProcessID != 0 && buf[i].Process.ProcessID != selfPID {
				return true, true
			}
		}
		return false, true
	}
	if r == 0 {
		return count > 0 || needed > 0, true
	}
	return false, false
}
