//go:build windows

package main

import (
	"log/slog"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	syswin "golang.org/x/sys/windows"
)

const (
	eventSystemForeground    = 0x0003
	eventSystemMinimizeStart = 0x0016
	eventSystemMinimizeEnd   = 0x0017
	winEventOutOfContext     = 0x0000

	wmMove          = 0x0003
	wmSize          = 0x0005
	wmQuit          = 0x0012
	wmTimer         = 0x0113
	wmApp           = 0x8000
	wmMarkMinimized = wmApp + 1

	sizeRestored  = 0
	sizeMaximized = 2
	pmNoRemove    = 0x0000

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoRedraw     = 0x0008
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	swpAsyncWinPos  = 0x4000

	rdwInvalidate  = 0x0001
	rdwAllChildren = 0x0080
	rdwFrame       = 0x0400

	restoreSettleDelayMs = 100
	restoreNudgeDelayMs  = 35
)

var (
	restoreUser32 = syswin.NewLazySystemDLL("user32.dll")

	procEnumWindows              = restoreUser32.NewProc("EnumWindows")
	procGetWindowThreadProcessID = restoreUser32.NewProc("GetWindowThreadProcessId")
	procGetClassNameW            = restoreUser32.NewProc("GetClassNameW")
	procIsIconic                 = restoreUser32.NewProc("IsIconic")
	procIsZoomed                 = restoreUser32.NewProc("IsZoomed")
	procIsWindowVisible          = restoreUser32.NewProc("IsWindowVisible")
	procGetWindowRect            = restoreUser32.NewProc("GetWindowRect")
	procGetClientRect            = restoreUser32.NewProc("GetClientRect")
	procFindWindowExW            = restoreUser32.NewProc("FindWindowExW")
	procSetWindowPos             = restoreUser32.NewProc("SetWindowPos")
	procPostMessageW             = restoreUser32.NewProc("PostMessageW")
	procRedrawWindow             = restoreUser32.NewProc("RedrawWindow")
	procSetWinEventHook          = restoreUser32.NewProc("SetWinEventHook")
	procUnhookWinEvent           = restoreUser32.NewProc("UnhookWinEvent")
	procSetTimer                 = restoreUser32.NewProc("SetTimer")
	procKillTimer                = restoreUser32.NewProc("KillTimer")
	procPeekMessageW             = restoreUser32.NewProc("PeekMessageW")
	procGetMessageW              = restoreUser32.NewProc("GetMessageW")
	procTranslateMessage         = restoreUser32.NewProc("TranslateMessage")
	procDispatchMessageW         = restoreUser32.NewProc("DispatchMessageW")
	procPostThreadMessageW       = restoreUser32.NewProc("PostThreadMessageW")
)

type restorePOINT struct {
	X int32
	Y int32
}

type restoreRECT struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type restoreMSG struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      restorePOINT
}

type pendingWebViewNudge struct {
	wvHwnd  uintptr
	wvW     int32
	wvH     int32
	clientW int32
	clientH int32
}

type restoreGuardLoopState struct {
	mainHwnd      uintptr
	logger        *slog.Logger
	wasMinimized  bool
	activeTimerID uintptr
	timerPhase    int // 0=none, 1=settle, 2=nudgeRestore
	pending       *pendingWebViewNudge
}

type mainWindowRestoreGuard struct {
	mu      sync.Mutex
	tid     uint32
	done    chan struct{}
	stopped atomic.Bool
	logger  *slog.Logger
}

var (
	restoreCallbacksOnce sync.Once
	enumWailsWinProcPtr  uintptr
	restoreWinEventPtr   uintptr

	enumWailsMu        sync.Mutex
	enumWailsTargetPID uint32
	enumWailsFoundHWND uintptr

	restoreGuardsMu sync.Mutex
	restoreGuards   = make(map[uintptr]*restoreGuardLoopState)
)

func initRestoreGuardCallbacks() {
	restoreCallbacksOnce.Do(func() {
		enumWailsWinProcPtr = syswin.NewCallback(enumWailsWindowProc)
		restoreWinEventPtr = syswin.NewCallback(restoreWinEventHookProc)
	})
}

