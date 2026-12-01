package commit

import (
	"context"
	"errors"
	"time"
)

type Backlog struct {
	Pending         int64      `json:"pending"`
	Blocked         int64      `json:"blocked"`
	Accepted        int64      `json:"accepted"`
	OldestPending   *time.Time `json:"oldest_pending,omitempty"`
	CleanupEligible *int64     `json:"cleanup_eligible,omitempty"`
}

var ErrReplayLeaseBusy = errors.New("commit: blocked event still has a live lease")

func (r *Relay) Backlog(ctx context.Context, cleanupBefore ...time.Time) (Backlog, error) {
	var b Backlog
	if r.Pool == nil {
		return b, errors.New("commit: customer database unavailable")
	}
	var cutoff any
	if len(cleanupBefore) > 0 {
		cutoff = cleanupBefore[0]
	}
	var cleanupCount int64
	err := r.Pool.QueryRow(ctx, `SELECT count(*) FILTER(WHERE accepted_at IS NULL AND blocked_code IS NULL),
 count(*) FILTER(WHERE accepted_at IS NULL AND blocked_code IS NOT NULL),
 count(*) FILTER(WHERE accepted_at IS NOT NULL),min(created_at) FILTER(WHERE accepted_at IS NULL),
 count(*) FILTER(WHERE accepted_at<$1::timestamptz)
 FROM public.gregale_outbox`, cutoff).Scan(&b.Pending, &b.Blocked, &b.Accepted, &b.OldestPending, &cleanupCount)
	if err == nil && cutoff != nil {
		b.CleanupEligible = &cleanupCount
	}
	return b, err
}

// ObserveBacklog reports the live queue and eligible cleanup without counting
// all retained acceptances. It reads both observations in one SQL snapshot.
func (r *Relay) ObserveBacklog(ctx context.Context, cutoff time.Time) (Backlog, error) {
	var b Backlog
	if r.Pool == nil {
		return b, errors.New("commit: customer database unavailable")
	}
	var cleanupCount int64
	err := r.Pool.QueryRow(ctx, `SELECT
 count(*) FILTER(WHERE blocked_code IS NULL),count(*) FILTER(WHERE blocked_code IS NOT NULL),min(created_at),
 (SELECT count(*) FROM public.gregale_outbox WHERE accepted_at IS NOT NULL AND accepted_at<$1)
 FROM public.gregale_outbox WHERE accepted_at IS NULL`, cutoff).Scan(&b.Pending, &b.Blocked, &b.OldestPending, &cleanupCount)
	if err == nil {
		b.CleanupEligible = &cleanupCount
	}
	return b, err
}

// ReplayBlocked preserves the event ID and payload. A changed accepted event
// cannot be republished under the old identity by clearing a block.
func (r *Relay) ReplayBlocked(ctx context.Context, eventID string) (bool, error) {
	if r.Pool == nil {
		return false, errors.New("commit: customer database unavailable")
	}
	var released, wasBlocked, bound bool
	binding := "SELECT true"
	args := []any{eventID}
	if r.SourceID != "" {
		binding = `SELECT EXISTS(SELECT 1 FROM public.gregale_commit_binding WHERE singleton AND source_id=$2::uuid)`
		args = append(args, r.SourceID)
	}
	err := r.Pool.QueryRow(ctx, `WITH binding(ok) AS (`+binding+`), released AS (
 UPDATE public.gregale_outbox SET blocked_code=NULL,next_attempt_at=clock_timestamp(),lease_token=NULL,lease_until=NULL
 WHERE event_id=$1::uuid AND accepted_at IS NULL AND blocked_code IS NOT NULL
 AND (SELECT ok FROM binding) AND (lease_until IS NULL OR lease_until<=clock_timestamp()) RETURNING event_id
 ) SELECT EXISTS(SELECT 1 FROM released),
 EXISTS(SELECT 1 FROM public.gregale_outbox WHERE event_id=$1::uuid AND accepted_at IS NULL AND blocked_code IS NOT NULL),
 (SELECT ok FROM binding)`, args...).Scan(&released, &wasBlocked, &bound)
	if err == nil && !bound {
		return false, errors.New("commit: database source binding is not qualified")
	}
	// Both reads use the same snapshot. A lease expiring during this statement
	// cannot turn an unreleased block into a completed replay request.
	if err == nil && !released && wasBlocked {
		return false, ErrReplayLeaseBusy
	}
	return released, err
}

// Run is the managed polling lifecycle. A source outage never exits the loop;
// cancellation ends it. Reporting receives only a boolean health signal, so
// secrets in driver errors cannot escape through ordinary platform telemetry.
func (r *Relay) Run(ctx context.Context, interval time.Duration, report func(int, bool)) error {
	if interval < time.Second || interval > time.Minute {
		return errors.New("commit: poll interval must be 1s-1m")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		tickCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		n, err := r.Tick(tickCtx)
		cancel()
		if report != nil {
			report(n, err == nil)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
