//go:build windows

package desktop

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/updater"
)

type wailsUpdaterState struct {
	mu         sync.Mutex
	latest     *UpdaterReleaseInfo
	progress   updater.Progress
	lastError  string
	checkedAt  string
	canSelf    bool
	cantReason string
}

func (h *WailsHost) initUpdaterEvents() {
	if h == nil || h.app == nil {
		return
	}
	// Wails v3 updater ships a helper-mode binary swap. It can only replace
	// the executable when the installation directory is writable.
	h.updaterState.canSelf, h.updaterState.cantReason = probeSelfUpdateWritable()
	h.app.Event.On(updater.EventUpdateAvailable, func(ev *application.CustomEvent) {
		var rel *updater.Release
		switch v := ev.Data.(type) {
		case *updater.Release:
			rel = v
		case updater.Release:
			rel = &v
		}
		if rel == nil {
			return
		}
		info := wailsReleaseInfo(rel)
		h.updaterState.mu.Lock()
		h.updaterState.latest = &info
		h.updaterState.lastError = ""
		h.updaterState.mu.Unlock()
		h.emitUpdaterStatus(ev.Name)
	})
	h.app.Event.On(updater.EventDownloadProgress, func(ev *application.CustomEvent) {
		progress, ok := ev.Data.(updater.Progress)
		if !ok {
			if p, ok := ev.Data.(*updater.Progress); ok && p != nil {
				progress = *p
			}
		}
		h.updaterState.mu.Lock()
		h.updaterState.progress = progress
		h.updaterState.mu.Unlock()
		h.emitUpdaterStatus(ev.Name)
	})
	h.app.Event.On(updater.EventDownloadStarted, func(ev *application.CustomEvent) {
		h.updaterState.mu.Lock()
		h.updaterState.progress = updater.Progress{}
		h.updaterState.lastError = ""
		h.updaterState.mu.Unlock()
		h.emitUpdaterStatus(ev.Name)
	})
	h.app.Event.On(updater.EventVerifying, func(ev *application.CustomEvent) {
		h.emitUpdaterStatus(ev.Name)
	})
	h.app.Event.On(updater.EventInstalling, func(ev *application.CustomEvent) {
		h.emitUpdaterStatus(ev.Name)
	})
	h.app.Event.On(updater.EventUpdateReady, func(ev *application.CustomEvent) {
		h.updaterState.mu.Lock()
		h.updaterState.lastError = ""
		h.updaterState.mu.Unlock()
		h.emitUpdaterStatus(ev.Name)
	})
	h.app.Event.On(updater.EventError, func(ev *application.CustomEvent) {
		var info updater.ErrorInfo
		ok := false
		switch v := ev.Data.(type) {
		case updater.ErrorInfo:
			info, ok = v, true
		case *updater.ErrorInfo:
			if v != nil {
				info, ok = *v, true
			}
		}
		h.updaterState.mu.Lock()
		if ok {
			h.updaterState.lastError = info.Message
		}
		h.updaterState.mu.Unlock()
		h.emitUpdaterStatus(ev.Name)
	})
	h.app.Event.On(updater.EventNoUpdate, func(ev *application.CustomEvent) {
		h.updaterState.mu.Lock()
		h.updaterState.lastError = ""
		h.updaterState.mu.Unlock()
		h.emitUpdaterStatus(ev.Name)
	})
	h.app.Event.On(updater.EventCheckStarted, func(ev *application.CustomEvent) {
		h.updaterState.mu.Lock()
		h.updaterState.lastError = ""
		h.updaterState.checkedAt = time.Now().UTC().Format(time.RFC3339)
		h.updaterState.progress = updater.Progress{}
		h.updaterState.mu.Unlock()
		h.emitUpdaterStatus(ev.Name)
	})
}

func (h *WailsHost) emitUpdaterStatus(eventName string) {
	if h == nil || h.deps == nil {
		return
	}
	h.deps.emit("updater", "event", map[string]any{
		"type":   eventName,
		"status": h.Status(),
	})
}

func wailsReleaseInfo(rel *updater.Release) UpdaterReleaseInfo {
	if rel == nil {
		return UpdaterReleaseInfo{}
	}
	info := UpdaterReleaseInfo{
		Version:     rel.Version,
		Name:        rel.Name,
		Notes:       rel.Notes,
		AssetName:   rel.Artifact.Filename,
		AssetSize:   rel.Artifact.Size,
		PublishedAt: "",
	}
	if !rel.PublishedAt.IsZero() {
		info.PublishedAt = rel.PublishedAt.UTC().Format(time.RFC3339)
	}
	if rel.Metadata != nil {
		if v, ok := rel.Metadata["github.release.tag"].(string); ok {
			info.TagName = v
		} else {
			info.TagName = "v" + strings.TrimPrefix(rel.Version, "v")
		}
		if v, ok := rel.Metadata["github.release.htmlURL"].(string); ok {
			info.HTMLURL = v
		}
		if v, ok := rel.Metadata["github.asset.url"].(string); ok {
			info.DownloadURL = v
		}
	}
	if rel.Verification != nil && len(rel.Verification.Digest) > 0 {
		info.ExpectedSHA256 = hex.EncodeToString(rel.Verification.Digest)
	}
	return info
}

