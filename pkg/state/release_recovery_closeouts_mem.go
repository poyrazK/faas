package state

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type recoveryCloseoutKey struct{ cohortID, fixID string }

type memReleaseRecoveryCloseout struct {
	key                       recoveryCloseoutKey
	reviewID, monitorRevision string
	nextCheckAt, leaseUntil   time.Time
	final                     ReleaseRecoveryCloseout
	dispatched                bool
	dispatchRetryAt           time.Time
	dispatchAttempts          int
	validationNextCheckAt     time.Time
	validationLeaseUntil      time.Time
	validationUnavailable     string
	validation                json.RawMessage
}

func recoveryValidationDueAt(at time.Time, funnel json.RawMessage, days int) time.Time {
	var request api.InsightFunnelRequest
	_ = json.Unmarshal(funnel, &request) // malformed sources are handled by the validator
	window, err := time.ParseDuration(request.Window)
	if err != nil {
		window = api.AnalyticsFunnelDefaultWindow
	}
	return at.Add(api.ReleaseRecoveryValidationSpan(days) + window)
}

func (m *MemStore) scheduleReleaseRecoveryCloseoutLocked(cohortID, reviewID string, fix api.ProjectReleaseActivation, funnel, validations json.RawMessage, days int, reschedule bool) {
	events := m.flagEventsLocked()
	if events.recoveryCloseouts == nil {
		events.recoveryCloseouts = make(map[recoveryCloseoutKey]*memReleaseRecoveryCloseout)
	}
	key := recoveryCloseoutKey{cohortID, fix.ID}
	for old, job := range events.recoveryCloseouts {
		if old.cohortID == cohortID && old != key && job.final.ClosedAt.IsZero() {
			delete(events.recoveryCloseouts, old)
		}
	}
	if events.recoveryCloseouts[key] == nil {
		events.recoveryCloseouts[key] = &memReleaseRecoveryCloseout{key: key, reviewID: reviewID,
			nextCheckAt: releaseRecoveryDueAt(fix.RecordedAt), validationNextCheckAt: recoveryValidationDueAt(fix.RecordedAt, funnel, days)}
		var saved map[string]json.RawMessage
		if validations != nil {
			_ = json.Unmarshal(validations, &saved)
		}
		if result := saved[fix.ID]; result != nil {
			m.settleReleaseRecoveryValidationLocked(cohortID, fix.ID, result)
		}
	} else if reschedule {
		job := events.recoveryCloseouts[key]
		job.validationNextCheckAt = recoveryValidationDueAt(fix.RecordedAt, funnel, days)
		job.validationLeaseUntil = time.Time{}
		job.validationUnavailable = ""
	}
}

func (m *MemStore) GetReleaseRecoveryCloseout(_ context.Context, environmentID, cohortID, fixID string) (ReleaseRecoveryCloseout, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	events := m.flagEventsLocked()
	entry := events.savedAccountCohorts[cohortID]
	job := events.recoveryCloseouts[recoveryCloseoutKey{cohortID, fixID}]
	if entry.cohort.EnvironmentID != environmentID || job == nil || job.final.ClosedAt.IsZero() {
		return ReleaseRecoveryCloseout{}, ErrNotFound
	}
	return cloneReleaseRecoveryCloseout(job.final), nil
}

func (m *MemStore) ClaimReleaseRecoveryCloseouts(_ context.Context, now, leaseUntil time.Time, limit int) ([]ReleaseRecoveryCloseoutClaim, error) {
	return m.claimReleaseRecoveryJobs(now, leaseUntil, limit, false)
}

func (m *MemStore) ClaimReleaseRecoveryValidations(_ context.Context, now, leaseUntil time.Time, limit int) ([]ReleaseRecoveryCloseoutClaim, error) {
	return m.claimReleaseRecoveryJobs(now, leaseUntil, limit, true)
}

