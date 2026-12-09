package api

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"time"
)

const (
	ProjectEnvironmentBackupAlertsDefaultLimit = 10
	ProjectEnvironmentBackupAlertsMaxLimit     = 20
	ProjectEnvironmentBackupAlertMaxSelectors  = 256
)

type ProjectEnvironmentBackupAlertListOptions struct {
	Limit          int
	Cursor         string
	EnvironmentIDs []string
}

type ProjectEnvironmentBackupAlertPage struct {
	Items            []ProjectEnvironmentBackupAlertItem `json:"items"`
	CoverageComplete bool                                `json:"coverage_complete"`
	NextCursor       string                              `json:"next_cursor,omitempty"`
}

type ProjectEnvironmentBackupAlertItem struct {
	Project             string                                  `json:"project"`
	ProjectID           string                                  `json:"project_id"`
	Environment         string                                  `json:"environment"`
	EnvironmentID       string                                  `json:"environment_id"`
	Status              string                                  `json:"status"`
	FreshUntil          time.Time                               `json:"fresh_until"`
	EvaluatedAt         time.Time                               `json:"evaluated_at"`
	Workloads           []ProjectEnvironmentBackupWorkload      `json:"workloads"`
	FollowUp            ProjectEnvironmentBackupAlertAction     `json:"follow_up"`
	CompletionForecasts []ProjectEnvironmentBackupAlertForecast `json:"completion_forecasts,omitempty"`
	BackupCheckFollowUp *ProjectEnvironmentBackupAlertAction    `json:"backup_check_follow_up,omitempty"`
}

type ProjectEnvironmentBackupAlertForecast struct {
	DatabaseID          string                                     `json:"database_id"`
	DatabaseName        string                                     `json:"database_name"`
	FreshUntil          time.Time                                  `json:"fresh_until"`
	NextRunAt           time.Time                                  `json:"next_run_at"`
	VerifyAfterDelivery bool                                       `json:"verify_after_delivery"`
	Forecast            ProjectEnvironmentBackupCompletionForecast `json:"forecast"`
}

type ProjectEnvironmentBackupAlertAction struct {
	Code        string                                 `json:"code"`
	CommandArgs []string                               `json:"command_args"`
	MCPTool     string                                 `json:"mcp_tool,omitempty"`
	MCPArgs     *ProjectEnvironmentBackupBatchPlanArgs `json:"mcp_args,omitempty"`
}

func (item ProjectEnvironmentBackupAlertItem) CheckFollowUp(org string) ProjectEnvironmentBackupAlertAction {
	return environmentBackupCoverageAction(org, item.Project, item.Environment, true)
}

func environmentBackupCoverageAction(org, project, environment string, policyEnabled bool) ProjectEnvironmentBackupAlertAction {
	if !policyEnabled {
		return ProjectEnvironmentBackupAlertAction{
			Code:        "inspect_environment_backup_policy",
			CommandArgs: append(backupRefreshCommand(org), "environment", "backup-policy", project, environment, "--json"),
		}
	}
	return ProjectEnvironmentBackupAlertAction{
		Code: "check_environment_backups", MCPTool: CheckEnvironmentPostgresBackupsTool,
		CommandArgs: append(backupRefreshCommand(org), "environment", "backup-check", project, environment, "--json"),
		MCPArgs:     &ProjectEnvironmentBackupBatchPlanArgs{Project: project, Environment: environment},
	}
}

