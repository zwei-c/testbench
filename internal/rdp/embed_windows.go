//go:build windows

package rdp

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"

	"testbench/internal/store"
)

const (
	embeddedRDPHostClass = "TestbenchEmbeddedRDPHost"

	wsOverlapped       = 0x00000000
	wsPopup            = 0x80000000
	wsCaption          = 0x00C00000
	wsSysMenu          = 0x00080000
	wsThickFrame       = 0x00040000
	wsMinimizeBox      = 0x00020000
	wsMaximizeBox      = 0x00010000
	wsOverlappedWindow = wsOverlapped | wsCaption | wsSysMenu | wsThickFrame | wsMinimizeBox | wsMaximizeBox
	wsClipChildren     = 0x02000000
	wsClipSiblings     = 0x04000000
	wsExToolWindow     = 0x00000080
	wsExAppWindow      = 0x00040000

	swHide           = 0
	swShowNoActivate = 4
	swShow           = 5
	swRestore        = 9

	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpFrameChanged = 0x0020
	swpShowWindow   = 0x0040

	rdwInvalidate  = 0x0001
	rdwErase       = 0x0004
	rdwAllChildren = 0x0080
	rdwUpdateNow   = 0x0100

	gwHwndPrev     = 3
	gwOwner        = 4
	gwlStyle       = ^uintptr(15) // -16 (GWL_STYLE)
	gwlExStyle     = ^uintptr(19) // -20 (GWL_EXSTYLE)
	gwlpHwndParent = ^uintptr(7)  // -8 (GWLP_HWNDPARENT)

	wmDestroy       = 0x0002
	wmSize          = 0x0005
	wmActivate      = 0x0006
	wmClose         = 0x0010
	wmQuit          = 0x0012
	wmGetMinMaxInfo = 0x0024
	wmKeyDown       = 0x0100
	wmSysKeyDown    = 0x0104
	wmDpiChanged    = 0x02E0
	wmApp           = 0x8000
	wmRunTask       = wmApp + 1
	wmSyncKbdHook   = wmApp + 10

	waInactive = 0

	pmNoRemove   = 0x0000
	whKeyboardLL = 13

	vkControl = 0x11
	vkMenu    = 0x12
	vkHome    = 0x24
	vkLeft    = 0x25
	vkRight   = 0x27

	dispidFocusReleased = 23

	sizeMinimized = 1

	hwndMessage = ^uintptr(2) // HWND_MESSAGE ((HWND)-3)

	oleiVerbInPlaceActivate = -5
	oleCloseNoSave          = 1

	eventSystemMinimizeStart   = 0x0016
	eventSystemMinimizeEnd     = 0x0017
	eventObjectLocationChange  = 0x800B
	winEventOutOfContext       = 0x0000

	dispEUnknownName = 0x80020006

	rdpDiscLocalNotError = 1
	rdpDiscByUser        = 2
	rdpDiscByServer      = 3
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	ole32DLL = windows.NewLazySystemDLL("ole32.dll")
	k32      = windows.NewLazySystemDLL("kernel32.dll")

	procOleInitialize   = ole32DLL.NewProc("OleInitialize")
	procOleUninitialize = ole32DLL.NewProc("OleUninitialize")
	procCoTaskMemAlloc  = ole32DLL.NewProc("CoTaskMemAlloc")
	procCoTaskMemFree   = ole32DLL.NewProc("CoTaskMemFree")

	procRegisterClassExW        = user32.NewProc("RegisterClassExW")
	procUnregisterClassW        = user32.NewProc("UnregisterClassW")
	procCreateWindowExW         = user32.NewProc("CreateWindowExW")
	procDestroyWindow           = user32.NewProc("DestroyWindow")
	procShowWindow              = user32.NewProc("ShowWindow")
	procSetWindowPos          = user32.NewProc("SetWindowPos")
	procGetWindowLongPtrW     = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW     = user32.NewProc("SetWindowLongPtrW")
	procSetWindowTextW        = user32.NewProc("SetWindowTextW")
	procGetClassNameW         = user32.NewProc("GetClassNameW")
	procAdjustWindowRectEx    = user32.NewProc("AdjustWindowRectEx")
	procSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	procRedrawWindow          = user32.NewProc("RedrawWindow")
	procGetClientRect           = user32.NewProc("GetClientRect")
	procClientToScreen          = user32.NewProc("ClientToScreen")
	procGetMessageW             = user32.NewProc("GetMessageW")
	procPeekMessageW            = user32.NewProc("PeekMessageW")
	procTranslateMessage        = user32.NewProc("TranslateMessage")
	procDispatchMessageW        = user32.NewProc("DispatchMessageW")
	procPostMessageW            = user32.NewProc("PostMessageW")
	procPostThreadMessageW      = user32.NewProc("PostThreadMessageW")
	procPostQuitMessage         = user32.NewProc("PostQuitMessage")
	procDefWindowProcW          = user32.NewProc("DefWindowProcW")
	procEnumWindows             = user32.NewProc("EnumWindows")
	procGetWindowThreadProcID   = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible         = user32.NewProc("IsWindowVisible")
	procGetWindow               = user32.NewProc("GetWindow")
	procGetWindowTextW          = user32.NewProc("GetWindowTextW")
	procIsIconic                = user32.NewProc("IsIconic")
	procSetWinEventHook         = user32.NewProc("SetWinEventHook")
	procUnhookWinEvent          = user32.NewProc("UnhookWinEvent")
	procSetWindowsHookExW       = user32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx     = user32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx          = user32.NewProc("CallNextHookEx")
	procGetForegroundWindow     = user32.NewProc("GetForegroundWindow")
	procIsChild                 = user32.NewProc("IsChild")
	procGetAsyncKeyState        = user32.NewProc("GetAsyncKeyState")
	procCreateSolidBrush        = gdi32.NewProc("CreateSolidBrush")
	procDeleteObject            = gdi32.NewProc("DeleteObject")
	procGetCurrentProcessId     = k32.NewProc("GetCurrentProcessId")
	procGetModuleHandleW        = k32.NewProc("GetModuleHandleW")
)

var (
	iidIOleObject         = ole.NewGUID("{00000112-0000-0000-C000-000000000046}")
	iidIOleInPlaceObject  = ole.NewGUID("{00000113-0000-0000-C000-000000000046}")
	iidIOleWindow         = ole.NewGUID("{00000114-0000-0000-C000-000000000046}")
	iidIOleInPlaceUIWin   = ole.NewGUID("{00000115-0000-0000-C000-000000000046}")
	iidIOleInPlaceFrame   = ole.NewGUID("{00000116-0000-0000-C000-000000000046}")
	iidIOleClientSite     = ole.NewGUID("{00000118-0000-0000-C000-000000000046}")
	iidIOleInPlaceSite    = ole.NewGUID("{00000119-0000-0000-C000-000000000046}")
	iidIMsTscAxEvents         = ole.NewGUID("{336D5562-EFA8-482E-8CB3-C5C0FC7A7DB6}")
	iidIMsTscNonScript        = ole.NewGUID("{C1E6743A-41C1-4A74-832A-0DD06C1C7A0E}")
	iidIMsRdpExtendedSettings = ole.NewGUID("{302D8188-0052-4807-806A-362B628F9AC5}")
	rdpClientCLSIDs       = []*ole.GUID{
		ole.NewGUID("{1DF7C823-B2D4-4B54-975A-F2AC5D7CF8B8}"), // MsRdpClient11NotSafeForScripting
		ole.NewGUID("{A0C63C30-F08D-4AB4-907C-34905D770C7D}"), // MsRdpClient10NotSafeForScripting
		ole.NewGUID("{8B918B82-7985-4C24-89DF-C33AD2BBFBCD}"), // MsRdpClient9NotSafeForScripting
		ole.NewGUID("{A3BC03A0-041D-42E3-AD22-882B7865C9C5}"), // MsRdpClient8NotSafeForScripting
		ole.NewGUID("{A9D7038D-B5ED-472E-9C47-94BEA90A5910}"), // MsRdpClient7NotSafeForScripting
	}
)

type winRECT struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type winPOINT struct {
	X int32
	Y int32
}

type winMINMAXINFO struct {
	PtReserved     winPOINT
	PtMaxSize      winPOINT
	PtMaxPosition  winPOINT
	PtMinTrackSize winPOINT
	PtMaxTrackSize winPOINT
}

type winMSG struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPOINT
}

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

type oleInPlaceFrameInfo struct {
	Cb            uint32
	FMDIApp       int32
	HwndFrame     uintptr
	HAccel        uintptr
	CAccelEntries uint32
	_             uint32
}

var _ [32]byte = [unsafe.Sizeof(oleInPlaceFrameInfo{})]byte{}

type winDispParams struct {
	Rgvarg            *ole.VARIANT
	RgdispidNamedArgs *int32
	CArgs             uint32
	CNamedArgs        uint32
}

type kbdLLHookStruct struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

type comVtbl [20]uintptr

type comHead struct {
	vtbl uintptr
}

type comHeadsBlock struct {
	clientSite   comHead
	inPlaceSite  comHead
	inPlaceFrame comHead
	eventSink    comHead
}

func ptrToCOMHeads(addr uintptr) *comHeadsBlock {
	return *(**comHeadsBlock)(unsafe.Pointer(&addr))
}

func ptrToIUnknown(addr uintptr) *ole.IUnknown {
	return *(**ole.IUnknown)(unsafe.Pointer(&addr))
}

var (
	comInitOnce         sync.Once
	comWndProc          uintptr
	comWinEventProc     uintptr
	comEnumWinProc      uintptr
	comKeyboardHookProc uintptr
	comClientSiteVtbl   [9]uintptr
	comInPlaceSiteVtbl  [15]uintptr
	comInPlaceFrameVtbl [15]uintptr
	comEventSinkVtbl    [7]uintptr

	staLock      sync.Mutex
	staViews     = make(map[uintptr]*embeddedView)
	staHwndViews = make(map[uintptr]*embeddedView)       // keyed by hostHwnd
	staBackends  = make(map[uintptr]*windowsEmbedBackend) // keyed by mainHwnd

	enumWinMu        sync.Mutex
	enumWinTargetPID uint32
	enumWinPreferred uintptr
	enumWinFallback  uintptr
)