func enumWailsWindowProc(hwnd, _ uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 1
			slog.Default().Error("enum wails window proc panic", "panic", r)
		}
	}()

	var pid uint32
	_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 || pid != enumWailsTargetPID {
		return 1
	}
	var classBuf [64]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&classBuf[0])), uintptr(len(classBuf)))
	if n > 0 && n <= uintptr(len(classBuf)) && syswin.UTF16ToString(classBuf[:n]) == "wailsWindow" {
		enumWailsFoundHWND = hwnd
		return 0
	}
	return 1
}

func findWailsMainWindowHWND() uintptr {
	initRestoreGuardCallbacks()
	enumWailsMu.Lock()
	defer enumWailsMu.Unlock()

	enumWailsTargetPID = uint32(os.Getpid())
	enumWailsFoundHWND = 0
	_, _, _ = procEnumWindows.Call(enumWailsWinProcPtr, 0)
	return enumWailsFoundHWND
}

func findWebViewChildHWND(mainHwnd uintptr) uintptr {
	classPtr, err := syswin.UTF16PtrFromString("Chrome_WidgetWin_0")
	if err != nil {
		return 0
	}
	child, _, _ := procFindWindowExW.Call(mainHwnd, 0, uintptr(unsafe.Pointer(classPtr)), 0)
	return child
}

func restoreWinEventHookProc(_ uintptr, event uint32, hwnd uintptr, idObject, idChild int32, _, _ uint32) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			slog.Default().Error("restore win event hook panic", "event", event, "panic", r)
		}
	}()

	if hwnd == 0 || idObject != 0 || idChild != 0 {
		return 0
	}

	restoreGuardsMu.Lock()
	state := restoreGuards[hwnd]
	restoreGuardsMu.Unlock()
	if state == nil {
		return 0
	}

	switch event {
	case eventSystemMinimizeStart:
		state.onMinimizeStart()
	case eventSystemMinimizeEnd:
		state.onRestored()
	case eventSystemForeground:
		if state.wasMinimized {
			iconic, _, _ := procIsIconic.Call(state.mainHwnd)
			if iconic == 0 {
				state.onRestored()
			}
		}
	}
	return 0
}

func (s *restoreGuardLoopState) cancelTimer() {
	if s.activeTimerID != 0 {
		_, _, _ = procKillTimer.Call(0, s.activeTimerID)
		s.activeTimerID = 0
	}
	s.timerPhase = 0
}

func (s *restoreGuardLoopState) restorePendingNudge(noRedraw bool) {
	if s.pending == nil {
		return
	}
	p := s.pending
	s.pending = nil
	if p.wvHwnd == 0 || p.wvW <= 0 || p.wvH <= 0 {
		return
	}
	iconic, _, _ := procIsIconic.Call(s.mainHwnd)
	if iconic != 0 {
		return
	}
	var curClient restoreRECT
	gotClient, _, _ := procGetClientRect.Call(s.mainHwnd, uintptr(unsafe.Pointer(&curClient)))
	if gotClient == 0 ||
		(curClient.Right-curClient.Left) != p.clientW ||
		(curClient.Bottom-curClient.Top) != p.clientH {
		return
	}
	flags := uintptr(swpNoMove | swpNoZOrder | swpNoActivate | swpAsyncWinPos)
	if noRedraw {
		flags |= swpNoRedraw
	}
	_, _, _ = procSetWindowPos.Call(
		p.wvHwnd,
		0,
		0,
		0,
		uintptr(p.wvW),
		uintptr(p.wvH),
		flags,
	)
}

func (s *restoreGuardLoopState) onMinimizeStart() {
	s.wasMinimized = true
	s.cancelTimer()
	s.restorePendingNudge(true)
}

func (s *restoreGuardLoopState) onRestored() {
	s.wasMinimized = false
	s.cancelTimer()
	s.restorePendingNudge(true)
	tid, _, _ := procSetTimer.Call(0, 0, restoreSettleDelayMs, 0)
	if tid != 0 {
		s.activeTimerID = tid
		s.timerPhase = 1
	}
}

