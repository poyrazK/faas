package agents

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ADR-20261209153953: a session remembers the API key that created it, so a
// revoked, expired or over-budget key's sessions close, and an agent key's
// measured sandbox use counts against its monthly budget.

// Reasons a key's sessions are closed, recorded as their outcome_code.
const (
	SandboxOutcomeKeyRevoked     = "key_revoked"
	SandboxOutcomeBudgetExceeded = "budget_exhausted"
)

// SandboxRef names a session and its account.
type SandboxRef struct {
	ID        string
	AccountID string
}

// CloseSandboxesCreatedByKey closes the queued sessions keyID created and
// asks agentd to close its claimed ones, with code and message as their
// outcome. It returns the sessions it closed or asked to close; a
// session already asked is not returned again.
func (s *Store) CloseSandboxesCreatedByKey(ctx context.Context, keyID, code, message string) ([]SandboxRef, error) {
	if !isUUID(keyID) {
		return nil, nil
	}
	queued, err := s.q.CloseQueuedSandboxSessionsByKey(ctx, s.pool, sqlc.CloseQueuedSandboxSessionsByKeyParams{
		KeyID: keyID, OutcomeCode: code, OutcomeMessage: message,
	})
	if err != nil {
		return nil, fmt.Errorf("close queued sandbox sessions of key: %w", err)
	}
	live, err := s.q.RequestSandboxSessionsCloseByKey(ctx, s.pool, sqlc.RequestSandboxSessionsCloseByKeyParams{
		KeyID: keyID, OutcomeCode: code, OutcomeMessage: message,
	})
	if err != nil {
		return nil, fmt.Errorf("request close of sandbox sessions of key: %w", err)
	}
	out := make([]SandboxRef, 0, len(queued)+len(live))
	for _, r := range queued {
		out = append(out, SandboxRef{ID: r.ID, AccountID: r.AccountID})
	}
	for _, r := range live {
		s.nudgeSandboxSession(ctx, r.ID)
		out = append(out, SandboxRef{ID: r.ID, AccountID: r.AccountID})
	}
	return out, nil
}

// SandboxOutcomeOperatorClosed is the outcome_code of a session an operator
// closed with CloseAccountSandboxes.
const SandboxOutcomeOperatorClosed = "operator_closed"

// CloseAccountSandboxes closes accountID's queued sessions and asks agentd to
// close its claimed ones, paused ones included, with code and message as
// their outcome. It returns the sessions it closed or asked to close; a
// session already asked is not returned again.
func (s *Store) CloseAccountSandboxes(ctx context.Context, accountID, code, message string) ([]SandboxRef, error) {
	if !isUUID(accountID) {
		return nil, nil
	}
	queued, err := s.q.CloseQueuedSandboxSessionsByAccount(ctx, s.pool, sqlc.CloseQueuedSandboxSessionsByAccountParams{
		AccountID: accountID, OutcomeCode: code, OutcomeMessage: message,
	})
	if err != nil {
		return nil, fmt.Errorf("close queued sandbox sessions of account: %w", err)
	}
	live, err := s.q.RequestSandboxSessionsCloseByAccount(ctx, s.pool, sqlc.RequestSandboxSessionsCloseByAccountParams{
		AccountID: accountID, OutcomeCode: code, OutcomeMessage: message,
	})
	if err != nil {
		return nil, fmt.Errorf("request close of sandbox sessions of account: %w", err)
	}
	out := make([]SandboxRef, 0, len(queued)+len(live))
	for _, r := range queued {
		out = append(out, SandboxRef{ID: r.ID, AccountID: r.AccountID})
	}
	for _, r := range live {
		s.nudgeSandboxSession(ctx, r.ID)
		out = append(out, SandboxRef{ID: r.ID, AccountID: r.AccountID})
	}
	return out, nil
}

// DeadKeysWithOpenSandboxes returns up to limit keys, revoked or past their
// expiry, that still have a session open and not asked to close.
func (s *Store) DeadKeysWithOpenSandboxes(ctx context.Context, limit int) ([]string, error) {
	keys, err := s.q.ListDeadKeysWithOpenSandboxSessions(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list dead keys with open sandbox sessions: %w", err)
	}
	return keys, nil
}

// SandboxBudgetCharge is a key charged for measured sandbox use, and the
// key's own account (where its row and budget live).
type SandboxBudgetCharge struct {
	KeyID     string
	AccountID string
}

// ChargeSandboxBudgets adds the measured use of sessions agent keys created,
// not yet charged, to each key's spend for the current UTC month, priced at
// rateMillicents per GB-hour. Agent keys carry agentScope or loginLabel. Only
// one caller charges at a time; another returns no charges. It returns the
// keys it charged.
func (s *Store) ChargeSandboxBudgets(ctx context.Context, rateMillicents int64, agentScope, loginLabel string) ([]SandboxBudgetCharge, error) {
	var out []SandboxBudgetCharge
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := s.q.TryLockSandboxBudgetCharging(ctx, tx)
		if err != nil || !locked {
			return err
		}
		rows, err := s.q.ChargeSandboxSessionBudgets(ctx, tx, sqlc.ChargeSandboxSessionBudgetsParams{
			RateMillicents: rateMillicents, AgentScope: agentScope, LoginLabel: loginLabel,
		})
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, SandboxBudgetCharge{KeyID: r.KeyID, AccountID: r.AccountID})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("charge sandbox budgets: %w", err)
	}
	return out, nil
}