func initStaticCOMTables() {
	comInitOnce.Do(func() {
		comWndProc = windows.NewCallback(hostWndProc)
		comWinEventProc = windows.NewCallback(mainWinEventHookProc)
		comEnumWinProc = windows.NewCallback(enumMainWindowProc)
		comKeyboardHookProc = windows.NewCallback(kbdLowLevelHookProc)

		comClientSiteVtbl = [9]uintptr{
			windows.NewCallback(siteQueryInterface),
			windows.NewCallback(siteAddRef),
			windows.NewCallback(siteRelease),
			windows.NewCallback(retENotImpl1), // SaveObject
			windows.NewCallback(retENotImpl4), // GetMoniker
			windows.NewCallback(siteGetContainer),
			windows.NewCallback(retSOK1),      // ShowObject
			windows.NewCallback(retSOK2),      // OnShowWindow
			windows.NewCallback(retENotImpl1), // RequestNewObjectLayout
		}

		comInPlaceSiteVtbl = [15]uintptr{
			windows.NewCallback(siteQueryInterface),
			windows.NewCallback(siteAddRef),
			windows.NewCallback(siteRelease),
			windows.NewCallback(inPlaceGetWindow),
			windows.NewCallback(retENotImpl2), // ContextSensitiveHelp
			windows.NewCallback(retSOK1),      // CanInPlaceActivate
			windows.NewCallback(retSOK1),      // OnInPlaceActivate
			windows.NewCallback(retSOK1),      // OnUIActivate
			windows.NewCallback(inPlaceSiteGetWindowContext),
			windows.NewCallback(retENotImpl2), // Scroll
			windows.NewCallback(retSOK2),      // OnUIDeactivate
			windows.NewCallback(retSOK1),      // OnInPlaceDeactivate
			windows.NewCallback(retENotImpl1), // DiscardUndoState
			windows.NewCallback(retENotImpl1), // DeactivateAndUndo
			windows.NewCallback(retSOK2),      // OnPosRectChange
		}

		comInPlaceFrameVtbl = [15]uintptr{
			windows.NewCallback(siteQueryInterface),
			windows.NewCallback(siteAddRef),
			windows.NewCallback(siteRelease),
			windows.NewCallback(inPlaceGetWindow),
			windows.NewCallback(retENotImpl2), // ContextSensitiveHelp
			windows.NewCallback(retENotImpl2), // GetBorder
			windows.NewCallback(retSOK2),      // RequestBorderSpace
			windows.NewCallback(retSOK2),      // SetBorderSpace
			windows.NewCallback(retSOK3),      // SetActiveObject
			windows.NewCallback(retENotImpl3), // InsertMenus
			windows.NewCallback(retSOK4),      // SetMenu
			windows.NewCallback(retENotImpl2), // RemoveMenus
			windows.NewCallback(retSOK2),      // SetStatusText
			windows.NewCallback(retSOK2),      // EnableModeless
			windows.NewCallback(retSFalse3),   // TranslateAccelerator
		}

		comEventSinkVtbl = [7]uintptr{
			windows.NewCallback(sinkQueryInterface),
			windows.NewCallback(siteAddRef),
			windows.NewCallback(siteRelease),
			windows.NewCallback(sinkGetTypeInfoCount),
			windows.NewCallback(sinkGetTypeInfo),
			windows.NewCallback(sinkGetIDsOfNames),
			windows.NewCallback(sinkInvoke),
		}
	})
}

type embeddedView struct {
	backend *windowsEmbedBackend
	worker  *viewWorker
	params  EmbedViewParams

	comBlock      uintptr
	comBlockFreed atomic.Bool

	ptrClientSite   uintptr
	ptrInPlaceSite  uintptr
	ptrInPlaceFrame uintptr
	ptrEventSink    uintptr

	refCount      atomic.Int32
	hostHwnd      uintptr
	popoutHwnd    uintptr
	unk           *ole.IUnknown
	disp          *ole.IDispatch
	oleObj        *ole.IUnknown
	inPlaceObj    *ole.IUnknown
	connPoint     *ole.IConnectionPoint
	adviseCookie  uint32

	bounds         EmbedBounds
	embeddedBounds EmbedBounds
	lastDeskW      int32
	lastDeskH      int32
	connectedAt    time.Time
	windowMode     WindowMode
	panelOccluded bool
	state         string
	readyToShow   bool
	ownerAttached bool
	shown         bool
	resizeTimer   *time.Timer
	activeTimer   *time.Timer
	closeTimer    *time.Timer
	finishTimer   *time.Timer
	closing       atomic.Bool
	destroyed     atomic.Bool
}

func (v *embeddedView) releaseRef() int32 {
	n := v.refCount.Add(-1)
	if n <= 0 {
		staLock.Lock()
		delete(staViews, v.ptrClientSite)
		delete(staViews, v.ptrInPlaceSite)
		delete(staViews, v.ptrInPlaceFrame)
		delete(staViews, v.ptrEventSink)
		staLock.Unlock()
		// Intentionally do NOT call CoTaskMemFree(v.comBlock) while the process is alive:
		// mstscax.dll worker threads or queued STA messages may still invoke Release/Invoke
		// shortly after teardown. Keeping the 32-byte vtable stub block intact guarantees
		// late COM callbacks see lookupView(this)==nil and return safely without 0xC0000005.
		return 0
	}
	return n
}

var (
	rdpPrewarmOnce sync.Once

	winClassOnce sync.Once
	winClassPtr  *uint16
	winBgBrush   uintptr
	winClassErr  error
)

func prewarmRDPDLL(logger *slog.Logger) {
	rdpPrewarmOnce.Do(func() {
		h, err := windows.LoadLibrary("mstscax.dll")
		if err != nil {
			if logger != nil {
				logger.Debug("mstscax.dll prewarm skipped", "err", err)
			}
			return
		}
		// Keep loaded for the process lifetime so the first RDP open avoids cold DLL load stalls.
		_ = h
	})
}

func ensureWindowClass() (*uint16, error) {
	initStaticCOMTables()
	winClassOnce.Do(func() {
		hInst, _, _ := procGetModuleHandleW.Call(0)
		className, _ := windows.UTF16PtrFromString(embeddedRDPHostClass)
		bgBrush, _, _ := procCreateSolidBrush.Call(0x0016110E) // #0e1116 BGR
		wc := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			LpfnWndProc:   comWndProc,
			HInstance:     hInst,
			HbrBackground: bgBrush,
			LpszClassName: className,
		}
		regAtom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if regAtom == 0 {
			if bgBrush != 0 {
				_, _, _ = procDeleteObject.Call(bgBrush)
			}
			winClassErr = fmt.Errorf("RegisterClassExW failed: %w", callErr)
			return
		}
		winClassPtr = className
		winBgBrush = bgBrush
	})
	return winClassPtr, winClassErr
}

type viewWorker struct {
	backend *windowsEmbedBackend
	panelID string

	msgHwnd atomic.Uintptr
	taskMu  sync.Mutex
	tasks   []func()
	closed  bool

	doneCh chan struct{}
	view   *embeddedView // accessed only on this worker's STA thread
}

type windowsEmbedBackend struct {
	logger *slog.Logger

	hookMu       sync.Mutex
	hookTid      uint32
	hookReady    chan struct{}
	hookDone     chan struct{}
	mainHwnd     atomic.Uintptr
	mainOccluded atomic.Bool

	cachedCLSID atomic.Pointer[ole.GUID]

	mu             sync.Mutex
	workers        map[string]*viewWorker
	closingWorkers map[*viewWorker]struct{}
}

func newPlatformEmbedBackend(logger *slog.Logger) EmbedBackend {
	go prewarmRDPDLL(logger)
	return &windowsEmbedBackend{
		logger:         logger,
		workers:        make(map[string]*viewWorker),
		closingWorkers: make(map[*viewWorker]struct{}),
	}
}

func (b *windowsEmbedBackend) Supported() bool {
	return true
}

func (b *windowsEmbedBackend) ensureHookLoop() {
	initStaticCOMTables()

	b.hookMu.Lock()
	if b.hookDone != nil {
		ready := b.hookReady
		b.hookMu.Unlock()
		if ready != nil {
			<-ready
		}
		return
	}
	mainHwnd := findMainWindowHWND()
	if mainHwnd == 0 {
		b.hookMu.Unlock()
		return
	}
	done := make(chan struct{})
	ready := make(chan struct{})
	b.hookDone = done
	b.hookReady = ready
	b.hookMu.Unlock()

	go b.runHookLoop(mainHwnd, ready, done)
	<-ready
}

func (b *windowsEmbedBackend) requestSyncKbdHook() {
	b.hookMu.Lock()
	tid := b.hookTid
	b.hookMu.Unlock()
	if tid != 0 {
		_, _, _ = procPostThreadMessageW.Call(uintptr(tid), wmSyncKbdHook, 0, 0)
	}
}

func (b *windowsEmbedBackend) stopHookLoop() {
	b.hookMu.Lock()
	tid := b.hookTid
	done := b.hookDone
	b.hookTid = 0
	b.hookReady = nil
	b.hookDone = nil
	b.hookMu.Unlock()

	if done == nil {
		return
	}
	if tid != 0 {
		_, _, _ = procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
	}
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
	}
}

func (b *windowsEmbedBackend) runHookLoop(mainHwnd uintptr, ready chan<- struct{}, done chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(done)

	var msg winMSG
	// Force creation of this thread's message queue before signaling ready to callers.
	_, _, _ = procPeekMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmNoRemove)

	tid := windows.GetCurrentThreadId()
	b.hookMu.Lock()
	if b.hookDone != done {
		b.hookMu.Unlock()
		close(ready)
		return
	}
	b.hookTid = tid
	b.hookMu.Unlock()

	b.mainHwnd.Store(mainHwnd)
	staLock.Lock()
	staBackends[mainHwnd] = b
	staLock.Unlock()

	hookMin, hookLoc := b.installMainHooksOnSTA(mainHwnd)
	hInst, _, _ := procGetModuleHandleW.Call(0)
	var hookKbd uintptr
	syncKbdHook := func() {
		staLock.Lock()
		hasViews := len(staHwndViews) > 0
		staLock.Unlock()

		if !hasViews {
			if hookKbd != 0 {
				_, _, _ = procUnhookWindowsHookEx.Call(hookKbd)
				hookKbd = 0
			}
			return
		}
		if hookKbd != 0 {
			_, _, _ = procUnhookWindowsHookEx.Call(hookKbd)
			hookKbd = 0
		}
		nextHook, _, hookErr := procSetWindowsHookExW.Call(
			whKeyboardLL,
			comKeyboardHookProc,
			hInst,
			0,
		)
		if nextHook == 0 && b.logger != nil {
			b.logger.Warn("install rdp low-level keyboard hook failed", "err", hookErr)
		}
		hookKbd = nextHook
	}
	syncKbdHook()

	close(ready)

	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if msg.Message == wmSyncKbdHook {
			syncKbdHook()
			continue
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	if hookKbd != 0 {
		_, _, _ = procUnhookWindowsHookEx.Call(hookKbd)
	}
	if hookMin != 0 {
		_, _, _ = procUnhookWinEvent.Call(hookMin)
	}
	if hookLoc != 0 {
		_, _, _ = procUnhookWinEvent.Call(hookLoc)
	}
	staLock.Lock()
	if cur, ok := staBackends[mainHwnd]; ok && cur == b {
		delete(staBackends, mainHwnd)
	}
	staLock.Unlock()
}

