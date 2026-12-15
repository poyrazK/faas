package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const BackupForecastCurrentScheduleHistory = "current_schedule_history"

type ProjectEnvironmentBackupSchedulePreview struct {
	Project                       string                                      `json:"project"`
	ProjectID                     string                                      `json:"project_id"`
	Environment                   string                                      `json:"environment"`
	EnvironmentID                 string                                      `json:"environment_id"`
	DatabaseID                    string                                      `json:"database_id"`
	DatabaseName                  string                                      `json:"database_name"`
	Workloads                     []ProjectEnvironmentBackupWorkload          `json:"workloads"`
	PolicyRevision                int64                                       `json:"policy_revision"`
	EvaluatedAt                   time.Time                                   `json:"evaluated_at"`
	BackupStatus                  string                                      `json:"backup_status"`
	DailyAtUTC                    string                                      `json:"daily_at_utc"`
	CurrentNextRunAt              time.Time                                   `json:"current_next_run_at"`
	ProposedNextRunAt             time.Time                                   `json:"proposed_next_run_at"`
	VerifyAfterDelivery           bool                                        `json:"verify_after_delivery"`
	ForecastBasis                 string                                      `json:"forecast_basis"`
	FreshUntil                    *time.Time                                  `json:"fresh_until,omitempty"`
	StartSecondsBeforeExpiry      *float64                                    `json:"start_seconds_before_expiry,omitempty"`
	CompletionSecondsBeforeExpiry *float64                                    `json:"completion_seconds_before_expiry,omitempty"`
	CompletionForecast            *ProjectEnvironmentBackupCompletionForecast `json:"completion_forecast,omitempty"`
}

func ParseProjectEnvironmentBackupScheduleProposal(database, dailyAtUTC string) (int16, error) {
	if !validEnvironmentBackupUUID(database) && !ValidManagedPostgresDatabaseName(database) {
		return 0, ErrValidation("database must be a name or canonical UUID")
	}
	return ParseManagedPostgresBackupDailyTime(dailyAtUTC)
}

func (p ProjectEnvironmentBackupSchedulePreview) MatchesDatabase(ref string) bool {
	if validEnvironmentBackupUUID(ref) {
		return p.DatabaseID == ref
	}
	return p.DatabaseName == ref
}

func (c *Client) PreviewProjectEnvironmentBackupSchedule(ctx context.Context, project, environment, database, dailyAtUTC string) (ProjectEnvironmentBackupSchedulePreview, error) {
	var preview ProjectEnvironmentBackupSchedulePreview
	if !ValidProjectSlug(project) || !ValidProjectEnvironmentSlug(environment) {
		return preview, ErrValidation("a project and named environment are required")
	}
	minute, err := ParseProjectEnvironmentBackupScheduleProposal(database, dailyAtUTC)
	if err != nil {
		return preview, err
	}
	path := "/v1/projects/" + url.PathEscape(project) + "/environments/" + url.PathEscape(environment) + "/backup-schedule-preview"
	query := url.Values{"database": {database}, "daily_at_utc": {dailyAtUTC}}
	if err := c.do(ctx, http.MethodGet, path+"?"+query.Encode(), nil, &preview); err != nil {
		return preview, err
	}
	if !preview.validFor(project, environment, database, dailyAtUTC, minute) {
		return ProjectEnvironmentBackupSchedulePreview{}, ErrValidation("backup schedule preview did not match the requested scope or timing")
	}
	return preview, nil
}

func (p ProjectEnvironmentBackupSchedulePreview) validFor(project, environment, database, dailyAtUTC string, minute int16) bool {
	if p.Project != project || p.Environment != environment || !p.MatchesDatabase(database) ||
		!validEnvironmentBackupUUID(p.ProjectID) || !validEnvironmentBackupUUID(p.EnvironmentID) ||
		!validEnvironmentBackupUUID(p.DatabaseID) || !ValidManagedPostgresDatabaseName(p.DatabaseName) ||
		len(p.Workloads) == 0 || !validEnvironmentBackupWorkloads(p.Workloads) || p.PolicyRevision <= 0 ||
		p.EvaluatedAt.IsZero() || p.CurrentNextRunAt.IsZero() || p.DailyAtUTC != dailyAtUTC ||
		!p.ProposedNextRunAt.Equal(NextManagedPostgresDailyBackup(p.EvaluatedAt, minute)) ||
		p.ForecastBasis != BackupForecastCurrentScheduleHistory {
		return false
	}
	switch p.BackupStatus {
	case "passed", "stale":
		return p.validForecast()
	case "missing", "unverified", "pending", "cleanup_pending", "failed", "unavailable":
		return p.FreshUntil == nil && p.StartSecondsBeforeExpiry == nil && p.CompletionForecast == nil && p.CompletionSecondsBeforeExpiry == nil
	default:
		return false
	}
}

func (p ProjectEnvironmentBackupSchedulePreview) validForecast() bool {
	if p.FreshUntil == nil || p.FreshUntil.IsZero() || (p.BackupStatus == "stale") != p.FreshUntil.Before(p.EvaluatedAt) ||
		p.StartSecondsBeforeExpiry == nil || *p.StartSecondsBeforeExpiry != p.FreshUntil.Sub(p.ProposedNextRunAt).Seconds() ||
		p.CompletionForecast == nil || p.CompletionForecast.FollowUp != nil {
		return false
	}
	timing := ProjectEnvironmentBackupScheduleTiming{
		FreshUntil: p.FreshUntil, NextRunAt: &p.ProposedNextRunAt,
		VerifyAfterDelivery: &p.VerifyAfterDelivery, CompletionForecast: p.CompletionForecast,
	}
	if !timing.validCompletionForecast(p.EvaluatedAt) {
		return false
	}
	if p.CompletionForecast.Status == "estimated" {
		return p.CurrentNextRunAt.After(p.EvaluatedAt) && p.CompletionSecondsBeforeExpiry != nil &&
			*p.CompletionSecondsBeforeExpiry == p.FreshUntil.Sub(*p.CompletionForecast.LatestCompletionAt).Seconds()
	}
	return p.CompletionSecondsBeforeExpiry == nil
}
