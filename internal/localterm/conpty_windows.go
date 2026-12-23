//go:build windows

package localterm

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procUpdateProcThreadAttribute = windows.NewLazySystemDLL("kernel32.dll").NewProc("UpdateProcThreadAttribute")

func startLocalShell(spec shellSpec, cols, rows int) (shellProcess, error) {
	var inRead, inWrite, outRead, outWrite windows.Handle
	if err := windows.CreatePipe(&inRead, &inWrite, nil, 0); err != nil {
		return nil, fmt.Errorf("create ConPTY input pipe: %w", err)
	}
	if err := windows.CreatePipe(&outRead, &outWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		return nil, fmt.Errorf("create ConPTY output pipe: %w", err)
	}
	closePipes := func() {
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		_ = windows.CloseHandle(outWrite)
	}

	var hPC windows.Handle
	size := windows.Coord{X: int16(clampDimension(cols)), Y: int16(clampDimension(rows))}
	if err := windows.CreatePseudoConsole(size, inRead, outWrite, 0, &hPC); err != nil {
		closePipes()
		return nil, fmt.Errorf("CreatePseudoConsole: %w", err)
	}
	cleanupPseudo := func() {
		// Close the parent's pipe ends first so conhost is not blocked writing
		// into an unread output pipe before ClosePseudoConsole waits on it.
		_ = windows.CloseHandle(inWrite)
		_ = windows.CloseHandle(outRead)
		windows.ClosePseudoConsole(hPC)
		_ = windows.CloseHandle(inRead)
		_ = windows.CloseHandle(outWrite)
	}

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		cleanupPseudo()
		return nil, fmt.Errorf("allocate process attribute list: %w", err)
	}
	defer attrs.Delete()
	// PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE expects the HPCON value itself as
	// lpValue (PVOID), not a pointer to the variable. Calling the Win32 API
	// directly passes the handle as a uintptr and keeps go vet's unsafeptr
	// analyzer satisfied (the x/sys Update helper requires uintptr ->
	// unsafe.Pointer, which vet flags).
	attrList := attrs.List()
	if ok, _, callErr := procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(attrList)),
		0,
		windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE,
		uintptr(hPC),
		unsafe.Sizeof(hPC),
		0,
		0,
	); ok == 0 {
		cleanupPseudo()
		return nil, fmt.Errorf("set pseudoconsole attribute: %w", callErr)
	}

	siEx := windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb: uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
		},
		ProcThreadAttributeList: attrs.List(),
	}
	appName, err := windows.UTF16PtrFromString(spec.Path)
	if err != nil {
		cleanupPseudo()
		return nil, fmt.Errorf("encode shell path: %w", err)
	}
	commandLine, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{spec.Path}, spec.Args...)))
	if err != nil {
		cleanupPseudo()
		return nil, fmt.Errorf("encode shell command line: %w", err)
	}
	var cwdPtr *uint16
	if cwd := shellWorkingDir(); cwd != "" {
		if ptr, cwdErr := windows.UTF16PtrFromString(cwd); cwdErr == nil {
			cwdPtr = ptr
		}
	}

	var pi windows.ProcessInformation
	err = windows.CreateProcess(
		appName,
		commandLine,
		nil,
		nil,
		false,
		windows.EXTENDED_STARTUPINFO_PRESENT,
		nil,
		cwdPtr,
		&siEx.StartupInfo,
		&pi,
	)
	if err != nil {
		cleanupPseudo()
		return nil, fmt.Errorf("CreateProcess %s: %w", spec.Path, err)
	}

	// The pseudoconsole keeps its own references to these ends; release the
	// parent's copies only after CreateProcess succeeded.
	_ = windows.CloseHandle(inRead)
	_ = windows.CloseHandle(outWrite)
	_ = windows.CloseHandle(pi.Thread)

	return &conptyProcess{
		hPC:      hPC,
		inWrite:  inWrite,
		outRead:  outRead,
		hProcess: pi.Process,
	}, nil
}

type conptyProcess struct {
	// Separate locks keep blocking WriteFile from blocking CloseConsole,
	// Terminate or Wait. hPC is protected by pcMu, inWrite by inMu and hProcess
	// by procMu. outRead is owned by the reader goroutine (closed by Read on
	// EOF/error), so CloseHandle never races with ReadFile.
	pcMu   sync.RWMutex
	inMu   sync.RWMutex
	procMu sync.RWMutex

	hPC      windows.Handle
	inWrite  windows.Handle
	hProcess windows.Handle
	outRead  windows.Handle

	closeInputOnce  sync.Once
	closeOutputOnce sync.Once
}