func (b *windowsEmbedBackend) installMainHooksOnSTA(mainHwnd uintptr) (uintptr, uintptr) {
	pid := getCurrentPID()
	tid, _, _ := procGetWindowThreadProcID.Call(mainHwnd, 0)
	hookMin, _, _ := procSetWinEventHook.Call(
		eventSystemMinimizeStart,
		eventSystemMinimizeEnd,
		0,
		comWinEventProc,
		uintptr(pid),
		tid,
		winEventOutOfContext,
	)
	hookLoc, _, _ := procSetWinEventHook.Call(
		eventObjectLocationChange,
		eventObjectLocationChange,
		0,
		comWinEventProc,
		uintptr(pid),
		tid,
		winEventOutOfContext,
	)
	return hookMin, hookLoc
}

func (b *windowsEmbedBackend) startViewWorker(panelID string) (*viewWorker, error) {
	w := &viewWorker{
		backend: b,
		panelID: panelID,
		doneCh:  make(chan struct{}),
	}
	ready := make(chan error, 1)
	go w.runSTALoop(ready)
	if err := <-ready; err != nil {
		return nil, err
	}
	return w, nil
}

func (w *viewWorker) runSTALoop(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer func() {
		w.backend.mu.Lock()
		if cur, ok := w.backend.workers[w.panelID]; ok && cur == w {
			delete(w.backend.workers, w.panelID)
		}
		delete(w.backend.closingWorkers, w)
		w.backend.mu.Unlock()
		close(w.doneCh)
	}()

	hr, _, _ := procOleInitialize.Call(0)
	if int32(hr) < 0 {
		ready <- fmt.Errorf("OleInitialize failed: 0x%x", uint32(hr))
		return
	}
	defer procOleUninitialize.Call()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	msgClass, _ := windows.UTF16PtrFromString("STATIC")
	msgHwnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(msgClass)),
		0,
		0,
		0, 0, 0, 0,
		hwndMessage,
		0,
		hInst,
		0,
	)
	if msgHwnd == 0 {
		ready <- fmt.Errorf("create STA message window: %w", callErr)
		return
	}

	w.taskMu.Lock()
	w.msgHwnd.Store(msgHwnd)
	w.taskMu.Unlock()

	defer func() {
		w.taskMu.Lock()
		w.closed = true
		w.tasks = nil
		w.msgHwnd.Store(0)
		w.taskMu.Unlock()
		_, _, _ = procDestroyWindow.Call(msgHwnd)
	}()

	ready <- nil

	var msg winMSG
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if msg.Hwnd == msgHwnd && msg.Message == wmRunTask {
			w.drainTasks()
			continue
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (w *viewWorker) post(fn func()) bool {
	w.taskMu.Lock()
	hwnd := w.msgHwnd.Load()
	if w.closed || hwnd == 0 {
		w.taskMu.Unlock()
		return false
	}
	w.tasks = append(w.tasks, fn)
	w.taskMu.Unlock()
	_, _, _ = procPostMessageW.Call(hwnd, wmRunTask, 0, 0)
	return true
}

func (w *viewWorker) call(fn func() error) error {
	done := make(chan error, 1)
	if !w.post(func() {
		defer func() {
			if r := recover(); r != nil {
				if w.backend.logger != nil {
					w.backend.logger.Error("embedded rdp STA call panic", "panel_id", w.panelID, "panic", r, "stack", string(debug.Stack()))
				}
				done <- fmt.Errorf("embedded rdp STA panic: %v", r)
			}
		}()
		done <- fn()
	}) {
		return errors.New("embedded rdp STA message window unavailable")
	}
	select {
	case err := <-done:
		return err
	case <-w.doneCh:
		return errors.New("embedded rdp STA loop exited")
	}
}

func (w *viewWorker) drainTasks() {
	for {
		w.taskMu.Lock()
		if len(w.tasks) == 0 {
			w.taskMu.Unlock()
			return
		}
		batch := w.tasks
		w.tasks = nil
		w.taskMu.Unlock()

		for _, fn := range batch {
			w.runTaskSafely(fn)
		}
	}
}

func (w *viewWorker) runTaskSafely(fn func()) {
	defer func() {
		if r := recover(); r != nil {
			if w.backend.logger != nil {
				w.backend.logger.Error("embedded rdp STA task panic", "panel_id", w.panelID, "panic", r, "stack", string(debug.Stack()))
			}
		}
	}()
	fn()
}

func (b *windowsEmbedBackend) detachWorkerLocked(panelID string) *viewWorker {
	w, ok := b.workers[panelID]
	if !ok {
		return nil
	}
	delete(b.workers, panelID)
	b.closingWorkers[w] = struct{}{}
	return w
}

func (b *windowsEmbedBackend) OpenView(params EmbedViewParams) error {
	if _, err := ensureWindowClass(); err != nil {
		return err
	}
	b.ensureHookLoop()
	if b.mainHwnd.Load() == 0 {
		if hwnd := findMainWindowHWND(); hwnd != 0 {
			b.mainHwnd.Store(hwnd)
		}
	}
	if b.mainHwnd.Load() == 0 {
		return fmt.Errorf("cannot locate Testbench main window handle")
	}

	b.mu.Lock()
	prev := b.detachWorkerLocked(params.PanelID)
	b.mu.Unlock()
	if prev != nil {
		prev.post(func() {
			prev.beginCloseOnSTA()
		})
	}

	w, err := b.startViewWorker(params.PanelID)
	if err != nil {
		return err
	}

	b.mu.Lock()
	if existing := b.detachWorkerLocked(params.PanelID); existing != nil {
		existing.post(func() {
			existing.beginCloseOnSTA()
		})
	}
	b.workers[params.PanelID] = w
	b.mu.Unlock()

	if err := w.call(func() error {
		return w.openOnSTA(params)
	}); err != nil {
		b.mu.Lock()
		if cur, ok := b.workers[params.PanelID]; ok && cur == w {
			delete(b.workers, params.PanelID)
			b.closingWorkers[w] = struct{}{}
		}
		b.mu.Unlock()
		w.post(func() {
			w.finishCloseOnSTA()
		})
		return err
	}
	return nil
}

func (b *windowsEmbedBackend) UpdateBounds(panelID string, bounds EmbedBounds) error {
	b.mu.Lock()
	w, ok := b.workers[panelID]
	b.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	w.post(func() {
		if w.view == nil || w.view.closing.Load() || w.view.destroyed.Load() {
			return
		}
		w.view.bounds = bounds
		if w.view.windowMode == WindowModeEmbedded {
			w.view.embeddedBounds = bounds
		}
		w.syncPositionOnSTA(true)
	})
	return nil
}

func (b *windowsEmbedBackend) SetWindowMode(panelID string, mode WindowMode, title string) error {
	b.mu.Lock()
	w, ok := b.workers[panelID]
	b.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	return w.call(func() error {
		return w.setWindowModeWithHWNDOnSTA(mode, title, 0)
	})
}

func (b *windowsEmbedBackend) SetWindowModeWithHWND(panelID string, mode WindowMode, targetHWND uintptr) error {
	b.mu.Lock()
	w, ok := b.workers[panelID]
	b.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	return w.call(func() error {
		return w.setWindowModeWithHWNDOnSTA(mode, "", targetHWND)
	})
}

func (b *windowsEmbedBackend) NotifyPopoutMoved(panelID string) {
	b.mu.Lock()
	w, ok := b.workers[panelID]
	b.mu.Unlock()
	if !ok {
		return
	}
	w.post(func() {
		if w.view == nil || w.view.closing.Load() || w.view.destroyed.Load() || w.view.windowMode != WindowModeWebPopout {
			return
		}
		w.syncPositionOnSTA(false)
	})
}

func (b *windowsEmbedBackend) FocusView(panelID string) error {
	b.mu.Lock()
	w, ok := b.workers[panelID]
	b.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	return w.call(func() error {
		return w.focusOnSTA()
	})
}

func (b *windowsEmbedBackend) SetMainOccluded(occluded bool) {
	b.mainOccluded.Store(occluded)
	b.mu.Lock()
	workers := make([]*viewWorker, 0, len(b.workers))
	for _, w := range b.workers {
		workers = append(workers, w)
	}
	b.mu.Unlock()

	for _, w := range workers {
		w.post(func() {
			if w.view == nil || w.view.windowMode != WindowModeEmbedded {
				return
			}
			w.syncPositionOnSTA(false)
		})
	}
}

func (b *windowsEmbedBackend) SetPanelOccluded(panelID string, occluded bool) {
	b.mu.Lock()
	w, ok := b.workers[panelID]
	b.mu.Unlock()
	if !ok {
		return
	}
	w.post(func() {
		if w.view == nil || w.view.closing.Load() || w.view.destroyed.Load() {
			return
		}
		w.view.panelOccluded = occluded
		if w.view.windowMode == WindowModeNativePopout {
			return
		}
		w.syncPositionOnSTA(false)
	})
}

func (b *windowsEmbedBackend) CloseView(panelID string) {
	b.mu.Lock()
	w := b.detachWorkerLocked(panelID)
	b.mu.Unlock()
	if w != nil {
		w.post(func() {
			w.beginCloseOnSTA()
		})
	}
}

func (b *windowsEmbedBackend) CloseAll() {
	b.mu.Lock()
	active := make([]*viewWorker, 0, len(b.workers))
	for id, w := range b.workers {
		delete(b.workers, id)
		b.closingWorkers[w] = struct{}{}
		active = append(active, w)
	}
	allClosing := make([]*viewWorker, 0, len(b.closingWorkers))
	for w := range b.closingWorkers {
		allClosing = append(allClosing, w)
	}
	b.mu.Unlock()

	for _, w := range active {
		w.post(func() {
			w.beginCloseOnSTA()
		})
	}

	deadline := time.Now().Add(1500 * time.Millisecond)
	for _, w := range allClosing {
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		select {
		case <-w.doneCh:
		case <-time.After(rem):
		}
	}

	b.mu.Lock()
	leftover := make([]*viewWorker, 0, len(b.closingWorkers))
	for w := range b.closingWorkers {
		leftover = append(leftover, w)
	}
	b.mu.Unlock()

	for _, w := range leftover {
		w.post(func() {
			w.finishCloseOnSTA()
		})
	}
	forceDeadline := time.Now().Add(300 * time.Millisecond)
	for _, w := range leftover {
		rem := time.Until(forceDeadline)
		if rem <= 0 {
			break
		}
		select {
		case <-w.doneCh:
		case <-time.After(rem):
		}
	}
	b.stopHookLoop()
}

func (w *viewWorker) openOnSTA(params EmbedViewParams) error {
	b := w.backend
	className, err := ensureWindowClass()
	if err != nil {
		return err
	}

	if b.logger != nil {
		b.logger.Info("embedded rdp opening view", "panel_id", params.PanelID, "connect_host", params.ConnectHost, "connect_port", params.ConnectPort)
	}

	comBlock, _, _ := procCoTaskMemAlloc.Call(unsafe.Sizeof(comHeadsBlock{}))
	if comBlock == 0 {
		return fmt.Errorf("CoTaskMemAlloc COM site block failed")
	}

	hInst, _, _ := procGetModuleHandleW.Call(0)
	x, y, width, height := b.calcScreenRect(params.Bounds)
	// Create unowned and hidden so CreateWindowExW does NOT trigger cross-thread
	// AttachThreadInput to b.mainHwnd during COM instantiation and Connect().
	hostHwnd, _, createErr := procCreateWindowExW.Call(
		wsExToolWindow,
		uintptr(unsafe.Pointer(className)),
		0,
		wsPopup|wsClipChildren|wsClipSiblings,
		uintptr(x),
		uintptr(y),
		uintptr(width),
		uintptr(height),
		0,
		0,
		hInst,
		0,
	)
	if hostHwnd == 0 {
		_, _, _ = procCoTaskMemFree.Call(comBlock)
		return fmt.Errorf("create embedded RDP host window: %w", createErr)
	}

	v := &embeddedView{
		backend:    b,
		worker:     w,
		params:     params,
		comBlock:   comBlock,
		hostHwnd:       hostHwnd,
		bounds:         params.Bounds,
		embeddedBounds: params.Bounds,
		windowMode:     WindowModeEmbedded,
		state:      "connecting",
	}
	v.refCount.Store(1)
	w.view = v

	heads := ptrToCOMHeads(comBlock)
	heads.clientSite.vtbl = uintptr(unsafe.Pointer(&comClientSiteVtbl[0]))
	heads.inPlaceSite.vtbl = uintptr(unsafe.Pointer(&comInPlaceSiteVtbl[0]))
	heads.inPlaceFrame.vtbl = uintptr(unsafe.Pointer(&comInPlaceFrameVtbl[0]))
	heads.eventSink.vtbl = uintptr(unsafe.Pointer(&comEventSinkVtbl[0]))

	v.ptrClientSite = uintptr(unsafe.Pointer(&heads.clientSite))
	v.ptrInPlaceSite = uintptr(unsafe.Pointer(&heads.inPlaceSite))
	v.ptrInPlaceFrame = uintptr(unsafe.Pointer(&heads.inPlaceFrame))
	v.ptrEventSink = uintptr(unsafe.Pointer(&heads.eventSink))

	staLock.Lock()
	staHwndViews[hostHwnd] = v
	staViews[v.ptrClientSite] = v
	staViews[v.ptrInPlaceSite] = v
	staViews[v.ptrInPlaceFrame] = v
	staViews[v.ptrEventSink] = v
	staLock.Unlock()

	cleanupFailure := func() {
		w.finishCloseOnSTA()
	}

	var unk *ole.IUnknown
	if cached := b.cachedCLSID.Load(); cached != nil {
		unk, err = ole.CreateInstance(cached, ole.IID_IUnknown)
	}
	if unk == nil {
		for _, clsid := range rdpClientCLSIDs {
			unk, err = ole.CreateInstance(clsid, ole.IID_IUnknown)
			if err == nil && unk != nil {
				b.cachedCLSID.Store(clsid)
				break
			}
		}
	}
	if unk == nil {
		cleanupFailure()
		return fmt.Errorf("create MsRdpClient ActiveX control: %w", err)
	}
	v.unk = unk

	oleObj, err := queryRawInterface(unk, iidIOleObject)
	if err != nil {
		cleanupFailure()
		return fmt.Errorf("query IOleObject: %w", err)
	}
	v.oleObj = oleObj

	if err := callComHR(vtblSlot(oleObj, 3), uintptr(unsafe.Pointer(oleObj)), v.ptrClientSite); err != nil {
		cleanupFailure()
		return fmt.Errorf("IOleObject.SetClientSite: %w", err)
	}

	disp, err := unk.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		cleanupFailure()
		return fmt.Errorf("query IDispatch: %w", err)
	}
	v.disp = disp

	if err := b.attachEventSinkOnSTA(v); err != nil {
		if b.logger != nil {
			b.logger.Warn("attach RDP ActiveX event sink failed", "err", err)
		}
	}

	deskW, deskH := clampDesktopSize(width, height)
	v.lastDeskW = deskW
	v.lastDeskH = deskH
	if err := configureRDPDispatch(v, params, deskW, deskH); err != nil {
		cleanupFailure()
		return err
	}

	clientRect := winRECT{Left: 0, Top: 0, Right: width, Bottom: height}
	verbInPlace := int32(oleiVerbInPlaceActivate)
	if err := callComHR(
		vtblSlot(oleObj, 11), // DoVerb
		uintptr(unsafe.Pointer(oleObj)),
		uintptr(verbInPlace),
		0,
		v.ptrClientSite,
		0,
		hostHwnd,
		uintptr(unsafe.Pointer(&clientRect)),
	); err != nil {
		cleanupFailure()
		return fmt.Errorf("IOleObject.DoVerb(InPlaceActivate): %w", err)
	}

	inPlaceObj, err := queryRawInterface(unk, iidIOleInPlaceObject)
	if err == nil && inPlaceObj != nil {
		v.inPlaceObj = inPlaceObj
		_ = callComHR(
			vtblSlot(inPlaceObj, 7), // SetObjectRects
			uintptr(unsafe.Pointer(inPlaceObj)),
			uintptr(unsafe.Pointer(&clientRect)),
			uintptr(unsafe.Pointer(&clientRect)),
		)
	}

	res, err := oleutil.CallMethod(disp, "Connect")
	if res != nil {
		_ = res.Clear()
	}
	if err != nil {
		cleanupFailure()
		return fmt.Errorf("MsRdpClient.Connect: %w", err)
	}
	if b.logger != nil {
		b.logger.Info("embedded rdp connect initiated", "panel_id", params.PanelID)
	}
	b.requestSyncKbdHook()

	runtime.KeepAlive(v)
	return nil
}

