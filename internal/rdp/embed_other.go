//go:build !windows

package rdp

import "log/slog"

type unsupportedEmbedBackend struct{}

func newPlatformEmbedBackend(_ *slog.Logger) EmbedBackend {
	return unsupportedEmbedBackend{}
}

func (unsupportedEmbedBackend) Supported() bool                        { return false }
func (unsupportedEmbedBackend) OpenView(_ EmbedViewParams) error       { return ErrUnsupportedPlatform }
func (unsupportedEmbedBackend) UpdateBounds(_ string, _ EmbedBounds) error {
	return ErrUnsupportedPlatform
}
func (unsupportedEmbedBackend) SetOccluded(_ bool)  {}
func (unsupportedEmbedBackend) CloseView(_ string)  {}
func (unsupportedEmbedBackend) CloseAll()           {}
