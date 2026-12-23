//go:build windows

package desktop

import "github.com/wailsapp/wails/v3/pkg/application"

// FilesDroppedPayload carries native Windows drop paths plus the SFTP pane
// metadata resolved from the DOM drop target attributes.
type FilesDroppedPayload struct {
	Files     []string `json:"files"`
	HostID    string   `json:"host_id,omitempty"`
	Path      string   `json:"path,omitempty"`
	SurfaceID string   `json:"surface_id,omitempty"`
}

// EmitSFTFilesDropped forwards a native Wails file drop to the window that
// received it. The SFTP store expands the paths and enqueues uploads.
func EmitSFTFilesDropped(deps *Deps, e *application.WindowEvent, target *application.WebviewWindow) {
	if deps == nil || e == nil {
		return
	}
	files := e.Context().DroppedFiles()
	if len(files) == 0 {
		return
	}
	payload := FilesDroppedPayload{Files: files}
	if details := e.Context().DropTargetDetails(); details != nil {
		payload.HostID = details.Attributes["data-sftp-drop-host"]
		payload.Path = details.Attributes["data-sftp-drop-path"]
		payload.SurfaceID = details.Attributes["data-sftp-drop-surface"]
	}
	envelope := EventEnvelope{Topic: "sftp", Type: "files_dropped", Data: payload}
	if target != nil {
		target.EmitEvent("sftp", envelope)
		return
	}
	deps.emit("sftp", "files_dropped", payload)
}