func (b *windowsEmbedBackend) attachEventSinkOnSTA(v *embeddedView) error {
	cpcDisp, err := v.unk.QueryInterface(ole.IID_IConnectionPointContainer)
	if err != nil {
		return err
	}
	cpc := (*ole.IConnectionPointContainer)(unsafe.Pointer(cpcDisp))
	defer cpc.Release()

	var cp *ole.IConnectionPoint
	if err := cpc.FindConnectionPoint(iidIMsTscAxEvents, &cp); err != nil {
		return err
	}
	cookie, err := cp.Advise(ptrToIUnknown(v.ptrEventSink))
	if err != nil {
		cp.Release()
		return err
	}
	v.connPoint = cp
	v.adviseCookie = cookie
	return nil
}

func configureRDPDispatch(v *embeddedView, params EmbedViewParams, deskW, deskH int32) error {
	disp := v.disp
	if err := putDispProp(disp, "Server", params.ConnectHost); err != nil {
		return fmt.Errorf("set RDP Server: %w", err)
	}
	if params.Username != "" {
		_ = putDispProp(disp, "UserName", params.Username)
		if params.Domain != "" && !strings.ContainsAny(params.Username, `\@`) {
			_ = putDispProp(disp, "Domain", params.Domain)
		}
	}
	colorDepth := int32(32)
	if params.Options.ColorDepth == 16 || params.Options.ColorDepth == 24 || params.Options.ColorDepth == 32 {
		colorDepth = int32(params.Options.ColorDepth)
	}
	_ = putDispProp(disp, "FullScreen", false)
	_ = putDispProp(disp, "ColorDepth", colorDepth)
	_ = putDispProp(disp, "DesktopWidth", deskW)
	_ = putDispProp(disp, "DesktopHeight", deskH)

	isXRDP := params.Options.ServerType == store.RDPServerXRDP

	for _, propName := range []string{"AdvancedSettings9", "AdvancedSettings8", "AdvancedSettings7", "AdvancedSettings5", "AdvancedSettings2"} {
		advVar, err := oleutil.GetProperty(disp, propName)
		if err != nil || advVar == nil {
			continue
		}
		adv := advVar.ToIDispatch()
		if adv != nil {
			_ = putDispProp(adv, "RDPPort", int32(params.ConnectPort))
			_ = putDispProp(adv, "EnableCredSspSupport", !isXRDP)
			_ = putDispProp(adv, "NegotiateSecurityLayer", true)

			authLevel := int32(0)
			if params.Options.IgnoreCertWarning != nil && !*params.Options.IgnoreCertWarning {
				authLevel = 2
			}
			_ = putDispProp(adv, "AuthenticationLevel", authLevel)
			_ = putDispProp(adv, "SmartSizing", true)

			clip := true
			if params.Options.RedirectClipboard != nil {
				clip = *params.Options.RedirectClipboard
			}
			_ = putDispProp(adv, "RedirectClipboard", clip)
			_ = putDispProp(adv, "RedirectDrives", params.Options.RedirectDrives)
			_ = putDispProp(adv, "ConnectToAdministerServer", params.Options.AdminSession)
			_ = putDispProp(adv, "DisplayConnectionBar", false)
			_ = putDispProp(adv, "EnableAutoReconnect", true)
			_ = putDispProp(adv, "GrabFocusOnConnect", false)
			_ = putDispProp(adv, "EnableWindowsKey", int32(1))
			_ = putDispProp(adv, "HotKeyFocusReleaseLeft", int32(vkLeft))
			_ = putDispProp(adv, "HotKeyFocusReleaseRight", int32(vkRight))

			audioMode := int32(0)
			switch params.Options.AudioMode {
			case store.RDPAudioRemote:
				audioMode = 1
			case store.RDPAudioNone:
				audioMode = 2
			}
			_ = putDispProp(adv, "AudioRedirectionMode", audioMode)
		}
		// VariantClear releases the IDispatch inside advVar; do NOT also call adv.Release()
		// (ToIDispatch does not AddRef, so calling both double-releases MsRdpClient and crashes).
		_ = advVar.Clear()
		break
	}

	hookMode := int32(1) // Default: send Windows key combos (Alt+Tab, Win, etc.) to remote whenever focused.
	switch params.Options.KeyboardHookMode {
	case store.RDPKeyboardLocal:
		hookMode = 0
	case store.RDPKeyboardFullscreen:
		hookMode = 2
	}
	for _, propName := range []string{"SecuredSettings3", "SecuredSettings2", "SecuredSettings"} {
		secVar, err := oleutil.GetProperty(disp, propName)
		if err != nil || secVar == nil {
			continue
		}
		sec := secVar.ToIDispatch()
		if sec != nil {
			_ = putDispProp(sec, "KeyboardHookMode", hookMode)
		}
		// VariantClear releases the IDispatch inside secVar; do NOT also call sec.Release().
		_ = secVar.Clear()
		if sec != nil {
			break
		}
	}

	if ext, err := queryRawInterface(v.unk, iidIMsRdpExtendedSettings); err == nil && ext != nil {
		bstr := ole.SysAllocString("AllowAxToContainerEvents")
		val := ole.NewVariant(ole.VT_BOOL, 0xffff)
		_ = callComHR(
			vtblSlot(ext, 3), // IMsRdpExtendedSettings::put_Property
			uintptr(unsafe.Pointer(ext)),
			uintptr(unsafe.Pointer(bstr)),
			uintptr(unsafe.Pointer(&val)),
		)
		runtime.KeepAlive(val)
		_ = val.Clear()
		_ = ole.SysFreeString(bstr)
		ext.Release()
	}

	if !params.PromptCredentials && params.Password != "" {
		ns, err := queryRawInterface(v.unk, iidIMsTscNonScript)
		if err == nil && ns != nil {
			bstr := ole.SysAllocString(params.Password)
			_ = callComHR(vtblSlot(ns, 3), uintptr(unsafe.Pointer(ns)), uintptr(unsafe.Pointer(bstr)))
			_ = ole.SysFreeString(bstr)
			ns.Release()
		}
	}
	return nil
}

