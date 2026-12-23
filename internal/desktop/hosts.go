package desktop

import (
	"context"
	"net/http"
	"reflect"
	"slices"

	"testbench/internal/ssh"
	"testbench/internal/store"
)

// HostsService exposes host inventory and connection testing.
type HostsService struct {
	deps *Deps
}

func NewHostsService(deps *Deps) *HostsService {
	return &HostsService{deps: deps}
}

func (s *HostsService) ListHosts(ctx context.Context) ([]store.SSHHost, error) {
	hosts, err := s.deps.Store.ListHosts(ctx)
	if err != nil {
		return nil, StoreError(err)
	}
	return hosts, nil
}

func (s *HostsService) CreateHost(ctx context.Context, in store.HostInput) (store.SSHHost, error) {
	host, err := s.deps.Store.CreateHost(ctx, in)
	if err != nil {
		return store.SSHHost{}, StoreError(err)
	}
	return host, nil
}

func (s *HostsService) UpdateHost(ctx context.Context, id string, in store.HostInput) (store.SSHHost, error) {
	prev, prevErr := s.deps.Store.GetHost(ctx, id)
	host, err := s.deps.Store.UpdateHost(ctx, id, in)
	if err != nil {
		return store.SSHHost{}, StoreError(err)
	}
	if prevErr != nil || hostConnectionChanged(prev, host) {
		if s.deps.SSH != nil {
			s.deps.SSH.InvalidateHost(id)
		}
		if s.deps.SFTP != nil {
			s.deps.SFTP.InvalidateHost(id)
		}
	}
	return host, nil
}

func (s *HostsService) DeleteHost(ctx context.Context, id string) error {
	// Stop transfers and wait for ephemeral-key cleanup before deleting.
	if s.deps.Transfers != nil {
		if err := s.deps.Transfers.CancelHostAndWait(id); err != nil {
			s.deps.Transfers.UnblockHost(id)
			return NewError(http.StatusServiceUnavailable, "等待遠端傳輸清理逾時，已取消刪除主機")
		}
	}
	if err := s.deps.Store.DeleteHost(ctx, id); err != nil {
		if s.deps.Transfers != nil {
			s.deps.Transfers.UnblockHost(id)
		}
		return StoreError(err)
	}
	if s.deps.Transfers != nil {
		s.deps.Transfers.UnblockHost(id)
	}
	if s.deps.Popout != nil {
		s.deps.Popout.CloseHost(id)
	}
	if s.deps.RDP != nil {
		s.deps.RDP.CloseHostSessions(id)
	}
	if s.deps.VNC != nil {
		s.deps.VNC.CloseHost(id)
	}
	if s.deps.Edit != nil {
		s.deps.Edit.CloseHost(id)
	}
	if s.deps.Downloads != nil {
		s.deps.Downloads.CancelHost(id)
	}
	if s.deps.Transfers != nil {
		s.deps.Transfers.CancelHost(id)
	}
	if s.deps.SFTP != nil {
		s.deps.SFTP.InvalidateHost(id)
	}
	if s.deps.Sessions != nil {
		s.deps.Sessions.CloseHost(id)
	}
	if s.deps.SSH != nil {
		s.deps.SSH.InvalidateHost(id)
	}
	return nil
}

func (s *HostsService) TestHost(ctx context.Context, id string) (ssh.TestResult, error) {
	if s.deps.SSH == nil {
		return ssh.TestResult{}, NewError(http.StatusServiceUnavailable, "ssh manager unavailable")
	}
	res, err := s.deps.SSH.TestConnection(ctx, id)
	if err != nil {
		return ssh.TestResult{}, StoreError(err)
	}
	return res, nil
}

func hostConnectionChanged(a, b store.SSHHost) bool {
	if !equalOptString(a.FolderID, b.FolderID) {
		return true
	}
	if a.Protocol != b.Protocol ||
		a.Address != b.Address ||
		a.Port != b.Port ||
		a.Username != b.Username ||
		a.CredentialID != b.CredentialID ||
		a.KeepaliveSec != b.KeepaliveSec ||
		a.TimeoutSec != b.TimeoutSec ||
		a.DisableSFTP != b.DisableSFTP ||
		a.IgnoreFolderJumps != b.IgnoreFolderJumps {
		return true
	}
	if !slices.Equal(a.JumpHostIDs, b.JumpHostIDs) {
		return true
	}
	if !reflect.DeepEqual(a.RDPOptions, b.RDPOptions) {
		return true
	}
	if !reflect.DeepEqual(a.VNCOptions, b.VNCOptions) {
		return true
	}
	return false
}

func equalOptString(a, b *string) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}
