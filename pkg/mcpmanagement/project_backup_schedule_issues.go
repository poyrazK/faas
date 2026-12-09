package mcpmanagement

import (
	"context"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

const projectBackupScheduleIssuesTool = "gregale_list_project_postgres_backup_schedule_issues"

type projectBackupScheduleIssuesArgs struct {
	Project         string `json:"project" jsonschema:"Project slug"`
	Limit           *int   `json:"limit,omitempty" jsonschema:"Schedule candidates per page from 1 to 20, default 10"`
	Cursor          string `json:"cursor,omitempty" jsonschema:"Opaque next_cursor from a previous issues page for this project"`
	Diagnose        bool   `json:"diagnose,omitempty" jsonschema:"Include pinned pending diagnostics and terminal follow-ups for this page"`
	PromotionPlanID string `json:"promotion_plan_id,omitempty" jsonschema:"Original MCP promotion plan refused by the backup gate. Diagnose issues for its exact destination and recorded blocking databases."`
}

type promotionBackupScheduleIssuesPage struct {
	api.ProjectBackupScheduleIssuePage
	PromotionRecovery promotionBackupScheduleRecovery `json:"promotion_recovery"`
}

type promotionBackupScheduleRecovery struct {
	PlanID        string                        `json:"promotion_plan_id"`
	Environment   string                        `json:"environment"`
	EnvironmentID string                        `json:"environment_id"`
	NextSteps     []promotionBackupScheduleStep `json:"next_steps"`
	Fallback      Recovery                      `json:"fallback"`
}

type promotionBackupScheduleStep struct {
	DatabaseID string   `json:"database_id"`
	Code       string   `json:"code"`
	Recovery   Recovery `json:"recovery"`
}

func (m *management) listProjectPostgresBackupScheduleIssues(ctx context.Context, args projectBackupScheduleIssuesArgs) (any, error) {
	if !api.ValidProjectSlug(args.Project) {
		return nil, invalid("invalid_argument", "a project slug is required")
	}
	options := api.ProjectBackupSchedulePageOptions{Cursor: args.Cursor, Diagnose: args.Diagnose}
	if args.Limit != nil {
		options.Limit = *args.Limit
		if options.Limit < 1 || options.Limit > api.ProjectBackupScheduleHistoryMaxLimit {
			return nil, invalid("invalid_argument", "backup schedule issues limit must be between 1 and 20")
		}
	}
	projectID, environmentIDs, err := m.projectBackupScheduleScope(ctx, args.Project)
	if err != nil {
		return nil, err
	}
	var plan environmentPlan
	if args.PromotionPlanID != "" {
		plan, err = m.scheduleIssuePromotionPlan(ctx, args.PromotionPlanID, args.Project, projectID)
		if err != nil {
			return nil, err
		}
		options.Diagnose = true
	}
	page := api.ProjectBackupScheduleIssuePage{
		Project: args.Project, ProjectID: projectID, Items: []api.ProjectBackupScheduleHistoryItem{},
	}
	if plan.ID == "" || len(plan.backupBlockerIDs) != 0 {
		page, err = m.client.ListProjectBackupScheduleIssues(ctx, args.Project, options)
		if err != nil {
			return nil, err
		}
		if page.ProjectID != projectID {
			return nil, invalid("invalid_response", "project identity changed during the backup schedule issues lookup")
		}
	}
	if plan.ID != "" {
		page.Items = slices.DeleteFunc(page.Items, func(item api.ProjectBackupScheduleHistoryItem) bool {
			return !slices.Contains(plan.backupBlockerIDs, item.DatabaseID) ||
				!slices.ContainsFunc(item.Environments, func(row api.ProjectBackupScheduleHistoryEnvironment) bool {
					return row.Environment == plan.Environment && row.EnvironmentID == plan.EnvironmentID
				})
		})
	}
	visible := m.visibleBackupScheduleItems(page.Project, projectID, environmentIDs, page.Items)
	page.CoverageComplete = page.CoverageComplete && len(visible) == len(page.Items)
	page.Items = visible
	if options.Diagnose {
		canPlan := m.hasCapability(api.ScopeManagedPostgresManage) && m.hasCapability(api.ScopeStorageManage)
		for i := range page.Items {
			item := &page.Items[i]
			item.RecoveryNextStep = m.visibleBackupScheduleRecoveryNextStep(ctx, item.RecoveryNextStep)
			if !canPlan && item.FollowUp != nil && item.FollowUp.Code == "plan_backup_refresh" {
				item.FollowUp = item.IssueDiagnosticRun(page.Project).RecoveryFollowUp(m.client.ProjectOrganization(), false)
			}
		}
	}
	if plan.ID != "" {
		return m.promotionBackupScheduleRecoveryPage(ctx, plan, page), nil
	}
	return page, nil
}

func (m *management) scheduleIssuePromotionPlan(ctx context.Context, id, project, projectID string) (environmentPlan, error) {
	plan, err := m.loadPromotionBackupHandoffPlan(ctx, id, project, projectID)
	if err != nil {
		return environmentPlan{}, err
	}
	target, err := m.environmentPlanTarget(ctx, &plan)
	if err != nil {
		return environmentPlan{}, err
	}
	handoff, err := promotionBackupHandoffPreflight(plan, target.PromotionBackupPolicy)
	if err != nil {
		return environmentPlan{}, err
	}
	switch handoff.Code {
	case "plan_expired":
		return environmentPlan{}, invalid("plan_expired", "the original promotion plan expired; review a new promotion plan")
	case "backup_policy_changed":
		return environmentPlan{}, invalid("plan_stale", "the destination backup policy changed; review a new promotion plan")
	}
	return plan, nil
}

func (m *management) promotionBackupScheduleRecoveryPage(ctx context.Context, plan environmentPlan, page api.ProjectBackupScheduleIssuePage) promotionBackupScheduleIssuesPage {
	fallback := m.recoveryTool(Recovery{Action: "inspect"}, environmentBackupCheckTool,
		map[string]any{"project": plan.Project, "environment": plan.Environment})
	recovery := promotionBackupScheduleRecovery{
		PlanID: plan.ID, Environment: plan.Environment, EnvironmentID: plan.EnvironmentID,
		NextSteps: []promotionBackupScheduleStep{}, Fallback: m.selectedRecovery(ctx, fallback),
	}
	for _, item := range page.Items {
		step := item.RecoveryNextStep
		if step == nil || step.MCPTool == "" || step.MCPArgs == nil {
			continue
		}
		args := map[string]any{"project": step.MCPArgs.Project, "plan_id": step.MCPArgs.PlanID, "database": step.MCPArgs.Database}
		if step.MCPTool == projectBackupScheduleRecoveryStatusTool {
			args["promotion_plan_id"] = plan.ID
		}
		recovery.NextSteps = append(recovery.NextSteps, promotionBackupScheduleStep{
			DatabaseID: item.DatabaseID, Code: step.Code,
			Recovery: Recovery{Action: "inspect", Tool: step.MCPTool, Arguments: args},
		})
	}
	return promotionBackupScheduleIssuesPage{ProjectBackupScheduleIssuePage: page, PromotionRecovery: recovery}
}