func (m *MemStore) claimReleaseRecoveryJobs(now, leaseUntil time.Time, limit int, validation bool) ([]ReleaseRecoveryCloseoutClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	events := m.flagEventsLocked()
	var due []*memReleaseRecoveryCloseout
	for key, job := range events.recoveryCloseouts {
		entry := events.savedAccountCohorts[key.cohortID]
		next, lease := job.nextCheckAt, job.leaseUntil
		if validation {
			next, lease = job.validationNextCheckAt, job.validationLeaseUntil
		} else if !job.final.ClosedAt.IsZero() {
			continue
		}
		if entry.recoveryFixID == key.fixID && !next.IsZero() && !next.After(now) && !lease.After(now) {
			due = append(due, job)
		}
	}
	slices.SortFunc(due, func(a, b *memReleaseRecoveryCloseout) int {
		order := a.nextCheckAt.Compare(b.nextCheckAt)
		if validation {
			order = a.validationNextCheckAt.Compare(b.validationNextCheckAt)
		}
		if order != 0 {
			return order
		}
		return cmp.Compare(a.key.cohortID, b.key.cohortID)
	})
	var claims []ReleaseRecoveryCloseoutClaim
	for _, job := range due[:min(len(due), limit)] {
		cohort := events.savedAccountCohorts[job.key.cohortID].cohort
		env, ok := m.projectEnvironments[cohort.EnvironmentID]
		if !ok {
			continue
		}
		cohort.Source = bytes.Clone(cohort.Source)
		if validation {
			job.validationLeaseUntil = leaseUntil
		} else {
			job.leaseUntil = leaseUntil
		}
		claims = append(claims, ReleaseRecoveryCloseoutClaim{
			Cohort: cohort, ReviewID: job.reviewID, FixID: job.key.fixID, AccountID: env.AccountID, ProjectID: env.ProjectID,
			EnvironmentSlug: env.Slug, Plan: string(m.accounts[env.AccountID].Plan), LeaseUntil: leaseUntil,
		})
	}
	return claims, nil
}

func (m *MemStore) DeferReleaseRecoveryCloseout(_ context.Context, claim ReleaseRecoveryCloseoutClaim, next time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.flagEventsLocked().recoveryCloseouts[recoveryCloseoutKey{claim.Cohort.ID, claim.FixID}]
	if job != nil && job.leaseUntil.Equal(claim.LeaseUntil) && job.final.ClosedAt.IsZero() {
		job.nextCheckAt, job.leaseUntil = next, time.Time{}
	}
	return nil
}

func (m *MemStore) CompleteReleaseRecoveryCloseout(_ context.Context, claim ReleaseRecoveryCloseoutClaim, final ReleaseRecoveryCloseout) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	events := m.flagEventsLocked()
	entry := events.savedAccountCohorts[claim.Cohort.ID]
	job := events.recoveryCloseouts[recoveryCloseoutKey{claim.Cohort.ID, claim.FixID}]
	if job == nil || entry.recoveryFixID != claim.FixID || !job.leaseUntil.Equal(claim.LeaseUntil) ||
		!job.leaseUntil.After(final.ClosedAt) || !job.final.ClosedAt.IsZero() {
		return nil
	}
	if monitor := m.funnelReleaseMonitors[entry.cohort.EnvironmentID]; final.Counts != nil && monitor != nil {
		stored := m.funnelReleaseReviews[entry.cohort.EnvironmentID][job.reviewID]
		if report := m.savedInsights[monitor.reportID]; report != nil && report.Kind == api.SavedInsightKindFunnel && stored.snapshot != nil {
			var review api.AnalyticsReleaseReview
			if err := json.Unmarshal(stored.snapshot, &review); err != nil {
				return err
			}
			if report.Key == review.ReportKey && m.releaseRecoveryReportChannelLocked(report.AccountID, monitor.ChannelID) {
				job.monitorRevision = monitor.revision
			}
		}
	}
	job.final, job.leaseUntil = cloneReleaseRecoveryCloseout(final), time.Time{}
	return nil
}

