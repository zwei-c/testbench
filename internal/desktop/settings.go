package desktop

import (
	"context"
	"encoding/json"
	"net/http"
)

// SettingsService exposes non-secret application settings.
type SettingsService struct {
	deps *Deps
}

func NewSettingsService(deps *Deps) *SettingsService {
	return &SettingsService{deps: deps}
}

func (s *SettingsService) GetSettings(ctx context.Context) (map[string]json.RawMessage, error) {
	settings, err := s.deps.Store.GetAppSettings(ctx)
	if err != nil {
		return nil, StoreError(err)
	}
	return settings, nil
}

func (s *SettingsService) PutSettings(ctx context.Context, settings map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	if settings == nil {
		return nil, NewError(http.StatusBadRequest, "settings field is required")
	}
	if len(settings) > 64 {
		return nil, NewError(http.StatusBadRequest, "too many settings entries in a single request")
	}
	if err := s.deps.Store.UpsertAppSettings(ctx, settings); err != nil {
		return nil, StoreError(err)
	}
	updated, err := s.deps.Store.GetAppSettings(ctx)
	if err != nil {
		return nil, StoreError(err)
	}
	return updated, nil
}
