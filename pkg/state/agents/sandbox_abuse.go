package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// StopSandboxForAbuse stops one running session whose VM reached an egress
// abuse ceiling (ADR-20261112121456 amendment 2). A session that keeps
// nothing is asked to close with code and message as its outcome; a
// persistent one is asked to pause, so its disk stays. stopped is false when
// the session is not running or was asked to stop within repeat, so callers
// that see the same signal count it once. accountID is the session's account.
func (s *Store) StopSandboxForAbuse(ctx context.Context, sandboxID, code, message string, repeat time.Duration) (accountID string, stopped bool, err error) {
	if !isUUID(sandboxID) {
		return "", false, nil
	}
	accountID, err = s.q.StopSandboxSessionForAbuse(ctx, s.pool, sqlc.StopSandboxSessionForAbuseParams{
		SessionID: sandboxID, OutcomeCode: code, OutcomeMessage: message, RepeatSeconds: repeat.Seconds(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("stop sandbox session for abuse: %w", err)
	}
	s.nudgeSandboxSession(ctx, sandboxID)
	return accountID, true, nil
}
