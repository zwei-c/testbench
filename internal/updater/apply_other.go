//go:build !windows

package updater

import "errors"

const canSelfUpdatePlatform = false

// LaunchSelfReplace is only implemented on Windows desktop builds.
func LaunchSelfReplace(_, _ string, _ int) error {
	return errors.New("自我更新僅支援 Windows 桌面端執行檔")
}
