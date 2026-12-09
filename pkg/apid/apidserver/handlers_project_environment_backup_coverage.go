package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

type projectEnvironmentBackupCoverageReader interface {
	ListProjectEnvironmentBackupCoverage(context.Context, state.ProjectEnvironmentBackupAlertQuery) ([]state.ProjectEnvironmentBackupCoverageRecord, error)
}

func (s *server) listProjectEnvironmentBackupCoverage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.canReadPromotionPostgres(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "PostgreSQL read access required", "Use postgres:read or admin and a role with PostgreSQL read access."))
		return
	}
	reader, ok := s.store.(projectEnvironmentBackupCoverageReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("The environment backup coverage inventory is unavailable."))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	ctx, query, problem := s.environmentBackupInventoryScope(ctx, r, acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	limit, scope, problem := parseEnvironmentBackupInventoryPage(r, actorAccount(r, acct).ID, "backup-coverage-v1", &query)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	records, err := reader.ListProjectEnvironmentBackupCoverage(ctx, query)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("The environment backup coverage inventory could not be read."))
		return
	}
	now := time.Now().UTC()
	page := api.ProjectEnvironmentBackupCoveragePage{
		Items: make([]api.ProjectEnvironmentBackupCoverageItem, 0, min(len(records), limit)), ObservedAt: now, CoverageComplete: true,
	}
	if len(records) > limit {
		page.NextCursor = environmentBackupInventoryCursor(scope, records[limit-1].Environment.ID)
		records = records[:limit]
	}
	grant, _ := projectaccess.From(ctx)
	for _, record := range records {
		item := projectEnvironmentBackupCoverage(record, query.OrganizationID, now)
		item.FollowUp = item.CheckFollowUp(grant.Org.Slug)
		page.Items = append(page.Items, item)
	}
	page.Summarize()
	writeJSON(w, http.StatusOK, page)
}

func projectEnvironmentBackupCoverage(record state.ProjectEnvironmentBackupCoverageRecord, orgID string, now time.Time) api.ProjectEnvironmentBackupCoverageItem {
	env := record.Environment
	item := api.ProjectEnvironmentBackupCoverageItem{
		Project: record.ProjectSlug, ProjectID: env.ProjectID, Environment: env.Slug, EnvironmentID: env.ID,
		PolicyRevision: env.PromotionBackupPolicyRevision, Workloads: record.Workloads, NextCheckAt: record.NextCheckAt,
		Status: api.BackupCoverageUnknown,
	}
	switch {
	case env.PromotionBackupMaxAgeSeconds <= 0:
		item.Status, item.Reason = api.BackupCoverageUnmonitored, "backup_policy_disabled"
	case env.PromotionBackupWarnBeforeSeconds <= 0:
		item.Status, item.Reason = api.BackupCoverageUnmonitored, "backup_warnings_disabled"
	case record.NextCheckAt == nil:
		item.Reason = "evaluation_not_scheduled"
	case record.LastAttemptedAt == nil:
		item.Reason = "awaiting_first_evaluation"
		if !now.Before(record.NextCheckAt.Add(time.Minute)) {
			item.Status, item.Reason = api.BackupCoverageOverdue, "evaluation_overdue"
		}
	case record.EvaluatedOrgID != orgID || record.EvaluatedRevision != env.PromotionBackupPolicyRevision ||
		record.EvaluatedWarnBefore != env.PromotionBackupWarnBeforeSeconds:
		item.Reason = "evaluation_policy_changed"
	default:
		item.LastAttemptedAt = record.LastAttemptedAt
		item.LastSuccessfulCheckAt = record.LastSuccessfulCheckAt
		item.Status, item.Reason, item.FreshUntil = currentBackupCoverageOutcome(record, now)
	}
	return item
}

func currentBackupCoverageOutcome(record state.ProjectEnvironmentBackupCoverageRecord, now time.Time) (api.ProjectEnvironmentBackupCoverageStatus, string, *time.Time) {
	last := record.LastAttemptedAt
	if !now.Before(*record.NextCheckAt) || !now.Before(last.Add(time.Minute)) {
		return api.BackupCoverageOverdue, "evaluation_overdue", nil
	}
	if last.After(now) || !record.NextCheckAt.Equal(last.Add(time.Minute)) {
		return api.BackupCoverageUnknown, "evaluation_pending", nil
	}
	status := api.ProjectEnvironmentBackupCoverageStatus(record.EvaluationStatus)
	if !status.EvidenceRead() || record.LastSuccessfulCheckAt == nil || !record.LastSuccessfulCheckAt.Equal(*last) {
		switch record.EvaluationStatus {
		case "failed":
			return api.BackupCoverageUnknown, "evaluation_failed", nil
		case string(api.BackupCoverageUnmonitored):
			return api.BackupCoverageUnmonitored, "monitoring_unavailable", nil
		default:
			return api.BackupCoverageUnknown, "evaluation_unavailable", nil
		}
	}
	switch status {
	case api.BackupCoverageBlocked:
		return status, "backup_check_blocked", nil
	case api.BackupCoverageNotApplicable:
		return status, "no_managed_postgres_bindings", nil
	default:
		deadline := record.FreshUntil
		if deadline == nil || deadline.IsZero() {
			return api.BackupCoverageUnknown, "freshness_deadline_unavailable", nil
		}
		if deadline.Before(now) {
			return api.BackupCoverageExpired, "backup_expired", deadline
		}
		if status == api.BackupCoverageExpired {
			return api.BackupCoverageUnknown, "evaluation_time_inconsistent", nil
		}
		window := time.Duration(record.Environment.PromotionBackupWarnBeforeSeconds) * time.Second
		if deadline.Sub(now) <= window {
			return api.BackupCoverageWarning, "backup_expiring", deadline
		}
		return api.BackupCoverageHealthy, "backup_fresh", deadline
	}
}
