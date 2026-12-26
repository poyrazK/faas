package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// HandedRun is a running run whose agentd stopped (ADR-20261225190100).
type HandedRun struct {
	RunID      string
	AccountID  string
	LeaseToken string
}

// HandOverRun leaves a running run without an owner for ttl. The next agentd
// adopts it with the same lease token; if none does, its lease expires.
func (s *Store) HandOverRun(ctx context.Context, runID, token string, ttl time.Duration) error {
	n, err := s.q.HandOverAgentRun(ctx, s.pool, sqlc.HandOverAgentRunParams{TtlSeconds: ttl.Seconds(), RunID: runID, LeaseToken: token})
	return fenced(n, err, "hand over run")
}

// AdoptRun takes one run handed over by another agentd. found is false when
// none waits.
func (s *Store) AdoptRun(ctx context.Context, owner string, ttl time.Duration) (run HandedRun, found bool, err error) {
	row, err := s.q.AdoptAgentRun(ctx, s.pool, sqlc.AdoptAgentRunParams{LeaseOwner: owner, TtlSeconds: ttl.Seconds()})
	if errors.Is(err, pgx.ErrNoRows) {
		return HandedRun{}, false, nil
	}
	if err != nil {
		return HandedRun{}, false, fmt.Errorf("adopt run: %w", err)
	}
	return HandedRun{RunID: row.ID, AccountID: row.AccountID, LeaseToken: row.LeaseToken}, true, nil
}
