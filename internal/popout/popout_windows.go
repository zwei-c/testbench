//go:build windows

package popout

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"

	"testbench/internal/rdp"
	"testbench/internal/store"
)

const (
	popoutWindowClass = "TestbenchNativePopoutWindow"

	wsOverlapped       = 0x00000000
	wsCaption          = 0x00C00000
	wsSysMenu          = 0x00080000
	wsThickFrame       = 0x00040000
	wsMinimizeBox      = 0x00020000
	wsMaximizeBox      = 0x00010000
	wsClipChildren     = 0x02000000
	wsOverlappedWindow = wsOverlapped | wsCaption | wsSysMenu | wsThickFrame | wsMinimizeBox | wsMaximizeBox

	cwUseDefault = ^uintptr(0x7FFFFFFF) // int32(-2147483648)

	swHide    = 0
	swShow    = 5
	swRestore = 9

	wmDestroy       = 0x0002
	wmMove          = 0x0003
	wmSize          = 0x0005
	wmSetFocus      = 0x0007
	wmClose         = 0x0010
	wmGetMinMaxInfo = 0x0024
	wmTimer         = 0x0113
	wmDpiChanged    = 0x02E0
	wmApp           = 0x8000
	wmFinishClose   = wmApp + 2

	sizeRestored  = 0
	sizeMinimized = 1
	sizeMaximized = 2

	popoutRestoreTimerID  = 1
	popoutRestoreSettleMs = 100
	popoutRestoreNudgeMs  = 35

	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010

	rdwInvalidate  = 0x0001
	rdwAllChildren = 0x0080
	rdwFrame       = 0x0400

	dwmwaUseImmersiveDarkMode   = 20
	dwmwaUseImmersiveDarkMode19 = 19

	defaultPopoutWidth  = 1160
	defaultPopoutHeight = 740
	minPopoutWidth      = 640
	minPopoutHeight     = 480

	gaRoot                  = 2
	monitorDefaultToNearest = 2
	vkEscape                = 0x1B
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procOleInitialize   = ole32.NewProc("OleInitialize")
	procOleUninitialize = ole32.NewProc("OleUninitialize")

	procRegisterClassExW      = user32.NewProc("RegisterClassExW")
	procCreateWindowExW       = user32.NewProc("CreateWindowExW")
	procDestroyWindow         = user32.NewProc("DestroyWindow")
	procShowWindow            = user32.NewProc("ShowWindow")
	procUpdateWindow          = user32.NewProc("UpdateWindow")
	procSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	procSetWindowTextW        = user32.NewProc("SetWindowTextW")
	procIsIconic              = user32.NewProc("IsIconic")
	procGetCursorPos          = user32.NewProc("GetCursorPos")
	procWindowFromPoint       = user32.NewProc("WindowFromPoint")
	procGetAncestor           = user32.NewProc("GetAncestor")
	procGetClassNameW         = user32.NewProc("GetClassNameW")
	procGetWindowThreadProcId = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowRect         = user32.NewProc("GetWindowRect")
	procGetClientRect         = user32.NewProc("GetClientRect")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
	procRedrawWindow          = user32.NewProc("RedrawWindow")
	procSetTimer              = user32.NewProc("SetTimer")
	procKillTimer             = user32.NewProc("KillTimer")
	procMonitorFromPoint      = user32.NewProc("MonitorFromPoint")
	procGetMonitorInfoW       = user32.NewProc("GetMonitorInfoW")
	procGetAsyncKeyState      = user32.NewProc("GetAsyncKeyState")
	procGetMessageW           = user32.NewProc("GetMessageW")
	procTranslateMessage      = user32.NewProc("TranslateMessage")
	procDispatchMessageW      = user32.NewProc("DispatchMessageW")
	procPostMessageW          = user32.NewProc("PostMessageW")
	procPostQuitMessage       = user32.NewProc("PostQuitMessage")
	procDefWindowProcW        = user32.NewProc("DefWindowProcW")
	procCreateSolidBrush      = gdi32.NewProc("CreateSolidBrush")
	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")
	procGetModuleHandleW      = kernel32.NewProc("GetModuleHandleW")
)

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type winPOINT struct {
	X int32
	Y int32
}

type winRECT struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor winRECT
	RcWork    winRECT
	DwFlags   uint32
}

type winMSG struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPOINT
}

