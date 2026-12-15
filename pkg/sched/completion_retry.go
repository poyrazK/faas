package sched

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// completionRetryDelays are the waits before each repeat of a completion write
// that the database aborted for a transient reason.
var completionRetryDelays = []time.Duration{100 * time.Millisecond, 300 * time.Millisecond, 900 * time.Millisecond}

// retryableCompletionError reports whether a completion write failed before it
// committed, for a reason a repeat can clear: Postgres chose the transaction as
// a deadlock victim (40P01), a serialization failure (40001), a lock that could
// not be taken (55P03), or the pool could not hand out a connection in time.
// An outcome the row itself decided (not found, conflict) is never retried.
func retryableCompletionError(ctx context.Context, err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "40P01", "40001", "55P03":
			return true
		}
		return false
	}
	// A pool acquire that outlived its own timeout while the caller's context
	// is still live. A cancelled caller is shutting down and must not retry.
	return errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil
}

// completeWithRetry records a settled delivery's completion. The handler
// already answered, so a completion lost to a transient abort leaves the row
// 'dispatching' until its lease lapses, and the sweep then delivers the same
// invocation again (production 2026-12-05: 11 of 380 webhooks reached the
// handler twice, 60 s apart, each a deadlock victim). The transaction is
// atomic, so an aborted attempt wrote nothing and a repeat is safe; the claim
// guard rejects it if the row was settled meanwhile. The delivery's lease
// keeper is still running here, so the claim cannot lapse during the retries.
func completeWithRetry(ctx context.Context, record func(context.Context) error, onRetry func(attempt int, err error)) error {
	err := record(ctx)
	for attempt, delay := range completionRetryDelays {
		if err == nil || !retryableCompletionError(ctx, err) {
			return err
		}
		if onRetry != nil {
			onRetry(attempt+1, err)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return err
		case <-timer.C:
		}
		err = record(ctx)
	}
	return err
}
