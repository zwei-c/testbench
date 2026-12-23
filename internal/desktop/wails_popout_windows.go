//go:build windows

package desktop

import (
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"golang.org/x/sys/windows"

	"testbench/internal/popout"
	"testbench/internal/rdp"
)

const (
	wailsPopoutDefaultWidth  = 1160
	wailsPopoutDefaultHeight = 740
	wailsPopoutMinWidth      = 640
	wailsPopoutMinHeight     = 480

	winGaRoot   = 2
	winVkEscape = 0x1B
)

var (
	wailsUser32               = windows.NewLazySystemDLL("user32.dll")
	wailsProcGetCursorPos     = wailsUser32.NewProc("GetCursorPos")
	wailsProcWindowFromPoint  = wailsUser32.NewProc("WindowFromPoint")
	wailsProcGetAncestor      = wailsUser32.NewProc("GetAncestor")
	wailsProcGetWindowRect    = wailsUser32.NewProc("GetWindowRect")
	wailsProcGetAsyncKeyState = wailsUser32.NewProc("GetAsyncKeyState")
)

type wailsWinPoint struct {
	X int32
	Y int32
}

type wailsWinRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

func packWailsWinPoint(pt wailsWinPoint) uintptr {
	return uintptr(uint32(pt.X)) | uintptr(uint32(pt.Y))<<32
}

type wailsPopoutWindow struct {
	windowID         string
	panelID          string
	kind             popout.Kind
	win              *application.WebviewWindow
	onClosed         func()
	onCloseRequested func()

	mu         sync.Mutex
	allowClose bool
	closing    bool
	closeOnce  sync.Once
	openOnce   sync.Once
	done       chan struct{}
}

type wailsPopoutBackend struct {
	app            *application.App
	deps           *Deps
	isShuttingDown func() bool
	mu             sync.Mutex
	windows        map[string]*wailsPopoutWindow
}

// SetShutdownCheck lets the desktop entry point tell the backend when the
// whole application is shutting down, so popout hooks do not block quit.
func (b *wailsPopoutBackend) SetShutdownCheck(fn func() bool) {
	if b == nil {
		return
	}
	b.isShuttingDown = fn
}

func NewWailsPopoutBackend(app *application.App, deps *Deps) *wailsPopoutBackend {
	return &wailsPopoutBackend{
		app:     app,
		deps:    deps,
		windows: make(map[string]*wailsPopoutWindow),
	}
}

func (b *wailsPopoutBackend) Supported() bool {
	return b != nil && b.app != nil
}

func (b *wailsPopoutBackend) Open(
	req popout.OpenRequest,
	popoutURL string,
	onOpened func(hwnd uintptr),
	onCloseRequested func(),
	onClosed func(),
) error {
	if b == nil || b.app == nil {
		return popout.ErrUnsupportedPlatform
	}
	name := "popout-" + req.WindowID
	opts := application.WebviewWindowOptions{
		Name:             name,
		Title:            req.Title,
		Width:            wailsPopoutDefaultWidth,
		Height:           wailsPopoutDefaultHeight,
		MinWidth:         wailsPopoutMinWidth,
		MinHeight:        wailsPopoutMinHeight,
		Frameless:        false,
		BackgroundColour: application.NewRGB(14, 17, 22),
		URL:              popoutURL,
		EnableFileDrop:   true,
		Windows: application.WindowsWindow{
			Theme: application.Dark,
		},
		DefaultContextMenuDisabled: true,
		Permissions: map[application.PermissionType]application.Permission{
			application.PermissionClipboardRead: application.PermissionAllow,
		},
	}
	if req.X != nil && req.Y != nil {
		x, y := clampPopoutOrigin(b.app, *req.X, *req.Y)
		opts.InitialPosition = application.WindowXY
		opts.X = x
		opts.Y = y
	}

	win := b.app.Window.NewWithOptions(opts)
	entry := &wailsPopoutWindow{
		windowID:         req.WindowID,
		panelID:          req.PanelID,
		kind:             req.Kind,
		win:              win,
		onCloseRequested: onCloseRequested,
		done:             make(chan struct{}),
	}
	entry.onClosed = func() {
		b.mu.Lock()
		if b.windows[req.WindowID] == entry {
			delete(b.windows, req.WindowID)
		}
		b.mu.Unlock()
		if onClosed != nil {
			onClosed()
		}
	}
	b.mu.Lock()
	b.windows[req.WindowID] = entry
	b.mu.Unlock()

	tryOpened := func(_ *application.WindowEvent) {
		hwnd := win.NativeWindow()
		if hwnd == nil {
			return
		}
		entry.openOnce.Do(func() {
			if onOpened != nil {
				onOpened(uintptr(hwnd))
			}
		})
	}
	for _, ev := range []events.WindowEventType{
		events.Common.WindowRuntimeReady,
		events.Common.WindowShow,
		events.Common.WindowDidMove,
	} {
		win.OnWindowEvent(ev, tryOpened)
	}

	win.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		EmitSFTFilesDropped(b.deps, e, win)
	})

	notifyMoved := func(_ *application.WindowEvent) {
		if req.Kind == popout.KindXRDP && b.deps != nil && b.deps.RDP != nil {
			b.deps.RDP.NotifyPopoutMoved(req.PanelID)
		}
	}
	for _, ev := range []events.WindowEventType{
		events.Common.WindowDidMove,
		events.Common.WindowDidResize,
		events.Common.WindowMinimise,
		events.Common.WindowRestore,
		events.Common.WindowDPIChanged,
	} {
		win.OnWindowEvent(ev, notifyMoved)
	}

	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		entry.mu.Lock()
		allowClose := entry.allowClose
		closing := entry.closing
		entry.mu.Unlock()
		if allowClose {
			entry.finishClosed()
			return
		}
		if b.isShuttingDown != nil && b.isShuttingDown() {
			// Application is quitting (main close or updater restart): let the
			// default WindowClosing listener close without confirmations.
			entry.finishClosed()
			return
		}
		if req.Kind == popout.KindSSH && entry.onCloseRequested != nil {
			e.Cancel()
			go entry.onCloseRequested()
			return
		}
		// xRDP and windows without a frontend confirmation: cancel the first
		// close, return the RDP host window to embedded mode, then close.
		e.Cancel()
		entry.mu.Lock()
		if closing {
			entry.mu.Unlock()
			return
		}
		entry.closing = true
		entry.mu.Unlock()
		go func() {
			_ = win.Hide()
			if req.Kind == popout.KindXRDP && b.deps != nil && b.deps.RDP != nil {
				_ = b.deps.RDP.SetWindowModeWithHWND(req.PanelID, rdp.WindowModeEmbedded, 0)
			}
			entry.mu.Lock()
			entry.allowClose = true
			entry.mu.Unlock()
			win.Close()
		}()
	})
	return nil
}

