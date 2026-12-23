package desktop

import (
	"context"
	"errors"
	"net/http"

	"testbench/internal/ssh"
	"testbench/internal/store"
	"testbench/internal/vnc"
)

// VNCCreateInput mirrors the frontend VNC session creation payload.
type VNCCreateInput struct {
	HostID      string `json:"host_id"`
	PanelID     string `json:"panel_id"`
	VNCPassword string `json:"vnc_password"`
	VNCUsername string `json:"vnc_username"`
}

// VNCService exposes VNC session creation and attachment lifecycle.
type VNCService struct {
	deps *Deps
}

func NewVNCService(deps *Deps) *VNCService {
	return &VNCService{deps: deps}
}

func (s *VNCService) CreateSession(ctx context.Context, in VNCCreateInput) (vnc.SessionInfo, error) {
	if s.deps.VNC == nil {
		return vnc.SessionInfo{}, NewError(http.StatusServiceUnavailable, "vnc manager unavailable")
	}
	if in.HostID == "" {
		return vnc.SessionInfo{}, NewError(http.StatusBadRequest, "host_id is required")
	}
	info, err := s.deps.VNC.CreateSession(ctx, vnc.CreateOptions{
		HostID:      in.HostID,
		PanelID:     in.PanelID,
		VNCPassword: in.VNCPassword,
		VNCUsername: in.VNCUsername,
	})
	if err != nil {
		var authErr *vnc.AuthError
		if errors.As(err, &authErr) {
			return vnc.SessionInfo{}, &Error{
				Status:   http.StatusUnauthorized,
				Code:     string(authErr.Code),
				AuthMode: string(authErr.AuthMode),
				Message:  authErr.Message,
			}
		}
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrInvalid) {
			return vnc.SessionInfo{}, StoreError(err)
		}
		if code := ssh.ClassifyDialErrorCode(err); code != "" {
			return vnc.SessionInfo{}, NewCodedError(http.StatusUnauthorized, code, err.Error())
		}
		return vnc.SessionInfo{}, NewError(http.StatusBadGateway, err.Error())
	}
	return info, nil
}

func (s *VNCService) DeleteSession(sessionID string) error {
	if s.deps.VNC == nil {
		return NewError(http.StatusServiceUnavailable, "vnc manager unavailable")
	}
	if err := s.deps.VNC.Close(sessionID); err != nil {
		return StoreError(err)
	}
	return nil
}
