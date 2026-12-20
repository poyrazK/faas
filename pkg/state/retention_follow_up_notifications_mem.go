package state

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type memRetentionFollowUpNotification struct {
	reportID, status          string
	nextAttemptAt, leaseUntil time.Time
	attempts                  int
}

func (m *MemStore) queueRetentionFollowUpNotificationsLocked(entry memSavedAccountCohort, closedAt time.Time, result api.RetentionFollowUpProgress) {
	var source api.InsightSavedAccountCohortSource
	if result.Status != "complete" || json.Unmarshal(entry.cohort.Source, &source) != nil ||
		source.RetentionFollowUp == nil || !source.RetentionFollowUp.NotifyIfTargetMissed {
		return
	}
	if result.TargetVerdict == "" {
		result.TargetReturnRateBPS = source.RetentionFollowUp.TargetReturnRateBPS
		result.TargetVerdict = result.AssessTarget()
	}
	if result.TargetVerdict != api.RetentionFollowUpTargetMissed {
		return
	}
	job := entry.retentionCloseout
	report := m.memSavedInsight(entry.cohort.EnvironmentID, source.RetentionFollowUp.ReportKey)
	if report == nil || report.AlertComparison != api.SavedInsightAlertRetentionPeriodDrop {
		return
	}
	if _, ok := m.savedRetentionAlerts[report.ID][job.alertID]; !ok {
		return
	}
	for _, channel := range m.notificationChannels[report.AccountID] {
		if !slices.Contains(report.ChannelIDs, channel.ID) {
			continue
		}
		if job.notifications == nil {
			job.notifications = make(map[string]*memRetentionFollowUpNotification)
		}
		job.notifications[channel.ID] = &memRetentionFollowUpNotification{
			reportID: report.ID, status: "pending", nextAttemptAt: closedAt,
		}
	}
}

func (m *MemStore) ClaimRetentionFollowUpNotification(_ context.Context, now, leaseUntil time.Time) (RetentionFollowUpNotification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type candidate struct {
		entry     memSavedAccountCohort
		job       *memRetentionFollowUpNotification
		channelID string
	}
	var due []candidate
	for _, entry := range m.flagEventsLocked().savedAccountCohorts {
		if entry.retentionCloseout == nil {
			continue
		}
		for channelID, job := range entry.retentionCloseout.notifications {
			if m.savedInsights[job.reportID] == nil {
				delete(entry.retentionCloseout.notifications, channelID)
				continue
			}
			if job.status == "pending" && !job.nextAttemptAt.After(now) && !job.leaseUntil.After(now) {
				due = append(due, candidate{entry: entry, job: job, channelID: channelID})
			}
		}
	}
	if len(due) == 0 {
		return RetentionFollowUpNotification{}, ErrNotFound
	}
	chosen := slices.MinFunc(due, func(a, b candidate) int {
		if order := a.job.nextAttemptAt.Compare(b.job.nextAttemptAt); order != 0 {
			return order
		}
		if order := cmp.Compare(a.entry.cohort.ID, b.entry.cohort.ID); order != 0 {
			return order
		}
		return cmp.Compare(a.channelID, b.channelID)
	})
	cohort := chosen.entry.cohort
	closeout := chosen.entry.retentionCloseout
	result, err := decodeRetentionFollowUpCloseout(closeout.result, closeout.closedAt, retentionFollowUpTarget(cohort.Source))
	if err != nil {
		return RetentionFollowUpNotification{}, err
	}
	env := m.projectEnvironments[cohort.EnvironmentID]
	report := m.savedInsights[chosen.job.reportID]
	chosen.job.leaseUntil = leaseUntil
	return RetentionFollowUpNotification{
		CohortID: cohort.ID, CohortName: cohort.Name, ChannelID: chosen.channelID,
		Report: SavedInsight{ID: report.ID, AccountID: env.AccountID, ProjectID: env.ProjectID, EnvironmentID: env.ID,
			EnvironmentSlug: env.Slug, Plan: string(m.accounts[env.AccountID].Plan)},
		Result: result, LeaseUntil: leaseUntil, Attempts: chosen.job.attempts,
		ChannelConfigured: report.AlertComparison == api.SavedInsightAlertRetentionPeriodDrop && slices.Contains(report.ChannelIDs, chosen.channelID),
	}, nil
}

func (m *MemStore) SettleRetentionFollowUpNotification(_ context.Context, claim RetentionFollowUpNotification, outcome RetentionFollowUpNotificationOutcome) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	closeout := m.flagEventsLocked().savedAccountCohorts[claim.CohortID].retentionCloseout
	if closeout == nil {
		return nil
	}
	job := closeout.notifications[claim.ChannelID]
	if job == nil || job.status != "pending" || !job.leaseUntil.Equal(claim.LeaseUntil) {
		return nil
	}
	job.status, job.leaseUntil = outcome.status(), time.Time{}
	if outcome.RetryAt != nil {
		job.nextAttemptAt = *outcome.RetryAt
	}
	if outcome.Attempted {
		job.attempts++
	}
	return nil
}
