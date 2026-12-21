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

type memRetentionFollowUpCloseout struct {
	alertID                  string
	windowEndAt, nextCheckAt time.Time
	leaseUntil, closedAt     time.Time
	result                   []byte
	notifications            map[string]*memRetentionFollowUpNotification
}

func newMemRetentionFollowUpCloseout(raw []byte) *memRetentionFollowUpCloseout {
	var source api.InsightSavedAccountCohortSource
	if err := json.Unmarshal(raw, &source); err != nil || source.RetentionFollowUp == nil {
		return nil
	}
	followUp := source.RetentionFollowUp
	ends := followUp.WindowEnd()
	return &memRetentionFollowUpCloseout{alertID: followUp.AlertID, windowEndAt: ends, nextCheckAt: ends}
}

func (m *MemStore) ClaimRetentionFollowUpCloseouts(_ context.Context, now, leaseUntil time.Time, limit int) ([]RetentionFollowUpCloseoutClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []memSavedAccountCohort
	for _, entry := range m.flagEventsLocked().savedAccountCohorts {
		job := entry.retentionCloseout
		if job != nil && job.closedAt.IsZero() && !job.nextCheckAt.After(now) && !job.leaseUntil.After(now) {
			due = append(due, entry)
		}
	}
	slices.SortFunc(due, func(a, b memSavedAccountCohort) int {
		if order := a.retentionCloseout.nextCheckAt.Compare(b.retentionCloseout.nextCheckAt); order != 0 {
			return order
		}
		return cmp.Compare(a.cohort.ID, b.cohort.ID)
	})
	var claims []RetentionFollowUpCloseoutClaim
	for _, entry := range due[:min(len(due), limit)] {
		cohort := entry.cohort
		env, ok := m.projectEnvironments[cohort.EnvironmentID]
		if !ok {
			continue
		}
		cohort.Source = bytes.Clone(cohort.Source)
		entry.retentionCloseout.leaseUntil = leaseUntil
		claims = append(claims, RetentionFollowUpCloseoutClaim{Cohort: cohort, AccountID: env.AccountID,
			ProjectID: env.ProjectID, EnvironmentSlug: env.Slug, Plan: string(m.accounts[env.AccountID].Plan), LeaseUntil: leaseUntil})
	}
	return claims, nil
}

func (m *MemStore) DeferRetentionFollowUpCloseout(_ context.Context, claim RetentionFollowUpCloseoutClaim, next time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.flagEventsLocked().savedAccountCohorts[claim.Cohort.ID].retentionCloseout
	if job != nil && job.closedAt.IsZero() && job.leaseUntil.Equal(claim.LeaseUntil) {
		job.nextCheckAt, job.leaseUntil = next, time.Time{}
	}
	return nil
}

func (m *MemStore) CompleteRetentionFollowUpCloseout(_ context.Context, claim RetentionFollowUpCloseoutClaim, closedAt time.Time, result api.RetentionFollowUpProgress) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.flagEventsLocked().savedAccountCohorts[claim.Cohort.ID]
	job := entry.retentionCloseout
	if job == nil || !job.closedAt.IsZero() || !job.leaseUntil.Equal(claim.LeaseUntil) ||
		!job.leaseUntil.After(closedAt) || job.windowEndAt.After(closedAt) {
		return false, nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return false, err
	}
	job.closedAt, job.result, job.leaseUntil = closedAt, raw, time.Time{}
	m.queueRetentionFollowUpNotificationsLocked(entry, closedAt, result)
	return true, nil
}

func (m *MemStore) GetRetentionFollowUpCloseout(_ context.Context, environmentID, cohortID string) (api.RetentionFollowUpProgress, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.flagEventsLocked().savedAccountCohorts[cohortID]
	job := entry.retentionCloseout
	if entry.cohort.EnvironmentID != environmentID || job == nil || job.closedAt.IsZero() {
		return api.RetentionFollowUpProgress{}, ErrNotFound
	}
	return decodeRetentionFollowUpCloseout(job.result, job.closedAt, retentionFollowUpTarget(entry.cohort.Source))
}

func (m *MemStore) addSavedRetentionFollowUpCloseout(c *SavedAccountCohort, job *memRetentionFollowUpCloseout) error {
	var source api.InsightSavedAccountCohortSource
	if err := json.Unmarshal(c.Source, &source); err != nil {
		return err
	}
	available := false
	if followUp := source.RetentionFollowUp; followUp != nil {
		if report := m.memSavedInsight(c.EnvironmentID, followUp.ReportKey); report != nil {
			_, available = m.savedRetentionAlerts[report.ID][job.alertID]
		}
	}
	c.RetentionAlertAvailable = &available
	if job.closedAt.IsZero() {
		return nil
	}
	result, err := decodeRetentionFollowUpCloseout(job.result, job.closedAt, retentionFollowUpTarget(c.Source))
	if err != nil {
		return err
	}
	c.RetentionFollowUpResult = &result
	return nil
}

func (m *MemStore) ListRetentionAlertFollowUps(_ context.Context, environmentID, reportID, alertID string) ([]SavedRetentionAlertFollowUp, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []SavedRetentionAlertFollowUp
	alerts := m.savedRetentionAlerts[reportID]
	for _, entry := range m.flagEventsLocked().savedAccountCohorts {
		job := entry.retentionCloseout
		if entry.cohort.EnvironmentID != environmentID || job == nil {
			continue
		}
		alert, belongsToReport := alerts[job.alertID]
		if job.alertID != alertID && (!belongsToReport || job.closedAt.IsZero()) {
			continue
		}
		row := SavedRetentionAlertFollowUp{
			RetentionAlertFollowUp: api.RetentionAlertFollowUp{CohortID: entry.cohort.ID, Name: entry.cohort.Name, Until: job.windowEndAt},
			AlertID:                job.alertID, Source: bytes.Clone(entry.cohort.Source), AlertSnapshot: bytes.Clone(alert.snapshot),
		}
		row.TargetReturnRateBPS = retentionFollowUpTarget(row.Source)
		if !job.closedAt.IsZero() {
			result, err := decodeRetentionFollowUpCloseout(job.result, job.closedAt, row.TargetReturnRateBPS)
			if err != nil {
				return nil, err
			}
			row.Result = &result
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b SavedRetentionAlertFollowUp) int {
		if order := a.Until.Compare(b.Until); order != 0 {
			return order
		}
		return cmp.Compare(a.CohortID, b.CohortID)
	})
	return out, nil
}
