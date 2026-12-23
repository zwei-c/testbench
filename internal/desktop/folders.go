package desktop

import (
	"context"

	"testbench/internal/store"
)

// FoldersService exposes folder CRUD and jump-host tree invalidation.
type FoldersService struct {
	deps *Deps
}

func NewFoldersService(deps *Deps) *FoldersService {
	return &FoldersService{deps: deps}
}

func (s *FoldersService) ListFolders(ctx context.Context) ([]store.Folder, error) {
	folders, err := s.deps.Store.ListFolders(ctx)
	if err != nil {
		return nil, StoreError(err)
	}
	return folders, nil
}

func (s *FoldersService) CreateFolder(ctx context.Context, in store.FolderInput) (store.Folder, error) {
	folder, err := s.deps.Store.CreateFolder(ctx, in)
	if err != nil {
		return store.Folder{}, StoreError(err)
	}
	return folder, nil
}

func (s *FoldersService) UpdateFolder(ctx context.Context, id string, in store.FolderInput) (store.Folder, error) {
	folder, err := s.deps.Store.UpdateFolder(ctx, id, in)
	if err != nil {
		return store.Folder{}, StoreError(err)
	}
	if affected, err := s.deps.Store.ListHostIDsInFolderSubtree(ctx, id); err == nil {
		s.invalidateHosts(affected)
	}
	return folder, nil
}

func (s *FoldersService) DeleteFolder(ctx context.Context, id string) error {
	affected, _ := s.deps.Store.ListHostIDsInFolderSubtree(ctx, id)
	if err := s.deps.Store.DeleteFolder(ctx, id); err != nil {
		return StoreError(err)
	}
	s.invalidateHosts(affected)
	return nil
}

func (s *FoldersService) invalidateHosts(hostIDs []string) {
	for _, hostID := range hostIDs {
		if s.deps.SSH != nil {
			s.deps.SSH.InvalidateHost(hostID)
		}
		if s.deps.SFTP != nil {
			s.deps.SFTP.InvalidateHost(hostID)
		}
	}
}
