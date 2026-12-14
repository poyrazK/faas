package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxRequestRulesNotRunning is a request rules change for a session
// whose browser is not running (ADR-20261214102716 §3): queued, paused,
// ended, or not a browser session.
var ErrSandboxRequestRulesNotRunning = errors.New("agents: the session's browser is not running")

// UpdateSandboxRequestRules replaces a running browser session's request
// rules and returns their new revision (ADR-20261214102716 §3). apid has
// checked rules; empty rules clear the list. The caller queues a
// request_rules action carrying the revision. A session that is not the
// account's is ErrNotFound; one whose browser is not running is
// ErrSandboxRequestRulesNotRunning.
func (s *Store) UpdateSandboxRequestRules(ctx context.Context, accountID, sessionID string, rules api.SandboxBrowserRequestRules) (int64, error) {
	if !isUUID(sessionID) || !isUUID(accountID) {
		return 0, ErrNotFound
	}
	var raw []byte
	if !rules.Empty() {
		b, err := json.Marshal(rules)
		if err != nil {
			return 0, fmt.Errorf("encode sandbox request rules: %w", err)
		}
		raw = b
	}
	rev, err := s.q.UpdateSandboxSessionRequestRules(ctx, s.pool, sqlc.UpdateSandboxSessionRequestRulesParams{
		Rules: raw, SessionID: sessionID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, gerr := s.Sandbox(ctx, accountID, sessionID); gerr != nil {
			return 0, gerr
		}
		return 0, ErrSandboxRequestRulesNotRunning
	}
	if err != nil {
		return 0, fmt.Errorf("update sandbox request rules: %w", err)
	}
	return rev, nil
}