func finalizeMainWindowRefresh(mainHwnd uintptr) {
	var cr restoreRECT
	ok, _, _ := procGetClientRect.Call(mainHwnd, uintptr(unsafe.Pointer(&cr)))
	if ok != 0 {
		cw := cr.Right - cr.Left
		ch := cr.Bottom - cr.Top
		if cw > 0 && ch > 0 {
			sizeType := uintptr(sizeRestored)
			zoomed, _, _ := procIsZoomed.Call(mainHwnd)
			if zoomed != 0 {
				sizeType = sizeMaximized
			}
			lParam := uintptr(uint32(uint16(cw)) | (uint32(uint16(ch)) << 16))
			_, _, _ = procPostMessageW.Call(mainHwnd, wmSize, sizeType, lParam)
		}
	}
	_, _, _ = procPostMessageW.Call(mainHwnd, wmMove, 0, 0)
	// Do not include RDW_ALLCHILDREN: invalidating the embedded WebView2 child
	// forces a full repaint of the page and is visible as flicker on restore.
	_, _, _ = procRedrawWindow.Call(mainHwnd, 0, 0, rdwInvalidate|rdwFrame)
}

func (s *restoreGuardLoopState) handleTimer() {
	phase := s.timerPhase
	s.cancelTimer()

	iconic, _, _ := procIsIconic.Call(s.mainHwnd)
	visible, _, _ := procIsWindowVisible.Call(s.mainHwnd)
	if iconic != 0 || visible == 0 {
		s.restorePendingNudge(true)
		return
	}

	switch phase {
	case 1:
		_, _, _ = procSetWindowPos.Call(
			s.mainHwnd,
			0,
			0,
			0,
			0,
			0,
			swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged|swpAsyncWinPos,
		)
		_, _, _ = procPostMessageW.Call(s.mainHwnd, wmMove, 0, 0)

		var mainClient restoreRECT
		gotClient, _, _ := procGetClientRect.Call(s.mainHwnd, uintptr(unsafe.Pointer(&mainClient)))
		wvHwnd := findWebViewChildHWND(s.mainHwnd)
		if gotClient != 0 && wvHwnd != 0 {
			var wvRect restoreRECT
			gotWV, _, _ := procGetWindowRect.Call(wvHwnd, uintptr(unsafe.Pointer(&wvRect)))
			wvW := wvRect.Right - wvRect.Left
			wvH := wvRect.Bottom - wvRect.Top
			if gotWV != 0 && wvW > 2 && wvH > 2 {
				_, _, _ = procSetWindowPos.Call(
					wvHwnd,
					0,
					0,
					0,
					uintptr(wvW),
					uintptr(wvH-1),
					swpNoMove|swpNoZOrder|swpNoActivate|swpNoRedraw|swpAsyncWinPos,
				)
				s.pending = &pendingWebViewNudge{
					wvHwnd:  wvHwnd,
					wvW:     wvW,
					wvH:     wvH,
					clientW: mainClient.Right - mainClient.Left,
					clientH: mainClient.Bottom - mainClient.Top,
				}
				tid, _, _ := procSetTimer.Call(0, 0, restoreNudgeDelayMs, 0)
				if tid != 0 {
					s.activeTimerID = tid
					s.timerPhase = 2
					return
				}
				s.restorePendingNudge(false)
			}
		}
		finalizeMainWindowRefresh(s.mainHwnd)

	case 2:
		if s.pending != nil {
			p := s.pending
			s.pending = nil
			var curClient restoreRECT
			gotClient, _, _ := procGetClientRect.Call(s.mainHwnd, uintptr(unsafe.Pointer(&curClient)))
			if gotClient != 0 &&
				(curClient.Right-curClient.Left) == p.clientW &&
				(curClient.Bottom-curClient.Top) == p.clientH &&
				p.wvHwnd != 0 && p.wvW > 0 && p.wvH > 0 {
				_, _, _ = procSetWindowPos.Call(
					p.wvHwnd,
					0,
					0,
					0,
					uintptr(p.wvW),
					uintptr(p.wvH),
					swpNoMove|swpNoZOrder|swpNoActivate|swpAsyncWinPos,
				)
			}
		}
		finalizeMainWindowRefresh(s.mainHwnd)
	}
}

