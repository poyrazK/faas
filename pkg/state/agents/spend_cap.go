package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ADR-20261214155209 amendment 4: an account at its monthly spend cap starts
// no sandbox session and no agent run, and its running sessions stop. meterd
// decides that the cap is reached and records it as the account's spend cap
// hold (ADR-20261026120843); this store only reads the hold.

// SandboxOutcomeSpendCapReached is the outcome_code of a session stopped
// because its account reached its spend cap.
const SandboxOutcomeSpendCapReached = "spend_cap_reached"

// SandboxOutcomeBudgetHeld is the outcome_code of a session stopped because a
// pause_and_ask budget of its account reached its limit.
const SandboxOutcomeBudgetHeld = "financial_budget_held"

// SpendCapError refuses an agent run for an account at its spend cap, or at
// the limit of a pause_and_ask budget, which Budget then names.
type SpendCapError struct {
	CapCents      int64
	ObservedCents int64
	Budget        string
}

func (e *SpendCapError) Error() string {
	if e.Budget != "" {
		return fmt.Sprintf("agents: the budget %q of %d cents is reached, observed %d", e.Budget, e.CapCents, e.ObservedCents)
	}
	return fmt.Sprintf("agents: the account's spend cap of %d cents is reached, observed %d", e.CapCents, e.ObservedCents)
}

// SpendCap is an account's spend cap that its month has reached, or the
// pause_and_ask budget named by Budget that holds its paid work.
type SpendCap struct {
	AccountID     string
	CapCents      int64
	ObservedCents int64
	Budget        string
}

func (c SpendCap) err() *SpendCapError {
	return &SpendCapError{CapCents: c.CapCents, ObservedCents: c.ObservedCents, Budget: c.Budget}
}

// spendCapHolds reports whether a hold recorded at holdCapCents still applies
// to an account of plan that stores storedCapCents (-1: none). A hold written
// for another cap is stale: the customer changed the cap since, and meterd
// has not looked again.
func spendCapHolds(holdCapCents, storedCapCents int64, plan string) bool {
	var stored *int64
	if storedCapCents >= 0 {
		stored = &storedCapCents
	}
	capCents, capped := state.EffectiveOverageCapCents(api.Plan(plan), stored)
	return capped && capCents == holdCapCents
}

// AccountSpendCapReached returns accountID's spend cap when its month has
// reached it, or else the budget that holds its paid work, and false when
// neither stops it.
func (s *Store) AccountSpendCapReached(ctx context.Context, accountID string) (SpendCap, bool, error) {
	return s.spendCapReachedIn(ctx, s.pool, accountID)
}

func (s *Store) spendCapReachedIn(ctx context.Context, db sqlc.DBTX, accountID string) (SpendCap, bool, error) {
	if !isUUID(accountID) {
		return SpendCap{}, false, nil
	}
	row, err := s.q.GetAccountSpendCapHold(ctx, db, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.budgetHoldIn(ctx, db, accountID)
	}
	if err != nil {
		return SpendCap{}, false, fmt.Errorf("read spend cap hold: %w", err)
	}
	if !spendCapHolds(row.CapCents, row.StoredCapCents, row.Plan) {
		return s.budgetHoldIn(ctx, db, accountID)
	}
	return SpendCap{AccountID: accountID, CapCents: row.CapCents, ObservedCents: row.ObservedCents}, true, nil
}

// SpendCapReachedAccountsWithRunningSandboxes returns the accounts at their
// spend cap that still have a session queued or running, reading up to limit
// holds.
func (s *Store) SpendCapReachedAccountsWithRunningSandboxes(ctx context.Context, limit int) ([]SpendCap, error) {
	rows, err := s.q.ListSpendCapHeldAccountsWithRunningSandboxSessions(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list accounts at their spend cap with running sandbox sessions: %w", err)
	}
	out := make([]SpendCap, 0, len(rows))
	for _, r := range rows {
		if spendCapHolds(r.CapCents, r.StoredCapCents, r.Plan) {
			out = append(out, SpendCap{AccountID: r.AccountID, CapCents: r.CapCents, ObservedCents: r.ObservedCents})
		}
	}
	return out, nil
}
