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
	DeploymentID string
	App          string
	StartedAt    time.Time
	FailedAt     *time.Time
}

// ReleaseOutcomeQuery selects the releases of AppIDs by when they first took
// production traffic. The caller names only apps its reader may see; deleted
// apps and previews are left out.
type ReleaseOutcomeQuery struct {
	AppIDs      []string
	From, Until time.Time
	Limit       int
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
	apps := make([]pgtype.UUID, 0, len(q.AppIDs))
	for _, raw := range q.AppIDs {
		id, err := parsePgUUID(raw)
		if err != nil {
			return nil, ErrNotFound
		}
		apps = append(apps, id)
	}
	rows, err := sqlc.New().ListReleaseOutcomes(ctx, s.pool, sqlc.ListReleaseOutcomesParams{AppIds: apps,
		WindowFrom: pgtype.Timestamptz{Time: q.From, Valid: true}, WindowUntil: pgtype.Timestamptz{Time: q.Until, Valid: true}, RowLimit: int32(q.Limit)})
	if err != nil {
		return nil, fmt.Errorf("state: list release outcomes: %w", err)
	}
	out := make([]ReleaseOutcome, 0, len(rows))
	for _, row := range rows {
		o := ReleaseOutcome{DeploymentID: pgUUIDString(row.ID), App: row.Slug, StartedAt: row.StartedAt.Time.UTC()}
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
	var out []ReleaseOutcome
	for id, d := range m.deployments {
		app := m.apps[d.AppID]
		if !slices.Contains(q.AppIDs, app.ID) || app.Status == AppDeleted || app.PreviewOfSlug != "" || !IsProductionScope(d.Scope) {
			continue
		}
		started := m.releaseStartedLocked(id)
		if started.IsZero() || started.Before(q.From) || !started.Before(q.Until) {
			continue
		}
		o := ReleaseOutcome{DeploymentID: id, App: app.Slug, StartedAt: started, FailedAt: m.releaseTakenBackLocked(d, started)}
		if at := d.RolloutAbortedAt; d.RolloutState == "aborted" && at != nil && !at.Before(started) &&
			!strings.HasPrefix(d.RolloutAbortedReason, "superseded by deployment ") && (o.FailedAt == nil || at.Before(*o.FailedAt)) {
			o.FailedAt = at
		}
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b ReleaseOutcome) int {
		return cmp.Or(b.StartedAt.Compare(a.StartedAt), cmp.Compare(a.DeploymentID, b.DeploymentID))
	})
	return out[:min(len(out), q.Limit)], nil
}

// releaseStartedLocked is when a deployment first served production, by
// itself or in a project release that was not a rollback; zero if never.
func (m *MemStore) releaseStartedLocked(id string) time.Time {
	started := m.deploymentFirstTraffic[id].recordedAt
	for _, r := range m.projectReleaseActivations[id] {
		a := r.baseline.ProjectActivation
		if IsProductionScope(a.Environment) && m.projectReleaseSets[a.ReleaseID].RollbackSourceReleaseID == "" &&
			(started.IsZero() || r.recordedAt.Before(started)) {
			started = r.recordedAt
		}
	}
	return started
}

// releaseTakenBackLocked is when traffic first went back from d to an older
// release. Going to a newer one undoes a rollback.
func (m *MemStore) releaseTakenBackLocked(d Deployment, started time.Time) *time.Time {
	var first *time.Time
	add := func(from, target string, at *time.Time) {
		t, known := m.deployments[target]
		if from == d.ID && at != nil && !at.Before(started) && (!known || t.CreatedAt.Before(d.CreatedAt)) && (first == nil || at.Before(*first)) {
			first = at
		}
	}
	for _, r := range m.rollbackRecords {
		if r.Status == RollbackStatusComplete {
			add(r.FromDeploymentID, r.TargetDeploymentID, r.FinishedAt)
		}
	}
	for _, r := range m.checkedRollbacks {
		if r.Status == "complete" {
			at := r.CompletedAt
			if at == nil {
				at = &r.UpdatedAt
			}
			add(r.CurrentDeploymentID, r.TargetDeploymentID, at)
		}
	}
	for target, receipts := range m.projectReleaseActivations {
		for _, r := range receipts {
			a := r.baseline.ProjectActivation
			if IsProductionScope(a.Environment) && m.projectReleaseSets[a.ReleaseID].RollbackSourceReleaseID != "" {
				add(a.PreviousDeploymentID, target, &r.recordedAt)
			}
		}
	}
	return first
}
