package api

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

const (
	ProjectBackupScheduleHistoryDefaultLimit = 10
	ProjectBackupScheduleHistoryMaxLimit     = 20
	ProjectBackupScheduleHistoryMaxCursor    = 256
)

type ProjectBackupSchedulePageOptions struct {
	Limit    int
	Cursor   string
	Diagnose bool
}

type ProjectBackupScheduleHistoryOptions = ProjectBackupSchedulePageOptions

type ProjectBackupScheduleHistoryPage struct {
	Project          string                             `json:"project"`
	ProjectID        string                             `json:"project_id"`
	Items            []ProjectBackupScheduleHistoryItem `json:"items"`
	NextCursor       string                             `json:"next_cursor,omitempty"`
	CoverageComplete bool                               `json:"coverage_complete"`
}

type BackupScheduleRevisionStatus string

const (
	BackupScheduleRevisionActive   BackupScheduleRevisionStatus = "active"
	BackupScheduleRevisionReplaced BackupScheduleRevisionStatus = "replaced"
	BackupScheduleRevisionDisabled BackupScheduleRevisionStatus = "disabled"
	BackupScheduleRevisionUnknown  BackupScheduleRevisionStatus = "unknown"
)

type ProjectBackupScheduleHistoryItem struct {
	PlanID                 string                                    `json:"plan_id"`
	Database               string                                    `json:"database"`
	DatabaseID             string                                    `json:"database_id"`
	PreviousDailyAtUTC     string                                    `json:"previous_daily_at_utc"`
	DailyAtUTC             string                                    `json:"daily_at_utc"`
	AppliedAt              time.Time                                 `json:"applied_at"`
	ScheduleRevision       string                                    `json:"schedule_revision,omitempty"`
	RevisionStatus         BackupScheduleRevisionStatus              `json:"revision_status"`
	FirstRunStatus         string                                    `json:"first_run_status"`
	HeadroomGate           BackupScheduleHeadroomGate                `json:"headroom_gate"`
	ErrorCode              string                                    `json:"error_code,omitempty"`
	Scope                  string                                    `json:"scope"`
	ReviewedEnvironmentIDs []string                                  `json:"reviewed_environment_ids,omitempty"`
	Environments           []ProjectBackupScheduleHistoryEnvironment `json:"environments"`
	FirstRun               ProjectBackupScheduleHistoryCheck         `json:"first_run"`
	IssueCode              string                                    `json:"issue_code,omitempty"`
	DeadlineAt             *time.Time                                `json:"deadline_at,omitempty"`
	ObservedAt             *time.Time                                `json:"observed_at,omitempty"`
	LimitingEnvironmentID  string                                    `json:"limiting_environment_id,omitempty"`
	ScheduledAt            *time.Time                                `json:"scheduled_at,omitempty"`
	VerificationRunID      string                                    `json:"verification_run_id,omitempty"`
	MinimumHeadroomSeconds *int64                                    `json:"minimum_headroom_seconds,omitempty"`
	PendingDiagnostics     *BackupSchedulePendingDiagnostics         `json:"pending_diagnostics,omitempty"`
	FollowUp               *BackupScheduleFirstRunFollowUp           `json:"follow_up,omitempty"`
	Recovery               *BackupScheduleRecoveryReceipt            `json:"recovery,omitempty"`
	RecoveryStatus         *ProjectBackupScheduleHistoryCheck        `json:"recovery_status,omitempty"`
	RecoveryNextStep       *BackupScheduleRecoveryNextStep           `json:"recovery_next_step,omitempty"`
}

type ProjectBackupScheduleHistoryEnvironment struct {
	Environment   string                             `json:"environment"`
	EnvironmentID string                             `json:"environment_id"`
	Workloads     []ProjectEnvironmentBackupWorkload `json:"workloads"`
}

type ProjectBackupScheduleHistoryCheck struct {
	APIPath     string   `json:"api_path"`
	CommandArgs []string `json:"command_args"`
}

func (r ProjectBackupScheduleHistoryItem) FirstRunCheck(project, organization string) ProjectBackupScheduleHistoryCheck {
	path := "/v1/projects/" + url.PathEscape(project)
	if organization != "" {
		path = "/v1/orgs/" + url.PathEscape(organization) + "/projects/" + url.PathEscape(project)
	}
	return ProjectBackupScheduleHistoryCheck{
		APIPath: path + "/backup-schedule-changes/" + r.PlanID + "/first-run?database=" + url.QueryEscape(r.DatabaseID),
		CommandArgs: append(backupRefreshCommand(organization), "postgres", "backup-schedule", r.DatabaseID,
			"--project", project, "--check-plan", r.PlanID, "--json"),
	}
}