func setWindowTitleW(hwnd uintptr, title string) {
	if hwnd == 0 {
		return
	}
	ptr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	_, _, _ = procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(ptr)))
}

func (w *viewWorker) updateActiveXRectOnSTA(v *embeddedView) {
	if v == nil || v.inPlaceObj == nil || v.hostHwnd == 0 {
		return
	}
	var rc winRECT
	_, _, _ = procGetClientRect.Call(v.hostHwnd, uintptr(unsafe.Pointer(&rc)))
	if rc.Right <= 0 || rc.Bottom <= 0 {
		return
	}
	_ = callComHR(
		vtblSlot(v.inPlaceObj, 7),
		uintptr(unsafe.Pointer(v.inPlaceObj)),
		uintptr(unsafe.Pointer(&rc)),
		uintptr(unsafe.Pointer(&rc)),
	)
}

func (w *viewWorker) setWindowModeOnSTA(mode WindowMode, title string) error {
	return w.setWindowModeWithHWNDOnSTA(mode, title, 0)
}

func (w *viewWorker) setWindowModeWithHWNDOnSTA(mode WindowMode, title string, targetHWND uintptr) error {
	v := w.view
	if v == nil || v.closing.Load() || v.destroyed.Load() || v.hostHwnd == 0 {
		return store.ErrNotFound
	}
	if v.windowMode == mode {
		if mode == WindowModeNativePopout && title != "" {
			setWindowTitleW(v.hostHwnd, title)
			return nil
		}
		if mode == WindowModeWebPopout && targetHWND != 0 && v.popoutHwnd != targetHWND {
			// Fall through to attach to the new targetHWND.
		} else {
			return nil
		}
	}

	switch mode {
	case WindowModeNativePopout:
		v.popoutHwnd = 0
		var clientRC winRECT
		_, _, _ = procGetClientRect.Call(v.hostHwnd, uintptr(unsafe.Pointer(&clientRC)))
		clientW := clientRC.Right - clientRC.Left
		clientH := clientRC.Bottom - clientRC.Top
		var screenX, screenY int32
		if v.bounds.Width >= 20 && v.bounds.Height >= 20 {
			bx, by, bw, bh := w.backend.calcScreenRect(v.bounds)
			screenX, screenY = bx, by
			if clientW <= 0 || clientH <= 0 || !v.shown {
				clientW, clientH = bw, bh
			}
		} else {
			pt := winPOINT{X: 0, Y: 0}
			_, _, _ = procClientToScreen.Call(v.hostHwnd, uintptr(unsafe.Pointer(&pt)))
			screenX, screenY = pt.X, pt.Y
		}
		clientW = max(clientW, 640)
		clientH = max(clientH, 480)

		style := uintptr(wsOverlappedWindow | wsClipChildren | wsClipSiblings)
		exStyle := uintptr(wsExAppWindow)
		adj := winRECT{Left: 0, Top: 0, Right: clientW, Bottom: clientH}
		_, _, _ = procAdjustWindowRectEx.Call(
			uintptr(unsafe.Pointer(&adj)),
			style,
			0,
			exStyle,
		)
		winW := adj.Right - adj.Left
		winH := adj.Bottom - adj.Top
		winX := screenX + adj.Left
		winY := screenY + adj.Top

		_, _, _ = procShowWindow.Call(v.hostHwnd, swHide)
		_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlStyle, style)
		curEx, _, _ := procGetWindowLongPtrW.Call(v.hostHwnd, gwlExStyle)
		newEx := (curEx &^ uintptr(wsExToolWindow)) | exStyle
		_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlExStyle, newEx)
		_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlpHwndParent, 0)
		v.ownerAttached = false

		if title == "" {
			title = "RDP — Testbench"
		}
		setWindowTitleW(v.hostHwnd, title)

		_, _, _ = procSetWindowPos.Call(
			v.hostHwnd,
			0,
			uintptr(winX),
			uintptr(winY),
			uintptr(winW),
			uintptr(winH),
			uintptr(swpFrameChanged|swpShowWindow),
		)
		_, _, _ = procShowWindow.Call(v.hostHwnd, swShow)
		_, _, _ = procSetForegroundWindow.Call(v.hostHwnd)
		v.windowMode = WindowModeNativePopout
		v.shown = true

		w.updateActiveXRectOnSTA(v)
		if v.state == "active" && v.params.Options.ServerType != store.RDPServerXRDP {
			w.scheduleDisplayResizeOnSTA(v, clientW, clientH)
		}
		return nil

	case WindowModeEmbedded:
		v.popoutHwnd = 0
		_, _, _ = procShowWindow.Call(v.hostHwnd, swHide)
		_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlpHwndParent, 0)
		v.ownerAttached = false
		style := uintptr(wsPopup | wsClipChildren | wsClipSiblings)
		_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlStyle, style)
		curEx, _, _ := procGetWindowLongPtrW.Call(v.hostHwnd, gwlExStyle)
		newEx := (curEx &^ uintptr(wsExAppWindow)) | uintptr(wsExToolWindow)
		_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlExStyle, newEx)

		mainHwnd := w.backend.mainHwnd.Load()
		if mainHwnd != 0 {
			_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlpHwndParent, mainHwnd)
			v.ownerAttached = true
		}
		setWindowTitleW(v.hostHwnd, "")

		_, _, _ = procSetWindowPos.Call(
			v.hostHwnd,
			0,
			0, 0, 0, 0,
			uintptr(swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged),
		)
		v.windowMode = WindowModeEmbedded
		v.bounds = v.embeddedBounds
		v.shown = false
		w.syncPositionOnSTA(true)
		return nil

	case WindowModeWebPopout:
		_, _, _ = procShowWindow.Call(v.hostHwnd, swHide)
		_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlpHwndParent, 0)
		v.ownerAttached = false
		if targetHWND != 0 {
			v.popoutHwnd = targetHWND
			style := uintptr(wsPopup | wsClipChildren | wsClipSiblings)
			_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlStyle, style)
			curEx, _, _ := procGetWindowLongPtrW.Call(v.hostHwnd, gwlExStyle)
			newEx := (curEx &^ uintptr(wsExAppWindow)) | uintptr(wsExToolWindow)
			_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlExStyle, newEx)
			_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlpHwndParent, targetHWND)
			v.ownerAttached = true
			_, _, _ = procSetWindowPos.Call(
				v.hostHwnd,
				0,
				0, 0, 0, 0,
				uintptr(swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged),
			)
		}
		v.windowMode = WindowModeWebPopout
		v.bounds.Visible = false
		v.shown = false
		w.syncPositionOnSTA(false)
		return nil

	default:
		return fmt.Errorf("%w: invalid window_mode %q", store.ErrInvalid, mode)
	}
}

func (w *viewWorker) focusOnSTA() error {
	v := w.view
	if v == nil || v.closing.Load() || v.destroyed.Load() || v.hostHwnd == 0 {
		return store.ErrNotFound
	}
	if v.windowMode == WindowModeNativePopout {
		iconic, _, _ := procIsIconic.Call(v.hostHwnd)
		if iconic != 0 {
			_, _, _ = procShowWindow.Call(v.hostHwnd, swRestore)
		} else if !v.shown {
			_, _, _ = procShowWindow.Call(v.hostHwnd, swShow)
			v.shown = true
		}
		_, _, _ = procSetForegroundWindow.Call(v.hostHwnd)
		return nil
	}
	mainHwnd := w.backend.mainHwnd.Load()
	if mainHwnd != 0 {
		iconic, _, _ := procIsIconic.Call(mainHwnd)
		if iconic != 0 {
			_, _, _ = procShowWindow.Call(mainHwnd, swRestore)
		}
		_, _, _ = procSetForegroundWindow.Call(mainHwnd)
	}
	return nil
}

func (w *viewWorker) releaseFocusOnSTA() {
	v := w.view
	if v == nil || v.closing.Load() || v.destroyed.Load() {
		return
	}
	target := w.backend.mainHwnd.Load()
	if v.windowMode == WindowModeWebPopout && v.popoutHwnd != 0 {
		target = v.popoutHwnd
	}
	if target == 0 {
		return
	}
	iconic, _, _ := procIsIconic.Call(target)
	if iconic != 0 {
		_, _, _ = procShowWindow.Call(target, swRestore)
	}
	_, _, _ = procSetForegroundWindow.Call(target)
}

