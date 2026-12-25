package state

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ReleaseOutcome is one production release that took traffic. FailedAt is
// when it was rolled back or aborted, and nil when it was not.
type ReleaseOutcome struct {
	App       string
	StartedAt time.Time
	FailedAt  *time.Time
}

// ReleaseOutcomeQuery selects an account's releases by when they first took
// production traffic. An empty AppID selects every app but previews.
type ReleaseOutcomeQuery struct {
	AccountID, AppID string
	From, Until      time.Time
	Limit            int
}

// ReleaseReportStore reads release outcomes, newest first (ADR-20261225200000).
type ReleaseReportStore interface {
	ReleaseOutcomes(ctx context.Context, q ReleaseOutcomeQuery) ([]ReleaseOutcome, error)
}

var (
	_ ReleaseReportStore = (*PgStore)(nil)
	_ ReleaseReportStore = (*MemStore)(nil)
)

func (s *PgStore) ReleaseOutcomes(ctx context.Context, q ReleaseOutcomeQuery) ([]ReleaseOutcome, error) {
	account, err := parsePgUUID(q.AccountID)
	if err != nil {
		return nil, ErrNotFound
	}
	var app pgtype.UUID
	if q.AppID != "" {
		if app, err = parsePgUUID(q.AppID); err != nil {
			return nil, ErrNotFound
		}
	}
	rows, err := sqlc.New().ListReleaseOutcomes(ctx, s.pool, sqlc.ListReleaseOutcomesParams{AccountID: account, AppID: app,
		WindowFrom: pgtype.Timestamptz{Time: q.From, Valid: true}, WindowUntil: pgtype.Timestamptz{Time: q.Until, Valid: true}, RowLimit: int32(q.Limit)})
	if err != nil {
		return nil, fmt.Errorf("state: list release outcomes: %w", err)
	}
	out := make([]ReleaseOutcome, 0, len(rows))
	for _, row := range rows {
		o := ReleaseOutcome{App: row.Slug, StartedAt: row.StartedAt.Time.UTC()}
		if row.FailedAt.Valid {
			at := row.FailedAt.Time.UTC()
			o.FailedAt = &at
		}
		out = append(out, o)
	}
	return out, nil
}

func (m *MemStore) ReleaseOutcomes(_ context.Context, q ReleaseOutcomeQuery) ([]ReleaseOutcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rolledBack := map[string]time.Time{}
	for _, r := range m.rollbackRecords {
		if r.Status == RollbackStatusComplete && r.FinishedAt != nil {
			if at, ok := rolledBack[r.FromDeploymentID]; !ok || r.FinishedAt.Before(at) {
				rolledBack[r.FromDeploymentID] = *r.FinishedAt
			}
		}
	}
	var out []ReleaseOutcome
	for id, receipt := range m.deploymentFirstTraffic {
		d := m.deployments[id]
		app := m.apps[d.AppID]
		if app.AccountID != q.AccountID || app.Status == AppDeleted || app.PreviewOfSlug != "" || q.AppID != "" && app.ID != q.AppID ||
			!IsProductionScope(d.Scope) || receipt.recordedAt.Before(q.From) || !receipt.recordedAt.Before(q.Until) {
			continue
		}
		o := ReleaseOutcome{App: app.Slug, StartedAt: receipt.recordedAt}
		if at := d.RolloutAbortedAt; d.RolloutState == "aborted" && at != nil && !at.Before(o.StartedAt) &&
			!strings.HasPrefix(d.RolloutAbortedReason, "superseded by deployment ") {
			o.FailedAt = at
		}
		if at, ok := rolledBack[id]; ok && !at.Before(o.StartedAt) && (o.FailedAt == nil || at.Before(*o.FailedAt)) {
			o.FailedAt = &at
		}
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b ReleaseOutcome) int {
		return cmp.Or(b.StartedAt.Compare(a.StartedAt), cmp.Compare(a.App, b.App))
	})
	return out[:min(len(out), q.Limit)], nil
}
