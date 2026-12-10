package api

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"time"
)

const (
	BackupScheduleImpactProjectScope  = "project_protected_environments"
	BackupScheduleImpactSelectedScope = "selected_protected_environments"
)

type ProjectBackupScheduleImpact struct {
	Project                              string                                   `json:"project"`
	ProjectID                            string                                   `json:"project_id"`
	DatabaseID                           string                                   `json:"database_id"`
	DatabaseName                         string                                   `json:"database_name"`
	EvaluatedAt                          time.Time                                `json:"evaluated_at"`
	DailyAtUTC                           string                                   `json:"daily_at_utc"`
	CurrentNextRunAt                     time.Time                                `json:"current_next_run_at"`
	ProposedNextRunAt                    time.Time                                `json:"proposed_next_run_at"`
	VerifyAfterDelivery                  bool                                     `json:"verify_after_delivery"`
	ForecastBasis                        string                                   `json:"forecast_basis"`
	Scope                                string                                   `json:"scope"`
	CoverageComplete                     bool                                     `json:"coverage_complete"`
	EvaluatedEnvironmentCount            int                                      `json:"evaluated_environment_count"`
	Status                               string                                   `json:"status"`
	Environments                         []ProjectBackupScheduleImpactEnvironment `json:"environments"`
	LimitingEnvironmentID                string                                   `json:"limiting_environment_id,omitempty"`
	MinimumCompletionSecondsBeforeExpiry *float64                                 `json:"minimum_completion_seconds_before_expiry,omitempty"`
}

type ProjectBackupScheduleImpactEnvironment struct {
	Environment                   string                                      `json:"environment"`
	EnvironmentID                 string                                      `json:"environment_id"`
	Workloads                     []ProjectEnvironmentBackupWorkload          `json:"workloads"`
	PolicyRevision                int64                                       `json:"policy_revision"`
	BackupStatus                  string                                      `json:"backup_status"`
	Status                        string                                      `json:"status"`
	Reason                        string                                      `json:"reason"`
	FreshUntil                    *time.Time                                  `json:"fresh_until,omitempty"`
	StartSecondsBeforeExpiry      *float64                                    `json:"start_seconds_before_expiry,omitempty"`
	CompletionSecondsBeforeExpiry *float64                                    `json:"completion_seconds_before_expiry,omitempty"`
	CompletionForecast            *ProjectEnvironmentBackupCompletionForecast `json:"completion_forecast,omitempty"`
}

func ValidateProjectBackupScheduleImpactEnvironmentIDs(ids []string) error {
	if len(ids) > ProjectEnvironmentBackupAlertMaxSelectors {
		return ErrValidation("too many environment_id selectors")
	}
	for _, id := range ids {
		if !validEnvironmentBackupUUID(id) {
			return ErrValidation("environment_id must be a canonical UUID")
		}
	}
	return nil
}

func (c *Client) PreviewProjectBackupScheduleImpact(ctx context.Context, project, database, dailyAtUTC string, environmentIDs []string) (ProjectBackupScheduleImpact, error) {
	var impact ProjectBackupScheduleImpact
	if !ValidProjectSlug(project) {
		return impact, ErrValidation("a project slug is required")
	}
	minute, err := ParseProjectEnvironmentBackupScheduleProposal(database, dailyAtUTC)
	if err != nil {
		return impact, err
	}
	if err := ValidateProjectBackupScheduleImpactEnvironmentIDs(environmentIDs); err != nil {
		return impact, err
	}
	query := url.Values{"database": {database}, "daily_at_utc": {dailyAtUTC}}
	for _, id := range environmentIDs {
		query.Add("environment_id", id)
	}
	path := "/v1/projects/" + url.PathEscape(project) + "/backup-schedule-impact?" + query.Encode()
	if err := c.do(ctx, http.MethodGet, path, nil, &impact); err != nil {
		return impact, err
	}
	if !impact.validFor(project, database, dailyAtUTC, minute, environmentIDs) {
		return ProjectBackupScheduleImpact{}, ErrValidation("backup schedule impact did not match the requested scope or timing")
	}
	return impact, nil
}

// Summarize derives the outcome and the tightest known completion headroom.
func (p *ProjectBackupScheduleImpact) Summarize() {
	p.Status = "before_expiry"
	p.LimitingEnvironmentID, p.MinimumCompletionSecondsBeforeExpiry = "", nil
	if !p.CoverageComplete || len(p.Environments) == 0 {
		p.Status = "unknown"
	}
	for i := range p.Environments {
		row := &p.Environments[i]
		row.Status, row.Reason = row.risk()
		if row.Status == "at_risk" || row.Status == "unknown" && p.Status == "before_expiry" {
			p.Status = row.Status
		}
		headroom := row.CompletionSecondsBeforeExpiry
		if least := p.MinimumCompletionSecondsBeforeExpiry; headroom != nil && (least == nil ||
			*headroom < *least || *headroom == *least && row.EnvironmentID < p.LimitingEnvironmentID) {
			p.LimitingEnvironmentID = row.EnvironmentID
			p.MinimumCompletionSecondsBeforeExpiry = headroom
		}
	}
}