func (p *conptyProcess) Read(buf []byte) (int, error) {
	var n uint32
	err := windows.ReadFile(p.outRead, buf, &n, nil)
	if err != nil {
		p.closeOutput()
		if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) || errors.Is(err, windows.ERROR_INVALID_HANDLE) {
			return int(n), io.EOF
		}
		return int(n), err
	}
	if n == 0 {
		p.closeOutput()
		return 0, io.EOF
	}
	return int(n), nil
}

func (p *conptyProcess) Write(data []byte) (int, error) {
	written := 0
	for written < len(data) {
		p.inMu.RLock()
		h := p.inWrite
		if h == 0 {
			p.inMu.RUnlock()
			return written, errors.New("pseudoconsole input closed")
		}
		var n uint32
		err := windows.WriteFile(h, data[written:], &n, nil)
		p.inMu.RUnlock()
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
		written += int(n)
	}
	return written, nil
}

func (p *conptyProcess) Resize(cols, rows int) error {
	size := windows.Coord{X: int16(clampDimension(cols)), Y: int16(clampDimension(rows))}
	p.pcMu.RLock()
	defer p.pcMu.RUnlock()
	if p.hPC == 0 {
		return errors.New("pseudoconsole closed")
	}
	return windows.ResizePseudoConsole(p.hPC, size)
}

func (p *conptyProcess) CloseConsole() {
	p.pcMu.Lock()
	h := p.hPC
	p.hPC = 0
	p.pcMu.Unlock()
	if h == 0 {
		return
	}
	// ClosePseudoConsole can block for several seconds while conhost and child
	// processes exit (and longer if a child ignores CTRL_CLOSE_EVENT). Never
	// call it synchronously on the session close path; the 2s Terminate
	// watchdog in Session.Close unblocks stuck teardown.
	go windows.ClosePseudoConsole(h)
}

func (p *conptyProcess) closeInput() {
	p.closeInputOnce.Do(func() {
		p.inMu.Lock()
		h := p.inWrite
		p.inWrite = 0
		p.inMu.Unlock()
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
	})
}

func (p *conptyProcess) Terminate() error {
	p.procMu.RLock()
	defer p.procMu.RUnlock()
	if p.hProcess == 0 {
		return nil
	}
	return windows.TerminateProcess(p.hProcess, 1)
}

func (p *conptyProcess) Wait() error {
	// Only Wait closes hProcess; Terminate coordinates through procMu.
	p.procMu.RLock()
	h := p.hProcess
	p.procMu.RUnlock()
	if h == 0 {
		return nil
	}
	if _, err := windows.WaitForSingleObject(h, windows.INFINITE); err != nil {
		p.procMu.Lock()
		if p.hProcess == h {
			_ = windows.CloseHandle(h)
			p.hProcess = 0
		}
		p.procMu.Unlock()
		return err
	}
	var code uint32
	codeErr := windows.GetExitCodeProcess(h, &code)

	p.procMu.Lock()
	if p.hProcess == h {
		_ = windows.CloseHandle(h)
		p.hProcess = 0
	}
	p.procMu.Unlock()
	if codeErr != nil {
		return codeErr
	}
	if code == 0 {
		return nil
	}
	return &ExitError{Code: int(code)}
}

func (p *conptyProcess) closeOutput() {
	p.closeOutputOnce.Do(func() {
		_ = windows.CloseHandle(p.outRead)
	})
}

func (p *conptyProcess) Close() error {
	p.CloseConsole()
	p.closeInput()
	// The reader goroutine closes outRead after observing EOF; ClosePseudoConsole
	// above tears down the pseudoconsole so its blocked ReadFile wakes up.
	return nil
}

// Abort releases every handle without waiting for reader/wait goroutines. It is
// only used when the session never started (manager closed during spawn).
func (p *conptyProcess) Abort() {
	// No reader/writer goroutines exist yet. Terminate and close the parent pipe
	// ends first so conhost cannot block writing into an unread output pipe
	// before ClosePseudoConsole waits on it.
	p.pcMu.Lock()
	h := p.hPC
	p.hPC = 0
	p.pcMu.Unlock()
	p.procMu.Lock()
	if p.hProcess != 0 {
		_ = windows.TerminateProcess(p.hProcess, 1)
		_ = windows.CloseHandle(p.hProcess)
		p.hProcess = 0
	}
	p.procMu.Unlock()
	p.closeInput()
	p.closeOutput()
	if h != 0 {
		windows.ClosePseudoConsole(h)
	}
}

func clampDimension(value int) int {
	if value < 1 {
		return 1
	}
	if value > 1000 {
		return 1000
	}
	return value
}
