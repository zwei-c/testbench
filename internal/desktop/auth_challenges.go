package desktop

import (
	"context"
	"net/http"

	"testbench/internal/ssh"
)

// AuthChallengeService exposes pending SSH keyboard-interactive/2FA challenges.
type AuthChallengeService struct {
	deps *Deps
}

func NewAuthChallengeService(deps *Deps) *AuthChallengeService {
	return &AuthChallengeService{deps: deps}
}

func (s *AuthChallengeService) List(ctx context.Context) ([]ssh.AuthChallenge, error) {
	_ = ctx
	if s.deps.SSH == nil {
		return []ssh.AuthChallenge{}, nil
	}
	list := s.deps.SSH.Challenges().ListPending()
	if list == nil {
		list = []ssh.AuthChallenge{}
	}
	return list, nil
}

func (s *AuthChallengeService) Respond(id string, answers []string, cancel bool) error {
	if s.deps.SSH == nil {
		return NewError(http.StatusNotFound, "ssh manager unavailable")
	}
	if err := s.deps.SSH.Challenges().Respond(id, answers, cancel); err != nil {
		return StoreError(err)
	}
	return nil
}
