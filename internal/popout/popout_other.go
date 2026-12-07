//go:build !windows

package popout

import (
	"log/slog"

	"testbench/internal/rdp"
)

type unsupportedBackend struct{}

func newPlatformBackend(_ *rdp.EmbedManager, _ *slog.Logger) Backend {
	return unsupportedBackend{}
}

func (unsupportedBackend) Supported() bool { return false }
func (unsupportedBackend) Open(_ OpenRequest, _ string, _ RuntimeInjectConfig, _ func(uintptr), _ func(), _ func()) error {
	return ErrUnsupportedPlatform
}
func (unsupportedBackend) Focus(_ string) error { return ErrUnsupportedPlatform }
func (unsupportedBackend) SetTitle(_, _ string) {}
func (unsupportedBackend) InspectCursor() (CursorTarget, error) {
	return CursorTarget{}, ErrUnsupportedPlatform
}
func (unsupportedBackend) Close(_ string) {}
func (unsupportedBackend) CloseAll()            {}