func (w *viewWorker) syncPositionOnSTA(allowDisplayResize bool) {
	v := w.view
	if v == nil || v.closing.Load() || v.destroyed.Load() || v.hostHwnd == 0 {
		return
	}
	if v.windowMode == WindowModeNativePopout {
		return
	}
	b := w.backend
	targetHwnd := b.mainHwnd.Load()
	if v.windowMode == WindowModeWebPopout {
		if v.popoutHwnd == 0 {
			v.shown = false
			_, _, _ = procShowWindow.Call(v.hostHwnd, swHide)
			return
		}
		targetHwnd = v.popoutHwnd
	}

	minimized := false
	if targetHwnd != 0 {
		r, _, _ := procIsIconic.Call(targetHwnd)
		minimized = r != 0
	}

	occluded := v.panelOccluded
	if v.windowMode == WindowModeEmbedded {
		occluded = occluded || b.mainOccluded.Load()
	}

	visible := v.readyToShow && v.bounds.Visible && !occluded && !minimized && v.bounds.Width >= 20 && v.bounds.Height >= 20
	if !visible {
		v.shown = false
		_, _, _ = procShowWindow.Call(v.hostHwnd, swHide)
		return
	}

	wasShown := v.shown
	newlyAttached := false
	if !v.ownerAttached && targetHwnd != 0 {
		_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlpHwndParent, targetHwnd)
		v.ownerAttached = true
		newlyAttached = true
	}

	flags := uintptr(swpNoZOrder | swpNoActivate)
	insertAfter := uintptr(0)
	if !wasShown || newlyAttached {
		if targetHwnd != 0 {
			prev, _, _ := procGetWindow.Call(targetHwnd, gwHwndPrev)
			if prev != v.hostHwnd {
				insertAfter = prev
				flags = uintptr(swpNoActivate | swpShowWindow)
			}
		} else {
			flags = uintptr(swpNoActivate | swpShowWindow)
		}
	}

	x, y, width, height := b.calcScreenRectForHWND(targetHwnd, v.bounds)
	_, _, _ = procSetWindowPos.Call(
		v.hostHwnd,
		insertAfter,
		uintptr(x),
		uintptr(y),
		uintptr(width),
		uintptr(height),
		flags,
	)
	if v.inPlaceObj != nil {
		rc := winRECT{Left: 0, Top: 0, Right: width, Bottom: height}
		_ = callComHR(
			vtblSlot(v.inPlaceObj, 7),
			uintptr(unsafe.Pointer(v.inPlaceObj)),
			uintptr(unsafe.Pointer(&rc)),
			uintptr(unsafe.Pointer(&rc)),
		)
	}
	_, _, _ = procShowWindow.Call(v.hostHwnd, swShowNoActivate)
	v.shown = true
	if !wasShown {
		_, _, _ = procRedrawWindow.Call(
			v.hostHwnd,
			0,
			0,
			rdwInvalidate|rdwErase|rdwAllChildren|rdwUpdateNow,
		)
	}

	if allowDisplayResize && v.state == "active" {
		w.scheduleDisplayResizeOnSTA(v, width, height)
	}
}

func (w *viewWorker) scheduleDisplayResizeOnSTA(v *embeddedView, width, height int32) {
	if v.resizeTimer != nil {
		v.resizeTimer.Stop()
	}
	deskW, deskH := clampDesktopSize(width, height)
	if deskW == v.lastDeskW && deskH == v.lastDeskH {
		return
	}
	delay := 400 * time.Millisecond
	if v.params.Options.ServerType == store.RDPServerXRDP {
		delay = 500 * time.Millisecond
		if !v.connectedAt.IsZero() {
			if since := time.Since(v.connectedAt); since < 2*time.Second {
				if remaining := 2*time.Second - since; remaining > delay {
					delay = remaining
				}
			}
		}
	}
	v.resizeTimer = time.AfterFunc(delay, func() {
		w.post(func() {
			if w.view != v || v.closing.Load() || v.destroyed.Load() || v.disp == nil || v.state != "active" {
				return
			}
			res, _ := oleutil.CallMethod(
				v.disp,
				"UpdateSessionDisplaySettings",
				uint32(deskW),
				uint32(deskH),
				uint32(deskW),
				uint32(deskH),
				uint32(0),
				uint32(100),
				uint32(100),
			)
			if res != nil {
				_ = res.Clear()
			}
			v.lastDeskW = deskW
			v.lastDeskH = deskH
		})
	})
}

func queryRDPConnected(disp *ole.IDispatch) int {
	if disp == nil {
		return 0
	}
	res, err := oleutil.GetProperty(disp, "Connected")
	if err != nil || res == nil {
		if res != nil {
			_ = res.Clear()
		}
		return 0
	}
	val := variantToInt(*res)
	_ = res.Clear()
	return val
}

func (w *viewWorker) beginCloseOnSTA() {
	v := w.view
	if v == nil || v.destroyed.Load() || v.closing.Load() {
		return
	}
	v.closing.Store(true)
	v.shown = false
	if v.resizeTimer != nil {
		v.resizeTimer.Stop()
		v.resizeTimer = nil
	}
	if v.activeTimer != nil {
		v.activeTimer.Stop()
		v.activeTimer = nil
	}
	if v.hostHwnd != 0 {
		_, _, _ = procShowWindow.Call(v.hostHwnd, swHide)
		if v.ownerAttached {
			_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlpHwndParent, 0)
			v.ownerAttached = false
		}
	}

	b := w.backend
	connected := queryRDPConnected(v.disp)
	if b.logger != nil {
		b.logger.Info("embedded rdp begin close", "panel_id", v.params.PanelID, "connected", connected, "state", v.state)
	}

	if connected != 0 && v.disp != nil {
		res, discErr := oleutil.CallMethod(v.disp, "Disconnect")
		if res != nil {
			_ = res.Clear()
		}
		if discErr != nil && queryRDPConnected(v.disp) == 0 {
			w.scheduleFinishCloseOnSTA(350 * time.Millisecond)
			return
		}
		v.closeTimer = time.AfterFunc(3*time.Second, func() {
			w.post(func() {
				if v != nil && !v.destroyed.Load() {
					if b.logger != nil {
						b.logger.Warn("embedded rdp close timeout, forcing COM teardown", "panel_id", v.params.PanelID)
					}
					w.finishCloseOnSTA()
				}
			})
		})
		return
	}

	w.scheduleFinishCloseOnSTA(350 * time.Millisecond)
}

func (w *viewWorker) scheduleFinishCloseOnSTA(delay time.Duration) {
	v := w.view
	if v == nil || v.destroyed.Load() || v.finishTimer != nil {
		return
	}
	v.finishTimer = time.AfterFunc(delay, func() {
		w.post(func() {
			if v != nil && !v.destroyed.Load() {
				w.finishCloseOnSTA()
			}
		})
	})
}

func (w *viewWorker) finishCloseOnSTA() {
	v := w.view
	if v == nil {
		_, _, _ = procPostQuitMessage.Call(0)
		return
	}
	if v.destroyed.Load() {
		return
	}
	v.destroyed.Store(true)
	w.view = nil

	if v.closeTimer != nil {
		v.closeTimer.Stop()
		v.closeTimer = nil
	}
	if v.finishTimer != nil {
		v.finishTimer.Stop()
		v.finishTimer = nil
	}
	if v.resizeTimer != nil {
		v.resizeTimer.Stop()
		v.resizeTimer = nil
	}
	if v.activeTimer != nil {
		v.activeTimer.Stop()
		v.activeTimer = nil
	}
	v.shown = false
	if v.hostHwnd != 0 {
		_, _, _ = procShowWindow.Call(v.hostHwnd, swHide)
		if v.ownerAttached {
			_, _, _ = procSetWindowLongPtrW.Call(v.hostHwnd, gwlpHwndParent, 0)
			v.ownerAttached = false
		}
	}

	if v.connPoint != nil {
		if v.adviseCookie != 0 {
			_ = v.connPoint.Unadvise(v.adviseCookie)
			v.adviseCookie = 0
		}
		v.connPoint.Release()
		v.connPoint = nil
	}
	if v.inPlaceObj != nil {
		_ = callComHR(vtblSlot(v.inPlaceObj, 6), uintptr(unsafe.Pointer(v.inPlaceObj))) // UIDeactivate
		_ = callComHR(vtblSlot(v.inPlaceObj, 5), uintptr(unsafe.Pointer(v.inPlaceObj))) // InPlaceDeactivate
		v.inPlaceObj.Release()
		v.inPlaceObj = nil
	}
	if v.oleObj != nil {
		_ = callComHR(vtblSlot(v.oleObj, 6), uintptr(unsafe.Pointer(v.oleObj)), oleCloseNoSave) // Close
		_ = callComHR(vtblSlot(v.oleObj, 3), uintptr(unsafe.Pointer(v.oleObj)), 0)              // SetClientSite(nil)
		v.oleObj.Release()
		v.oleObj = nil
	}
	if v.disp != nil {
		v.disp.Release()
		v.disp = nil
	}
	if v.unk != nil {
		v.unk.Release()
		v.unk = nil
	}
	if v.hostHwnd != 0 {
		staLock.Lock()
		delete(staHwndViews, v.hostHwnd)
		staLock.Unlock()
		w.backend.requestSyncKbdHook()
		_, _, _ = procDestroyWindow.Call(v.hostHwnd)
		v.hostHwnd = 0
	}

	rem := v.releaseRef()
	if w.backend.logger != nil {
		w.backend.logger.Info("embedded rdp finished close", "panel_id", v.params.PanelID, "remaining_com_refs", rem)
	}
	_, _, _ = procPostQuitMessage.Call(0)
}

func (b *windowsEmbedBackend) calcScreenRect(bounds EmbedBounds) (x, y, w, h int32) {
	return b.calcScreenRectForHWND(b.mainHwnd.Load(), bounds)
}

func (b *windowsEmbedBackend) calcScreenRectForHWND(targetHwnd uintptr, bounds EmbedBounds) (x, y, w, h int32) {
	w = int32(math.Round(bounds.Width))
	h = int32(math.Round(bounds.Height))
	if targetHwnd == 0 {
		return int32(math.Round(bounds.X)), int32(math.Round(bounds.Y)), max(w, 64), max(h, 64)
	}

	var client winRECT
	_, _, _ = procGetClientRect.Call(targetHwnd, uintptr(unsafe.Pointer(&client)))
	origin := winPOINT{X: 0, Y: 0}
	_, _, _ = procClientToScreen.Call(targetHwnd, uintptr(unsafe.Pointer(&origin)))

	scaleX := 1.0
	scaleY := 1.0
	if bounds.ViewportWidth > 0 && client.Right > 0 {
		scaleX = float64(client.Right) / bounds.ViewportWidth
	}
	if bounds.ViewportHeight > 0 && client.Bottom > 0 {
		scaleY = float64(client.Bottom) / bounds.ViewportHeight
	}

	x = origin.X + int32(math.Round(bounds.X*scaleX))
	y = origin.Y + int32(math.Round(bounds.Y*scaleY))
	w = max(int32(math.Round(bounds.Width*scaleX)), 64)
	h = max(int32(math.Round(bounds.Height*scaleY)), 64)
	return x, y, w, h
}

func clampDesktopSize(w, h int32) (int32, int32) {
	dw := max(w, 640)
	dw -= dw % 4
	dh := max(h, 480)
	dh -= dh % 2
	return dw, dh
}

func putDispProp(disp *ole.IDispatch, name string, val any) error {
	v, err := oleutil.PutProperty(disp, name, val)
	if v != nil {
		_ = v.Clear()
	}
	return err
}

func vtblSlot(unk *ole.IUnknown, idx int) uintptr {
	tbl := (*comVtbl)(unsafe.Pointer(unk.RawVTable))
	return tbl[idx]
}