type minMaxInfo struct {
	PtReserved     winPOINT
	PtMaxSize      winPOINT
	PtMaxPosition  winPOINT
	PtMinTrackSize winPOINT
	PtMaxTrackSize winPOINT
}

type comControllerObj struct {
	vtbl *[26]uintptr
}

type popoutRuntimePayload struct {
	IsDesktop  bool   `json:"isDesktop"`
	APIBaseURL string `json:"apiBaseUrl"`
	Token      string `json:"token"`
	DataDir    string `json:"dataDir"`
	IsPortable bool   `json:"isPortable"`
	Version    string `json:"version"`
	IsPopout   bool   `json:"isPopout"`
}

var (
	regClassOnce sync.Once
	regClassErr  error
	wndProcPtr   uintptr

	hwndMapMu sync.Mutex
	hwndMap   = make(map[uintptr]*popoutWindow)
)

type popoutWindow struct {
	backend          *windowsBackend
	embedRdpMgr      *rdp.EmbedManager
	logger           *slog.Logger
	windowID         string
	req              OpenRequest
	hwnd             atomic.Uintptr
	chromium         *edge.Chromium
	onCloseRequested func()
	onClosed         func()
	closeOnce        sync.Once
	closing          atomic.Bool
	cancelRequested  atomic.Bool
	doneCh           chan struct{}

	// STA-thread-only minimize/restore refresh state.
	wasMinimized bool
	restorePhase int
}

type windowsBackend struct {
	embedRdpMgr *rdp.EmbedManager
	logger      *slog.Logger

	mu      sync.Mutex
	windows map[string]*popoutWindow
}

func newPlatformBackend(embedRdpMgr *rdp.EmbedManager, logger *slog.Logger) Backend {
	return &windowsBackend{
		embedRdpMgr: embedRdpMgr,
		logger:      logger,
		windows:     make(map[string]*popoutWindow),
	}
}

func (b *windowsBackend) Supported() bool { return true }

func ensurePopoutClass() error {
	regClassOnce.Do(func() {
		wndProcPtr = windows.NewCallback(popoutWndProc)
		hInst, _, _ := procGetModuleHandleW.Call(0)
		classPtr, err := windows.UTF16PtrFromString(popoutWindowClass)
		if err != nil {
			regClassErr = err
			return
		}
		// #0e1116 -> COLORREF 0x00BBGGRR = 0x0016110E
		bgBrush, _, _ := procCreateSolidBrush.Call(0x0016110E)
		wc := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			LpfnWndProc:   wndProcPtr,
			HInstance:     hInst,
			HbrBackground: bgBrush,
			LpszClassName: classPtr,
		}
		atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			regClassErr = fmt.Errorf("RegisterClassExW: %w", callErr)
		}
	})
	return regClassErr
}

func (b *windowsBackend) Open(
	req OpenRequest,
	popoutURL string,
	runtimeCfg RuntimeInjectConfig,
	onOpened func(hwnd uintptr),
	onCloseRequested func(),
	onClosed func(),
) error {
	if err := ensurePopoutClass(); err != nil {
		return err
	}

	windowID := req.WindowID
	if windowID == "" {
		windowID = req.PanelID
	}

	readyCh := make(chan error, 1)
	pw := &popoutWindow{
		backend:          b,
		embedRdpMgr:      b.embedRdpMgr,
		logger:           b.logger,
		windowID:         windowID,
		req:              req,
		onCloseRequested: onCloseRequested,
		onClosed:         onClosed,
		doneCh:           make(chan struct{}),
	}

	b.mu.Lock()
	b.windows[windowID] = pw
	b.mu.Unlock()

	go pw.runSTA(popoutURL, runtimeCfg, readyCh)

	if err := <-readyCh; err != nil {
		b.mu.Lock()
		if cur, ok := b.windows[windowID]; ok && cur == pw {
			delete(b.windows, windowID)
		}
		b.mu.Unlock()
		return err
	}
	if onOpened != nil {
		onOpened(pw.hwnd.Load())
	}
	return nil
}

func (b *windowsBackend) Focus(windowID string) error {
	b.mu.Lock()
	pw, ok := b.windows[windowID]
	b.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	hwnd := pw.hwnd.Load()
	if hwnd == 0 {
		return store.ErrNotFound
	}
	iconic, _, _ := procIsIconic.Call(hwnd)
	if iconic != 0 {
		_, _, _ = procShowWindow.Call(hwnd, swRestore)
	} else {
		_, _, _ = procShowWindow.Call(hwnd, swShow)
	}
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	return nil
}

