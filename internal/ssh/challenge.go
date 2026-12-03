package ssh

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"testbench/internal/store"
)

const (
	// DefaultAuthChallengeTimeout bounds how long an interactive 2FA prompt waits for a user reply.
	DefaultAuthChallengeTimeout = 120 * time.Second
)

// ErrAuthChallengeCanceled indicates the user dismissed or canceled the 2FA prompt.
var ErrAuthChallengeCanceled = errors.New("authentication challenge canceled by user")

// AuthChallenge represents a pending SSH keyboard-interactive 2FA prompt waiting for user input.
type AuthChallenge struct {
	ID          string   `json:"id"`
	HostID      string   `json:"host_id"`
	HostName    string   `json:"host_name"`
	HostAddress string   `json:"host_address"`
	User        string   `json:"user"`
	Instruction string   `json:"instruction"`
	Questions   []string `json:"questions"`
	Echos       []bool   `json:"echos"`
	CreatedAt   string   `json:"created_at"`
	ExpiresAt   string   `json:"expires_at"`
}

type challengeResponse struct {
	answers []string
	err     error
}

type pendingChallenge struct {
	dto AuthChallenge
	ch  chan challengeResponse
}

// AuthChallengeManager brokers interactive SSH keyboard-interactive challenges between
// background SSH dialers and connected frontend clients.
type AuthChallengeManager struct {
	mu         sync.Mutex
	pending    map[string]*pendingChallenge
	subs       map[uint64]chan []AuthChallenge
	nextSubID  uint64
}

// NewAuthChallengeManager creates an empty AuthChallengeManager.
func NewAuthChallengeManager() *AuthChallengeManager {
	return &AuthChallengeManager{
		pending: make(map[string]*pendingChallenge),
		subs:    make(map[uint64]chan []AuthChallenge),
	}
}

// Request registers a 2FA prompt and blocks until the user responds, cancels, or ctx finishes.
func (m *AuthChallengeManager) Request(
	ctx context.Context,
	host store.SSHHost,
	user, instruction string,
	questions []string,
	echos []bool,
) ([]string, error) {
	if len(questions) == 0 {
		return []string{}, nil
	}

	qCopy := slices.Clone(questions)
	eCopy := make([]bool, len(qCopy))
	for i := range qCopy {
		if i < len(echos) {
			eCopy[i] = echos[i]
		}
	}

	now := time.Now().UTC()
	deadline := now.Add(DefaultAuthChallengeTimeout)
	if dl, ok := ctx.Deadline(); ok {
		deadline = dl.UTC()
	}

	displayUser := strings.TrimSpace(user)
	if displayUser == "" {
		displayUser = host.Username
	}

	entry := &pendingChallenge{
		dto: AuthChallenge{
			ID:          uuid.NewString(),
			HostID:      host.ID,
			HostName:    host.Name,
			HostAddress: host.Address,
			User:        displayUser,
			Instruction: instruction,
			Questions:   qCopy,
			Echos:       eCopy,
			CreatedAt:   now.Format(time.RFC3339Nano),
			ExpiresAt:   deadline.Format(time.RFC3339Nano),
		},
		ch: make(chan challengeResponse, 1),
	}

	m.mu.Lock()
	m.pending[entry.dto.ID] = entry
	m.broadcastLocked()
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		if cur, ok := m.pending[entry.dto.ID]; ok && cur == entry {
			delete(m.pending, entry.dto.ID)
			m.broadcastLocked()
		}
		m.mu.Unlock()
	}()

	waitCtx, cancel := context.WithTimeout(ctx, DefaultAuthChallengeTimeout)
	defer cancel()

	select {
	case res := <-entry.ch:
		return res.answers, res.err
	case <-waitCtx.Done():
		return nil, fmt.Errorf("2FA verification timed out or canceled: %w", waitCtx.Err())
	}
}

// Respond completes or cancels an active authentication challenge.
func (m *AuthChallengeManager) Respond(id string, answers []string, cancel bool) error {
	m.mu.Lock()
	entry, ok := m.pending[id]
	if !ok {
		m.mu.Unlock()
		return store.ErrNotFound
	}
	if !cancel && len(answers) != len(entry.dto.Questions) {
		m.mu.Unlock()
		return fmt.Errorf("%w: expected %d answers, got %d", store.ErrInvalid, len(entry.dto.Questions), len(answers))
	}
	delete(m.pending, id)
	m.broadcastLocked()
	m.mu.Unlock()

	if cancel {
		entry.ch <- challengeResponse{err: ErrAuthChallengeCanceled}
		return nil
	}
	entry.ch <- challengeResponse{answers: slices.Clone(answers)}
	return nil
}

// ListPending returns a sorted snapshot of pending authentication challenges.
func (m *AuthChallengeManager) ListPending() []AuthChallenge {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

// Subscribe registers a listener channel receiving updated pending challenge snapshots.
func (m *AuthChallengeManager) Subscribe() (<-chan []AuthChallenge, func()) {
	ch := make(chan []AuthChallenge, 8)
	m.mu.Lock()
	m.nextSubID++
	id := m.nextSubID
	m.subs[id] = ch
	m.mu.Unlock()

	unsubscribe := func() {
		m.mu.Lock()
		if c, ok := m.subs[id]; ok {
			delete(m.subs, id)
			close(c)
		}
		m.mu.Unlock()
	}
	return ch, unsubscribe
}

func (m *AuthChallengeManager) snapshotLocked() []AuthChallenge {
	out := make([]AuthChallenge, 0, len(m.pending))
	for _, entry := range m.pending {
		out = append(out, cloneChallengeDTO(entry.dto))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out
}

func (m *AuthChallengeManager) broadcastLocked() {
	if len(m.subs) == 0 {
		return
	}
	snap := m.snapshotLocked()
	for _, ch := range m.subs {
		// Drop older buffered snapshot if subscriber hasn't drained yet.
		select {
		case ch <- snap:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- snap:
			default:
			}
		}
	}
}

func cloneChallengeDTO(c AuthChallenge) AuthChallenge {
	c.Questions = slices.Clone(c.Questions)
	c.Echos = slices.Clone(c.Echos)
	return c
}
