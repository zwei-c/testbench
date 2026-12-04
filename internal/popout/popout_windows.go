//go:build windows

package popout

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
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
	wmClose         = 0x0010
	wmGetMinMaxInfo = 0x0024
	wmApp           = 0x8000
	wmFinishClose   = wmApp + 2

	dwmwaUseImmersiveDarkMode   = 20
	dwmwaUseImmersiveDarkMode19 = 19

	defaultPopoutWidth  = 1160
	defaultPopoutHeight = 740
	minPopoutWidth      = 640
	minPopoutHeight     = 480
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
	procIsIconic              = user32.NewProc("IsIconic")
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
	backend         *windowsBackend
	embedRdpMgr     *rdp.EmbedManager
	logger          *slog.Logger
	req             OpenRequest
	hwnd            atomic.Uintptr
	chromium        *edge.Chromium
	onClosed        func()
	closeOnce       sync.Once
	closing         atomic.Bool
	cancelRequested atomic.Bool
	doneCh          chan struct{}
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
	onClosed func(),
) error {
	if err := ensurePopoutClass(); err != nil {
		return err
	}

	readyCh := make(chan error, 1)
	pw := &popoutWindow{
		backend:     b,
		embedRdpMgr: b.embedRdpMgr,
		logger:      b.logger,
		req:         req,
		onClosed:    onClosed,
		doneCh:      make(chan struct{}),
	}

	b.mu.Lock()
	b.windows[req.PanelID] = pw
	b.mu.Unlock()

	go pw.runSTA(popoutURL, runtimeCfg, readyCh)

	if err := <-readyCh; err != nil {
		b.mu.Lock()
		if cur, ok := b.windows[req.PanelID]; ok && cur == pw {
			delete(b.windows, req.PanelID)
		}
		b.mu.Unlock()
		return err
	}
	if onOpened != nil {
		onOpened(pw.hwnd.Load())
	}
	return nil
}

func (b *windowsBackend) Focus(panelID string) error {
	b.mu.Lock()
	pw, ok := b.windows[panelID]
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

func (b *windowsBackend) Close(panelID string) {
	b.mu.Lock()
	pw, ok := b.windows[panelID]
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
		if cur, ok := pw.backend.windows[pw.req.PanelID]; ok && cur == pw {
			delete(pw.backend.windows, pw.req.PanelID)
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

	hwnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(wsOverlappedWindow|wsClipChildren),
		cwUseDefault,
		cwUseDefault,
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

func (pw *popoutWindow) finishClose(hwnd uintptr) {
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
			if pw.chromium != nil {
				pw.chromium.Resize()
			}
			if pw.req.Kind == KindXRDP && pw.embedRdpMgr != nil {
				pw.embedRdpMgr.NotifyPopoutMoved(pw.req.PanelID)
			}
			return 0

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
