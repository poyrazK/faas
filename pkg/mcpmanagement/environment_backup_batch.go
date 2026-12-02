package mcpmanagement

import (
	"context"
	"errors"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	planEnvironmentBackupBatchTool  = api.PlanEnvironmentPostgresBackupRefreshTool
	applyEnvironmentBackupBatchTool = "gregale_apply_environment_postgres_backup_refresh"
	getEnvironmentBackupBatchTool   = "gregale_get_environment_postgres_backup_refresh"
)

type environmentBackupBatchTargetArgs = api.ProjectEnvironmentBackupBatchPlanArgs

type environmentBackupBatchStatusArgs struct {
	environmentBackupBatchTargetArgs
	BatchID string `json:"batch_id" jsonschema:"Exact UUID returned by the batch plan"`
}

type environmentBackupBatchGetArgs struct {
	environmentBackupBatchStatusArgs
	PromotionPlanID string `json:"promotion_plan_id,omitempty" jsonschema:"Original promotion plan ID previously refused by the destination backup policy"`
}

type environmentBackupBatchApplyArgs struct {
	environmentBackupBatchStatusArgs
	PlanDigest string `json:"plan_digest" jsonschema:"Exact digest returned by the reviewed batch plan"`
}

func registerEnvironmentBackupBatch(s *mcp.Server, m *management) {
	if !m.hasCapability(api.ScopeManagedPostgresRead) || !m.hasCapability(api.ScopeManagedPostgresManage) || !m.hasCapability(api.ScopeStorageManage) {
		return
	}
	register(s, m, planEnvironmentBackupBatchTool, "Review the saved backup policy and exact database and private bucket targets for a consented destination. Each database appears once. Returns the reviewed batch ID and digest for the human approval flow.", m.planEnvironmentBackupBatch)
	register(s, m, getEnvironmentBackupBatchTool, "Read an admitted backup refresh batch, its original plan, child status, and current backup policy verdict when finished. Poll this tool while the batch runs in the background. Repeat the original apply only for older batches in awaiting_resume. Pass promotion_plan_id to read the retry handoff for a promotion refused by the backup policy.", m.getEnvironmentBackupBatch)
	if m.opts.AllowWrites && m.remote() {
		registerTool(s, m, applyEnvironmentBackupBatchTool, "Request human approval or submit the approved batch by its original ID and digest. Repeat the exact inputs after approval. Use the status tool to monitor background execution. Requires a writable consented environment.", false, m.applyEnvironmentBackupBatch)
	}
}

func (m *management) planEnvironmentBackupBatch(ctx context.Context, args environmentBackupBatchTargetArgs) (any, error) {
	project, env, err := m.environmentAccess(ctx, args.Project, args.Environment, false, false)
	if err != nil {
		return nil, err
	}
	plan, err := m.client.PlanProjectEnvironmentBackupBatch(ctx, m.client.ProjectOrganization(), args.Project, args.Environment)
	if err != nil {
		return nil, err
	}
	if err := m.environmentBackupBatchConsent(ctx, plan, args, project.ID, env.ID); err != nil {
		return nil, err
	}
	return plan, nil
}

func (m *management) getEnvironmentBackupBatch(ctx context.Context, args environmentBackupBatchGetArgs) (any, error) {
	project, env, err := m.environmentAccess(ctx, args.Project, args.Environment, false, false)
	if err != nil {
		return nil, err
	}
	batch, err := m.client.GetProjectEnvironmentBackupBatch(ctx, m.client.ProjectOrganization(), args.Project, args.Environment, args.BatchID)
	if err != nil {
		return nil, err
	}
	batch, err = m.environmentBackupBatchResult(ctx, batch, args.environmentBackupBatchTargetArgs, project.ID, env.ID)
	if err != nil || args.PromotionPlanID == "" {
		return batch, err
	}
	return m.promotionBackupBatchHandoff(ctx, args, batch, env.PromotionBackupPolicy)
}