func (b *windowsBackend) SetTitle(windowID, title string) {
	b.mu.Lock()
	pw, ok := b.windows[windowID]
	b.mu.Unlock()
	if !ok || pw.closing.Load() {
		return
	}
	hwnd := pw.hwnd.Load()
	if hwnd == 0 {
		return
	}
	ptr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	_, _, _ = procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(ptr)))
}

func packWinPoint(pt winPOINT) uintptr {
	return uintptr(uint32(pt.X)) | (uintptr(uint32(pt.Y)) << 32)
}

func clampWindowOrigin(x, y, w, h int32) (int32, int32) {
	pt := winPOINT{X: x + w/2, Y: y + 24}
	hm, _, _ := procMonitorFromPoint.Call(packWinPoint(pt), monitorDefaultToNearest)
	if hm == 0 {
		return x, y
	}
	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	ok, _, _ := procGetMonitorInfoW.Call(hm, uintptr(unsafe.Pointer(&mi)))
	if ok == 0 {
		return x, y
	}
	work := mi.RcWork
	if maxX := work.Right - w; x > maxX {
		x = maxX
	}
	if x < work.Left {
		x = work.Left
	}
	if maxY := work.Bottom - h; y > maxY {
		y = maxY
	}
	if y < work.Top {
		y = work.Top
	}
	return x, y
}

func (b *windowsBackend) InspectCursor() (CursorTarget, error) {
	escState, _, _ := procGetAsyncKeyState.Call(vkEscape)
	if uint16(escState)&0x8000 != 0 {
		return CursorTarget{Kind: CursorTargetMain, Canceled: true}, nil
	}

	var pt winPOINT
	ok, _, callErr := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if ok == 0 {
		return CursorTarget{}, fmt.Errorf("GetCursorPos: %w", callErr)
	}

	hwnd, _, _ := procWindowFromPoint.Call(packWinPoint(pt))
	rootHwnd := hwnd
	if hwnd != 0 {
		if anc, _, _ := procGetAncestor.Call(hwnd, gaRoot); anc != 0 {
			rootHwnd = anc
		}
	}

	if rootHwnd != 0 {
		hwndMapMu.Lock()
		pw := hwndMap[rootHwnd]
		hwndMapMu.Unlock()
		if pw != nil && !pw.closing.Load() {
			return CursorTarget{
				Kind:     CursorTargetPopout,
				WindowID: pw.windowID,
				X:        int(pt.X),
				Y:        int(pt.Y),
			}, nil
		}

		var pid uint32
		_, _, _ = procGetWindowThreadProcId.Call(rootHwnd, uintptr(unsafe.Pointer(&pid)))
		if pid != 0 && pid == uint32(os.Getpid()) {
			var classBuf [64]uint16
			n, _, _ := procGetClassNameW.Call(rootHwnd, uintptr(unsafe.Pointer(&classBuf[0])), uintptr(len(classBuf)))
			className := ""
			if n > 0 && n <= uintptr(len(classBuf)) {
				className = windows.UTF16ToString(classBuf[:n])
			}
			if className != "TestbenchEmbeddedRDPHost" {
				return CursorTarget{
					Kind: CursorTargetMain,
					X:    int(pt.X),
					Y:    int(pt.Y),
				}, nil
			}
		}
	} else {
		hwndMapMu.Lock()
		var fallbackID string
		for h, pw := range hwndMap {
			if pw == nil || pw.closing.Load() {
				continue
			}
			var r winRECT
			if gotRect, _, _ := procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r))); gotRect != 0 {
				if pt.X >= r.Left && pt.X <= r.Right && pt.Y >= r.Top && pt.Y <= r.Bottom {
					fallbackID = pw.windowID
					break
				}
			}
		}
		hwndMapMu.Unlock()
		if fallbackID != "" {
			return CursorTarget{
				Kind:     CursorTargetPopout,
				WindowID: fallbackID,
				X:        int(pt.X),
				Y:        int(pt.Y),
			}, nil
		}
	}

	return CursorTarget{
		Kind: CursorTargetOutside,
		X:    int(pt.X),
		Y:    int(pt.Y),
	}, nil
}

