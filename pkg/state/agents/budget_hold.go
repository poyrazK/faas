package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ADR-20270101150000 slice 2: an account at the limit of a pause_and_ask
// budget starts no session and no run until a person changes the budget.
// meterd decides that the limit is reached and records the stop; this store
// only reads it.

func (s *Store) budgetHoldIn(ctx context.Context, db sqlc.DBTX, accountID string) (SpendCap, bool, error) {
	row, err := s.q.GetAccountBudgetHold(ctx, db, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SpendCap{}, false, nil
	}
	if err != nil {
		return SpendCap{}, false, fmt.Errorf("read budget hold: %w", err)
	}
	return SpendCap{AccountID: accountID, Budget: row.Name, CapCents: api.CentsCeil(row.LimitMillicents),
		ObservedCents: api.CentsCeil(row.KnownMillicents)}, true, nil
}

// BudgetHeldAccountsWithRunningWork returns up to limit accounts held by a
// pause_and_ask budget that still have a session or a run to stop.
func (s *Store) BudgetHeldAccountsWithRunningWork(ctx context.Context, limit int) ([]string, error) {
	rows, err := s.q.ListBudgetHeldAccountsWithRunningWork(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list accounts held by a budget: %w", err)
	}
	return rows, nil
}

// CancelAccountRuns cancels up to limit of the account's runs that wait for or
// use a VM, as CancelRun, and returns those it cancelled. A run cannot pause.
func (s *Store) CancelAccountRuns(ctx context.Context, accountID string, limit int) ([]string, error) {
	if !isUUID(accountID) {
		return nil, nil
	}
	ids, err := s.q.ListCancellableAccountRuns(ctx, s.pool, sqlc.ListCancellableAccountRunsParams{AccountID: accountID, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list the account's runs: %w", err)
	}
	cancelled := make([]string, 0, len(ids))
	var failures []error
	for _, id := range ids {
		if _, err := s.CancelRun(ctx, accountID, id); errors.Is(err, ErrFinished) {
			continue
		} else if err != nil {
			failures = append(failures, err)
			continue
		}
		cancelled = append(cancelled, id)
	}
	return cancelled, errors.Join(failures...)
}
