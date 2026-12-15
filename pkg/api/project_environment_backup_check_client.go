package api

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"time"
)

// GetProjectEnvironmentBackupCheck evaluates the destination's saved backup
// policy. A positive maxAge selects an explicit age for this read.
func (c *Client) GetProjectEnvironmentBackupCheck(ctx context.Context, project, environment string, maxAge time.Duration) (ProjectEnvironmentBackupCheckResponse, error) {
	return c.getProjectEnvironmentBackupCheck(ctx, "/v1/projects", c.ProjectOrganization(), project, environment, maxAge, nil)
}

// GetOrgProjectEnvironmentBackupCheck addresses the named organization.
func (c *Client) GetOrgProjectEnvironmentBackupCheck(ctx context.Context, organization, project, environment string, maxAge time.Duration) (ProjectEnvironmentBackupCheckResponse, error) {
	return c.getProjectEnvironmentBackupCheck(ctx, orgProjectPath(organization), organization, project, environment, maxAge, nil)
}

// GetProjectEnvironmentBackupCheckForRefresh reads the exact refresh and
// reevaluates current destination evidence in one snapshot. A zero maxAge
// uses the saved promotion policy.
func (c *Client) GetProjectEnvironmentBackupCheckForRefresh(ctx context.Context, project, environment string, maxAge time.Duration, ref ProjectEnvironmentBackupRefreshRef) (ProjectEnvironmentBackupCheckResponse, error) {
	if !validEnvironmentBackupUUID(ref.DatabaseID) || !validEnvironmentBackupUUID(ref.OperationID) {
		return ProjectEnvironmentBackupCheckResponse{}, ErrValidation("database_id and refresh_id must both be canonical UUIDs")
	}
	return c.getProjectEnvironmentBackupCheck(ctx, "/v1/projects", c.ProjectOrganization(), project, environment, maxAge, &ref)
}

func (c *Client) getProjectEnvironmentBackupCheck(ctx context.Context, prefix, organization, project, environment string, maxAge time.Duration, ref *ProjectEnvironmentBackupRefreshRef) (ProjectEnvironmentBackupCheckResponse, error) {
	var out ProjectEnvironmentBackupCheckResponse
	if maxAge < 0 {
		return out, ErrValidation("max_age must be a positive duration")
	}
	path := prefix + "/" + url.PathEscape(project) + "/environments/" + url.PathEscape(environment) + "/backup-check"
	query := url.Values{}
	if maxAge > 0 {
		query.Set("max_age", maxAge.String())
	}
	if ref != nil {
		query.Set("database_id", ref.DatabaseID)
		query.Set("refresh_id", ref.OperationID)
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return out, err
	}
	if !out.validFor(project, environment, organization, maxAge, ref) {
		return ProjectEnvironmentBackupCheckResponse{}, ErrValidation("environment backup check response did not match the requested scope or backup evidence")
	}
	return out, nil
}

func (r ProjectEnvironmentBackupCheckResponse) validFor(project, environment, organization string, maxAge time.Duration, ref *ProjectEnvironmentBackupRefreshRef) bool {
	if r.ProjectSlug != project || r.Environment != environment || r.ProjectID == "" || r.EnvironmentID == "" ||
		r.EvaluatedAt.IsZero() || r.Code == "" || r.Workloads == nil || r.Databases == nil {
		return false
	}
	if maxAge == 0 {
		if r.MaxAgeSource != "policy" || r.Policy == nil || r.Policy.Revision <= 0 ||
			r.Policy.MaxAgeSeconds <= 0 || !ValidPromotionBackupMaxAgeSeconds(r.Policy.MaxAgeSeconds) {
			return false
		}
		maxAge = time.Duration(r.Policy.MaxAgeSeconds) * time.Second
	} else if r.MaxAgeSource != "explicit" {
		return false
	}
	if r.MaxAgeSeconds != maxAge.Seconds() {
		return false
	}
	if !r.validFreshnessDeadline(maxAge) || !r.validBackupNextSteps() {
		return false
	}
	if !r.InventoryComplete {
		return r.Status == "incomplete" && len(r.Databases) == 0 && len(r.Workloads) == 0 &&
			r.ActiveAlert == nil && r.BatchFollowUp == nil && r.ProactiveBatchFollowUp == nil
	}
	workloads := make(map[string]string, len(r.Workloads))
	for _, workload := range r.Workloads {
		if workload.AppID == "" || workload.WorkloadSlug == "" || workloads[workload.AppID] != "" {
			return false
		}
		workloads[workload.AppID] = workload.WorkloadSlug
	}
	expectedStatus := "not_applicable"
	if len(r.Databases) > 0 {
		expectedStatus = "ready"
	}
	var warnBefore time.Duration
	if alert := r.ActiveAlert; r.MaxAgeSource == "policy" && alert != nil &&
		alert.WarnBeforeSeconds > 0 && alert.WarnBeforeSeconds < r.Policy.MaxAgeSeconds {
		warnBefore = time.Duration(alert.WarnBeforeSeconds) * time.Second
	}
	databases := make(map[string]bool, len(r.Databases))
	for _, row := range r.Databases {
		check := row.BackupCheck
		if check.DatabaseID == "" || databases[check.DatabaseID] || len(row.Bindings) == 0 ||
			row.DeliveryErrorCode != "" && !IsProjectBackupDeliveryFailureCode(row.DeliveryErrorCode) ||
			!check.validFor(check.DatabaseID, organization, maxAge) {
			return false
		}
		if row.Refresh != nil && (!row.Refresh.valid() ||
			row.Refresh.Done() && (ref == nil || ref.DatabaseID != check.DatabaseID || ref.OperationID != row.Refresh.OperationID)) {
			return false
		}
		if row.RefreshPlanAvailable && (check.Status != "stale" || row.DeliveryErrorCode != "" || row.Refresh != nil && !row.Refresh.Done()) {
			return false
		}
		if row.ScheduleTiming != nil && (r.MaxAgeSource != "policy" || !check.EvaluatedAt.Equal(r.EvaluatedAt) ||
			!row.validBackupScheduleTiming(maxAge, warnBefore, ref) || !r.validScheduleTimingFollowUp(row, organization)) {
			return false
		}
		databases[check.DatabaseID] = true
		for _, binding := range row.Bindings {
			if binding.BindingID == "" || binding.WorkloadSlug == "" || workloads[binding.AppID] != binding.WorkloadSlug {
				return false
			}
		}
		if !check.Passed {
			expectedStatus = "blocked"
		}
	}
	if ref != nil {
		refresh := r.RefreshStatus(ref.DatabaseID)
		if refresh == nil || refresh.OperationID != ref.OperationID {
			return false
		}
	}
	return r.Status == expectedStatus && r.validBackupExpiryAlert(organization) &&
		r.validBatchFollowUp(organization) && r.validProactiveBatchFollowUp(organization)
}