func (b *windowsBackend) Close(windowID string) {
	b.mu.Lock()
	pw, ok := b.windows[windowID]
	b.mu.Unlock()
	if !ok {
		return
	}
	pw.cancelRequested.Store(true)
	if hwnd := pw.hwnd.Load(); hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
}

func (b *windowsBackend) CloseAll() {
	b.mu.Lock()
	list := make([]*popoutWindow, 0, len(b.windows))
	for _, pw := range b.windows {
		list = append(list, pw)
	}
	b.mu.Unlock()

	for _, pw := range list {
		pw.cancelRequested.Store(true)
		if hwnd := pw.hwnd.Load(); hwnd != 0 {
			_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
		}
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for _, pw := range list {
		select {
		case <-pw.doneCh:
		case <-deadline.C:
			return
		}
	}
}

func (pw *popoutWindow) notifyClosed() {
	pw.closeOnce.Do(func() {
		pw.backend.mu.Lock()
		if cur, ok := pw.backend.windows[pw.windowID]; ok && cur == pw {
			delete(pw.backend.windows, pw.windowID)
		}
		pw.backend.mu.Unlock()
		if pw.onClosed != nil {
			pw.onClosed()
		}
	})
}

func (pw *popoutWindow) runSTA(
	popoutURL string,
	runtimeCfg RuntimeInjectConfig,
	readyCh chan<- error,
) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(pw.doneCh)

	_, _, _ = procOleInitialize.Call(0)
	defer procOleUninitialize.Call()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	classPtr, _ := windows.UTF16PtrFromString(popoutWindowClass)
	titlePtr, _ := windows.UTF16PtrFromString(pw.req.Title)

	winX := cwUseDefault
	winY := cwUseDefault
	if pw.req.X != nil && pw.req.Y != nil {
		cx, cy := clampWindowOrigin(int32(*pw.req.X), int32(*pw.req.Y), defaultPopoutWidth, defaultPopoutHeight)
		winX = uintptr(uint32(cx))
		winY = uintptr(uint32(cy))
	}

	hwnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(wsOverlappedWindow|wsClipChildren),
		winX,
		winY,
		uintptr(defaultPopoutWidth),
		uintptr(defaultPopoutHeight),
		0,
		0,
		hInst,
		0,
	)
	if hwnd == 0 {
		readyCh <- fmt.Errorf("CreateWindowExW: %w", callErr)
		pw.notifyClosed()
		return
	}

	pw.hwnd.Store(hwnd)
	if pw.cancelRequested.Load() {
		_, _, _ = procDestroyWindow.Call(hwnd)
		readyCh <- errors.New("popout window canceled before ready")
		pw.notifyClosed()
		return
	}
	hwndMapMu.Lock()
	hwndMap[hwnd] = pw
	hwndMapMu.Unlock()

	enableDarkTitleBar(hwnd)

	e := edge.NewChromium()
	e.DataPath = runtimeCfg.WebViewDir
	e.AdditionalBrowserArgs = []string{"--disable-features=msSmartScreenProtection"}
	e.SetErrorCallback(func(err error) {
		if pw.logger != nil {
			pw.logger.Error("popout webview2 error", "panel_id", pw.req.PanelID, "err", err)
		}
	})

	if ok := e.Embed(hwnd); !ok {
		hwndMapMu.Lock()
		delete(hwndMap, hwnd)
		hwndMapMu.Unlock()
		_, _, _ = procDestroyWindow.Call(hwnd)
		readyCh <- fmt.Errorf("webview2 embed failed for panel %s", pw.req.PanelID)
		pw.notifyClosed()
		return
	}
	pw.chromium = e

	e.SetBackgroundColour(14, 17, 22, 255)
	e.SetPermission(edge.CoreWebView2PermissionKindClipboardRead, edge.CoreWebView2PermissionStateAllow)
	if settings, err := e.GetSettings(); err == nil && settings != nil {
		_ = settings.PutIsStatusBarEnabled(false)
		_ = settings.PutAreBrowserAcceleratorKeysEnabled(false)
		_ = settings.PutAreDefaultContextMenusEnabled(false)
	}

	injectPayload, _ := json.Marshal(popoutRuntimePayload{
		IsDesktop:  true,
		APIBaseURL: runtimeCfg.APIBaseURL,
		Token:      runtimeCfg.Token,
		DataDir:    runtimeCfg.DataDir,
		IsPortable: runtimeCfg.IsPortable,
		Version:    runtimeCfg.Version,
		IsPopout:   true,
	})
	allowedOrigin := runtimeCfg.APIBaseURL
	if parsed, err := url.Parse(runtimeCfg.APIBaseURL); err == nil && parsed.Scheme != "" && parsed.Host != "" {
		allowedOrigin = parsed.Scheme + "://" + parsed.Host
	}
	originJSON, _ := json.Marshal(allowedOrigin)
	e.Init("if (window.location.origin === " + string(originJSON) + ") { window.__TESTBENCH_POPOUT_RUNTIME__ = " + string(injectPayload) + "; }")

	if pw.cancelRequested.Load() {
		readyCh <- errors.New("popout window canceled before navigate")
		pw.finishClose(hwnd)
		return
	}

	_, _, _ = procShowWindow.Call(hwnd, swShow)
	_, _, _ = procUpdateWindow.Call(hwnd)
	e.Resize()
	_ = e.Show()
	e.Navigate(popoutURL)

	readyCh <- nil

	var msg winMSG
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	hwndMapMu.Lock()
	delete(hwndMap, hwnd)
	hwndMapMu.Unlock()
	pw.notifyClosed()
}

