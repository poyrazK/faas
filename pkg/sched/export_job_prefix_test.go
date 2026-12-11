package sched

import (
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// XJobPrefixDispatchEnv is the environment a prefix run's task gets at
// dispatch (ADR-20261211103408).
func (e *Engine) XJobPrefixDispatchEnv(ctx context.Context, runID string, taskIndex int, instanceID, lease string) (map[string]string, error) {
	return e.jobPrefixDispatchEnv(ctx, runID, taskIndex, instanceID, lease)
}

// XJobPrefixListingPending reports whether dispatch holds a run's tasks
// back because its prefix listing has not finished.
func (e *Engine) XJobPrefixListingPending(ctx context.Context, runID string) bool {
	return e.jobPrefixListingPending(ctx, runID)
}

// XScheduledJobsTick runs one cron tick over store as of now.
func XScheduledJobsTick(ctx context.Context, store state.Store, now time.Time) {
	loop := &Loop{engine: &Engine{store: store}, now: func() time.Time { return now }, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	loop.runScheduledJobsTick(ctx)
}
