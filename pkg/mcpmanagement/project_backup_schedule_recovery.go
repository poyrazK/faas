package mcpmanagement

import (
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	projectBackupScheduleRecoveryTool       = api.PreviewProjectBackupScheduleRecoveryTool
	projectBackupScheduleRecoveryStatusTool = api.GetProjectBackupScheduleRecoveryTool
)

func (m *management) previewProjectPostgresBackupScheduleRecovery(ctx context.Context, args projectBackupScheduleFirstRunArgs) (any, error) {
	if !api.ValidProjectSlug(args.Project) {
		return nil, invalid("invalid_argument", "a project slug is required")
	}
	projectID, environmentIDs, err := m.projectBackupScheduleScope(ctx, args.Project)
	if err != nil {
		return nil, err
	}
	preview, err := m.client.PreviewProjectBackupScheduleRecovery(ctx, args.Project, args.PlanID, args.Database)
	if err != nil {
		return nil, err
	}
	if err := m.checkBackupScheduleRecoveryConsent(projectID, environmentIDs, preview.ProjectBackupScheduleRecoveryScope); err != nil {
		return nil, err
	}
	if preview.RefreshPlan != nil && !m.appIDAllowed(preview.RefreshPlan.BucketAppID) {
		return nil, invalid("app_access_denied", "the recovery preview requires consent for the backup destination app")
	}
	return preview, nil
}

type projectBackupScheduleRecoveryStatusArgs struct {
	projectBackupScheduleFirstRunArgs
	CheckPromotion         bool   `json:"check_promotion,omitempty" jsonschema:"Recheck the current saved backup policies for the reviewed environments"`
	PromotionPlanID        string `json:"promotion_plan_id,omitempty" jsonschema:"Original MCP promotion plan refused by the destination backup gate. Recheck current backup evidence and return retry guidance for that plan."`
	PromotionEnvironmentID string `json:"promotion_environment_id,omitempty" jsonschema:"Exact destination environment UUID saved with the original promotion plan. Requires promotion_plan_id and rejects a plan for another destination."`
}

type backupScheduleRecoveryWithHandoff struct {
	api.ProjectBackupScheduleRecoveryStatus
	PromotionHandoff environmentPromotionBackupHandoff `json:"promotion_handoff"`
}

func (m *management) getProjectPostgresBackupScheduleRecovery(ctx context.Context, args projectBackupScheduleRecoveryStatusArgs) (any, error) {
	if !api.ValidProjectSlug(args.Project) {
		return nil, invalid("invalid_argument", "a project slug is required")
	}
	if args.PromotionEnvironmentID != "" && args.PromotionPlanID == "" {
		return nil, invalid("invalid_argument", "promotion_environment_id requires promotion_plan_id")
	}
	projectID, environmentIDs, err := m.projectBackupScheduleScope(ctx, args.Project)
	if err != nil {
		return nil, err
	}
	status, err := m.client.GetProjectBackupScheduleRecoveryStatusWithOptions(ctx, args.Project, args.PlanID, args.Database,
		api.ProjectBackupScheduleRecoveryStatusOptions{CheckPromotion: args.CheckPromotion || args.PromotionPlanID != ""})
	if err != nil {
		return nil, err
	}
	if err := m.checkBackupScheduleRecoveryConsent(projectID, environmentIDs, status.ProjectBackupScheduleRecoveryScope); err != nil {
		return nil, err
	}
	status.Recovery = *m.visibleBackupScheduleRecoveryReceipt(&status.Recovery)
	if recheck := status.PromotionRecheck; recheck != nil {
		for i := range recheck.Environments {
			row := &recheck.Environments[i]
			if check := row.BackupCheck; check != nil &&
				!m.environmentBackupInventoryAllowed(status.Project, row.Environment, status.ProjectID, row.EnvironmentID, check.Workloads) {
				row.Status, row.ReasonCode = api.BackupSchedulePromotionIncomplete, api.BackupSchedulePromotionConsentIncomplete
				row.BackupCheck, row.ReviewedDatabaseBound = nil, nil
			}
		}
		recheck.Status = recheck.Verdict()
	}
	if args.PromotionPlanID == "" {
		return status, nil
	}
	handoff, err := m.promotionBackupScheduleRecoveryHandoff(ctx, args.PromotionPlanID, args.PromotionEnvironmentID, status)
	if err != nil {
		return nil, err
	}
	handoff.EnvironmentID = args.PromotionEnvironmentID
	return backupScheduleRecoveryWithHandoff{ProjectBackupScheduleRecoveryStatus: status, PromotionHandoff: handoff}, nil
}

