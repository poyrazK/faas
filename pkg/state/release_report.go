package state

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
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
		started := m.releaseStartedLocked(d)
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

// releaseStartedLocked is when a deployment first served production: by
// itself, to a canary's chosen customers, in a project canary, or in a project
// release that was not a rollback; zero if never.
func (m *MemStore) releaseStartedLocked(d Deployment) time.Time {
	started := m.deploymentFirstTraffic[d.ID].recordedAt
	add := func(at time.Time) {
		if started.IsZero() || at.Before(started) {
			started = at
		}
	}
	if _, ok := d.CanaryAudience(); ok && d.RolloutStartedAt != nil {
		add(*d.RolloutStartedAt)
	}
	for _, c := range m.projectCanariesOfLocked(d.ID) {
		if at := c.Policy.SharedTrafficStartedAt; at != nil {
			add(*at)
		}
	}
	for _, r := range m.projectReleaseActivations[d.ID] {
		a := r.baseline.ProjectActivation
		if IsProductionScope(a.Environment) && m.projectReleaseSets[a.ReleaseID].RollbackSourceReleaseID == "" {
			add(r.recordedAt)
		}
	}
	return started
}

// projectCanariesOfLocked are the project canaries whose candidate release
// brought the deployment; the baseline's own served before and serve on.
func (m *MemStore) projectCanariesOfLocked(deploymentID string) []projectCanaryRecord {
	member := func(releaseID string) bool {
		return slices.ContainsFunc(m.projectReleaseSets[releaseID].Members, func(r ProjectReleaseMember) bool { return r.DeploymentID == deploymentID })
	}
	var out []projectCanaryRecord
	for _, c := range m.projectCanaries {
		if member(c.Policy.CandidateReleaseID) && !member(c.Policy.BaselineReleaseID) {
			out = append(out, c)
		}
	}
	return out
}

// projectCanaryConflictedLocked reports a canary that a newer production
// change stopped, which is no failure of its release.
func (m *MemStore) projectCanaryConflictedLocked(c projectCanaryRecord) bool {
	var receipt api.ProjectSubmissionReceipt
	err := json.Unmarshal(m.projectSubmissions[c.AccountID+"\x00"+c.AttemptID].Payload, &receipt)
	return err == nil && receipt.Apply.SafeRelease != nil && receipt.Apply.SafeRelease.Status == "conflicted"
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
	restoredFrom := map[string]bool{}
	for _, c := range m.projectCanariesOfLocked(d.ID) {
		switch {
		case c.Policy.Status == "rolled_back":
			restoredFrom[c.Policy.CandidateReleaseID] = true
		case c.Policy.Status == "aborted" && !m.projectCanaryConflictedLocked(c):
			add(d.ID, "", c.Policy.SharedTrafficEndedAt)
		}
	}
	for target, receipts := range m.projectReleaseActivations {
		for _, r := range receipts {
			a := r.baseline.ProjectActivation
			if IsProductionScope(a.Environment) && m.projectReleaseSets[a.ReleaseID].RollbackSourceReleaseID != "" {
				add(a.PreviousDeploymentID, target, &r.recordedAt)
			}
			if restoredFrom[a.PreviousReleaseID] {
				add(a.PreviousDeploymentID, "", &r.recordedAt)
			}
		}
	}
	return first
}
