//go:build !windows

package edit

type unsupportedOpener struct{}

func newPlatformOpener() Opener {
	return unsupportedOpener{}
}

func (unsupportedOpener) Open(localPath, editorCmd string) error {
	return ErrUnsupportedPlatform
}
