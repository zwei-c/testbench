package desktop

import (
	"context"
	"errors"
	"net/http"

	"testbench/internal/rdp"
	"testbench/internal/store"
)

// RDPService exposes embedded mstscax session operations.
type RDPService struct {
	deps *Deps
}

func NewRDPService(deps *Deps) *RDPService {
	return &RDPService{deps: deps}
}

func (s *RDPService) Open(ctx context.Context, req rdp.EmbedOpenRequest) (rdp.EmbedSessionInfo, error) {
	if s.deps.RDP == nil {
		return rdp.EmbedSessionInfo{}, NewError(http.StatusNotImplemented, "內嵌 RDP 功能未啟用")
	}
	info, err := s.deps.RDP.Open(ctx, req)
	if err != nil {
		switch {
		case errors.Is(err, rdp.ErrUnsupportedPlatform):
			return rdp.EmbedSessionInfo{}, NewError(http.StatusNotImplemented, "內嵌 RDP 分頁僅支援 Windows 桌面版 (testbench.exe)")
		case errors.Is(err, store.ErrNotFound):
			return rdp.EmbedSessionInfo{}, NewError(http.StatusNotFound, err.Error())
		case errors.Is(err, store.ErrInvalid):
			return rdp.EmbedSessionInfo{}, NewError(http.StatusBadRequest, err.Error())
		default:
			return rdp.EmbedSessionInfo{}, NewError(http.StatusBadGateway, err.Error())
		}
	}
	return info, nil
}

func (s *RDPService) UpdateBounds(panelID string, bounds rdp.EmbedBounds) error {
	if s.deps.RDP == nil {
		return NewError(http.StatusNotImplemented, "內嵌 RDP 功能未啟用")
	}
	if err := s.deps.RDP.UpdateBounds(panelID, bounds); err != nil {
		return StoreError(err)
	}
	return nil
}

func (s *RDPService) SetWindowMode(panelID string, mode rdp.WindowMode, seq uint64) (rdp.EmbedSessionInfo, error) {
	if s.deps.RDP == nil {
		return rdp.EmbedSessionInfo{}, NewError(http.StatusNotImplemented, "內嵌 RDP 功能未啟用")
	}
	info, err := s.deps.RDP.SetWindowMode(panelID, mode, seq)
	if err != nil {
		if errors.Is(err, rdp.ErrUnsupportedPlatform) {
			return rdp.EmbedSessionInfo{}, NewError(http.StatusNotImplemented, err.Error())
		}
		return rdp.EmbedSessionInfo{}, StoreError(err)
	}
	return info, nil
}

func (s *RDPService) Focus(panelID string) error {
	if s.deps.RDP == nil {
		return NewError(http.StatusNotImplemented, "內嵌 RDP 功能未啟用")
	}
	if err := s.deps.RDP.FocusView(panelID); err != nil {
		if errors.Is(err, rdp.ErrUnsupportedPlatform) {
			return NewError(http.StatusNotImplemented, err.Error())
		}
		return StoreError(err)
	}
	return nil
}

func (s *RDPService) SetOccluded(occluded bool) error {
	if s.deps.RDP != nil {
		s.deps.RDP.SetMainOccluded(occluded)
	}
	return nil
}

func (s *RDPService) SetPanelOccluded(panelID string, occluded bool) error {
	if s.deps.RDP != nil {
		s.deps.RDP.SetPanelOccluded(panelID, occluded)
	}
	return nil
}

func (s *RDPService) Close(panelID string) error {
	if s.deps.RDP == nil {
		return NewError(http.StatusNotFound, store.ErrNotFound.Error())
	}
	if err := s.deps.RDP.Close(panelID); err != nil {
		return StoreError(err)
	}
	return nil
}

func (s *RDPService) ListSessions() ([]rdp.EmbedSessionInfo, error) {
	if s.deps.RDP == nil {
		return []rdp.EmbedSessionInfo{}, nil
	}
	sessions := s.deps.RDP.ListSessions()
	if sessions == nil {
		sessions = []rdp.EmbedSessionInfo{}
	}
	return sessions, nil
}