func (m *management) visibleBackupScheduleRecoveryReceipt(receipt *api.BackupScheduleRecoveryReceipt) *api.BackupScheduleRecoveryReceipt {
	if receipt == nil || receipt.WebhookDelivery == nil || m.appIDAllowed(receipt.WebhookDelivery.AppID) {
		return receipt
	}
	visible := *receipt
	visible.WebhookDelivery = nil
	return &visible
}

func (m *management) promotionBackupScheduleRecoveryHandoff(ctx context.Context, promotionPlanID, promotionEnvironmentID string, status api.ProjectBackupScheduleRecoveryStatus) (environmentPromotionBackupHandoff, error) {
	plan, err := m.loadPromotionBackupHandoffPlan(ctx, promotionPlanID, status.Project, status.ProjectID)
	if err != nil {
		return environmentPromotionBackupHandoff{}, err
	}
	if promotionEnvironmentID != "" && promotionEnvironmentID != plan.EnvironmentID {
		return environmentPromotionBackupHandoff{}, invalid("promotion_destination_mismatch", "the original promotion plan targets a different environment")
	}
	// The API client validated these rows against the reviewed schedule scope.
	rows := status.PromotionRecheck.Environments
	destination := slices.IndexFunc(rows, func(row api.BackupSchedulePromotionEnvironmentCheck) bool {
		return row.Environment == plan.Environment && row.EnvironmentID == plan.EnvironmentID
	})
	if destination < 0 {
		return environmentPromotionBackupHandoff{}, invalid("invalid_plan", "the promotion destination was not reviewed by this schedule plan")
	}
	target, err := m.environmentPlanTarget(ctx, &plan)
	if err != nil {
		return environmentPromotionBackupHandoff{}, err
	}
	handoff, err := promotionBackupHandoffPreflight(plan, target.PromotionBackupPolicy)
	if err != nil || handoff.Action != "" {
		return handoff, err
	}

	wait := environmentPromotionBackupHandoff{PlanID: plan.ID, Action: "wait"}
	switch status.Recovery.Status {
	case api.BackupScheduleRecoveryNotStarted:
		wait.Code = "backup_schedule_recovery_not_started"
		return wait, nil
	case api.BackupScheduleRecoveryFailed:
		wait.Code = "backup_schedule_recovery_failed"
		return wait, nil
	case api.BackupScheduleRecoveryInProgress:
		wait.Code = "backup_schedule_recovery_in_progress"
	case api.BackupScheduleRecoveryVerified:
	default:
		return handoff, invalid("invalid_response", "unexpected linked backup recovery status")
	}
	wait.Tool = projectBackupScheduleRecoveryStatusTool
	wait.Arguments = map[string]any{
		"project": status.Project, "plan_id": status.PlanID,
		"database": status.DatabaseID, "promotion_plan_id": plan.ID,
	}
	if promotionEnvironmentID != "" {
		wait.Arguments["promotion_environment_id"] = promotionEnvironmentID
	}
	row := rows[destination]
	if wait.Code != "" {
		if row.Status == api.BackupSchedulePromotionIncomplete && row.ReasonCode != api.BackupSchedulePromotionCheckUnavailable {
			wait.Code = row.ReasonCode
			return wait, nil
		}
		return wait.withPolling(plan, time.Now(), 10), nil
	}
	if row.BackupCheck == nil {
		wait.Code = row.ReasonCode
		return wait, nil
	}
	return m.reviewPromotionBackupRetry(ctx, plan, row.BackupCheck, "", wait)
}

func (m *management) checkBackupScheduleRecoveryConsent(projectID string, environmentIDs []string, scope api.ProjectBackupScheduleRecoveryScope) error {
	if scope.ProjectID != projectID {
		return invalid("invalid_response", "project identity changed during the recovery lookup")
	}
	if !backupScheduleEnvironmentsAllowed(environmentIDs, scope.ReviewedEnvironmentIDs) {
		return invalid("environment_access_denied", "schedule recovery requires consent for every reviewed environment")
	}
	for _, row := range scope.Environments {
		if !m.environmentBackupInventoryAllowed(scope.Project, row.Environment, scope.ProjectID, row.EnvironmentID, row.Workloads) {
			return invalid("app_access_denied", "schedule recovery requires consent for every reviewed environment and its workloads")
		}
	}
	return nil
}

func (m *management) visibleBackupScheduleRecoveryNextStep(ctx context.Context, step *api.BackupScheduleRecoveryNextStep) *api.BackupScheduleRecoveryNextStep {
	if step == nil {
		return nil
	}
	if step.Code == api.BackupScheduleRecoveryPreviewStep &&
		(!m.hasCapability(api.ScopeManagedPostgresManage) || !m.hasCapability(api.ScopeStorageManage)) {
		return nil
	}
	if m.toolNames[step.MCPTool] && m.toolListedForContext(ctx, step.MCPTool) {
		return step
	}
	visible := *step
	visible.MCPTool, visible.MCPArgs = "", nil
	return &visible
}
