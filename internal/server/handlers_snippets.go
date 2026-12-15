package server

import (
	"context"
	"net/http"
	"sync"

	"testbench/internal/store"
)

type snippetBroker struct {
	mu   sync.Mutex
	subs map[chan []store.CommandSnippet]struct{}
}

func newSnippetBroker() *snippetBroker {
	return &snippetBroker{
		subs: make(map[chan []store.CommandSnippet]struct{}),
	}
}

func (b *snippetBroker) Subscribe() (<-chan []store.CommandSnippet, func()) {
	ch := make(chan []store.CommandSnippet, 8)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, ch)
			close(ch)
			b.mu.Unlock()
		})
	}
	return ch, unsub
}

func (b *snippetBroker) Publish(list []store.CommandSnippet) {
	if b == nil {
		return
	}
	cp := make([]store.CommandSnippet, len(list))
	copy(cp, list)

	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- cp:
		default:
			// Drop stale snapshot if subscriber is lagging and enqueue latest.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- cp:
			default:
			}
		}
	}
}

func (s *Server) broadcastSnippets(ctx context.Context) {
	if s.store == nil || s.snippetHub == nil {
		return
	}
	list, err := s.store.ListSnippets(ctx)
	if err != nil {
		return
	}
	s.snippetHub.Publish(list)
}

func (s *Server) handleListSnippets(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListSnippets(r.Context())
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snippets": list})
}

func (s *Server) handleCreateSnippet(w http.ResponseWriter, r *http.Request) {
	var in store.SnippetInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	sn, err := s.store.CreateSnippet(r.Context(), in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.broadcastSnippets(r.Context())
	writeJSON(w, http.StatusCreated, sn)
}

func (s *Server) handleUpdateSnippet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in store.SnippetInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	sn, err := s.store.UpdateSnippet(r.Context(), id, in)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.broadcastSnippets(r.Context())
	writeJSON(w, http.StatusOK, sn)
}

func (s *Server) handleDeleteSnippet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteSnippet(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	s.broadcastSnippets(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleUseSnippet(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sn, err := s.store.TouchSnippetUsage(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	s.broadcastSnippets(r.Context())
	writeJSON(w, http.StatusOK, sn)
}
