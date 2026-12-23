package desktop

import "context"

type UpdaterReleaseInfo struct {
	Version        string `json:"version"`
	TagName        string `json:"tag_name"`
	Name           string `json:"name"`
	Notes          string `json:"notes"`
	HTMLURL        string `json:"html_url"`
	PublishedAt    string `json:"published_at"`
	AssetName      string `json:"asset_name"`
	AssetSize      int64  `json:"asset_size"`
	DownloadURL    string `json:"download_url"`
	ChecksumURL    string `json:"checksum_url"`
	ExpectedSHA256 string `json:"expected_sha256"`
}

type UpdaterStatus struct {
	CurrentVersion       string              `json:"current_version"`
	State                string              `json:"state"`
	CanSelfUpdate        bool                `json:"can_self_update"`
	CantSelfUpdateReason string              `json:"cant_self_update_reason,omitempty"`
	Latest               *UpdaterReleaseInfo `json:"latest,omitempty"`
	DownloadedBytes      int64               `json:"downloaded_bytes"`
	TotalBytes           int64               `json:"total_bytes"`
	Percent              int                 `json:"percent"`
	StagedPath           string              `json:"staged_path,omitempty"`
	Error                string              `json:"error,omitempty"`
	LastCheckedAt        string              `json:"last_checked_at,omitempty"`
}

// UpdaterHost adapts Wails v3 app.Updater to the frontend-compatible status
// model. It is implemented by the Windows WailsHost.
type UpdaterHost interface {
	Status() UpdaterStatus
	Check(ctx context.Context) (UpdaterStatus, error)
	Download(ctx context.Context) (UpdaterStatus, error)
	Apply(ctx context.Context) (UpdaterStatus, error)
}

type UpdaterService struct {
	Host UpdaterHost
}

func (s *UpdaterService) Status() UpdaterStatus {
	if s == nil || s.Host == nil {
		return UpdaterStatus{State: "idle"}
	}
	return s.Host.Status()
}

func (s *UpdaterService) Check(ctx context.Context) (UpdaterStatus, error) {
	if s == nil || s.Host == nil {
		return UpdaterStatus{State: "error", Error: "updater unavailable"}, NewError(503, "updater unavailable")
	}
	return s.Host.Check(ctx)
}

func (s *UpdaterService) Download(ctx context.Context) (UpdaterStatus, error) {
	if s == nil || s.Host == nil {
		return UpdaterStatus{State: "error", Error: "updater unavailable"}, NewError(503, "updater unavailable")
	}
	return s.Host.Download(ctx)
}

func (s *UpdaterService) Apply(ctx context.Context) (UpdaterStatus, error) {
	if s == nil || s.Host == nil {
		return UpdaterStatus{State: "error", Error: "updater unavailable"}, NewError(503, "updater unavailable")
	}
	return s.Host.Apply(ctx)
}
