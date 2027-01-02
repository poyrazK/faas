package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// PinCheckout fixes the commit of a starting run that names a branch and
// returns it. A fan-out's runs all get the commit that the first of them
// found, so their results can be compared (ADR-20261231160000 §1). It returns
// ErrLeaseLost once token no longer holds the run.
func (s *Store) PinCheckout(ctx context.Context, runID, token, commit string) (string, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		shared, err := s.q.PinAgentRunFanoutCheckout(ctx, tx, sqlc.PinAgentRunFanoutCheckoutParams{RunID: runID, Commit: commit})
		switch {
		case errors.Is(err, pgx.ErrNoRows): // no fan-out
		case err != nil:
			return fmt.Errorf("pin the fan-out's checkout: %w", err)
		default:
			commit = shared
		}
		n, err := s.q.PinAgentRunCheckout(ctx, tx, sqlc.PinAgentRunCheckoutParams{RunID: runID, LeaseToken: token, Commit: commit})
		return fenced(n, err, "pin checkout")
	})
	return commit, err
}