func clampPopoutOrigin(app *application.App, x, y int) (int, int) {
	if app == nil || app.Screen == nil {
		return x, y
	}
	screens := app.Screen.GetAll()
	if len(screens) == 0 {
		return x, y
	}
	// GetCursorPos returns physical pixels, while Wails stores work areas in
	// DIPs and Window.X/Y are DIPs. Find the screen by physical work area and
	// convert before clamping.
	var target *application.Screen
	for _, s := range screens {
		if s == nil {
			continue
		}
		phys := s.PhysicalWorkArea
		if x >= phys.X && x <= phys.X+phys.Width &&
			y >= phys.Y && y <= phys.Y+phys.Height {
			target = s
			break
		}
	}
	if target == nil {
		target = app.Screen.ScreenNearestPhysicalPoint(application.Point{X: x, Y: y})
	}
	if target == nil {
		target = app.Screen.GetPrimary()
	}
	if target == nil {
		return x, y
	}
	scale := float64(target.ScaleFactor)
	if scale <= 0 {
		scale = 1
	}
	phys := target.PhysicalWorkArea
	x = target.WorkArea.X + int(float64(x-phys.X)/scale)
	y = target.WorkArea.Y + int(float64(y-phys.Y)/scale)

	maxX := target.WorkArea.X + target.WorkArea.Width - wailsPopoutDefaultWidth
	maxY := target.WorkArea.Y + target.WorkArea.Height - wailsPopoutDefaultHeight
	if maxX < target.WorkArea.X {
		maxX = target.WorkArea.X
	}
	if maxY < target.WorkArea.Y {
		maxY = target.WorkArea.Y
	}
	if x < target.WorkArea.X {
		x = target.WorkArea.X
	}
	if y < target.WorkArea.Y {
		y = target.WorkArea.Y
	}
	if x > maxX {
		x = maxX
	}
	if y > maxY {
		y = maxY
	}
	return x, y
}

func (b *wailsPopoutBackend) Focus(windowID string) error {
	entry := b.lookup(windowID)
	if entry == nil || entry.win == nil {
		return popout.ErrUnsupportedPlatform
	}
	entry.win.Show()
	entry.win.UnMinimise()
	entry.win.Focus()
	return nil
}

func (b *wailsPopoutBackend) SetTitle(windowID, title string) {
	if entry := b.lookup(windowID); entry != nil && entry.win != nil {
		entry.win.SetTitle(title)
	}
}

