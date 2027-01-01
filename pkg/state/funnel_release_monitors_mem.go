package state

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type memFunnelReleaseMonitor struct {
	FunnelReleaseMonitor
	environmentID, reportID, revision string
	nextCheckAt, leaseUntil           time.Time
}

type memFunnelReleaseMonitorCheck struct {
	revision, reviewID string
	checkedAt, retryAt time.Time
	// changedAt is when the alerted release or deploy took over and
	// observedUntil the end of what its comparison observed; zero when the
	// check did not alert.
	changedAt, observedUntil time.Time
	pending                  bool
	attempts                 int
}

func (m *MemStore) GetFunnelReleaseMonitor(_ context.Context, environmentID string) (FunnelReleaseMonitor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	monitor := m.funnelReleaseMonitors[environmentID]
	if monitor == nil {
		return FunnelReleaseMonitor{}, ErrNotFound
	}
	if report := m.savedInsights[monitor.reportID]; report == nil || report.Kind != api.SavedInsightKindFunnel {
		return FunnelReleaseMonitor{}, ErrNotFound
	}
	return monitor.FunnelReleaseMonitor, nil
}

func (m *MemStore) SetFunnelReleaseMonitor(_ context.Context, environmentID, reportID string, settings FunnelReleaseMonitorSettings, now time.Time) (FunnelReleaseMonitor, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	env, ok := m.projectEnvironments[environmentID]
	report := m.savedInsights[reportID]
	if !ok || env.Slug != "production" || report == nil || report.EnvironmentID != environmentID || report.Kind != api.SavedInsightKindFunnel {
		return FunnelReleaseMonitor{}, ErrNotFound
	}
	if !slices.ContainsFunc(m.notificationChannels[report.AccountID], func(c NotificationChannel) bool { return c.ID == settings.ChannelID }) {
		return FunnelReleaseMonitor{}, ErrNotFound
	}
	startedAt := now
	if old := m.funnelReleaseMonitors[environmentID]; old != nil && old.reportID == reportID {
		if old.FunnelReleaseMonitorSettings == settings {
			return old.FunnelReleaseMonitor, nil
		}
		startedAt = old.StartedAt
	}
	if m.funnelReleaseMonitors == nil {
		m.funnelReleaseMonitors = make(map[string]*memFunnelReleaseMonitor)
	}
	monitor := FunnelReleaseMonitor{FunnelReleaseMonitorSettings: settings, StartedAt: startedAt}
	m.funnelReleaseMonitors[environmentID] = &memFunnelReleaseMonitor{
		FunnelReleaseMonitor: monitor, environmentID: environmentID, reportID: reportID,
		revision: uuid.NewString(), nextCheckAt: now,
	}
	return monitor, nil
}

func (m *MemStore) DeleteFunnelReleaseMonitor(_ context.Context, environmentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.funnelReleaseMonitors, environmentID)
	return nil
}

func (m *MemStore) ClaimFunnelReleaseMonitors(_ context.Context, now, leaseUntil time.Time, limit int) ([]FunnelReleaseMonitorClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []*memFunnelReleaseMonitor
	for _, monitor := range m.funnelReleaseMonitors {
		report := m.savedInsights[monitor.reportID]
		if report != nil && report.Kind == api.SavedInsightKindFunnel && !monitor.nextCheckAt.After(now) && !monitor.leaseUntil.After(now) {
			due = append(due, monitor)
		}
	}
	slices.SortFunc(due, func(a, b *memFunnelReleaseMonitor) int {
		if order := a.nextCheckAt.Compare(b.nextCheckAt); order != 0 {
			return order
		}
		return cmp.Compare(a.environmentID, b.environmentID)
	})
	claims := make([]FunnelReleaseMonitorClaim, 0, min(limit, len(due)))
	for _, monitor := range due[:min(limit, len(due))] {
		env := m.projectEnvironments[monitor.environmentID]
		report := cloneSavedInsight(m.savedInsights[monitor.reportID].SavedInsight)
		report.ProjectID, report.EnvironmentSlug, report.Plan = env.ProjectID, env.Slug, string(m.accounts[env.AccountID].Plan)
		monitor.leaseUntil = leaseUntil
		claims = append(claims, FunnelReleaseMonitorClaim{
			FunnelReleaseMonitor: monitor.FunnelReleaseMonitor, Report: report, Revision: monitor.revision, LeaseUntil: leaseUntil,
		})
	}
	return claims, nil
}