func mapUpdaterState(state updater.State) string {
	switch state {
	case updater.StateChecking:
		return "checking"
	case updater.StateUpToDate:
		return "up_to_date"
	case updater.StateAvailable:
		return "available"
	case updater.StateDownloading, updater.StateVerifying, updater.StateInstalling:
		// DownloadAndInstall covers download, SHA-256 verification and staging;
		// the UI keeps showing the download/progress phase until StateReady.
		return "downloading"
	case updater.StateReady:
		return "ready"
	case updater.StateError:
		return "error"
	default:
		return "idle"
	}
}

func (h *WailsHost) Status() UpdaterStatus {
	h.updaterState.mu.Lock()
	defer h.updaterState.mu.Unlock()
	state := "idle"
	currentVersion := ""
	if h != nil && h.app != nil && h.app.Updater != nil {
		state = mapUpdaterState(h.app.Updater.State())
		currentVersion = h.app.Updater.CurrentVersion()
	}
	status := UpdaterStatus{
		CurrentVersion:  currentVersion,
		State:           state,
		CanSelfUpdate:   h.updaterState.canSelf,
		Latest:          h.updaterState.latest,
		DownloadedBytes: h.updaterState.progress.Written,
		TotalBytes:      h.updaterState.progress.Total,
		Error:           h.updaterState.lastError,
		LastCheckedAt:   h.updaterState.checkedAt,
		StagedPath:      "",
	}
	if status.TotalBytes > 0 {
		status.Percent = int(status.DownloadedBytes * 100 / status.TotalBytes)
	}
	if h != nil && h.app != nil && h.app.Updater != nil {
		status.StagedPath = h.app.Updater.DownloadedPath()
	}
	return status
}

func (h *WailsHost) Check(ctx context.Context) (UpdaterStatus, error) {
	if h == nil || h.app == nil || h.app.Updater == nil {
		return UpdaterStatus{State: "error", Error: "updater unavailable"}, NewError(503, "updater unavailable")
	}
	rel, err := h.app.Updater.Check(ctx)
	h.updaterState.mu.Lock()
	h.updaterState.checkedAt = time.Now().UTC().Format(time.RFC3339)
	if err != nil {
		h.updaterState.lastError = err.Error()
	} else if rel != nil {
		info := wailsReleaseInfo(rel)
		h.updaterState.latest = &info
		h.updaterState.lastError = ""
	} else {
		h.updaterState.latest = nil
		h.updaterState.lastError = ""
	}
	h.updaterState.mu.Unlock()
	if err != nil {
		return h.Status(), NewError(500, err.Error())
	}
	return h.Status(), nil
}

func (h *WailsHost) Download(ctx context.Context) (UpdaterStatus, error) {
	if h == nil || h.app == nil || h.app.Updater == nil {
		return UpdaterStatus{State: "error", Error: "updater unavailable"}, NewError(503, "updater unavailable")
	}
	h.updaterState.mu.Lock()
	canSelf := h.updaterState.canSelf
	reason := h.updaterState.cantReason
	h.updaterState.mu.Unlock()
	if !canSelf {
		if reason == "" {
			reason = "目前環境無法自動替換執行檔"
		}
		return h.Status(), NewError(400, reason)
	}
	err := h.app.Updater.DownloadAndInstall(ctx)
	h.updaterState.mu.Lock()
	if err != nil {
		h.updaterState.lastError = err.Error()
	} else {
		h.updaterState.lastError = ""
	}
	h.updaterState.mu.Unlock()
	if err != nil {
		return h.Status(), NewError(500, err.Error())
	}
	return h.Status(), nil
}

func (h *WailsHost) Apply(ctx context.Context) (UpdaterStatus, error) {
	if h == nil || h.app == nil || h.app.Updater == nil {
		return UpdaterStatus{State: "error", Error: "updater unavailable"}, NewError(503, "updater unavailable")
	}
	h.updaterState.mu.Lock()
	canSelf := h.updaterState.canSelf
	reason := h.updaterState.cantReason
	h.updaterState.mu.Unlock()
	if !canSelf {
		if reason == "" {
			reason = "目前環境無法自動替換執行檔"
		}
		return h.Status(), NewError(400, reason)
	}
	var restore func()
	if h.restartBypass != nil {
		restore = h.restartBypass()
	}
	err := h.app.Updater.Restart(ctx)
	if err != nil && restore != nil {
		restore()
	}
	h.updaterState.mu.Lock()
	if err != nil {
		h.updaterState.lastError = err.Error()
	}
	h.updaterState.mu.Unlock()
	if err != nil {
		return h.Status(), NewError(500, err.Error())
	}
	return h.Status(), nil
}

func probeSelfUpdateWritable() (bool, string) {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return false, "無法判斷執行檔位置"
	}
	dir := filepath.Dir(exe)
	f, err := os.CreateTemp(dir, ".testbench-update-probe-*")
	if err != nil {
		return false, "安裝目錄不可寫入，請以管理員身分執行或改用手動下載更新"
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true, ""
}
