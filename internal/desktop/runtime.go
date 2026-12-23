// Package desktop contains the Wails v3 service layer. Services in this package
// are plain Go structs so they remain testable independently of the Wails
// runtime; the Windows-only adapter files provide the Wails implementation.
package desktop

// RuntimeConfig is the non-secret runtime information exposed to the frontend.
// Unlike the v2 binding it carries no loopback API base URL or auth token:
// frontend/backend calls go through Wails v3 services and events.
type RuntimeConfig struct {
	Version    string `json:"version"`
	DataDir    string `json:"dataDir"`
	IsPortable bool   `json:"isPortable"`
}

// RuntimeService exposes application metadata to every Wails window.
type RuntimeService struct {
	Config RuntimeConfig
}

// GetRuntimeConfig returns the current runtime metadata.
func (s *RuntimeService) GetRuntimeConfig() RuntimeConfig {
	return s.Config
}