func (m *MemStore) NextFunnelReleaseMonitorActivation(_ context.Context, claim FunnelReleaseMonitorClaim) (api.ProjectReleaseActivation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	environmentID := claim.Report.EnvironmentID
	var earliest api.ProjectReleaseActivation
	for _, event := range m.projectReleaseActivationEvents {
		if event.EnvironmentID != environmentID || event.RecordedAt.Before(claim.StartedAt) {
			continue
		}
		if _, checked := m.funnelReleaseMonitorChecks[environmentID][event.ID]; checked {
			continue
		}
		if earliest.ID == "" || compareActivationKeys(projectActivationKey(event.ProjectReleaseActivation), projectActivationKey(earliest)) < 0 {
			earliest = event.ProjectReleaseActivation
		}
	}
	if earliest.ID == "" {
		return earliest, ErrNotFound
	}
	return earliest, nil
}

func (m *MemStore) NextFunnelReleaseMonitorDeployment(_ context.Context, claim FunnelReleaseMonitorClaim, since time.Time) (api.DeploymentTrafficChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	report := claim.Report
	var earliest api.DeploymentTrafficChange
	for _, row := range m.deploymentTrafficChanges {
		if row.accountID != report.AccountID || row.projectID != report.ProjectID || row.environment != report.EnvironmentSlug ||
			row.change.StartedAt.Before(claim.StartedAt) || row.change.StartedAt.Before(since) {
			continue
		}
		if _, checked := m.funnelReleaseMonitorChecks[report.EnvironmentID][row.change.ID]; checked {
			continue
		}
		if earliest.ID == "" || cmp.Or(row.change.StartedAt.Compare(earliest.StartedAt), cmp.Compare(row.change.ID, earliest.ID)) < 0 {
			earliest = row.change
		}
	}
	if earliest.ID == "" {
		return earliest, ErrNotFound
	}
	return earliest, nil
}

func (m *MemStore) DeferFunnelReleaseMonitor(_ context.Context, claim FunnelReleaseMonitorClaim, next time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	row := m.funnelReleaseMonitors[claim.Report.EnvironmentID]
	if row != nil && row.revision == claim.Revision && row.leaseUntil.Equal(claim.LeaseUntil) {
		row.nextCheckAt, row.leaseUntil = next, time.Time{}
	}
	return nil
}

