package mcpmanagement

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const applyEnvironmentPromotionTool = "gregale_apply_environment_promotion"

type environmentPromotionBackupHandoff struct {
	PlanID     string         `json:"plan_id"`
	Action     string         `json:"action"`
	Code       string         `json:"code"`
	Tool       string         `json:"tool,omitempty"`
	Arguments  map[string]any `json:"arguments,omitempty"`
	FreshUntil *time.Time     `json:"fresh_until,omitempty"`
	RetryUntil *time.Time     `json:"retry_until,omitempty"`
}

type environmentBackupBatchWithHandoff struct {
	api.ProjectEnvironmentBackupBatch
	PromotionHandoff environmentPromotionBackupHandoff `json:"promotion_handoff"`
}

func (m *management) promotionBackupBatchHandoff(ctx context.Context, args environmentBackupBatchGetArgs, batch api.ProjectEnvironmentBackupBatch, currentPolicy *api.ProjectPromotionBackupPolicy) (any, error) {
	if !m.toolNames[applyEnvironmentPromotionTool] || !m.toolListedForContext(ctx, applyEnvironmentPromotionTool) ||
		(!m.hasCapability(api.ScopeDeployWrite) && !m.hasCapability(api.ScopeAdmin)) {
		return nil, invalid("write_access_denied", "promotion retry guidance requires access to the environment promotion apply tool")
	}
	plan, found := m.promotionBackupHandoffPlan(args.PromotionPlanID)
	if !found || plan.Action != "environment_promotion" || plan.APIBase != m.opts.APIBase ||
		plan.Project != batch.Plan.ProjectSlug || plan.ProjectID != batch.Plan.ProjectID ||
		plan.Environment != batch.Plan.Environment || plan.EnvironmentID != batch.Plan.EnvironmentID {
		return nil, invalid("invalid_plan", "no promotion plan for this batch destination and connection")
	}
	if err := m.checkEnvironmentPlanAccess(ctx, &plan); err != nil {
		return nil, err
	}
	result := environmentBackupBatchWithHandoff{ProjectEnvironmentBackupBatch: batch}
	result.PromotionHandoff.PlanID = plan.ID
	handoff := &result.PromotionHandoff
	wait := func(code string) {
		handoff.Action, handoff.Code, handoff.Tool = "wait", code, getEnvironmentBackupBatchTool
		handoff.Arguments = map[string]any{
			"project": args.Project, "environment": args.Environment,
			"batch_id": args.BatchID, "promotion_plan_id": plan.ID,
		}
	}
	if !time.Now().Before(plan.ExpiresAt) {
		handoff.Action, handoff.Code = "replan", "plan_expired"
		return result, nil
	}
	if plan.result != nil || plan.backupRefusal == "" {
		return nil, invalid("promotion_backup_refusal_missing", "the original plan has no current refusal from the destination backup policy")
	}
	if plan.backupRefusal == api.CodePromotionBackupPolicyChanged || plan.PromotionBackupPolicy == nil ||
		currentPolicy == nil || *currentPolicy != *plan.PromotionBackupPolicy || batch.Plan.Policy != *currentPolicy {
		handoff.Action, handoff.Code = "replan", "backup_policy_changed"
		return result, nil
	}
	if result.Check == nil {
		check, err := m.client.GetProjectEnvironmentBackupCheck(ctx, args.Project, args.Environment, 0)
		if err != nil {
			return nil, err
		}
		check, err = m.environmentBackupConsent(ctx, check, environmentBackupCheckArgs{Project: args.Project, Environment: args.Environment}, plan.ProjectID, plan.EnvironmentID)
		if err != nil {
			return nil, err
		}
		result.Check = &check
	}
	if result.Check.Policy == nil || *result.Check.Policy != *currentPolicy {
		handoff.Action, handoff.Code = "replan", "backup_policy_changed"
		return result, nil
	}
	if !result.Check.Ready() {
		wait(result.Check.Code)
		return result, nil
	}
	if !batch.Done() {
		wait("backup_batch_in_progress")
		return result, nil
	}
	preview, err := m.client.GetProjectEnvironmentPromotionPreview(ctx, plan.Project, plan.Environment, plan.FromEnvironment)
	if err != nil {
		return nil, err
	}
	if preview.PromotionBackupPolicy == nil || *preview.PromotionBackupPolicy != *currentPolicy {
		handoff.Action, handoff.Code = "replan", "backup_policy_changed"
		return result, nil
	}
	if !matchesEnvironmentPromotionPreview(&plan, preview) || preview.ApprovalRequired != plan.ApprovalRequired {
		handoff.Action, handoff.Code = "replan", "plan_stale"
		return result, nil
	}

	validUntil := plan.ExpiresAt
	var approvalExpiry time.Time
	if plan.ApprovalRequired {
		expiry, reason, err := m.promotionBackupApprovalExpiry(ctx, plan)
		if err != nil {
			return nil, err
		}
		if reason != "" {
			handoff.Action, handoff.Code = "renew_approval", reason
			return result, nil
		}
		approvalExpiry = expiry
		if expiry.Before(validUntil) {
			validUntil = expiry
		}
	}
	if expiry := result.Check.FreshUntil; expiry != nil && expiry.Before(validUntil) {
		validUntil = *expiry
	}
	now := time.Now()
	if !now.Before(plan.ExpiresAt) {
		handoff.Action, handoff.Code = "replan", "plan_expired"
		return result, nil
	}
	if !approvalExpiry.IsZero() && !now.Before(approvalExpiry) {
		handoff.Action, handoff.Code = "renew_approval", "approval_expired"
		return result, nil
	}
	if !now.Before(validUntil) || (result.Check.Status == "ready" && result.Check.FreshUntil == nil) {
		wait("backup_readiness_elapsed")
		return result, nil
	}

	// A concurrent apply can admit the promotion while this tool reads the
	// preview and approval. Recheck the refusal before offering another call.
	m.mu.Lock()
	current := m.environmentPlans[plan.ID]
	sameRefusal := current != nil && current.result == nil && current.backupRefusal == plan.backupRefusal &&
		current.approvalID == plan.approvalID && current.approval == plan.approval
	m.mu.Unlock()
	if !sameRefusal {
		return nil, invalid("promotion_backup_refusal_missing", "the promotion state changed during the backup handoff")
	}
	handoff.Action, handoff.Code, handoff.Tool = "retry", "backups_ready", applyEnvironmentPromotionTool
	handoff.Arguments = retryPlanArguments(plan.ID, handoff.Tool)
	handoff.FreshUntil, handoff.RetryUntil = result.Check.FreshUntil, &validUntil
	return result, nil
}

