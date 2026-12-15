package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxRequestRulesNotRunning is a request rules change for a session
// whose browser is not running (ADR-20261214102716 §3): queued, paused,
// ended, or not a browser session.
var ErrSandboxRequestRulesNotRunning = errors.New("agents: the session's browser is not running")

// UpdateSandboxRequestRules replaces a running browser session's request
// rules, bumps their revision and queues the request_rules action that
// carries them to the guest, in one transaction (ADR-20261214102716 §3):
// when the action cannot be queued (the session's read budget, maxReads, is
// used up, or it ended) the rules are not changed either. apid has checked
// rules; empty rules clear the list. A session that is not the account's is
// ErrNotFound; one whose browser is not running is
// ErrSandboxRequestRulesNotRunning; a full one is *SandboxActionsFullError.
func (s *Store) UpdateSandboxRequestRules(ctx context.Context, accountID, sessionID string, rules api.SandboxBrowserRequestRules,
	idempotencyKey string, maxReads int) (SandboxAction, error) {
	if !isUUID(sessionID) || !isUUID(accountID) {
		return SandboxAction{}, ErrNotFound
	}
	var raw []byte
	if !rules.Empty() {
		b, err := json.Marshal(rules)
		if err != nil {
			return SandboxAction{}, fmt.Errorf("encode sandbox request rules: %w", err)
		}
		raw = b
	}
	var a SandboxAction
	var full bool
	try := func(tx pgx.Tx) error {
		rev, err := s.q.UpdateSandboxSessionRequestRules(ctx, tx, sqlc.UpdateSandboxSessionRequestRulesParams{
			Rules: raw, SessionID: sessionID, AccountID: accountID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSandboxRequestRulesNotRunning
		}
		if err != nil {
			return fmt.Errorf("update sandbox request rules: %w", err)
		}
		args := SandboxActionArgs{RequestRules: &api.SandboxBrowserRequestRulesAction{Revision: rev, Rules: rules.Effective()}}
		params, err := apiActionParams(accountID, sessionID, api.SandboxBrowserActionRequestRules, args, idempotencyKey, maxReads)
		if err != nil {
			return err
		}
		row, err := s.q.InsertSandboxAPIAction(ctx, tx, params)
		if errors.Is(err, pgx.ErrNoRows) {
			full = true
			return errRequestRulesActionRefused
		}
		if err != nil {
			return err
		}
		a = SandboxAction{ID: row.ID, SessionID: sessionID, Seq: int(row.Seq), Kind: api.SandboxBrowserActionRequestRules, Args: args}
		return nil
	}
	err := pgx.BeginFunc(ctx, s.pool, try)
	// Two actions queued at once read the same max(seq); the loser retries.
	for attempt := 1; attempt < apiActionInsertAttempts && isUniqueViolation(err); attempt++ {
		err = pgx.BeginFunc(ctx, s.pool, try)
	}
	switch {
	case errors.Is(err, ErrSandboxRequestRulesNotRunning):
		if _, gerr := s.Sandbox(ctx, accountID, sessionID); gerr != nil {
			return SandboxAction{}, gerr
		}
		return SandboxAction{}, err
	case full:
		return SandboxAction{}, s.apiActionRefusal(ctx, accountID, sessionID, api.SandboxBrowserActionRequestRules, maxReads)
	case isUniqueViolation(err):
		return SandboxAction{}, ErrSandboxActionBusy
	case err != nil:
		return SandboxAction{}, fmt.Errorf("replace sandbox request rules: %w", err)
	}
	s.nudgeSandboxAction(ctx, db.NotifySandboxActionCreated, sessionID)
	return a, nil
}

// errRequestRulesActionRefused rolls a rules change back when its action
// cannot be queued.
var errRequestRulesActionRefused = errors.New("agents: request rules action refused")