func (c *Client) ListProjectBackupScheduleHistory(ctx context.Context, project, database string, options ProjectBackupScheduleHistoryOptions) (ProjectBackupScheduleHistoryPage, error) {
	var page ProjectBackupScheduleHistoryPage
	if !ValidProjectSlug(project) || !validEnvironmentBackupUUID(database) && !ValidManagedPostgresDatabaseName(database) {
		return page, ErrValidation("a project slug and database name or canonical UUID are required")
	}
	limit := options.Limit
	if limit == 0 {
		limit = ProjectBackupScheduleHistoryDefaultLimit
	}
	if limit < 1 || limit > ProjectBackupScheduleHistoryMaxLimit || len(options.Cursor) > ProjectBackupScheduleHistoryMaxCursor {
		return page, ErrValidation("invalid backup schedule history limit or cursor")
	}
	query := url.Values{"database": {database}, "limit": {strconv.Itoa(limit)}}
	if options.Cursor != "" {
		query.Set("cursor", options.Cursor)
	}
	path := "/v1/projects/" + url.PathEscape(project) + "/backup-schedule-changes?" + query.Encode()
	if err := c.do(ctx, http.MethodGet, path, nil, &page); err != nil {
		return page, err
	}
	if !page.validFor(project, database, c.ProjectOrganization(), limit, options.Cursor) {
		return ProjectBackupScheduleHistoryPage{}, ErrValidation("backup schedule history did not match the requested scope or page")
	}
	return page, nil
}

func (p ProjectBackupScheduleHistoryPage) validFor(project, database, organization string, limit int, cursor string) bool {
	if p.Project != project || !validEnvironmentBackupUUID(p.ProjectID) || !p.CoverageComplete || p.Items == nil ||
		len(p.Items) > limit || len(p.NextCursor) > ProjectBackupScheduleHistoryMaxCursor ||
		p.NextCursor != "" && (p.NextCursor == cursor || len(p.Items) != limit) {
		return false
	}
	seen := make(map[string]bool, len(p.Items))
	for i, item := range p.Items {
		ref := ProjectEnvironmentBackupSchedulePreview{DatabaseID: item.DatabaseID, DatabaseName: item.Database}
		if seen[item.PlanID] || !ref.MatchesDatabase(database) || !item.validFor(project, organization) {
			return false
		}
		if i > 0 {
			previous := p.Items[i-1]
			if item.DatabaseID != previous.DatabaseID || !previous.newerThan(item) {
				return false
			}
		}
		seen[item.PlanID] = true
	}
	return true
}

func (r ProjectBackupScheduleHistoryItem) newerThan(other ProjectBackupScheduleHistoryItem) bool {
	return r.AppliedAt.After(other.AppliedAt) || r.AppliedAt.Equal(other.AppliedAt) && r.PlanID > other.PlanID
}

func (r ProjectBackupScheduleHistoryItem) validFor(project, organization string) bool {
	if !validEnvironmentBackupUUID(r.PlanID) || !validEnvironmentBackupUUID(r.DatabaseID) ||
		!ValidManagedPostgresDatabaseName(r.Database) || r.AppliedAt.IsZero() ||
		r.DailyAtUTC == r.PreviousDailyAtUTC || !r.validScope() || !r.validRevision() || !r.validFirstRunStatus() {
		return false
	}
	if _, err := ParseManagedPostgresBackupDailyTime(r.DailyAtUTC); err != nil {
		return false
	}
	if _, err := ParseManagedPostgresBackupDailyTime(r.PreviousDailyAtUTC); err != nil {
		return false
	}
	check := r.FirstRunCheck(project, organization)
	return r.FirstRun.APIPath == check.APIPath && slices.Equal(r.FirstRun.CommandArgs, check.CommandArgs)
}

func (r ProjectBackupScheduleHistoryItem) validScope() bool {
	if len(r.Environments) == 0 || r.Scope != BackupScheduleImpactProjectScope && r.Scope != BackupScheduleImpactSelectedScope ||
		r.Scope == BackupScheduleImpactProjectScope && len(r.ReviewedEnvironmentIDs) != 0 ||
		ValidateProjectBackupScheduleImpactEnvironmentIDs(r.ReviewedEnvironmentIDs) != nil {
		return false
	}
	seen := make(map[string]bool, len(r.Environments))
	for _, row := range r.Environments {
		if seen[row.EnvironmentID] || !validEnvironmentBackupUUID(row.EnvironmentID) || !ValidProjectEnvironmentSlug(row.Environment) ||
			len(row.Workloads) == 0 || !validEnvironmentBackupWorkloads(row.Workloads) ||
			len(r.ReviewedEnvironmentIDs) != 0 && !slices.Contains(r.ReviewedEnvironmentIDs, row.EnvironmentID) {
			return false
		}
		seen[row.EnvironmentID] = true
	}
	return true
}

func (r ProjectBackupScheduleHistoryItem) validRevision() bool {
	switch r.RevisionStatus {
	case BackupScheduleRevisionUnknown:
		return r.ScheduleRevision == "" && r.FirstRunStatus == "tracking_unavailable"
	case BackupScheduleRevisionActive, BackupScheduleRevisionReplaced, BackupScheduleRevisionDisabled:
		return validEnvironmentBackupUUID(r.ScheduleRevision)
	default:
		return false
	}
}

func (r ProjectBackupScheduleHistoryItem) validFirstRunStatus() bool {
	switch r.FirstRunStatus {
	case "scheduled", "delivering", "awaiting_verification", "verifying", "met_headroom", "missed_headroom",
		"delivery_failed", "verification_failed", "verification_unavailable", "superseded", "tracking_unavailable":
		return (ProjectBackupScheduleFirstRun{Status: r.FirstRunStatus}).GateOutcome() == r.HeadroomGate
	default:
		return false
	}
}
