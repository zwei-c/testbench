//go:build !windows

package rdp

import "log/slog"

type unsupportedEmbedBackend struct{}

func newPlatformEmbedBackend(_ *slog.Logger) EmbedBackend {
	return unsupportedEmbedBackend{}
}

func (unsupportedEmbedBackend) Supported() bool                              { return false }
func (unsupportedEmbedBackend) OpenView(_ EmbedViewParams) error             { return ErrUnsupportedPlatform }
func (unsupportedEmbedBackend) UpdateBounds(_ string, _ EmbedBounds) error   { return ErrUnsupportedPlatform }
func (unsupportedEmbedBackend) SetWindowMode(_ string, _ WindowMode, _ string) error {
	return ErrUnsupportedPlatform
}
func (unsupportedEmbedBackend) SetWindowModeWithHWND(_ string, _ WindowMode, _ uintptr) error {
	return ErrUnsupportedPlatform
}
func (unsupportedEmbedBackend) NotifyPopoutMoved(_ string)    {}
func (unsupportedEmbedBackend) FocusView(_ string) error      { return ErrUnsupportedPlatform }
func (unsupportedEmbedBackend) SetMainOccluded(_ bool)        {}
func (unsupportedEmbedBackend) SetPanelOccluded(_ string, _ bool) {}
func (unsupportedEmbedBackend) CloseView(_ string)            {}
func (unsupportedEmbedBackend) CloseAll()                     {}