func (m *management) promotionBackupHandoffPlan(id string) (environmentPlan, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.environmentPlans[id]; p != nil {
		return *p, true
	}
	// A pruned plan can still give scoped replan guidance through its history.
	if entry, ok := m.environmentActions[id]; ok && !time.Now().Before(entry.PlanExpiresAt) && time.Now().Before(entry.RetainedUntil) {
		return environmentPlan{
			ID: entry.PlanID, Action: entry.Action, AccountID: entry.AccountID, APIBase: entry.APIBase,
			Project: entry.Project, ProjectID: entry.ProjectID, Environment: entry.Environment, EnvironmentID: entry.EnvironmentID,
			FromEnvironment: entry.FromEnvironment, FromID: entry.FromID, ExpiresAt: entry.PlanExpiresAt,
		}, true
	}
	return environmentPlan{}, false
}

func (m *management) promotionBackupApprovalExpiry(ctx context.Context, plan environmentPlan) (time.Time, string, error) {
	if !plan.approvalExpiresAt.IsZero() && !time.Now().Before(plan.approvalExpiresAt) {
		return time.Time{}, "approval_expired", nil
	}
	if plan.approval == "" || plan.approvalID == "" {
		// Caller-supplied approval tokens are opaque and have no recorded ID.
		return time.Time{}, "approval_status_unverified", nil
	}
	status, err := m.client.GetProjectEnvironmentApprovalStatus(ctx, plan.Project, plan.Environment, plan.approvalID)
	if err != nil {
		var problem *api.APIError
		if errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound {
			return time.Time{}, "approval_unavailable", nil
		}
		return time.Time{}, "", err
	}
	expiry, err := time.Parse(time.RFC3339Nano, status.ExpiresAt)
	if err != nil || status.ApprovalID != plan.approvalID || status.Environment != plan.Environment || status.TokenKind != "promotion" {
		return time.Time{}, "", invalid("invalid_response", "could not verify the original promotion approval")
	}
	switch {
	case status.Status == "consumed" || status.ConsumedAt != "":
		return time.Time{}, "approval_consumed", nil
	case status.Status == "expired" || !time.Now().Before(expiry):
		return time.Time{}, "approval_expired", nil
	case status.Status != "pending":
		return time.Time{}, "", invalid("invalid_response", "unexpected promotion approval status")
	}
	return expiry, "", nil
}
