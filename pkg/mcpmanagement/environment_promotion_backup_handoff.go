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
	PlanID           string         `json:"plan_id"`
	EnvironmentID    string         `json:"environment_id,omitempty"`
	Action           string         `json:"action"`
	Code             string         `json:"code"`
	Tool             string         `json:"tool,omitempty"`
	Arguments        map[string]any `json:"arguments,omitempty"`
	PollAfterSeconds int64          `json:"poll_after_seconds,omitempty"`
	PollUntil        *time.Time     `json:"poll_until,omitempty"`
	FreshUntil       *time.Time     `json:"fresh_until,omitempty"`
	RetryUntil       *time.Time     `json:"retry_until,omitempty"`
}

type environmentBackupBatchWithHandoff struct {
	api.ProjectEnvironmentBackupBatch
	PromotionHandoff environmentPromotionBackupHandoff `json:"promotion_handoff"`
}

func (m *management) promotionBackupBatchHandoff(ctx context.Context, args environmentBackupBatchGetArgs, batch api.ProjectEnvironmentBackupBatch, currentPolicy *api.ProjectPromotionBackupPolicy) (any, error) {
	plan, err := m.loadPromotionBackupHandoffPlan(ctx, args.PromotionPlanID, batch.Plan.ProjectSlug, batch.Plan.ProjectID)
	if err != nil {
		return nil, err
	}
	if plan.Environment != batch.Plan.Environment || plan.EnvironmentID != batch.Plan.EnvironmentID {
		return nil, invalid("invalid_plan", "no promotion plan for this batch destination and connection")
	}
	if err := m.checkEnvironmentPlanAccess(ctx, &plan); err != nil {
		return nil, err
	}
	handoff, err := promotionBackupHandoffPreflight(plan, currentPolicy)
	if err != nil {
		return nil, err
	}
	result := environmentBackupBatchWithHandoff{ProjectEnvironmentBackupBatch: batch, PromotionHandoff: handoff}
	if handoff.Action != "" {
		return result, nil
	}
	if batch.Plan.Policy != *currentPolicy {
		result.PromotionHandoff.Action, result.PromotionHandoff.Code = "replan", "backup_policy_changed"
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
	wait := environmentPromotionBackupHandoff{
		PlanID: plan.ID, Action: "wait", Tool: getEnvironmentBackupBatchTool,
		Arguments: map[string]any{"project": args.Project, "environment": args.Environment,
			"batch_id": args.BatchID, "promotion_plan_id": plan.ID},
	}
	pendingCode := ""
	if !batch.Done() {
		pendingCode = "backup_batch_in_progress"
	}
	result.PromotionHandoff, err = m.reviewPromotionBackupRetry(ctx, plan, result.Check, pendingCode, wait)
	if err != nil {
		return nil, err
	}
	if result.PromotionHandoff.Action == "wait" && result.Check.InventoryComplete && (batch.State == "running" || batch.State == "waiting") {
		now := time.Now()
		result.PromotionHandoff = result.PromotionHandoff.withPolling(plan, now, backupBatchPollAfterSeconds(batch.Progress, now))
	}
	return result, nil
}

func backupBatchPollAfterSeconds(progress *api.ProjectEnvironmentBackupBatchProgress, now time.Time) int64 {
	if progress == nil || progress.EstimateStatus != "estimated" || progress.RemainingMinSeconds == nil {
		return 15
	}
	elapsed := max(int64(now.Sub(progress.EvaluatedAt)/time.Second), 0)
	remaining := *progress.RemainingMinSeconds - elapsed
	return min(max(remaining/4, 10), 60)
}

// Polling uses the saved approval deadline. Retry guidance verifies the live
// approval before offering a promotion apply.
func (h environmentPromotionBackupHandoff) withPolling(plan environmentPlan, now time.Time, delaySeconds int64) environmentPromotionBackupHandoff {
	if !now.Before(plan.ExpiresAt) {
		return environmentPromotionBackupHandoff{PlanID: plan.ID, Action: "replan", Code: "plan_expired"}
	}
	deadline := plan.ExpiresAt
	if expiry := plan.approvalExpiresAt; plan.ApprovalRequired && !expiry.IsZero() {
		if !now.Before(expiry) {
			return environmentPromotionBackupHandoff{PlanID: plan.ID, Action: "renew_approval", Code: "approval_expired"}
		}
		if expiry.Before(deadline) {
			deadline = expiry
		}
	}
	if now.Add(time.Duration(delaySeconds) * time.Second).Before(deadline) {
		until := deadline.UTC()
		h.PollAfterSeconds, h.PollUntil = delaySeconds, &until
	}
	return h
}

func (m *management) loadPromotionBackupHandoffPlan(ctx context.Context, id, project, projectID string) (environmentPlan, error) {
	if !m.toolNames[applyEnvironmentPromotionTool] || !m.toolListedForContext(ctx, applyEnvironmentPromotionTool) ||
		(!m.hasCapability(api.ScopeDeployWrite) && !m.hasCapability(api.ScopeAdmin)) {
		return environmentPlan{}, invalid("write_access_denied", "promotion retry guidance requires access to the environment promotion apply tool")
	}
	plan, found := m.promotionBackupHandoffPlan(id)
	if !found || plan.Action != "environment_promotion" || plan.APIBase != m.opts.APIBase ||
		plan.Project != project || plan.ProjectID != projectID {
		return environmentPlan{}, invalid("invalid_plan", "no promotion plan for this project and connection")
	}
	return plan, nil
}

func promotionBackupHandoffPreflight(plan environmentPlan, policy *api.ProjectPromotionBackupPolicy) (environmentPromotionBackupHandoff, error) {
	handoff := environmentPromotionBackupHandoff{PlanID: plan.ID}
	if !time.Now().Before(plan.ExpiresAt) {
		handoff.Action, handoff.Code = "replan", "plan_expired"
		return handoff, nil
	}
	if plan.result != nil || plan.backupRefusal == "" {
		return handoff, invalid("promotion_backup_refusal_missing", "the original plan has no current refusal from the destination backup policy")
	}
	if plan.backupRefusal == api.CodePromotionBackupPolicyChanged || plan.PromotionBackupPolicy == nil ||
		policy == nil || *policy != *plan.PromotionBackupPolicy {
		handoff.Action, handoff.Code = "replan", "backup_policy_changed"
	}
	return handoff, nil
}

func (m *management) reviewPromotionBackupRetry(ctx context.Context, plan environmentPlan, check *api.ProjectEnvironmentBackupCheckResponse, pendingCode string, wait environmentPromotionBackupHandoff) (environmentPromotionBackupHandoff, error) {
	handoff := environmentPromotionBackupHandoff{PlanID: plan.ID}
	if check.Policy == nil || *check.Policy != *plan.PromotionBackupPolicy {
		handoff.Action, handoff.Code = "replan", "backup_policy_changed"
		return handoff, nil
	}
	if !check.Ready() {
		wait.Code = check.Code
		return wait, nil
	}
	if pendingCode != "" {
		wait.Code = pendingCode
		return wait, nil
	}
	preview, err := m.previewSavedEnvironmentPromotion(ctx, &plan)
	if err != nil {
		return handoff, err
	}
	if preview.PromotionBackupPolicy == nil || *preview.PromotionBackupPolicy != *plan.PromotionBackupPolicy {
		handoff.Action, handoff.Code = "replan", "backup_policy_changed"
		return handoff, nil
	}
	if environmentPromotionPreviewIdentityMatches(&plan, preview) {
		if _, err := plan.checkPromotionPostgres(preview); err != nil {
			if promotionCheckHasCode(err, "plan_stale") || promotionCheckHasCode(err, api.CodePromotionPostgresSchemaNeedsReview) {
				handoff.Action, handoff.Code = "replan", "plan_stale"
				return handoff, nil
			}
			return handoff, err
		}
	}
	if !matchesEnvironmentPromotionPreview(&plan, preview) || preview.ApprovalRequired != plan.ApprovalRequired {
		handoff.Action, handoff.Code = "replan", "plan_stale"
		return handoff, nil
	}

	validUntil := plan.ExpiresAt
	var approvalExpiry time.Time
	if plan.ApprovalRequired {
		expiry, reason, err := m.promotionBackupApprovalExpiry(ctx, plan)
		if err != nil {
			return handoff, err
		}
		if reason != "" {
			handoff.Action, handoff.Code = "renew_approval", reason
			return handoff, nil
		}
		approvalExpiry = expiry
		if expiry.Before(validUntil) {
			validUntil = expiry
		}
	}
	if expiry := check.FreshUntil; expiry != nil && expiry.Before(validUntil) {
		validUntil = *expiry
	}
	now := time.Now()
	if !now.Before(plan.ExpiresAt) {
		handoff.Action, handoff.Code = "replan", "plan_expired"
		return handoff, nil
	}
	if !approvalExpiry.IsZero() && !now.Before(approvalExpiry) {
		handoff.Action, handoff.Code = "renew_approval", "approval_expired"
		return handoff, nil
	}
	if !now.Before(validUntil) || (check.Status == "ready" && check.FreshUntil == nil) {
		wait.Code = "backup_readiness_elapsed"
		return wait, nil
	}

	// A concurrent apply can admit the promotion while this tool reads the
	// preview and approval. Recheck the refusal before offering another call.
	m.mu.Lock()
	current := m.environmentPlans[plan.ID]
	sameRefusal := current != nil && current.result == nil && current.backupRefusal == plan.backupRefusal &&
		current.approvalID == plan.approvalID && current.approval == plan.approval
	m.mu.Unlock()
	if !sameRefusal {
		return handoff, invalid("promotion_backup_refusal_missing", "the promotion state changed during the backup handoff")
	}
	handoff.Action, handoff.Code, handoff.Tool = "retry", "backups_ready", applyEnvironmentPromotionTool
	handoff.Arguments = retryPlanArguments(plan.ID, handoff.Tool)
	handoff.FreshUntil, handoff.RetryUntil = check.FreshUntil, &validUntil
	return handoff, nil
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