func queryRawInterface(unk *ole.IUnknown, iid *ole.GUID) (*ole.IUnknown, error) {
	var out *ole.IUnknown
	hr, _, _ := syscall.SyscallN(
		unk.VTable().QueryInterface,
		uintptr(unsafe.Pointer(unk)),
		uintptr(unsafe.Pointer(iid)),
		uintptr(unsafe.Pointer(&out)),
	)
	if hr != 0 {
		return nil, ole.NewError(hr)
	}
	return out, nil
}

func callComHR(proc uintptr, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(proc, args...)
	if int32(hr) < 0 {
		return ole.NewError(hr)
	}
	return nil
}

func getCurrentPID() uint32 {
	pid, _, _ := procGetCurrentProcessId.Call()
	return uint32(pid)
}

func logWin32CallbackPanic(name string, r any) {
	slog.Default().Error("embedded rdp Win32/COM callback panic", "callback", name, "panic", r, "stack", string(debug.Stack()))
}

func enumMainWindowProc(hwnd uintptr, _ uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 1
			logWin32CallbackPanic("enumMainWindowProc", r)
		}
	}()
	var pid uint32
	_, _, _ = procGetWindowThreadProcID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid != enumWinTargetPID {
		return 1
	}
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	if vis == 0 {
		return 1
	}
	owner, _, _ := procGetWindow.Call(hwnd, gwOwner)
	if owner != 0 {
		return 1
	}
	clsBuf := make([]uint16, 128)
	cn, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&clsBuf[0])), uintptr(len(clsBuf)))
	if cn > 0 && windows.UTF16ToString(clsBuf[:cn]) == embeddedRDPHostClass {
		return 1
	}
	buf := make([]uint16, 128)
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	title := windows.UTF16ToString(buf[:n])
	if title == "Testbench" {
		enumWinPreferred = hwnd
		return 0
	}
	if enumWinFallback == 0 {
		enumWinFallback = hwnd
	}
	return 1
}

func findMainWindowHWND() uintptr {
	initStaticCOMTables()
	enumWinMu.Lock()
	defer enumWinMu.Unlock()

	enumWinTargetPID = getCurrentPID()
	enumWinPreferred = 0
	enumWinFallback = 0
	_, _, _ = procEnumWindows.Call(comEnumWinProc, 0)
	if enumWinPreferred != 0 {
		return enumWinPreferred
	}
	return enumWinFallback
}

func lookupView(this uintptr) *embeddedView {
	staLock.Lock()
	v := staViews[this]
	staLock.Unlock()
	return v
}

func lookupViewByHwnd(hwnd uintptr) *embeddedView {
	if hwnd == 0 {
		return nil
	}
	staLock.Lock()
	v := staHwndViews[hwnd]
	staLock.Unlock()
	return v
}

func findActiveViewForForeground(fg uintptr) *embeddedView {
	if fg == 0 {
		return nil
	}
	type hwndView struct {
		hwnd uintptr
		view *embeddedView
	}
	staLock.Lock()
	if v, ok := staHwndViews[fg]; ok {
		staLock.Unlock()
		return v
	}
	candidates := make([]hwndView, 0, len(staHwndViews))
	for hwnd, v := range staHwndViews {
		if hwnd != 0 && v != nil {
			candidates = append(candidates, hwndView{hwnd: hwnd, view: v})
		}
	}
	staLock.Unlock()

	for _, c := range candidates {
		isChild, _, _ := procIsChild.Call(c.hwnd, fg)
		if isChild != 0 {
			return c.view
		}
	}
	return nil
}

func kbdLowLevelHookProc(nCode, wParam, lParam uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			logWin32CallbackPanic("kbdLowLevelHookProc", r)
			ret, _, _ = procCallNextHookEx.Call(0, nCode, wParam, lParam)
		}
	}()
	const llkhfInjected = 0x10
	if int32(nCode) >= 0 && (wParam == wmKeyDown || wParam == wmSysKeyDown) && lParam != 0 {
		kb := *(**kbdLLHookStruct)(unsafe.Pointer(&lParam))
		if (kb.Flags&llkhfInjected) == 0 && kb.VkCode == vkHome {
			ctrlState, _, _ := procGetAsyncKeyState.Call(vkControl)
			altState, _, _ := procGetAsyncKeyState.Call(vkMenu)
			if (int16(ctrlState)&-32768) != 0 && (int16(altState)&-32768) != 0 {
				fg, _, _ := procGetForegroundWindow.Call()
				if v := findActiveViewForForeground(fg); v != nil && !v.closing.Load() && !v.destroyed.Load() {
					if w := v.worker; w != nil {
						w.post(func() {
							w.releaseFocusOnSTA()
						})
					}
					return 1
				}
			}
		}
	}
	ret, _, _ = procCallNextHookEx.Call(0, nCode, wParam, lParam)
	return ret
}

func hostWndProc(hwnd, msg, wParam, lParam uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			logWin32CallbackPanic("hostWndProc", r)
		}
	}()
	v := lookupViewByHwnd(hwnd)
	switch msg {
	case wmClose:
		if v != nil && !v.closing.Load() && !v.destroyed.Load() && v.windowMode == WindowModeNativePopout {
			if v.worker != nil {
				_ = v.worker.setWindowModeOnSTA(WindowModeEmbedded, "")
			}
			if v.params.OnWindowModeChange != nil {
				go v.params.OnWindowModeChange(WindowModeEmbedded)
			}
		}
		return 0
	case wmDestroy:
		return 0
	case wmActivate:
		if (wParam&0xFFFF) != waInactive && v != nil && !v.closing.Load() && !v.destroyed.Load() && v.worker != nil && v.worker.backend != nil {
			v.worker.backend.requestSyncKbdHook()
		}
	case wmSize:
		if v != nil && !v.closing.Load() && !v.destroyed.Load() && v.windowMode == WindowModeNativePopout {
			if wParam != sizeMinimized {
				width := int32(lParam & 0xFFFF)
				height := int32((lParam >> 16) & 0xFFFF)
				if width > 0 && height > 0 && v.worker != nil {
					v.worker.updateActiveXRectOnSTA(v)
					if v.state == "active" && v.params.Options.ServerType != store.RDPServerXRDP {
						v.worker.scheduleDisplayResizeOnSTA(v, width, height)
					}
				}
			}
		}
		return 0
	case wmGetMinMaxInfo:
		if v != nil && !v.closing.Load() && !v.destroyed.Load() && v.windowMode == WindowModeNativePopout && lParam != 0 {
			mmi := *(**winMINMAXINFO)(unsafe.Pointer(&lParam))
			mmi.PtMinTrackSize.X = 640
			mmi.PtMinTrackSize.Y = 480
			return 0
		}
	case wmDpiChanged:
		if v != nil && !v.closing.Load() && !v.destroyed.Load() && v.windowMode == WindowModeNativePopout && lParam != 0 {
			suggested := *(**winRECT)(unsafe.Pointer(&lParam))
			w := suggested.Right - suggested.Left
			h := suggested.Bottom - suggested.Top
			_, _, _ = procSetWindowPos.Call(
				hwnd,
				0,
				uintptr(suggested.Left),
				uintptr(suggested.Top),
				uintptr(w),
				uintptr(h),
				uintptr(swpNoZOrder|swpNoActivate),
			)
			if v.worker != nil {
				v.worker.updateActiveXRectOnSTA(v)
			}
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return r
}

func mainWinEventHookProc(hook uintptr, event uint32, hwnd uintptr, idObject, idChild int32, eventThread, eventTime uint32) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			logWin32CallbackPanic("mainWinEventHookProc", r)
		}
	}()
	staLock.Lock()
	b := staBackends[hwnd]
	staLock.Unlock()
	if b == nil {
		return 0
	}
	if event == eventSystemMinimizeStart || event == eventSystemMinimizeEnd || (event == eventObjectLocationChange && idObject == 0 && idChild == 0) {
		b.mu.Lock()
		workers := make([]*viewWorker, 0, len(b.workers))
		for _, w := range b.workers {
			workers = append(workers, w)
		}
		b.mu.Unlock()
		for _, w := range workers {
			w.post(func() {
				if w.view == nil || w.view.windowMode == WindowModeNativePopout {
					return
				}
				w.syncPositionOnSTA(false)
			})
		}
	}
	return 0
}

func siteQueryInterface(this uintptr, riid *ole.GUID, ppv *uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = uintptr(ole.E_NOINTERFACE)
			logWin32CallbackPanic("siteQueryInterface", r)
		}
	}()
	if ppv == nil {
		return uintptr(ole.E_POINTER)
	}
	*ppv = 0
	v := lookupView(this)
	if v == nil || riid == nil {
		return uintptr(ole.E_NOINTERFACE)
	}
	switch {
	case ole.IsEqualGUID(riid, ole.IID_IUnknown), ole.IsEqualGUID(riid, iidIOleClientSite):
		v.refCount.Add(1)
		*ppv = v.ptrClientSite
		return uintptr(ole.S_OK)
	case ole.IsEqualGUID(riid, iidIOleInPlaceSite):
		v.refCount.Add(1)
		*ppv = v.ptrInPlaceSite
		return uintptr(ole.S_OK)
	case ole.IsEqualGUID(riid, iidIOleWindow):
		v.refCount.Add(1)
		*ppv = v.ptrInPlaceSite
		return uintptr(ole.S_OK)
	case ole.IsEqualGUID(riid, iidIOleInPlaceFrame), ole.IsEqualGUID(riid, iidIOleInPlaceUIWin):
		v.refCount.Add(1)
		*ppv = v.ptrInPlaceFrame
		return uintptr(ole.S_OK)
	default:
		return uintptr(ole.E_NOINTERFACE)
	}
}

func siteAddRef(this uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 1
			logWin32CallbackPanic("siteAddRef", r)
		}
	}()
	v := lookupView(this)
	if v == nil {
		return 1
	}
	return uintptr(v.refCount.Add(1))
}

func siteRelease(this uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = 0
			logWin32CallbackPanic("siteRelease", r)
		}
	}()
	v := lookupView(this)
	if v == nil {
		return 0
	}
	return uintptr(v.releaseRef())
}

func siteGetContainer(_ uintptr, ppContainer *uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = uintptr(ole.E_NOINTERFACE)
			logWin32CallbackPanic("siteGetContainer", r)
		}
	}()
	if ppContainer != nil {
		*ppContainer = 0
	}
	return uintptr(ole.E_NOINTERFACE)
}

func inPlaceGetWindow(this uintptr, phwnd *uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = uintptr(ole.E_FAIL)
			logWin32CallbackPanic("inPlaceGetWindow", r)
		}
	}()
	if phwnd == nil {
		return uintptr(ole.E_POINTER)
	}
	v := lookupView(this)
	if v == nil {
		*phwnd = 0
		return uintptr(ole.E_FAIL)
	}
	*phwnd = v.hostHwnd
	return uintptr(ole.S_OK)
}

