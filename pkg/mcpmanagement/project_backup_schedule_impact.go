package mcpmanagement

import (
	"context"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	projectBackupScheduleImpactTool          = "gregale_preview_project_postgres_backup_schedule"
	projectBackupScheduleRecommendationsTool = api.RecommendProjectPostgresBackupScheduleTool
	projectBackupScheduleChangePlanTool      = "gregale_plan_project_postgres_backup_schedule_change"
	projectBackupScheduleFirstRunTool        = "gregale_check_project_postgres_backup_schedule_first_run"
)

type projectBackupScheduleImpactArgs struct {
	Project    string `json:"project" jsonschema:"Project slug"`
	Database   string `json:"database" jsonschema:"Name or exact UUID of a database bound to a protected environment"`
	DailyAtUTC string `json:"daily_at_utc" jsonschema:"Proposed daily UTC start in HH:MM format"`
}

func (m *management) previewProjectPostgresBackupSchedule(ctx context.Context, args projectBackupScheduleImpactArgs) (any, error) {
	if !api.ValidProjectSlug(args.Project) {
		return nil, invalid("invalid_argument", "a project slug is required")
	}
	if _, err := api.ParseProjectEnvironmentBackupScheduleProposal(args.Database, args.DailyAtUTC); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	projectID, environmentIDs, err := m.projectBackupScheduleScope(ctx, args.Project)
	if err != nil {
		return nil, err
	}
	impact, err := m.client.PreviewProjectBackupScheduleImpact(ctx, args.Project, args.Database, args.DailyAtUTC, environmentIDs)
	if err != nil {
		return nil, err
	}
	if err := m.checkProjectBackupScheduleConsent(projectID, impact); err != nil {
		return nil, err
	}
	return impact, nil
}

func (m *management) recommendProjectPostgresBackupSchedule(ctx context.Context, args api.ProjectBackupScheduleRecommendationArgs) (any, error) {
	if !api.ValidProjectSlug(args.Project) {
		return nil, invalid("invalid_argument", "a project slug is required")
	}
	if _, err := api.ParseProjectBackupScheduleWindow(args.Database, args.WindowUTC, args.MinimumHeadroomSeconds); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	if err := api.ValidateProjectBackupScheduleImpactEnvironmentIDs(args.EnvironmentIDs); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	projectID, environmentIDs, err := m.projectBackupScheduleScope(ctx, args.Project)
	if err != nil {
		return nil, err
	}
	if len(args.EnvironmentIDs) != 0 {
		if !backupScheduleEnvironmentsAllowed(environmentIDs, args.EnvironmentIDs) {
			return nil, invalid("environment_access_denied", "schedule recommendations require consent for every selected environment")
		}
		environmentIDs = args.EnvironmentIDs
	}
	result, err := m.client.RecommendProjectBackupSchedule(ctx, args.Project, args.Database, args.WindowUTC, args.MinimumHeadroomSeconds, environmentIDs)
	if err != nil {
		return nil, err
	}
	if err := m.checkProjectBackupScheduleConsent(projectID, result.Impact); err != nil {
		return nil, err
	}
	return result, nil
}

type projectBackupScheduleChangePlanArgs struct {
	Project                string `json:"project" jsonschema:"Project slug"`
	Database               string `json:"database" jsonschema:"Name or exact UUID of a database used in a protected environment"`
	DailyAtUTC             string `json:"daily_at_utc" jsonschema:"Exact reviewed daily UTC start in HH:MM format"`
	MinimumHeadroomSeconds int64  `json:"minimum_headroom_seconds,omitempty" jsonschema:"Minimum whole seconds between latest completion and expiry (default 0)"`
}

func (m *management) planProjectPostgresBackupScheduleChange(ctx context.Context, args projectBackupScheduleChangePlanArgs) (any, error) {
	if !api.ValidProjectSlug(args.Project) {
		return nil, invalid("invalid_argument", "a project slug is required")
	}
	request := api.PlanProjectBackupScheduleChangeRequest{Database: args.Database, DailyAtUTC: args.DailyAtUTC, MinimumHeadroomSeconds: args.MinimumHeadroomSeconds}
	if _, err := request.Validate(); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	projectID, environmentIDs, err := m.projectBackupScheduleScope(ctx, args.Project)
	if err != nil {
		return nil, err
	}
	request.EnvironmentIDs = environmentIDs
	plan, err := m.client.PlanProjectBackupScheduleChange(ctx, args.Project, request)
	if err != nil {
		return nil, err
	}
	if err := m.checkProjectBackupScheduleConsent(projectID, plan.Impact); err != nil {
		return nil, err
	}
	if !m.appIDAllowed(plan.BucketAppID) {
		return nil, invalid("app_access_denied", "backup schedule review requires consent for the backup destination app")
	}
	return plan, nil
}

