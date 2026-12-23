package desktop

import "context"

// EventSink is the small event surface services need. The Wails adapter emits
// through app.Event.Emit; tests can use a recording implementation.
type EventSink interface {
	Emit(name string, data any)
}

// DesktopHost is the platform-specific OS integration surface used by
// DesktopService and the SFTP pickers.
type DesktopHost interface {
	OpenURL(rawURL string) error
	ClipboardText() (string, bool)
	OpenFileManager(path string) error
	PickSaveFile(ctx context.Context, title, defaultName, filterDisplay, filterPattern string) (string, error)
	PickOpenFile(ctx context.Context, title, filterDisplay, filterPattern string) (string, error)
	PickLocalFiles(ctx context.Context, title string) ([]string, error)
	PickDirectory(ctx context.Context, title string) (string, error)
}