func inPlaceSiteGetWindowContext(
	this uintptr,
	ppFrame *uintptr,
	ppDoc *uintptr,
	lprcPos *winRECT,
	lprcClip *winRECT,
	lpFrameInfo *oleInPlaceFrameInfo,
) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = uintptr(ole.E_FAIL)
			logWin32CallbackPanic("inPlaceSiteGetWindowContext", r)
		}
	}()
	v := lookupView(this)
	if v == nil {
		return uintptr(ole.E_FAIL)
	}
	if ppFrame != nil {
		v.refCount.Add(1)
		*ppFrame = v.ptrInPlaceFrame
	}
	if ppDoc != nil {
		*ppDoc = 0
	}
	var rc winRECT
	_, _, _ = procGetClientRect.Call(v.hostHwnd, uintptr(unsafe.Pointer(&rc)))
	if lprcPos != nil {
		*lprcPos = rc
	}
	if lprcClip != nil {
		*lprcClip = rc
	}
	if lpFrameInfo != nil {
		lpFrameInfo.FMDIApp = 0
		lpFrameInfo.HwndFrame = v.hostHwnd
		lpFrameInfo.HAccel = 0
		lpFrameInfo.CAccelEntries = 0
	}
	return uintptr(ole.S_OK)
}

func sinkQueryInterface(this uintptr, riid *ole.GUID, ppv *uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = uintptr(ole.E_NOINTERFACE)
			logWin32CallbackPanic("sinkQueryInterface", r)
		}
	}()
	if ppv == nil {
		return uintptr(ole.E_POINTER)
	}
	*ppv = 0
	v := lookupView(this)
	if v == nil || riid == nil {
		return uintptr(ole.E_NOINTERFACE)
	}
	if ole.IsEqualGUID(riid, ole.IID_IUnknown) || ole.IsEqualGUID(riid, ole.IID_IDispatch) || ole.IsEqualGUID(riid, iidIMsTscAxEvents) {
		v.refCount.Add(1)
		*ppv = v.ptrEventSink
		return uintptr(ole.S_OK)
	}
	return uintptr(ole.E_NOINTERFACE)
}

func sinkGetTypeInfoCount(_ uintptr, pctinfo *uint32) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = uintptr(ole.E_FAIL)
			logWin32CallbackPanic("sinkGetTypeInfoCount", r)
		}
	}()
	if pctinfo != nil {
		*pctinfo = 0
	}
	return uintptr(ole.S_OK)
}

func sinkGetTypeInfo(_ uintptr, _ uint32, _ uint32, ppTInfo *uintptr) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = uintptr(ole.E_NOTIMPL)
			logWin32CallbackPanic("sinkGetTypeInfo", r)
		}
	}()
	if ppTInfo != nil {
		*ppTInfo = 0
	}
	return uintptr(ole.E_NOTIMPL)
}

func sinkGetIDsOfNames(_ uintptr, _ *ole.GUID, _ **uint16, cNames uint32, _ uint32, rgDispId *int32) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = dispEUnknownName
			logWin32CallbackPanic("sinkGetIDsOfNames", r)
		}
	}()
	if cNames > 0 && rgDispId != nil {
		*rgDispId = -1
	}
	return dispEUnknownName
}

func sinkInvoke(
	this uintptr,
	dispID int32,
	_ *ole.GUID,
	_ uint32,
	_ uint16,
	pDispParams *winDispParams,
	_ *ole.VARIANT,
	_ *ole.EXCEPINFO,
	_ *uint32,
) (ret uintptr) {
	defer func() {
		if r := recover(); r != nil {
			ret = uintptr(ole.S_OK)
			logWin32CallbackPanic("sinkInvoke", r)
		}
	}()
	v := lookupView(this)
	if v == nil || v.destroyed.Load() {
		return uintptr(ole.S_OK)
	}

	if v.closing.Load() {
		switch dispID {
		case 4, 10:
			code := 0
			if pDispParams != nil && pDispParams.CArgs >= 1 && pDispParams.Rgvarg != nil {
				code = variantToInt(*pDispParams.Rgvarg)
			}
			if dispID == 4 {
				v.state = "disconnected"
			} else {
				v.state = "error"
			}
			b := v.backend
			if b.logger != nil {
				b.logger.Info("embedded rdp closing signal received", "panel_id", v.params.PanelID, "disp_id", dispID, "code", code)
			}
			if w := v.worker; w != nil {
				w.post(func() {
					w.scheduleFinishCloseOnSTA(350 * time.Millisecond)
				})
			}
		}
		return uintptr(ole.S_OK)
	}

	switch dispID {
	case 1: // OnConnecting
		v.state = "connecting"
		if v.params.OnEvent != nil {
			go v.params.OnEvent("connecting", "", 0)
		}
	case 2: // OnConnected
		isXRDP := v.params.Options.ServerType == store.RDPServerXRDP
		if isXRDP {
			v.state = "active"
		} else {
			v.state = "connected"
		}
		if w := v.worker; w != nil {
			w.post(func() {
				if w.view != v || v.closing.Load() || v.destroyed.Load() {
					return
				}
				v.connectedAt = time.Now()
				v.readyToShow = true
				w.syncPositionOnSTA(false)
				w.backend.requestSyncKbdHook()
				if !isXRDP && v.state == "connected" {
					if v.activeTimer != nil {
						v.activeTimer.Stop()
					}
					v.activeTimer = time.AfterFunc(5*time.Second, func() {
						w.post(func() {
							if w.view != v || v.closing.Load() || v.destroyed.Load() || v.state != "connected" {
								return
							}
							v.state = "active"
							if v.params.OnEvent != nil {
								go v.params.OnEvent("active", "", 0)
							}
						})
					})
				}
			})
		}
		if v.params.OnEvent != nil {
			if isXRDP {
				go v.params.OnEvent("active", "", 0)
			} else {
				go v.params.OnEvent("connected", "", 0)
			}
		}
	case 3: // OnLoginComplete
		v.state = "active"
		if w := v.worker; w != nil {
			w.post(func() {
				if w.view != v || v.closing.Load() || v.destroyed.Load() {
					return
				}
				if v.activeTimer != nil {
					v.activeTimer.Stop()
					v.activeTimer = nil
				}
				v.connectedAt = time.Now()
				v.readyToShow = true
				w.syncPositionOnSTA(false)
				w.backend.requestSyncKbdHook()
				if v.shown && v.hostHwnd != 0 {
					_, _, _ = procRedrawWindow.Call(
						v.hostHwnd,
						0,
						0,
						rdwInvalidate|rdwAllChildren|rdwUpdateNow,
					)
				}
			})
		}
		if v.params.OnEvent != nil {
			go v.params.OnEvent("active", "", 0)
		}
	case dispidFocusReleased: // OnFocusReleased(long direction)
		if w := v.worker; w != nil {
			w.post(func() {
				w.releaseFocusOnSTA()
			})
		}
	case 4: // OnDisconnected(long discReason)
		code := 0
		if pDispParams != nil && pDispParams.CArgs >= 1 && pDispParams.Rgvarg != nil {
			code = variantToInt(*pDispParams.Rgvarg)
		}
		errMsg := describeRDPDisconnect(v.disp, code)
		v.state = "disconnected"
		v.windowMode = WindowModeEmbedded
		onEv := v.params.OnEvent
		b := v.backend
		w := v.worker
		if b.logger != nil {
			b.logger.Info("embedded rdp disconnected", "panel_id", v.params.PanelID, "code", code, "reason", errMsg)
		}
		if onEv != nil {
			go onEv("disconnected", errMsg, code)
		}
		if w != nil {
			b.mu.Lock()
			if cur, ok := b.workers[v.params.PanelID]; ok && cur == w {
				delete(b.workers, v.params.PanelID)
				b.closingWorkers[w] = struct{}{}
			}
			b.mu.Unlock()
			w.post(func() {
				w.beginCloseOnSTA()
			})
		}
	case 10: // OnFatalError(long errorCode)
		code := 0
		if pDispParams != nil && pDispParams.CArgs >= 1 && pDispParams.Rgvarg != nil {
			code = variantToInt(*pDispParams.Rgvarg)
		}
		v.state = "error"
		v.windowMode = WindowModeEmbedded
		errMsg := fmt.Sprintf("RDP 發生嚴重錯誤 (code %d)", code)
		onEv := v.params.OnEvent
		b := v.backend
		w := v.worker
		if onEv != nil {
			go onEv("error", errMsg, code)
		}
		if w != nil {
			b.mu.Lock()
			if cur, ok := b.workers[v.params.PanelID]; ok && cur == w {
				delete(b.workers, v.params.PanelID)
				b.closingWorkers[w] = struct{}{}
			}
			b.mu.Unlock()
			w.post(func() {
				w.beginCloseOnSTA()
			})
		}
	}
	return uintptr(ole.S_OK)
}

func variantToInt(v ole.VARIANT) int {
	switch v.VT {
	case ole.VT_I4:
		return int(int32(v.Val))
	case ole.VT_UI4:
		return int(uint32(v.Val))
	case ole.VT_I2:
		return int(int16(v.Val))
	case ole.VT_UI2:
		return int(uint16(v.Val))
	default:
		return int(int32(v.Val))
	}
}

func describeRDPDisconnect(disp *ole.IDispatch, code int) string {
	if code == rdpDiscLocalNotError || code == rdpDiscByUser || code == rdpDiscByServer {
		if code == rdpDiscByServer {
			return "遠端主機已登出或關閉連線"
		}
		return "遠端桌面已中斷連線"
	}
	if disp != nil {
		res, err := oleutil.CallMethod(disp, "GetErrorDescription", uint32(code), uint32(0))
		if err == nil && res != nil {
			msg := strings.TrimSpace(res.ToString())
			_ = res.Clear()
			if msg != "" {
				return fmt.Sprintf("%s (code %d)", msg, code)
			}
		}
	}
	return fmt.Sprintf("遠端桌面連線已中斷 (code %d)", code)
}

func retSOK1(_ uintptr) uintptr                            { return uintptr(ole.S_OK) }
func retSOK2(_, _ uintptr) uintptr                         { return uintptr(ole.S_OK) }
func retSOK3(_, _, _ uintptr) uintptr                      { return uintptr(ole.S_OK) }
func retSOK4(_, _, _, _ uintptr) uintptr                   { return uintptr(ole.S_OK) }
func retSFalse3(_, _, _ uintptr) uintptr                   { return 1 }
func retENotImpl1(_ uintptr) uintptr                       { return uintptr(ole.E_NOTIMPL) }
func retENotImpl2(_, _ uintptr) uintptr                    { return uintptr(ole.E_NOTIMPL) }
func retENotImpl3(_, _, _ uintptr) uintptr                 { return uintptr(ole.E_NOTIMPL) }
func retENotImpl4(_, _, _, _ uintptr) uintptr              { return uintptr(ole.E_NOTIMPL) }