func enableDarkTitleBar(hwnd uintptr) {
	dark := int32(1)
	hr, _, _ := procDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), 4)
	if hr != 0 {
		_, _, _ = procDwmSetWindowAttribute.Call(hwnd, dwmwaUseImmersiveDarkMode19, uintptr(unsafe.Pointer(&dark)), 4)
	}
}

func closeWebView2Controller(ctrl *edge.ICoreWebView2Controller) {
	if ctrl == nil {
		return
	}
	// ICoreWebView2Controller::Close is slot 24 (after 3 IUnknown + 21 controller methods).
	vtbl := (*comControllerObj)(unsafe.Pointer(ctrl)).vtbl
	if vtbl != nil && vtbl[24] != 0 {
		_, _, _ = syscall.SyscallN(vtbl[24], uintptr(unsafe.Pointer(ctrl)))
	}
}

func (pw *popoutWindow) cancelRestoreTimer(hwnd uintptr) {
	if pw.restorePhase != 0 && hwnd != 0 {
		_, _, _ = procKillTimer.Call(hwnd, popoutRestoreTimerID)
	}
	pw.restorePhase = 0
}

func (pw *popoutWindow) finishClose(hwnd uintptr) {
	pw.cancelRestoreTimer(hwnd)
	if pw.chromium != nil {
		pw.chromium.ShuttingDown()
		if ctrl := pw.chromium.GetController(); ctrl != nil {
			closeWebView2Controller(ctrl)
			ctrl.Release()
		}
		pw.chromium = nil
	}
	_, _, _ = procDestroyWindow.Call(hwnd)
	_, _, _ = procPostQuitMessage.Call(0)
	pw.notifyClosed()
}

func popoutWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			slog.Default().Error("popout wndproc panic", "hwnd", hwnd, "msg", msg, "panic", r)
		}
	}()

	hwndMapMu.Lock()
	pw := hwndMap[hwnd]
	hwndMapMu.Unlock()

	if pw != nil {
		switch msg {
		case wmSize:
			if pw.closing.Load() {
				return 0
			}
			if wParam == sizeMinimized {
				pw.wasMinimized = true
				pw.cancelRestoreTimer(hwnd)
				if pw.req.Kind == KindXRDP && pw.embedRdpMgr != nil {
					pw.embedRdpMgr.NotifyPopoutMoved(pw.req.PanelID)
				}
				return 0
			}
			if pw.wasMinimized {
				pw.wasMinimized = false
				pw.cancelRestoreTimer(hwnd)
				if pw.chromium != nil {
					_ = pw.chromium.NotifyParentWindowPositionChanged()
				}
				if tid, _, _ := procSetTimer.Call(hwnd, popoutRestoreTimerID, popoutRestoreSettleMs, 0); tid != 0 {
					pw.restorePhase = 1
				}
			}
			if pw.chromium != nil {
				pw.chromium.Resize()
			}
			if pw.req.Kind == KindXRDP && pw.embedRdpMgr != nil {
				pw.embedRdpMgr.NotifyPopoutMoved(pw.req.PanelID)
			}
			return 0

		case wmSetFocus:
			if !pw.closing.Load() && pw.chromium != nil {
				pw.chromium.Focus()
				return 0
			}

		case wmDpiChanged:
			if pw.closing.Load() {
				return 0
			}
			if lParam != 0 {
				suggested := *(**winRECT)(unsafe.Pointer(&lParam))
				_, _, _ = procSetWindowPos.Call(
					hwnd,
					0,
					uintptr(suggested.Left),
					uintptr(suggested.Top),
					uintptr(suggested.Right-suggested.Left),
					uintptr(suggested.Bottom-suggested.Top),
					swpNoZOrder|swpNoActivate,
				)
			}
			if pw.chromium != nil {
				pw.chromium.Resize()
				_ = pw.chromium.NotifyParentWindowPositionChanged()
			}
			if pw.req.Kind == KindXRDP && pw.embedRdpMgr != nil {
				pw.embedRdpMgr.NotifyPopoutMoved(pw.req.PanelID)
			}
			return 0

		case wmTimer:
			if wParam == popoutRestoreTimerID {
				phase := pw.restorePhase
				pw.cancelRestoreTimer(hwnd)
				if pw.closing.Load() || pw.chromium == nil {
					return 0
				}
				iconic, _, _ := procIsIconic.Call(hwnd)
				if iconic != 0 {
					return 0
				}
				if phase == 1 {
					var cr winRECT
					got, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
					cw := cr.Right - cr.Left
					ch := cr.Bottom - cr.Top
					if got != 0 && cw > 2 && ch > 2 {
						pw.chromium.ResizeWithBounds(&edge.Rect{
							Left:   0,
							Top:    0,
							Right:  cw,
							Bottom: ch - 1,
						})
						if tid, _, _ := procSetTimer.Call(hwnd, popoutRestoreTimerID, popoutRestoreNudgeMs, 0); tid != 0 {
							pw.restorePhase = 2
							return 0
						}
					}
				}
				pw.chromium.Resize()
				_ = pw.chromium.NotifyParentWindowPositionChanged()
				// Avoid RDW_ALLCHILDREN so the WebView2 child is not fully
				// invalidated (which flashes the page when restoring).
				_, _, _ = procRedrawWindow.Call(hwnd, 0, 0, rdwInvalidate|rdwFrame)
				return 0
			}

		case wmMove:
			if pw.closing.Load() {
				return 0
			}
			if pw.chromium != nil {
				_ = pw.chromium.NotifyParentWindowPositionChanged()
			}
			if pw.req.Kind == KindXRDP && pw.embedRdpMgr != nil {
				pw.embedRdpMgr.NotifyPopoutMoved(pw.req.PanelID)
			}
			return 0

		case wmGetMinMaxInfo:
			if lParam != 0 {
				mmi := *(**minMaxInfo)(unsafe.Pointer(&lParam))
				mmi.PtMinTrackSize.X = minPopoutWidth
				mmi.PtMinTrackSize.Y = minPopoutHeight
				return 0
			}

		case wmClose:
			if pw.req.Kind == KindSSH && !pw.cancelRequested.Load() && pw.chromium != nil && pw.onCloseRequested != nil {
				go pw.onCloseRequested()
				return 0
			}
			if !pw.closing.CompareAndSwap(false, true) {
				return 0
			}
			_, _, _ = procShowWindow.Call(hwnd, swHide)
			if pw.req.Kind == KindXRDP && pw.embedRdpMgr != nil {
				go func() {
					_ = pw.embedRdpMgr.SetWindowModeWithHWND(pw.req.PanelID, rdp.WindowModeEmbedded, 0)
					_, _, _ = procPostMessageW.Call(hwnd, wmFinishClose, 0, 0)
				}()
				return 0
			}
			pw.finishClose(hwnd)
			return 0

		case wmFinishClose:
			pw.finishClose(hwnd)
			return 0

		case wmDestroy:
			pw.cancelRestoreTimer(hwnd)
			hwndMapMu.Lock()
			delete(hwndMap, hwnd)
			hwndMapMu.Unlock()
			_, _, _ = procPostQuitMessage.Call(0)
			pw.notifyClosed()
			return 0
		}
	}

	ret, _, _ = procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