func (m *management) applyEnvironmentBackupBatch(ctx context.Context, args environmentBackupBatchApplyArgs) (any, error) {
	if !m.opts.AllowWrites || !m.remote() || !m.hasCapability(api.ScopeManagedPostgresRead) ||
		!m.hasCapability(api.ScopeManagedPostgresManage) || !m.hasCapability(api.ScopeStorageManage) {
		return nil, invalid("write_access_denied", "backup refresh batches require a writable hosted connection with PostgreSQL and storage management")
	}
	project, env, err := m.environmentAccess(ctx, args.Project, args.Environment, true, false)
	if err != nil {
		return nil, err
	}
	org := m.client.ProjectOrganization()
	status, err := m.client.GetProjectEnvironmentBackupBatch(ctx, org, args.Project, args.Environment, args.BatchID)
	plan := status.Plan
	if err != nil {
		var problem *api.APIError
		if !errors.As(err, &problem) || problem.Problem.Status != http.StatusNotFound {
			return nil, err
		}
		plan, err = m.client.PlanProjectEnvironmentBackupBatch(ctx, org, args.Project, args.Environment)
		if err != nil {
			return nil, err
		}
	}
	if err := m.environmentBackupBatchConsent(ctx, plan, args.environmentBackupBatchTargetArgs, project.ID, env.ID); err != nil {
		return nil, err
	}
	if plan.PlanDigest != args.PlanDigest {
		return nil, invalid(api.CodePostgresBackupRefreshPlanChanged, "the original plan digest must match the approved batch")
	}
	if !status.Done() {
		check, err := m.client.GetProjectEnvironmentBackupCheck(ctx, args.Project, args.Environment, 0)
		if err != nil {
			return nil, err
		}
		check, err = m.environmentBackupConsent(ctx, check, environmentBackupCheckArgs{Project: args.Project, Environment: args.Environment}, project.ID, env.ID)
		if err != nil {
			return nil, err
		}
		if !check.InventoryComplete {
			return nil, invalid("environment_access_denied", "the complete destination backup inventory must be within consent before applying")
		}
	}
	batch, err := m.client.AdvanceProjectEnvironmentBackupBatch(ctx, org, args.Project, args.Environment, args.BatchID, args.PlanDigest)
	if err != nil {
		return nil, err
	}
	return m.environmentBackupBatchResult(ctx, batch, args.environmentBackupBatchTargetArgs, project.ID, env.ID)
}

func (m *management) environmentBackupBatchConsent(ctx context.Context, plan api.ProjectEnvironmentBackupBatchPlan, args environmentBackupBatchTargetArgs, projectID, envID string) error {
	report, err := m.environmentBackupConsent(ctx, api.ProjectEnvironmentBackupCheckResponse{
		ProjectID: plan.ProjectID, EnvironmentID: plan.EnvironmentID, Workloads: plan.Workloads, InventoryComplete: true,
	}, environmentBackupCheckArgs{Project: args.Project, Environment: args.Environment}, projectID, envID)
	if err != nil {
		return err
	}
	if !report.InventoryComplete {
		return invalid("environment_access_denied", "the complete backup refresh batch must be within destination consent")
	}
	for _, item := range plan.Databases {
		if item.Plan != nil && !m.appIDAllowed(item.Plan.BucketAppID) {
			return invalid("app_access_denied", "a planned private backup destination is outside consent")
		}
	}
	return nil
}

func (m *management) environmentBackupBatchResult(ctx context.Context, batch api.ProjectEnvironmentBackupBatch, args environmentBackupBatchTargetArgs, projectID, envID string) (api.ProjectEnvironmentBackupBatch, error) {
	if err := m.environmentBackupBatchConsent(ctx, batch.Plan, args, projectID, envID); err != nil {
		return api.ProjectEnvironmentBackupBatch{}, err
	}
	if batch.Check != nil {
		check, err := m.environmentBackupConsent(ctx, *batch.Check, environmentBackupCheckArgs{Project: args.Project, Environment: args.Environment}, projectID, envID)
		if err != nil {
			return api.ProjectEnvironmentBackupBatch{}, err
		}
		batch.Check = &check
	}
	return batch, nil
}