func (m *MemStore) CompleteFunnelReleaseMonitorCheck(_ context.Context, claim FunnelReleaseMonitorClaim, check FunnelReleaseMonitorCheck) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	env := claim.Report.EnvironmentID
	row := m.funnelReleaseMonitors[env]
	if row == nil || row.revision != claim.Revision || !row.leaseUntil.Equal(claim.LeaseUntil) || !row.leaseUntil.After(check.At) {
		return false, nil
	}
	if report := m.savedInsights[row.reportID]; report == nil || report.Kind != api.SavedInsightKindFunnel || !report.UpdatedAt.Equal(claim.Report.UpdatedAt) {
		return false, nil
	}
	if _, checked := m.funnelReleaseMonitorChecks[env][check.ActivationID]; checked {
		return false, nil
	}
	run := memFunnelReleaseMonitorCheck{revision: claim.Revision, checkedAt: check.At, pending: check.Notify}
	if o := check.Overlap; o != nil {
		for _, earlier := range m.funnelReleaseMonitorChecks[env] {
			if earlier.revision == claim.Revision && !earlier.changedAt.IsZero() && !earlier.changedAt.Before(o.From) &&
				earlier.changedAt.Before(o.Until) && earlier.observedUntil.After(o.ChangedAt) {
				run.pending = false
			}
		}
	}
	if run.pending && check.Review != nil {
		switch {
		case check.Review.DeploymentComparison != nil:
			run.changedAt, run.observedUntil = check.Review.DeploymentComparison.Change.StartedAt, check.Review.DeploymentComparison.ObservationUntil
		case check.Review.ReleaseComparison != nil:
			run.changedAt, run.observedUntil = check.Review.ReleaseComparison.Activation.RecordedAt, check.Review.ReleaseComparison.ObservationUntil
		}
	}
	if check.Review != nil && (run.pending || check.Overlap == nil) {
		raw, err := json.Marshal(check.Review)
		if err != nil {
			return false, err
		}
		if err := m.saveFunnelReleaseReviewLocked(env, check.Review.AnalyticsReleaseReviewSummary, raw); err != nil {
			return false, err
		}
		run.reviewID = check.Review.ID
	}
	if m.funnelReleaseMonitorChecks == nil {
		m.funnelReleaseMonitorChecks = make(map[string]map[string]memFunnelReleaseMonitorCheck)
	}
	if m.funnelReleaseMonitorChecks[env] == nil {
		m.funnelReleaseMonitorChecks[env] = make(map[string]memFunnelReleaseMonitorCheck)
	}
	m.funnelReleaseMonitorChecks[env][check.ActivationID] = run
	row.nextCheckAt, row.leaseUntil = check.At, time.Time{}
	return true, nil
}

func (m *MemStore) ClaimFunnelReleaseMonitorNotification(_ context.Context, now time.Time) (FunnelReleaseMonitorNotification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var environmentID, activationID string
	var next memFunnelReleaseMonitorCheck
	for id, checks := range m.funnelReleaseMonitorChecks {
		monitor := m.funnelReleaseMonitors[id]
		if monitor == nil {
			continue
		}
		for activation, check := range checks {
			if check.pending && check.reviewID != "" && check.revision == monitor.revision && !check.retryAt.After(now) &&
				(activationID == "" || check.checkedAt.Before(next.checkedAt)) {
				environmentID, activationID, next = id, activation, check
			}
		}
	}
	if activationID == "" {
		return FunnelReleaseMonitorNotification{}, ErrNotFound
	}
	next.pending = false
	m.funnelReleaseMonitorChecks[environmentID][activationID] = next
	env := m.projectEnvironments[environmentID]
	monitor := m.funnelReleaseMonitors[environmentID]
	notice := FunnelReleaseMonitorNotification{
		EnvironmentID: environmentID, ActivationID: activationID, Attempts: next.attempts,
		AccountID: env.AccountID, ProjectID: env.ProjectID, EnvironmentSlug: env.Slug,
		ChannelID: monitor.ChannelID, Threshold: monitor.Threshold,
	}
	err := json.Unmarshal(m.funnelReleaseReviews[environmentID][next.reviewID].snapshot, &notice.Review)
	return notice, err
}

func (m *MemStore) RetryFunnelReleaseMonitorNotification(_ context.Context, notice FunnelReleaseMonitorNotification, retryAt time.Time, attempted bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	check, ok := m.funnelReleaseMonitorChecks[notice.EnvironmentID][notice.ActivationID]
	if !ok || check.pending {
		return nil
	}
	check.pending, check.retryAt = true, retryAt
	if attempted {
		check.attempts++
	}
	m.funnelReleaseMonitorChecks[notice.EnvironmentID][notice.ActivationID] = check
	return nil
}

func (m *MemStore) DropFunnelReleaseMonitorNotification(_ context.Context, notice FunnelReleaseMonitorNotification) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if check, ok := m.funnelReleaseMonitorChecks[notice.EnvironmentID][notice.ActivationID]; ok && !check.pending {
		check.changedAt, check.observedUntil = time.Time{}, time.Time{}
		m.funnelReleaseMonitorChecks[notice.EnvironmentID][notice.ActivationID] = check
	}
	return nil
}