type projectBackupScheduleFirstRunArgs struct {
	Project  string `json:"project" jsonschema:"Project slug"`
	Database string `json:"database" jsonschema:"Database name or canonical UUID from the reviewed plan"`
	PlanID   string `json:"plan_id" jsonschema:"Exact reviewed schedule change plan UUID"`
}

func (m *management) checkProjectPostgresBackupScheduleFirstRun(ctx context.Context, args projectBackupScheduleFirstRunArgs) (any, error) {
	if !api.ValidProjectSlug(args.Project) {
		return nil, invalid("invalid_argument", "a project slug is required")
	}
	projectID, environmentIDs, err := m.projectBackupScheduleScope(ctx, args.Project)
	if err != nil {
		return nil, err
	}
	run, err := m.client.GetProjectBackupScheduleFirstRun(ctx, args.Project, args.PlanID, args.Database)
	if err != nil {
		return nil, err
	}
	if run.ProjectID != projectID {
		return nil, invalid("invalid_response", "project identity changed during the first backup status lookup")
	}
	if !backupScheduleEnvironmentsAllowed(environmentIDs, run.ReviewedEnvironmentIDs) {
		run.ReviewedEnvironmentIDs = nil
		run.Recovery, run.RecoveryNextStep = nil, nil
	}
	if action := run.FollowUp; action != nil && action.MCPArgs != nil &&
		!backupScheduleEnvironmentsAllowed(environmentIDs, action.MCPArgs.EnvironmentIDs) {
		run.FollowUp = nil
	}
	if action := run.FollowUp; action != nil && action.Code == "plan_backup_refresh" &&
		(!m.hasCapability(api.ScopeManagedPostgresManage) || !m.hasCapability(api.ScopeStorageManage)) {
		run.FollowUp = run.RecoveryFollowUp(m.client.ProjectOrganization(), false)
	}
	for _, row := range run.Environments {
		if !m.environmentBackupInventoryAllowed(run.Project, row.Environment, run.ProjectID, row.EnvironmentID, row.Workloads) {
			return nil, invalid("app_access_denied", "first backup status requires consent for every reviewed environment and its workloads")
		}
	}
	run.RecoveryNextStep = m.visibleBackupScheduleRecoveryNextStep(ctx, run.RecoveryNextStep)
	run.Recovery = m.visibleBackupScheduleRecoveryReceipt(run.Recovery)
	return run, nil
}

func backupScheduleEnvironmentsAllowed(consented, selected []string) bool {
	if consented == nil {
		return true
	}
	for _, id := range selected {
		if !slices.Contains(consented, id) {
			return false
		}
	}
	return true
}

func (m *management) projectBackupScheduleScope(ctx context.Context, projectSlug string) (string, []string, error) {
	if m.opts.AllowedApps != nil && m.opts.Environments == nil {
		return "", nil, invalid("environment_access_denied", "project backup schedule access requires named environment consent")
	}
	var environmentIDs []string
	var consentedProjectID string
	if consent := m.opts.Environments; consent != nil {
		for _, grant := range consent.Named {
			if grant.Project != projectSlug {
				continue
			}
			if grant.ProjectID == "" || consentedProjectID != "" && grant.ProjectID != consentedProjectID {
				return "", nil, invalid("environment_access_denied", "project consent is inconsistent; reconnect to review access")
			}
			consentedProjectID = grant.ProjectID
			environmentIDs = append(environmentIDs, grant.EnvironmentID)
		}
		if len(environmentIDs) == 0 {
			return "", nil, invalid("environment_access_denied", "no named environments in this project are in consent")
		}
		slices.Sort(environmentIDs)
		environmentIDs = slices.Compact(environmentIDs)
	}
	project, err := m.client.GetProject(ctx, projectSlug)
	if err != nil {
		return "", nil, err
	}
	if project.ID == "" || project.Slug != projectSlug {
		return "", nil, invalid("invalid_response", "API returned inconsistent project identity")
	}
	if consentedProjectID != "" && project.ID != consentedProjectID {
		return "", nil, invalid("environment_access_denied", "project identity changed; reconnect to review access")
	}
	return project.ID, environmentIDs, nil
}

func (m *management) checkProjectBackupScheduleConsent(projectID string, impact api.ProjectBackupScheduleImpact) error {
	if impact.ProjectID != projectID {
		return invalid("invalid_response", "project identity changed during the backup schedule preview")
	}
	for _, row := range impact.Environments {
		if !m.environmentBackupInventoryAllowed(impact.Project, row.Environment, impact.ProjectID, row.EnvironmentID, row.Workloads) {
			return invalid("app_access_denied", "project backup schedule impact requires consent for the affected environment workloads")
		}
	}
	return nil
}
