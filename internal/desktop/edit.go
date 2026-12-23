package desktop

import (
	"context"
	"errors"
	"net/http"

	"testbench/internal/edit"
	"testbench/internal/store"
)

// EditService exposes external editor session management.
type EditService struct {
	deps *Deps
}

func NewEditService(deps *Deps) *EditService {
	return &EditService{deps: deps}
}

func (s *EditService) Open(ctx context.Context, hostID, remotePath, editorCmd string) (edit.SessionInfo, error) {
	if s.deps.Edit == nil {
		return edit.SessionInfo{}, NewError(http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
	}
	info, _, err := s.deps.Edit.Open(ctx, hostID, remotePath, editorCmd)
	if err != nil {
		return edit.SessionInfo{}, editError(err)
	}
	return info, nil
}

func (s *EditService) List(ctx context.Context) ([]edit.SessionInfo, error) {
	_ = ctx
	if s.deps.Edit == nil {
		return []edit.SessionInfo{}, nil
	}
	list := s.deps.Edit.List()
	if list == nil {
		list = []edit.SessionInfo{}
	}
	return list, nil
}

func (s *EditService) Sync(ctx context.Context, id string, force bool) (edit.SessionInfo, error) {
	if s.deps.Edit == nil {
		return edit.SessionInfo{}, NewError(http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
	}
	info, err := s.deps.Edit.SyncNow(ctx, id, force)
	if err != nil {
		return info, editError(err)
	}
	return info, nil
}

func (s *EditService) SetAutoSync(id string, autoSync bool) (edit.SessionInfo, error) {
	if s.deps.Edit == nil {
		return edit.SessionInfo{}, NewError(http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
	}
	info, err := s.deps.Edit.SetAutoSync(id, autoSync)
	if err != nil {
		return edit.SessionInfo{}, editError(err)
	}
	return info, nil
}

func (s *EditService) Reload(ctx context.Context, id string) (edit.SessionInfo, error) {
	if s.deps.Edit == nil {
		return edit.SessionInfo{}, NewError(http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
	}
	info, err := s.deps.Edit.ReloadRemote(ctx, id)
	if err != nil {
		return edit.SessionInfo{}, editError(err)
	}
	return info, nil
}

func (s *EditService) Close(id string) error {
	if s.deps.Edit == nil {
		return NewError(http.StatusNotImplemented, edit.ErrUnsupportedPlatform.Error())
	}
	if err := s.deps.Edit.Close(id); err != nil {
		return editError(err)
	}
	return nil
}

func editError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, edit.ErrUnsupportedPlatform):
		return NewError(http.StatusNotImplemented, err.Error())
	case errors.Is(err, edit.ErrSessionNotFound):
		return NewError(http.StatusNotFound, err.Error())
	case errors.Is(err, edit.ErrConflict):
		return NewError(http.StatusConflict, err.Error())
	case errors.Is(err, edit.ErrFileTooLarge):
		return NewError(http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, store.ErrNotFound):
		return NewError(http.StatusNotFound, err.Error())
	default:
		return NewError(http.StatusInternalServerError, err.Error())
	}
}