func (m *MemStore) ClaimReleaseRecoveryCloseoutNotification(_ context.Context, now time.Time) (ReleaseRecoveryCloseoutNotification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var notice ReleaseRecoveryCloseoutNotification
	var next *memReleaseRecoveryCloseout
	events := m.flagEventsLocked()
	for key, job := range events.recoveryCloseouts {
		entry := events.savedAccountCohorts[key.cohortID]
		if entry.recoveryFixID != key.fixID || job.monitorRevision == "" || job.dispatched || job.dispatchRetryAt.After(now) ||
			(job.validation == nil && job.validationUnavailable == "") ||
			(next != nil && !job.final.ClosedAt.Before(next.final.ClosedAt)) {
			continue
		}
		monitor := m.funnelReleaseMonitors[entry.cohort.EnvironmentID]
		env := m.projectEnvironments[entry.cohort.EnvironmentID]
		if monitor == nil || monitor.revision != job.monitorRevision || !m.releaseRecoveryReportChannelLocked(env.AccountID, monitor.ChannelID) {
			continue
		}
		next = job
		notice = ReleaseRecoveryCloseoutNotification{
			CohortID: key.cohortID, ReviewID: job.reviewID, FixID: key.fixID, Name: entry.cohort.Name, AccountID: env.AccountID,
			ProjectID: env.ProjectID, EnvironmentSlug: env.Slug, ChannelID: monitor.ChannelID, Closeout: cloneReleaseRecoveryCloseout(job.final),
			Validation: bytes.Clone(job.validation), ValidationUnavailable: job.validationUnavailable,
			Attempts: job.dispatchAttempts,
		}
	}
	if next == nil {
		return notice, ErrNotFound
	}
	_, metadata, err := releaseRecoveryMetadata(events.savedAccountCohorts[next.key.cohortID].cohort.Source, next.reviewID)
	if err != nil {
		return notice, err
	}
	targets, err := readRecoveryValidationTargets(metadata)
	if err != nil {
		return notice, err
	}
	if target, ok := targets[next.key.fixID]; ok {
		notice.ValidationTarget = &target
	}
	next.dispatched = true
	return notice, nil
}

func (m *MemStore) settleReleaseRecoveryValidationLocked(cohortID, fixID string, result json.RawMessage) {
	if job := m.flagEventsLocked().recoveryCloseouts[recoveryCloseoutKey{cohortID, fixID}]; job != nil {
		job.validationNextCheckAt, job.validationLeaseUntil = time.Time{}, time.Time{}
		job.validation, job.validationUnavailable = bytes.Clone(result), ""
	}
}

func (m *MemStore) ReleaseRecoveryValidationUnavailable(_ context.Context, environmentID, cohortID, fixID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	events := m.flagEventsLocked()
	if events.savedAccountCohorts[cohortID].cohort.EnvironmentID == environmentID {
		if job := events.recoveryCloseouts[recoveryCloseoutKey{cohortID, fixID}]; job != nil {
			return job.validationUnavailable, nil
		}
	}
	return "", nil
}

func (m *MemStore) DeferReleaseRecoveryValidation(_ context.Context, claim ReleaseRecoveryCloseoutClaim, next time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.flagEventsLocked().recoveryCloseouts[recoveryCloseoutKey{claim.Cohort.ID, claim.FixID}]
	if job != nil && job.validationLeaseUntil.Equal(claim.LeaseUntil) && !job.validationNextCheckAt.IsZero() {
		job.validationNextCheckAt, job.validationLeaseUntil = next, time.Time{}
	}
	return nil
}

func (m *MemStore) MarkReleaseRecoveryValidationUnavailable(_ context.Context, claim ReleaseRecoveryCloseoutClaim, now time.Time, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	events := m.flagEventsLocked()
	job := events.recoveryCloseouts[recoveryCloseoutKey{claim.Cohort.ID, claim.FixID}]
	if job != nil && events.savedAccountCohorts[claim.Cohort.ID].recoveryFixID == claim.FixID &&
		job.validationLeaseUntil.Equal(claim.LeaseUntil) && job.validationLeaseUntil.After(now) && !job.validationNextCheckAt.IsZero() {
		job.validationNextCheckAt, job.validationLeaseUntil = time.Time{}, time.Time{}
		job.validationUnavailable = reason
	}
	return nil
}

func (m *MemStore) releaseRecoveryReportChannelLocked(accountID, channelID string) bool {
	return slices.ContainsFunc(m.notificationChannels[accountID], func(channel NotificationChannel) bool {
		return channel.ID == channelID && channel.Kind != "pagerduty"
	})
}

func cloneReleaseRecoveryCloseout(final ReleaseRecoveryCloseout) ReleaseRecoveryCloseout {
	if final.Counts != nil {
		counts := *final.Counts
		final.Counts = &counts
	}
	return final
}

func (m *MemStore) RetryReleaseRecoveryCloseoutNotification(_ context.Context, notice ReleaseRecoveryCloseoutNotification, retryAt time.Time, attempted bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.flagEventsLocked().recoveryCloseouts[recoveryCloseoutKey{notice.CohortID, notice.FixID}]
	if job == nil || !job.dispatched {
		return nil
	}
	job.dispatched, job.dispatchRetryAt = false, retryAt
	if attempted {
		job.dispatchAttempts++
	}
	return nil
}
