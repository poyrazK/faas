package api

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"time"
)

const BackupScheduleIssueFirstRunOverdue = "first_run_overdue"

type ProjectBackupScheduleIssuePage struct {
	Project          string                             `json:"project"`
	ProjectID        string                             `json:"project_id"`
	Items            []ProjectBackupScheduleHistoryItem `json:"items"`
	NextCursor       string                             `json:"next_cursor,omitempty"`
	CoverageComplete bool                               `json:"coverage_complete"`
}

// ReviewedDeadline returns the earliest completion deadline saved by the review.
func (run ProjectBackupScheduleFirstRun) ReviewedDeadline() (time.Time, string) {
	if run.MinimumHeadroomSeconds < 0 || run.MinimumHeadroomSeconds > maxBackupScheduleHeadroomSeconds {
		return time.Time{}, ""
	}
	var expiry time.Time
	var limitingID string
	for _, environment := range run.Environments {
		if environment.FreshUntil == nil || environment.FreshUntil.IsZero() || !validEnvironmentBackupUUID(environment.EnvironmentID) {
			return time.Time{}, ""
		}
		if expiry.IsZero() || environment.FreshUntil.Before(expiry) ||
			environment.FreshUntil.Equal(expiry) && environment.EnvironmentID < limitingID {
			expiry, limitingID = *environment.FreshUntil, environment.EnvironmentID
		}
	}
	if expiry.IsZero() {
		return time.Time{}, ""
	}
	return expiry.UTC().Add(-time.Duration(run.MinimumHeadroomSeconds) * time.Second), limitingID
}

func (run ProjectBackupScheduleFirstRun) IsOverdueAt(deadline, observedAt time.Time) bool {
	return run.GateOutcome() == BackupScheduleHeadroomPending && !deadline.IsZero() && !observedAt.IsZero() &&
		(observedAt.After(deadline) || run.MinimumHeadroomSeconds == 0 && observedAt.Equal(deadline))
}

// ObserveFirstRunDeadline records an overdue issue using the deadlines saved by the review.
func (r *ProjectBackupScheduleHistoryItem) ObserveFirstRunDeadline(run ProjectBackupScheduleFirstRun, observedAt time.Time) {
	if r.RevisionStatus != BackupScheduleRevisionActive {
		return
	}
	deadline, limitingID := run.ReviewedDeadline()
	if run.IsOverdueAt(deadline, observedAt) {
		observed := observedAt.UTC()
		r.IssueCode = BackupScheduleIssueFirstRunOverdue
		r.DeadlineAt, r.ObservedAt, r.LimitingEnvironmentID = &deadline, &observed, limitingID
	}
}

func (r ProjectBackupScheduleHistoryItem) IsCurrentIssue() bool {
	if r.RevisionStatus != BackupScheduleRevisionActive {
		return false
	}
	if r.IssueCode == "" {
		return r.DeadlineAt == nil && r.ObservedAt == nil && r.LimitingEnvironmentID == "" &&
			(r.HeadroomGate == BackupScheduleHeadroomFailed || r.HeadroomGate == BackupScheduleHeadroomUnavailable)
	}
	if r.IssueCode != BackupScheduleIssueFirstRunOverdue || r.HeadroomGate != BackupScheduleHeadroomPending ||
		r.DeadlineAt == nil || r.DeadlineAt.IsZero() || r.ObservedAt == nil || r.ObservedAt.Before(*r.DeadlineAt) ||
		!validEnvironmentBackupUUID(r.LimitingEnvironmentID) {
		return false
	}
	for _, environment := range r.Environments {
		if environment.EnvironmentID == r.LimitingEnvironmentID {
			return true
		}
	}
	return false
}

func (c *Client) ListProjectBackupScheduleIssues(ctx context.Context, project string, options ProjectBackupSchedulePageOptions) (ProjectBackupScheduleIssuePage, error) {
	var page ProjectBackupScheduleIssuePage
	if !ValidProjectSlug(project) {
		return page, ErrValidation("a project slug is required")
	}
	limit := options.Limit
	if limit == 0 {
		limit = ProjectBackupScheduleHistoryDefaultLimit
	}
	if limit < 1 || limit > ProjectBackupScheduleHistoryMaxLimit || len(options.Cursor) > ProjectBackupScheduleHistoryMaxCursor {
		return page, ErrValidation("invalid backup schedule issues limit or cursor")
	}
	query := url.Values{"limit": {strconv.Itoa(limit)}}
	if options.Cursor != "" {
		query.Set("cursor", options.Cursor)
	}
	if options.Diagnose {
		query.Set("diagnose", "true")
	}
	path := "/v1/projects/" + url.PathEscape(project) + "/backup-schedule-issues?" + query.Encode()
	if err := c.do(ctx, http.MethodGet, path, nil, &page); err != nil {
		return page, err
	}
	if !page.validFor(project, c.ProjectOrganization(), limit, options.Cursor, options.Diagnose) {
		return ProjectBackupScheduleIssuePage{}, ErrValidation("backup schedule issues did not match the requested scope or page")
	}
	return page, nil
}

