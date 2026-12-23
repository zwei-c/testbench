package desktop

import (
	"context"
	"errors"
	"net/http"

	"testbench/internal/popout"
	"testbench/internal/store"
)

// PopoutService exposes popout window lifecycle through Wails v3 services.
type PopoutService struct {
	deps *Deps
}

func NewPopoutService(deps *Deps) *PopoutService {
	return &PopoutService{deps: deps}
}

func (s *PopoutService) Open(ctx context.Context, req popout.OpenRequest) (popout.PopoutInfo, error) {
	if s.deps.Popout == nil {
		return popout.PopoutInfo{}, NewError(http.StatusNotImplemented, popout.ErrUnsupportedPlatform.Error())
	}
	info, err := s.deps.Popout.Open(ctx, req)
	if err != nil {
		return popout.PopoutInfo{}, popoutError(err)
	}
	return info, nil
}

func (s *PopoutService) DropAtCursor(ctx context.Context, req popout.OpenRequest) (popout.DropAtCursorResult, error) {
	if s.deps.Popout == nil {
		return popout.DropAtCursorResult{}, NewError(http.StatusNotImplemented, popout.ErrUnsupportedPlatform.Error())
	}
	if req.Kind == "rdp-native" {
		target, err := s.deps.Popout.InspectCursor()
		if err != nil {
			return popout.DropAtCursorResult{}, popoutError(err)
		}
		if target.Canceled || target.Kind == popout.CursorTargetMain {
			return popout.DropAtCursorResult{Action: "none"}, nil
		}
		return popout.DropAtCursorResult{Action: "native-popout"}, nil
	}
	res, err := s.deps.Popout.DropAtCursor(ctx, req)
	if err != nil {
		return popout.DropAtCursorResult{}, popoutError(err)
	}
	return res, nil
}

func (s *PopoutService) Focus(panelID string) error {
	if s.deps.Popout == nil {
		return NewError(http.StatusNotImplemented, popout.ErrUnsupportedPlatform.Error())
	}
	if err := s.deps.Popout.Focus(panelID); err != nil {
		return popoutError(err)
	}
	return nil
}

func (s *PopoutService) UpdateSession(panelID, sessionID string) (popout.PopoutInfo, error) {
	if s.deps.Popout == nil {
		return popout.PopoutInfo{}, NewError(http.StatusNotImplemented, popout.ErrUnsupportedPlatform.Error())
	}
	if sessionID == "" {
		return popout.PopoutInfo{}, NewError(http.StatusBadRequest, "session_id is required")
	}
	info, err := s.deps.Popout.UpdateSession(panelID, sessionID)
	if err != nil {
		return popout.PopoutInfo{}, popoutError(err)
	}
	return info, nil
}

func (s *PopoutService) Close(panelID string, dispose bool) error {
	if s.deps.Popout == nil {
		return NewError(http.StatusNotImplemented, popout.ErrUnsupportedPlatform.Error())
	}
	var disposedInfo popout.PopoutInfo
	var hasInfo bool
	if dispose {
		disposedInfo, hasInfo = s.deps.Popout.Get(panelID)
	}
	if err := s.deps.Popout.ClosePanel(panelID, dispose); err != nil {
		return popoutError(err)
	}
	if dispose && hasInfo && disposedInfo.Kind == popout.KindSSH && disposedInfo.SessionID != "" {
		s.terminateTerminalSession(disposedInfo.SessionID)
	}
	return nil
}

// terminateTerminalSession stops either an SSH or a local terminal session
// when a popped-out tab is discarded. Local sessions are not stored in SQLite
// and live in a separate manager, so they must be routed explicitly.
func (s *PopoutService) terminateTerminalSession(sessionID string) {
	if sessionID == "" {
		return
	}
	if s.deps.LocalTerm != nil {
		if _, ok := s.deps.LocalTerm.Get(sessionID); ok {
			_ = s.deps.LocalTerm.Delete(sessionID)
			return
		}
	}
	if s.deps.Sessions != nil {
		_ = s.deps.Sessions.Delete(sessionID)
	}
}

func (s *PopoutService) CloseWindow(windowID string, dispose bool) error {
	if s.deps.Popout == nil {
		return NewError(http.StatusNotImplemented, popout.ErrUnsupportedPlatform.Error())
	}
	var disposedTabs []popout.PopoutInfo
	if dispose {
		disposedTabs = s.deps.Popout.ListByWindow(windowID)
	}
	if err := s.deps.Popout.CloseWindow(windowID, dispose); err != nil {
		return popoutError(err)
	}
	if dispose {
		for _, tab := range disposedTabs {
			if tab.Kind == popout.KindSSH && tab.SessionID != "" {
				s.terminateTerminalSession(tab.SessionID)
			}
		}
	}
	return nil
}

func popoutError(err error) error {
	switch {
	case errors.Is(err, popout.ErrUnsupportedPlatform):
		return NewError(http.StatusNotImplemented, err.Error())
	case errors.Is(err, store.ErrNotFound):
		return NewError(http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrInvalid), errors.Is(err, store.ErrConflict):
		return StoreError(err)
	default:
		return NewError(http.StatusInternalServerError, err.Error())
	}
}