func environmentBackupPagePath(resource string, opts ProjectEnvironmentBackupAlertListOptions) string {
	path := "/v1/projects/environments/" + resource
	q := url.Values{}
	if opts.Limit != 0 {
		q.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Cursor != "" {
		q.Set("cursor", opts.Cursor)
	}
	for _, id := range opts.EnvironmentIDs {
		q.Add("environment_id", id)
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return path
}

func (c *Client) ListProjectEnvironmentBackupAlerts(ctx context.Context, opts ProjectEnvironmentBackupAlertListOptions) (ProjectEnvironmentBackupAlertPage, error) {
	org := c.ProjectOrganization()
	var page ProjectEnvironmentBackupAlertPage
	if err := c.do(ctx, http.MethodGet, environmentBackupPagePath("backup-alerts", opts), nil, &page); err != nil {
		return ProjectEnvironmentBackupAlertPage{}, err
	}
	limit := opts.Limit
	if limit == 0 {
		limit = ProjectEnvironmentBackupAlertsDefaultLimit
	}
	if page.Items == nil || len(page.Items) > limit || len(page.NextCursor) > 256 || page.NextCursor != "" && page.NextCursor == opts.Cursor {
		return ProjectEnvironmentBackupAlertPage{}, ErrValidation("invalid environment backup alert page")
	}
	seen := make(map[string]bool, len(page.Items))
	for _, item := range page.Items {
		if seen[item.EnvironmentID] || len(opts.EnvironmentIDs) > 0 && !slices.Contains(opts.EnvironmentIDs, item.EnvironmentID) || !item.validFor(org) {
			return ProjectEnvironmentBackupAlertPage{}, ErrValidation("environment backup alert did not match the selected scope")
		}
		seen[item.EnvironmentID] = true
	}
	return page, nil
}

func (item ProjectEnvironmentBackupAlertItem) validFor(org string) bool {
	if !ValidProjectSlug(item.Project) || !ValidProjectEnvironmentSlug(item.Environment) ||
		!validEnvironmentBackupUUID(item.ProjectID) || !validEnvironmentBackupUUID(item.EnvironmentID) ||
		item.EvaluatedAt.IsZero() || item.FreshUntil.IsZero() || len(item.Workloads) == 0 ||
		item.Status != "warning" && item.Status != "expired" || (item.Status == "expired") != item.FreshUntil.Before(item.EvaluatedAt) {
		return false
	}
	if !validEnvironmentBackupWorkloads(item.Workloads) || !item.validCompletionForecasts(org) {
		return false
	}
	action, want := item.FollowUp, item.CheckFollowUp(org)
	if action.Code == "plan_at_risk_backup_refresh_batch" && item.Status == "warning" {
		want.Code, want.MCPTool = action.Code, PlanEnvironmentPostgresBackupRefreshTool
		want.MCPArgs.IncludeAtRisk = true
		want.CommandArgs = append(backupRefreshCommand(org), "environment", "backup-refresh", "plan", item.Project, item.Environment, "--include-at-risk", "--json")
	}
	return action.Code == want.Code && action.MCPTool == want.MCPTool &&
		slices.Equal(action.CommandArgs, want.CommandArgs) && action.MCPArgs != nil && *action.MCPArgs == *want.MCPArgs
}

func (item ProjectEnvironmentBackupAlertItem) validCompletionForecasts(org string) bool {
	if item.BackupCheckFollowUp != nil {
		if len(item.CompletionForecasts) == 0 || item.FollowUp.Code != "plan_at_risk_backup_refresh_batch" ||
			!reflect.DeepEqual(*item.BackupCheckFollowUp, item.CheckFollowUp(org)) {
			return false
		}
	} else if len(item.CompletionForecasts) > 0 && item.FollowUp.Code == "plan_at_risk_backup_refresh_batch" {
		return false
	}
	seen := make(map[string]bool, len(item.CompletionForecasts))
	for _, row := range item.CompletionForecasts {
		timing := ProjectEnvironmentBackupScheduleTiming{
			FreshUntil: &row.FreshUntil, NextRunAt: &row.NextRunAt, VerifyAfterDelivery: &row.VerifyAfterDelivery, CompletionForecast: &row.Forecast,
		}
		if seen[row.DatabaseID] || !validEnvironmentBackupUUID(row.DatabaseID) || !ValidManagedPostgresDatabaseName(row.DatabaseName) ||
			row.FreshUntil.Before(item.EvaluatedAt) || row.FreshUntil.Before(item.FreshUntil) || row.NextRunAt.IsZero() ||
			!timing.validCompletionForecast(item.EvaluatedAt) || !item.validCompletionForecastPreview(row, org) {
			return false
		}
		seen[row.DatabaseID] = true
	}
	return true
}

func (item ProjectEnvironmentBackupAlertItem) validCompletionForecastPreview(row ProjectEnvironmentBackupAlertForecast, org string) bool {
	action := row.Forecast.FollowUp
	if action == nil {
		return true
	}
	if row.Forecast.Status != "estimated" || row.Forecast.Reason == BackupCompletionBeforeExpiry {
		return false
	}
	database := ProjectEnvironmentBackupDatabase{BackupCheck: ManagedPostgresBackupCheck{DatabaseID: row.DatabaseID}}
	if app := action.MCPArgs["app"]; app != "" {
		if !slices.ContainsFunc(item.Workloads, func(workload ProjectEnvironmentBackupWorkload) bool {
			return workload.WorkloadSlug == app
		}) {
			return false
		}
		database.Bindings = []ProjectPromotionRecoveryBinding{{WorkloadSlug: app}}
	}
	report := ProjectEnvironmentBackupCheckResponse{ProjectSlug: item.Project, Environment: item.Environment}
	return reflect.DeepEqual(action, report.planBackupRefresh(database, org))
}

func validEnvironmentBackupWorkloads(workloads []ProjectEnvironmentBackupWorkload) bool {
	if workloads == nil {
		return false
	}
	seen := make(map[string]bool, len(workloads))
	for _, workload := range workloads {
		if workload.WorkloadSlug == "" || !validEnvironmentBackupUUID(workload.AppID) || seen[workload.AppID] {
			return false
		}
		seen[workload.AppID] = true
	}
	return true
}