func (b *wailsPopoutBackend) Close(windowID string) {
	entry := b.lookup(windowID)
	if entry == nil || entry.win == nil {
		return
	}
	if entry.kind == popout.KindXRDP && b.deps != nil && b.deps.RDP != nil {
		go func() {
			_ = entry.win.Hide()
			_ = b.deps.RDP.SetWindowModeWithHWND(entry.panelID, rdp.WindowModeEmbedded, 0)
			entry.mu.Lock()
			entry.allowClose = true
			entry.mu.Unlock()
			entry.win.Close()
		}()
		return
	}
	entry.mu.Lock()
	entry.allowClose = true
	entry.mu.Unlock()
	entry.win.Close()
}

func (b *wailsPopoutBackend) CloseAll() {
	b.mu.Lock()
	entries := make([]*wailsPopoutWindow, 0, len(b.windows))
	for _, entry := range b.windows {
		entries = append(entries, entry)
	}
	b.mu.Unlock()
	if len(entries) == 0 {
		return
	}
	shuttingDown := b.isShuttingDown != nil && b.isShuttingDown()
	for _, entry := range entries {
		go func(e *wailsPopoutWindow) {
			if e == nil || e.win == nil {
				return
			}
			if !shuttingDown && e.kind == popout.KindXRDP && b.deps != nil && b.deps.RDP != nil {
				_ = e.win.Hide()
				_ = b.deps.RDP.SetWindowModeWithHWND(e.panelID, rdp.WindowModeEmbedded, 0)
			}
			e.mu.Lock()
			e.allowClose = true
			e.mu.Unlock()
			e.win.Close()
		}(entry)
	}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for _, entry := range entries {
		select {
		case <-entry.done:
		case <-deadline.C:
			return
		}
	}
}

func (b *wailsPopoutBackend) lookup(windowID string) *wailsPopoutWindow {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.windows[windowID]
}

func (entry *wailsPopoutWindow) finishClosed() {
	entry.closeOnce.Do(func() {
		if entry.onClosed != nil {
			entry.onClosed()
		}
		if entry.done != nil {
			close(entry.done)
		}
	})
}

func (b *wailsPopoutBackend) InspectCursor() (popout.CursorTarget, error) {
	escState, _, _ := wailsProcGetAsyncKeyState.Call(winVkEscape)
	if uint16(escState)&0x8000 != 0 {
		return popout.CursorTarget{Kind: popout.CursorTargetMain, Canceled: true}, nil
	}
	var pt wailsWinPoint
	ok, _, callErr := wailsProcGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	if ok == 0 {
		return popout.CursorTarget{}, fmt.Errorf("GetCursorPos: %w", callErr)
	}
	hwnd, _, _ := wailsProcWindowFromPoint.Call(packWailsWinPoint(pt))
	rootHwnd := hwnd
	if hwnd != 0 {
		if anc, _, _ := wailsProcGetAncestor.Call(hwnd, winGaRoot); anc != 0 {
			rootHwnd = anc
		}
	}
	if rootHwnd != 0 {
		b.mu.Lock()
		entries := make([]*wailsPopoutWindow, 0, len(b.windows))
		for _, entry := range b.windows {
			entries = append(entries, entry)
		}
		b.mu.Unlock()
		for _, entry := range entries {
			if entry == nil || entry.win == nil {
				continue
			}
			native := entry.win.NativeWindow()
			if native != nil && uintptr(native) == rootHwnd {
				return popout.CursorTarget{
					Kind:     popout.CursorTargetPopout,
					WindowID: entry.windowID,
					X:        int(pt.X),
					Y:        int(pt.Y),
				}, nil
			}
		}
		if mainWin, ok := b.app.Window.GetByName("main"); ok && mainWin != nil {
			if native := mainWin.NativeWindow(); native != nil && uintptr(native) == rootHwnd {
				return popout.CursorTarget{
					Kind: popout.CursorTargetMain,
					X:    int(pt.X),
					Y:    int(pt.Y),
				}, nil
			}
		}
	} else {
		b.mu.Lock()
		var fallbackID string
		for _, entry := range b.windows {
			if entry == nil || entry.win == nil {
				continue
			}
			native := entry.win.NativeWindow()
			if native == nil {
				continue
			}
			var r wailsWinRect
			if got, _, _ := wailsProcGetWindowRect.Call(uintptr(native), uintptr(unsafe.Pointer(&r))); got != 0 {
				if pt.X >= r.Left && pt.X <= r.Right && pt.Y >= r.Top && pt.Y <= r.Bottom {
					fallbackID = entry.windowID
					break
				}
			}
		}
		b.mu.Unlock()
		if fallbackID != "" {
			return popout.CursorTarget{
				Kind:     popout.CursorTargetPopout,
				WindowID: fallbackID,
				X:        int(pt.X),
				Y:        int(pt.Y),
			}, nil
		}
	}
	return popout.CursorTarget{Kind: popout.CursorTargetOutside, X: int(pt.X), Y: int(pt.Y)}, nil
}
