//go:build windows

package desktop

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// WailsHost adapts the Wails v3 application to the service layer event and
// stream contracts.
type WailsHost struct {
	app           *application.App
	deps          *Deps
	updaterState  wailsUpdaterState
	restartBypass func() func()
}

// SetRestartBypass lets the desktop entry point mark the application as
// shutting down before app.Updater.Restart closes windows. The returned
// restore callback is invoked when Restart fails without quitting.
func (h *WailsHost) SetRestartBypass(fn func() func()) {
	if h == nil {
		return
	}
	h.restartBypass = fn
}

// NewWailsHost wraps a Wails v3 application for the service layer.
func NewWailsHost(app *application.App, deps *Deps) *WailsHost {
	h := &WailsHost{app: app, deps: deps}
	h.initUpdaterEvents()
	return h
}

// Emit publishes a custom event to every window.
func (h *WailsHost) Emit(name string, data any) {
	if h == nil || h.app == nil {
		return
	}
	h.app.Event.Emit(name, data)
}

// RegisterTerminalStream installs the single fixed "terminal" GoStream
// handler. Each connection sends an attach control frame with its session ID,
// so no per-session handler registrations (which cannot be removed in Wails
// v3.1) are needed.
func (h *WailsHost) RegisterTerminalStream() {
	if h == nil || h.app == nil || h.deps == nil {
		return
	}
	h.app.HandleStream("terminal", func(c *application.StreamConn) {
		ServeTerminalHandshakeWithResolver(c, terminalSessionResolver{
			local: h.deps.LocalTerm,
			ssh:   h.deps.Sessions,
		})
	})
}

// RegisterVNCStream installs the single fixed "vnc" GoStream handler. Each
// connection sends an attach control frame with its session ID.
func (h *WailsHost) RegisterVNCStream() {
	if h == nil || h.app == nil || h.deps == nil {
		return
	}
	h.app.HandleStream("vnc", func(c *application.StreamConn) {
		ServeVNCHandshake(c, h.deps.VNC)
	})
}

// OpenURL hands an already validated link to the system default browser.
func (h *WailsHost) OpenURL(rawURL string) error {
	if h == nil || h.app == nil {
		return fmt.Errorf("wails application not ready")
	}
	return h.app.Browser.OpenURL(rawURL)
}

// ClipboardText reads the native clipboard.
func (h *WailsHost) ClipboardText() (string, bool) {
	if h == nil || h.app == nil {
		return "", false
	}
	return h.app.Clipboard.Text()
}

// OpenFileManager opens a directory in the system file manager.
func (h *WailsHost) OpenFileManager(path string) error {
	if h == nil || h.app == nil {
		return fmt.Errorf("wails application not ready")
	}
	return h.app.Env.OpenFileManager(path, false)
}

// PickSaveFile opens a native save dialog.
func (h *WailsHost) PickSaveFile(_ context.Context, title, defaultName, filterDisplay, filterPattern string) (string, error) {
	if h == nil || h.app == nil {
		return "", fmt.Errorf("wails application not ready")
	}
	opts := &application.SaveFileDialogOptions{
		Title:    title,
		Filename: defaultName,
		Window:   h.app.Window.Current(),
	}
	if filterDisplay != "" && filterPattern != "" {
		opts.Filters = []application.FileFilter{{DisplayName: filterDisplay, Pattern: filterPattern}}
	}
	path, err := h.app.Dialog.SaveFileWithOptions(opts).PromptForSingleSelection()
	return normalizeDialogPath(path, err)
}

// PickOpenFile opens a native single-file open dialog.
func (h *WailsHost) PickOpenFile(_ context.Context, title, filterDisplay, filterPattern string) (string, error) {
	if h == nil || h.app == nil {
		return "", fmt.Errorf("wails application not ready")
	}
	opts := &application.OpenFileDialogOptions{
		Title:          title,
		CanChooseFiles: true,
		Window:         h.app.Window.Current(),
	}
	if filterDisplay != "" && filterPattern != "" {
		opts.Filters = []application.FileFilter{{DisplayName: filterDisplay, Pattern: filterPattern}}
	}
	path, err := h.app.Dialog.OpenFileWithOptions(opts).PromptForSingleSelection()
	return normalizeDialogPath(path, err)
}

// PickDirectory opens a native directory picker.
func (h *WailsHost) PickLocalFiles(_ context.Context, title string) ([]string, error) {
	if h == nil || h.app == nil {
		return nil, fmt.Errorf("wails application not ready")
	}
	opts := &application.OpenFileDialogOptions{
		Title:                   title,
		CanChooseFiles:          true,
		CanChooseDirectories:    false,
		AllowsMultipleSelection: true,
		Window:                  h.app.Window.Current(),
	}
	paths, err := h.app.Dialog.OpenFileWithOptions(opts).PromptForMultipleSelection()
	if err != nil && isDialogCanceled(err) {
		return nil, nil
	}
	return paths, err
}

func (h *WailsHost) PickDirectory(_ context.Context, title string) (string, error) {
	if h == nil || h.app == nil {
		return "", fmt.Errorf("wails application not ready")
	}
	opts := &application.OpenFileDialogOptions{
		Title:                title,
		CanChooseDirectories: true,
		CanChooseFiles:       false,
		CanCreateDirectories: true,
		Window:               h.app.Window.Current(),
	}
	path, err := h.app.Dialog.OpenFileWithOptions(opts).PromptForSingleSelection()
	return normalizeDialogPath(path, err)
}

func isDialogCanceled(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "cancelled by user") || strings.Contains(msg, "canceled by user")
}

func normalizeDialogPath(path string, err error) (string, error) {
	if err != nil && isDialogCanceled(err) {
		return "", nil
	}
	return path, err
}