func startMainWindowRestoreGuard(logger *slog.Logger) *mainWindowRestoreGuard {
	initRestoreGuardCallbacks()
	g := &mainWindowRestoreGuard{
		done:   make(chan struct{}),
		logger: logger,
	}
	go g.run()
	return g
}

func (g *mainWindowRestoreGuard) run() {
	defer close(g.done)

	var mainHwnd uintptr
	deadline := time.Now().Add(3 * time.Second)
	for !g.stopped.Load() {
		mainHwnd = findWailsMainWindowHWND()
		if mainHwnd != 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if g.stopped.Load() || mainHwnd == 0 {
		if g.logger != nil && !g.stopped.Load() {
			g.logger.Warn("main window hwnd not found for restore guard")
		}
		return
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var msg restoreMSG
	// Ensure message queue exists on this OS thread before exposing tid.
	_, _, _ = procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmNoRemove)

	tid := syswin.GetCurrentThreadId()
	g.mu.Lock()
	if g.stopped.Load() {
		g.mu.Unlock()
		return
	}
	g.tid = tid
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		g.tid = 0
		g.mu.Unlock()
	}()

	state := &restoreGuardLoopState{
		mainHwnd: mainHwnd,
		logger:   g.logger,
	}

	restoreGuardsMu.Lock()
	restoreGuards[mainHwnd] = state
	restoreGuardsMu.Unlock()
	defer func() {
		state.cancelTimer()
		state.restorePendingNudge(true)
		restoreGuardsMu.Lock()
		if cur, ok := restoreGuards[mainHwnd]; ok && cur == state {
			delete(restoreGuards, mainHwnd)
		}
		restoreGuardsMu.Unlock()
	}()

	pid := uint32(os.Getpid())
	mainTid, _, _ := procGetWindowThreadProcessID.Call(mainHwnd, 0)
	hookMin, _, hookMinErr := procSetWinEventHook.Call(
		eventSystemMinimizeStart,
		eventSystemMinimizeEnd,
		0,
		restoreWinEventPtr,
		uintptr(pid),
		mainTid,
		winEventOutOfContext,
	)
	if hookMin == 0 && g.logger != nil {
		g.logger.Warn("failed to install minimize win event hook", "err", hookMinErr)
	} else if hookMin != 0 {
		defer procUnhookWinEvent.Call(hookMin)
	}

	hookFg, _, hookFgErr := procSetWinEventHook.Call(
		eventSystemForeground,
		eventSystemForeground,
		0,
		restoreWinEventPtr,
		uintptr(pid),
		0,
		winEventOutOfContext,
	)
	if hookFg == 0 && g.logger != nil {
		g.logger.Warn("failed to install foreground win event hook", "err", hookFgErr)
	} else if hookFg != 0 {
		defer procUnhookWinEvent.Call(hookFg)
	}

	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if msg.Message == wmMarkMinimized {
			state.onMinimizeStart()
			continue
		}
		if msg.Message == wmTimer && msg.Hwnd == 0 && state.activeTimerID != 0 && msg.WParam == state.activeTimerID {
			state.handleTimer()
			continue
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (g *mainWindowRestoreGuard) MarkMinimized() {
	if g == nil || g.stopped.Load() {
		return
	}
	g.mu.Lock()
	tid := g.tid
	g.mu.Unlock()
	if tid != 0 {
		_, _, _ = procPostThreadMessageW.Call(uintptr(tid), wmMarkMinimized, 0, 0)
	}
}

func (g *mainWindowRestoreGuard) Stop() {
	if g == nil {
		return
	}
	g.stopped.Store(true)
	g.mu.Lock()
	tid := g.tid
	done := g.done
	g.mu.Unlock()

	if tid != 0 {
		_, _, _ = procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(500 * time.Millisecond):
		}
	}
}