func (row ProjectBackupScheduleImpactEnvironment) risk() (string, string) {
	switch {
	case row.BackupStatus == "unmonitored":
		return "unknown", "backup_policy_disabled"
	case row.StartSecondsBeforeExpiry != nil && *row.StartSecondsBeforeExpiry <= 0:
		return "at_risk", "proposed_start_at_or_after_expiry"
	case row.CompletionForecast == nil:
		return "unknown", "verified_backup_unavailable"
	case row.CompletionForecast.Status == "unknown":
		return "unknown", row.CompletionForecast.Reason
	case row.CompletionForecast.Reason == BackupCompletionBeforeExpiry:
		return "before_expiry", row.CompletionForecast.Reason
	default:
		return "at_risk", row.CompletionForecast.Reason
	}
}

func (p ProjectBackupScheduleImpact) validFor(project, database, dailyAtUTC string, minute int16, environmentIDs []string) bool {
	expectedScope := BackupScheduleImpactProjectScope
	if len(environmentIDs) != 0 {
		expectedScope = BackupScheduleImpactSelectedScope
	}
	schedule := ProjectEnvironmentBackupSchedulePreview{DatabaseID: p.DatabaseID, DatabaseName: p.DatabaseName}
	if p.Project != project || !validEnvironmentBackupUUID(p.ProjectID) || !validEnvironmentBackupUUID(p.DatabaseID) ||
		!ValidManagedPostgresDatabaseName(p.DatabaseName) || !schedule.MatchesDatabase(database) ||
		p.DailyAtUTC != dailyAtUTC || p.EvaluatedAt.IsZero() || p.CurrentNextRunAt.IsZero() ||
		!p.ProposedNextRunAt.Equal(NextManagedPostgresDailyBackup(p.EvaluatedAt, minute)) ||
		p.ForecastBasis != BackupForecastCurrentScheduleHistory || p.Scope != expectedScope ||
		len(p.Environments) == 0 || p.EvaluatedEnvironmentCount < len(p.Environments) ||
		len(environmentIDs) != 0 && p.EvaluatedEnvironmentCount > len(environmentIDs) {
		return false
	}
	seen := make(map[string]bool, len(p.Environments))
	for _, row := range p.Environments {
		if seen[row.EnvironmentID] || !validEnvironmentBackupUUID(row.EnvironmentID) || !ValidProjectEnvironmentSlug(row.Environment) ||
			len(environmentIDs) != 0 && !slices.Contains(environmentIDs, row.EnvironmentID) ||
			len(row.Workloads) == 0 || !validEnvironmentBackupWorkloads(row.Workloads) || !row.validEvidence(p) {
			return false
		}
		status, reason := row.risk()
		if row.Status != status || row.Reason != reason {
			return false
		}
		seen[row.EnvironmentID] = true
	}
	expected := p
	expected.Environments = slices.Clone(p.Environments)
	expected.Summarize()
	return p.Status == expected.Status && p.LimitingEnvironmentID == expected.LimitingEnvironmentID &&
		reflect.DeepEqual(p.MinimumCompletionSecondsBeforeExpiry, expected.MinimumCompletionSecondsBeforeExpiry)
}

func (row ProjectBackupScheduleImpactEnvironment) validEvidence(p ProjectBackupScheduleImpact) bool {
	switch row.BackupStatus {
	case "passed", "stale":
		preview := ProjectEnvironmentBackupSchedulePreview{
			BackupStatus: row.BackupStatus, EvaluatedAt: p.EvaluatedAt, CurrentNextRunAt: p.CurrentNextRunAt,
			ProposedNextRunAt: p.ProposedNextRunAt, VerifyAfterDelivery: p.VerifyAfterDelivery,
			FreshUntil: row.FreshUntil, StartSecondsBeforeExpiry: row.StartSecondsBeforeExpiry,
			CompletionSecondsBeforeExpiry: row.CompletionSecondsBeforeExpiry, CompletionForecast: row.CompletionForecast,
		}
		return row.PolicyRevision > 0 && preview.validForecast()
	case "unmonitored", "missing", "unverified", "pending", "cleanup_pending", "failed", "unavailable":
		return row.PolicyRevision >= 0 && (row.BackupStatus == "unmonitored" || row.PolicyRevision > 0) &&
			row.FreshUntil == nil && row.StartSecondsBeforeExpiry == nil && row.CompletionSecondsBeforeExpiry == nil && row.CompletionForecast == nil
	default:
		return false
	}
}
