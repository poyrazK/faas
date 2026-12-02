package state

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// CronSuccessReader answers when each cron of an app last ran successfully,
// for the cron_missed_runs alert metric (ADR-045 amendment 2). It is
// optional: the evaluator degrades a rule on a store without it.
type CronSuccessReader interface {
	// CronLastSuccesses maps each cron of the app that ever succeeded to the
	// scheduled time of its newest successful run, HTTP or command. A cron
	// with no success is absent.
	CronLastSuccesses(ctx context.Context, appID string) (map[string]time.Time, error)
}

// CronLastSuccesses runs the sqlc ListAppCronLastSuccesses query.
func (s *PgStore) CronLastSuccesses(ctx context.Context, appID string) (map[string]time.Time, error) {
	id, err := uuid.Parse(appID)
	if err != nil {
		return nil, ErrNotFound
	}
	rows, err := sqlc.New().ListAppCronLastSuccesses(ctx, s.pool, pgtype.UUID{Bytes: id, Valid: true})
	if err != nil {
		return nil, fmt.Errorf("state: cron last successes: %w", err)
	}
	out := make(map[string]time.Time, len(rows))
	for _, r := range rows {
		var last time.Time
		if r.HttpSuccessAt.Valid {
			last = r.HttpSuccessAt.Time
		}
		if r.TaskSuccessAt.Valid && r.TaskSuccessAt.Time.After(last) {
			last = r.TaskSuccessAt.Time
		}
		if !last.IsZero() {
			out[r.CronID] = last.UTC()
		}
	}
	return out, nil
}

// CronLastSuccesses implements CronSuccessReader over the in-memory
// invocations and app tasks.
func (m *MemStore) CronLastSuccesses(_ context.Context, appID string) (map[string]time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	crons := map[string]bool{}
	for _, c := range m.crons {
		if c.AppID == appID {
			crons[c.ID] = true
		}
	}
	out := map[string]time.Time{}
	keep := func(cronID string, at time.Time) {
		if crons[cronID] && at.After(out[cronID]) {
			out[cronID] = at.UTC()
		}
	}
	for _, inv := range m.invocations {
		if inv.Source == InvocationCron && inv.State == InvocationCompleted && inv.CronID != nil {
			keep(*inv.CronID, inv.DueAt)
		}
	}
	for _, t := range m.appTasks {
		if t.CronID == "" || t.Status != AppTaskSucceeded {
			continue
		}
		at := t.CreatedAt
		if t.ScheduledFor != nil {
			at = *t.ScheduledFor
		}
		keep(t.CronID, at)
	}
	return out, nil
}
