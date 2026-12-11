//go:build !windows

package edit

type unsupportedOpener struct{}

func newPlatformOpener() Opener {
	return unsupportedOpener{}
}

func (unsupportedOpener) Open(localPath, editorCmd string) (OpenHandle, error) {
	return OpenHandle{}, ErrUnsupportedPlatform
}

func isFileInUse(string) (locked bool, supported bool) {
	return false, false
}