func (r ProjectEnvironmentBackupCheckResponse) validScheduleTimingFollowUp(row ProjectEnvironmentBackupDatabase, organization string) bool {
	action := row.ScheduleTiming.FollowUp
	var forecastAction *ProjectEnvironmentBackupFollowUp
	if f := row.ScheduleTiming.CompletionForecast; f != nil {
		forecastAction = f.FollowUp
	}
	if action == nil && forecastAction == nil {
		return true
	}
	scopeAction := row.BackupCheck.Action
	if alert := r.ActiveAlert; scopeAction == nil && alert != nil && len(alert.Databases) > 0 {
		scopeAction = alert.Databases[0].Action
	}
	org, ok := backupReadActionOrganization(scopeAction, organization)
	return ok && (action == nil || reflect.DeepEqual(action, r.BackupScheduleFollowUp(row, org, true))) &&
		(forecastAction == nil || reflect.DeepEqual(forecastAction, r.BackupCompletionFollowUp(row, org, true)))
}

func (r ProjectEnvironmentBackupCheckResponse) validBatchFollowUp(organization string) bool {
	if r.BatchFollowUp == nil {
		return true
	}
	for _, row := range r.Databases {
		if row.RefreshPlanAvailable {
			org, ok := backupReadActionOrganization(row.BackupCheck.Action, organization)
			return ok && reflect.DeepEqual(r.BatchFollowUp, r.BackupBatchPlanningAction(org))
		}
	}
	return false
}

func (r ProjectEnvironmentBackupCheckResponse) validProactiveBatchFollowUp(organization string) bool {
	if r.ProactiveBatchFollowUp == nil {
		return true
	}
	if r.ActiveAlert == nil || len(r.ActiveAlert.Databases) == 0 {
		return false
	}
	org, ok := backupReadActionOrganization(r.ActiveAlert.Databases[0].Action, organization)
	return ok && reflect.DeepEqual(r.ProactiveBatchFollowUp, r.ProactiveBackupBatchPlanningAction(org))
}

func (r ProjectEnvironmentBackupCheckResponse) validBackupNextSteps() bool {
	if r.NextSteps == nil {
		return true
	}
	expected := r.BackupNextSteps()
	if len(r.NextSteps) != len(expected) {
		return false
	}
	for i, step := range r.NextSteps {
		// Older servers omit the additive follow-up.
		if step.FollowUp == nil {
			expected[i].FollowUp = nil
		}
		if !reflect.DeepEqual(step, expected[i]) {
			return false
		}
	}
	return true
}

func (r ProjectEnvironmentBackupCheckResponse) validFreshnessDeadline(maxAge time.Duration) bool {
	if r.FreshUntil == nil && r.SecondsRemaining == nil && r.FirstExpiringDatabaseID == "" {
		return true
	}
	if r.FreshUntil == nil || r.SecondsRemaining == nil || r.FirstExpiringDatabaseID == "" {
		return false
	}
	deadline, databaseID := r.FreshnessDeadline(maxAge)
	return !deadline.IsZero() && deadline.Equal(*r.FreshUntil) && databaseID == r.FirstExpiringDatabaseID &&
		*r.SecondsRemaining >= 0 && *r.SecondsRemaining == deadline.Sub(r.EvaluatedAt).Seconds()
}

func (r ProjectEnvironmentBackupCheckResponse) validBackupExpiryAlert(organization string) bool {
	alert := r.ActiveAlert
	if alert == nil {
		return true
	}
	if len(alert.Databases) == 0 || alert.Databases[0].Action == nil {
		return false
	}
	org, ok := backupReadActionOrganization(alert.Databases[0].Action, organization)
	if !ok {
		return false
	}
	expected := r.BackupExpiryAlert(alert.WarnBeforeSeconds, org)
	if expected != nil && alert.FollowUp == nil {
		// Accept older servers that omit the additive alert follow-up.
		expected.FollowUp = nil
	}
	return reflect.DeepEqual(alert, expected)
}
