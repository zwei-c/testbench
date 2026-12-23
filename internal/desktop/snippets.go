package desktop

import (
	"context"

	"testbench/internal/store"
)

// SnippetsService exposes command snippet CRUD and usage tracking.
type SnippetsService struct {
	deps *Deps
}

func NewSnippetsService(deps *Deps) *SnippetsService {
	return &SnippetsService{deps: deps}
}

func (s *SnippetsService) ListSnippets(ctx context.Context) ([]store.CommandSnippet, error) {
	list, err := s.deps.Store.ListSnippets(ctx)
	if err != nil {
		return nil, StoreError(err)
	}
	return list, nil
}

func (s *SnippetsService) CreateSnippet(ctx context.Context, in store.SnippetInput) (store.CommandSnippet, error) {
	sn, err := s.deps.Store.CreateSnippet(ctx, in)
	if err != nil {
		return store.CommandSnippet{}, StoreError(err)
	}
	s.broadcastSnippets(ctx)
	return sn, nil
}

func (s *SnippetsService) UpdateSnippet(ctx context.Context, id string, in store.SnippetInput) (store.CommandSnippet, error) {
	sn, err := s.deps.Store.UpdateSnippet(ctx, id, in)
	if err != nil {
		return store.CommandSnippet{}, StoreError(err)
	}
	s.broadcastSnippets(ctx)
	return sn, nil
}

func (s *SnippetsService) DeleteSnippet(ctx context.Context, id string) error {
	if err := s.deps.Store.DeleteSnippet(ctx, id); err != nil {
		return StoreError(err)
	}
	s.broadcastSnippets(ctx)
	return nil
}

func (s *SnippetsService) UseSnippet(ctx context.Context, id string) (store.CommandSnippet, error) {
	sn, err := s.deps.Store.TouchSnippetUsage(ctx, id)
	if err != nil {
		return store.CommandSnippet{}, StoreError(err)
	}
	s.broadcastSnippets(ctx)
	return sn, nil
}

func (s *SnippetsService) broadcastSnippets(ctx context.Context) {
	list, err := s.deps.Store.ListSnippets(ctx)
	if err != nil {
		return
	}
	s.deps.emit("snippets", "snapshot", map[string]any{"snippets": list})
}
