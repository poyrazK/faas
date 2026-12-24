package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxAbuse is one egress abuse signal of a sandbox VM and what it costs
// its account (ADR-20261112121456 amendment 2).
type SandboxAbuse struct {
	// Code and Message are the outcome a session that keeps nothing records.
	Code, Message string
	// Repeat is how long a session asked to stop has before the signal
	// counts again.
	Repeat time.Duration
	// HoldReason is the strike's reason, and the abuse hold's on the
	// HoldStrikes-th strike within Window.
	HoldReason  string
	HoldStrikes int
	Window      time.Duration
}

// SandboxAbuseStop is what StopSandboxForAbuse did. Stopped is false when the
// session was not running or was asked to stop within Repeat, so callers that
// see one signal count it once. Held: this stop placed the account's hold.
type SandboxAbuseStop struct {
	AccountID     string
	Stopped, Held bool
}

// StopSandboxForAbuse stops one running session whose VM reached an egress
// abuse ceiling, records the strike and places the hold it reaches, all in
// one transaction: a failure leaves the session running, so the next signal
// tries all of it again. A session that keeps nothing is asked to close with
// the abuse's outcome; a persistent one is asked to pause, so its disk stays.
func (s *Store) StopSandboxForAbuse(ctx context.Context, sandboxID string, abuse SandboxAbuse) (SandboxAbuseStop, error) {
	if !isUUID(sandboxID) {
		return SandboxAbuseStop{}, nil
	}
	var stop SandboxAbuseStop
	var hold sqlc.HoldStruckAccountParams
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		accountID, err := s.q.StopSandboxSessionForAbuse(ctx, tx, sqlc.StopSandboxSessionForAbuseParams{
			SessionID: sandboxID, OutcomeCode: abuse.Code, OutcomeMessage: abuse.Message, RepeatSeconds: abuse.Repeat.Seconds(),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("stop sandbox session for abuse: %w", err)
		}
		if err := s.q.RecordSandboxAbuseStrike(ctx, tx, sqlc.RecordSandboxAbuseStrikeParams{AccountID: accountID, Reason: abuse.HoldReason}); err != nil {
			return fmt.Errorf("record abuse strike: %w", err)
		}
		hold = sqlc.HoldStruckAccountParams{AccountID: accountID, WindowSeconds: abuse.Window.Seconds(), Reason: abuse.HoldReason,
			HoldStrikes: int32(abuse.HoldStrikes)} //nolint:gosec // G115: a limits.go constant.
		held, err := s.q.HoldStruckAccount(ctx, tx, hold)
		if err != nil {
			return fmt.Errorf("hold account for abuse: %w", err)
		}
		stop = SandboxAbuseStop{AccountID: accountID, Stopped: true, Held: held}
		return nil
	})
	if err != nil {
		return SandboxAbuseStop{}, err
	}
	if !stop.Stopped {
		return stop, nil
	}
	s.nudgeSandboxSession(ctx, sandboxID)
	if !stop.Held {
		// A strike another schedd committed meanwhile was invisible to the
		// transaction; whichever of the two looks last sees both.
		if stop.Held, err = s.q.HoldStruckAccount(ctx, s.pool, hold); err != nil {
			return stop, fmt.Errorf("hold account for abuse: %w", err)
		}
	}
	if err := s.q.PruneAbuseStrikes(ctx, s.pool, hold.WindowSeconds); err != nil {
		return stop, fmt.Errorf("prune abuse strikes: %w", err)
	}
	return stop, nil
}