func (p ProjectBackupScheduleIssuePage) validFor(project, organization string, limit int, cursor string, diagnose bool) bool {
	if p.Project != project || !validEnvironmentBackupUUID(p.ProjectID) || !p.CoverageComplete || p.Items == nil ||
		len(p.Items) > limit || len(p.NextCursor) > ProjectBackupScheduleHistoryMaxCursor ||
		p.NextCursor != "" && p.NextCursor == cursor {
		return false
	}
	databases := make(map[string]bool, len(p.Items))
	plans := make(map[string]bool, len(p.Items))
	for i, item := range p.Items {
		if databases[item.DatabaseID] || plans[item.PlanID] || !item.IsCurrentIssue() || !item.validFor(project, organization) ||
			!item.validIssueDiagnostics(project, organization, diagnose) ||
			i > 0 && !p.Items[i-1].newerThan(item) {
			return false
		}
		databases[item.DatabaseID], plans[item.PlanID] = true, true
	}
	return true
}

// IssueDiagnosticRun provides the pinned fields needed to verify or constrain an issue's follow-up.
func (r ProjectBackupScheduleHistoryItem) IssueDiagnosticRun(project string) ProjectBackupScheduleFirstRun {
	run := ProjectBackupScheduleFirstRun{
		PlanID: r.PlanID, Project: project, DatabaseID: r.DatabaseID, Status: r.FirstRunStatus,
		ErrorCode: r.ErrorCode, Scope: r.Scope, ReviewedEnvironmentIDs: r.ReviewedEnvironmentIDs,
		ScheduledAt: r.ScheduledAt, ScheduleRevision: r.ScheduleRevision, VerificationRunID: r.VerificationRunID, PendingDiagnostics: r.PendingDiagnostics,
		Environments: make([]ProjectBackupScheduleFirstRunEnvironment, 0, len(r.Environments)),
	}
	if r.MinimumHeadroomSeconds != nil {
		run.MinimumHeadroomSeconds = *r.MinimumHeadroomSeconds
	}
	for _, row := range r.Environments {
		run.Environments = append(run.Environments, ProjectBackupScheduleFirstRunEnvironment{EnvironmentID: row.EnvironmentID})
	}
	return run
}

func (r ProjectBackupScheduleHistoryItem) validIssueDiagnostics(project, organization string, diagnose bool) bool {
	if !diagnose {
		return r.ScheduledAt == nil && r.VerificationRunID == "" && r.MinimumHeadroomSeconds == nil &&
			r.PendingDiagnostics == nil && r.FollowUp == nil && r.Recovery == nil && r.RecoveryStatus == nil && r.RecoveryNextStep == nil
	}
	if r.MinimumHeadroomSeconds == nil || *r.MinimumHeadroomSeconds < 0 || *r.MinimumHeadroomSeconds > maxBackupScheduleHeadroomSeconds ||
		r.ScheduledAt == nil || r.ScheduledAt.IsZero() || r.VerificationRunID != "" && !validEnvironmentBackupUUID(r.VerificationRunID) {
		return false
	}
	run := r.IssueDiagnosticRun(project)
	if !run.validRecoveryMetadata(organization, r.Recovery, r.RecoveryNextStep) {
		return false
	}
	if r.Recovery != nil || r.RecoveryStatus != nil {
		scope := ProjectBackupScheduleRecoveryScope{Project: project, PlanID: r.PlanID, DatabaseID: r.DatabaseID}
		if r.Recovery == nil ||
			r.RecoveryStatus == nil || !reflect.DeepEqual(*r.RecoveryStatus, scope.RecoveryStatusCheck(organization)) ||
			r.Recovery.Status != BackupScheduleRecoveryNotStarted && r.FollowUp != nil && r.FollowUp.Code == "plan_backup_refresh" {
			return false
		}
	}
	if !run.Done() {
		return r.FollowUp == nil && r.PendingDiagnostics != nil &&
			r.ObservedAt != nil && r.PendingDiagnostics.ObservedAt.Equal(*r.ObservedAt) &&
			r.PendingDiagnostics.validFor(run, organization)
	}
	return r.PendingDiagnostics == nil &&
		reflect.DeepEqual(r.FollowUp, run.RecoveryFollowUp(organization, r.FollowUp != nil && r.FollowUp.Code == "plan_backup_refresh"))
}
