package desktop

import (
	"context"
	"errors"
	"net/http"

	"testbench/internal/ssh"
	"testbench/internal/store"
)

// SessionsService exposes interactive SSH terminal session lifecycle.
type SessionsService struct {
	deps *Deps
}

func NewSessionsService(deps *Deps) *SessionsService {
	return &SessionsService{deps: deps}
}

func (s *SessionsService) CreateSession(ctx context.Context, hostID string, cols, rows int) (ssh.SessionInfo, error) {
	if s.deps.Sessions == nil {
		return ssh.SessionInfo{}, NewError(http.StatusServiceUnavailable, "session manager unavailable")
	}
	if hostID == "" {
		return ssh.SessionInfo{}, NewError(http.StatusBadRequest, "host_id is required")
	}
	info, err := s.deps.Sessions.CreateSession(ctx, hostID, cols, rows)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrInvalid) {
			return ssh.SessionInfo{}, StoreError(err)
		}
		if code := ssh.ClassifyDialErrorCode(err); code != "" {
			return ssh.SessionInfo{}, NewCodedError(http.StatusUnauthorized, code, err.Error())
		}
		return ssh.SessionInfo{}, NewError(http.StatusBadGateway, err.Error())
	}
	return info, nil
}

func (s *SessionsService) DeleteSession(sessionID string) error {
	if s.deps.Sessions == nil {
		return NewError(http.StatusServiceUnavailable, "session manager unavailable")
	}
	if err := s.deps.Sessions.Delete(sessionID); err != nil {
		return StoreError(err)
	}
	return nil
}

// ResizeSession forwards a terminal resize to the remote PTY.
func (s *SessionsService) ResizeSession(sessionID string, cols, rows int) error {
	if s.deps.Sessions == nil {
		return NewError(http.StatusServiceUnavailable, "session manager unavailable")
	}
	ts, ok := s.deps.Sessions.Get(sessionID)
	if !ok {
		return NewError(http.StatusNotFound, "session not found or expired")
	}
	if err := ts.Resize(cols, rows); err != nil {
		return NewError(http.StatusBadGateway, err.Error())
	}
	return nil
}
