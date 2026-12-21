// adr: 20261103193000
package mcpmanagement

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const recoveryContractVersion = 1

// Recovery contains only known tool names and value-free selectors. It never
// copies native problem extensions, configuration values or original inputs.
type Recovery struct {
	Action       string         `json:"action"`
	Tool         string         `json:"tool,omitempty"`
	Arguments    map[string]any `json:"arguments,omitempty"`
	AfterSeconds *int64         `json:"after_seconds,omitempty"`
	ReuseInputs  bool           `json:"reuse_original_inputs,omitempty"`
	Toolsets     []string       `json:"toolsets,omitempty"`
}

type planFailure struct {
	Status  string    `json:"status"`
	Problem ToolError `json:"problem"`
}

func recoveryForError(p ToolError) Recovery {
	action := "inspect"
	switch {
	case strings.HasPrefix(p.Code, "plan_limit_") || p.Code == "plan_cron_quota":
		action = "replan"
	case p.Code == "quota_exhausted":
		action = "inspect"
	case p.Status == http.StatusUnauthorized || p.Status == http.StatusForbidden || p.Code == api.CodePromotionPostgresWriterAccessRequired ||
		p.Code == codePromotionPostgresSchemaAccess:
		action = "request_access"
	case p.Code == "writes_disabled" || p.Code == "tool_build_access_denied" || p.Code == "job_access_denied" || p.Code == "capability_required" || p.Code == "approval_required" || p.Code == "account_changed" ||
		p.Code == "app_access_denied" || p.Code == "environment_access_denied" || p.Code == "request_access_denied":
		action = "request_access"
	case p.Code == api.CodeEnvBatchRevisionConflict || p.Code == "plan_stale" || p.Code == "preflight_changed" || p.Code == "plan_expired" ||
		p.Code == "invalid_plan" || p.Code == api.CodePromotionPostgresSchemaNeedsReview:
		action = "replan"
	}
	return Recovery{Action: action}
}

func (m *management) recoveryTool(r Recovery, tool string, args map[string]any) Recovery {
	if (strings.HasPrefix(tool, "gregale_apply_") || tool == "gregale_promote_deployment" || tool == "gregale_start_job" || tool == "gregale_cancel_job_run" || tool == "gregale_verify_application_response") && !m.opts.AllowWrites {
		return Recovery{Action: "request_access"}
	}
	capability := ""
	switch tool {
	case "gregale_plan_env_change", "gregale_apply_env_change", "gregale_plan_config_rollback":
		capability = api.ScopeEnvWrite
	case "gregale_plan_bucket":
		capability = api.ScopeStorageManage
	case "gregale_plan_postgres":
		capability = api.ScopeManagedPostgresManage
	case "gregale_plan_redis":
		// Registered only with both: the cache create needs deploy:write
		// and the bind secrets:write.
		capability = api.ScopeSecretsWrite
		if !m.hasCapability(api.ScopeDeployWrite) {
			capability = api.ScopeDeployWrite
		}
	}
	if capability != "" && !m.hasCapability(capability) {
		return Recovery{Action: "request_access"}
	}
	if m.toolNames[tool] {
		r.Tool, r.Arguments = tool, args
	} else if set, ok := toolsetOf[tool]; ok {
		r.Toolsets = []string{set}
	}
	return r
}

func plannerFor(p *releasePlan) string {
	if p.LocalSource != nil {
		if p.LocalSource.Uploaded {
			return "gregale_plan_upload_deploy"
		}
		return "gregale_plan_local_deploy"
	}
	if p.Operation != nil {
		switch p.Operation.Kind {
		case "env":
			return "gregale_plan_env_change"
		case "config_rollback", "config_rollback_guarded":
			return "gregale_plan_config_rollback"
		case "cron_update", "cron_delete":
			return "gregale_plan_cron_change"
		case "domain_delete":
			return "gregale_plan_domain_removal"
		case "restart", "scale":
			return "gregale_plan_" + p.Operation.Kind
		}
	}
	if p.Provision != nil {
		return "gregale_plan_" + p.Provision.Kind
	}
	switch p.Action {
	case "deploy":
		if p.Source != nil {
			return "gregale_plan_source_deploy"
		}
		return "gregale_plan_deploy"
	case "local_deploy":
		return "gregale_plan_local_deploy"
	case "upload_deploy":
		return "gregale_plan_upload_deploy"
	case "rollback":
		return "gregale_plan_rollback"
	case "workload_rollout", "service_abort", "route_budgets", "regression_action", comparisonAbortAction, comparisonAdvanceAction:
		return "gregale_plan_" + p.Action
	}
	return ""
}

func retryPlanArguments(id, tool string) map[string]any {
	args := map[string]any{"plan_id": id}
	if tool == "gregale_apply_provision" {
		args["async"] = true
	}
	return args
}

func applyToolFor(p *releasePlan) string {
	if p.LocalSource != nil {
		if p.LocalSource.Uploaded {
			return "gregale_apply_upload_deploy"
		}
		return "gregale_apply_local_deploy"
	}
	if p.Operation != nil {
		if p.Operation.Kind == "env" {
			return "gregale_apply_env_change"
		}
		return "gregale_apply_operation"
	}
	if p.Provision != nil {
		return "gregale_apply_provision"
	}
	switch p.Action {
	case "deploy":
		return "gregale_apply_deploy"
	case "local_deploy":
		return "gregale_apply_local_deploy"
	case "upload_deploy":
		return "gregale_apply_upload_deploy"
	case "rollback":
		return "gregale_apply_rollback"
	case "workload_rollout":
		return "gregale_apply_workload_rollout"
	case "service_abort":
		return "gregale_apply_service_abort"
	case comparisonAbortAction:
		return applyCanaryAbortTool
	case comparisonAdvanceAction:
		return applyCanaryAdvanceTool
	}
	return ""
}

func safePlanRetry(p *releasePlan, tool string) bool {
	if p == nil {
		return false
	}
	if p.Provision != nil {
		return p.Provision.Native != nil
	}
	if p.Operation != nil {
		return p.Operation.Kind != "config_rollback" && p.Operation.Kind != "config_rollback_guarded" && p.Operation.Kind != "cron_update" && p.Operation.Kind != "cron_delete"
	}
	return p.Action == "deploy" && p.Source == nil && tool == "gregale_apply_deploy" || p.Action == comparisonAbortAction && tool == applyCanaryAbortTool || p.Action == comparisonAdvanceAction && tool == applyCanaryAdvanceTool
}

// Caller holds m.mu. A known refusal is terminal for this reviewed plan;
// ambiguous attempts retain their original request and idempotency identity.
func (m *management) operationFailure(p *releasePlan, err error, priorAttempt bool) error {
	problem := m.toolError(err).StructuredContent.(ToolError)
	if problem.Approval != nil && problem.Code == api.CodeApprovalRequired {
		// apid's approval gate answers before the route runs: nothing was
		// written, and the approval allows exactly this plan's retry.
		// Recording a refusal would make the approved retry impossible.
		return err
	}
	status := "outcome_unknown"
	if p.configReceipt != nil {
		status = "partial"
	} else if p.Operation.Kind == "scale" && knownScalingRefusal(err) {
		// Atomic receipts are returned before revision checks, so this native
		// conflict proves the reviewed request did not commit, even on retry.
		status = "refused"
	} else if !priorAttempt && p.Operation.Kind != "config_rollback" && p.Operation.Kind != "config_rollback_guarded" {
		var native *api.APIError
		if errors.As(err, &native) && native.Problem.Status >= 400 && native.Problem.Status < 500 &&
			native.Problem.Status != 408 && native.Problem.Status != 425 && native.Problem.Status != 429 {
			status = "refused"
		}
	}
	problem.Outcome = status
	p.failure = &planFailure{Status: status, Problem: problem}
	if saveErr := m.persistPlans(); saveErr != nil {
		return saveErr
	}
	return err
}

// toolErrorForCall adds deterministic recovery to the standard sanitized error.
// Its arguments are derived from a connection-local plan ID, never error prose.
func (m *management) toolErrorForCall(name string, args any, err error) *mcp.CallToolResult {
	result := m.toolError(err)
	p := result.StructuredContent.(ToolError)
	if p.Approval != nil {
		// A person decides; the plan and its retry advice wait for them.
		return result
	}
	if name == planFirstGitPreviewTool {
		if candidates := m.firstGitWorkloadCandidates(err); len(candidates) != 0 {
			p.WorkloadCandidates = candidates
			p.Outcome = "refused"
			p.Recovery = m.recoveryTool(Recovery{Action: "replan", ReuseInputs: true}, planFirstGitPreviewTool, nil)
			return errorResult(p)
		}
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.Problem.StartCommandRequired {
			// The guess comes from repository content: clean it like any
			// diagnostic. The agent confirms it with the user or replaces it.
			p.StartCommandRequired = true
			p.SuggestedStartCommand = safetext.Truncate(m.clean(apiErr.Problem.SuggestedStartCommand), maxDiagnosticBytes)
			p.Outcome = "refused"
			p.Recovery = m.recoveryTool(Recovery{Action: "replan", ReuseInputs: true}, planFirstGitPreviewTool, nil)
			return errorResult(p)
		}
	}
	if name == "gregale_verify_application_response" {
		var target applicationResponseArgs
		raw, _ := json.Marshal(args)
		_ = json.Unmarshal(raw, &target)
		if p.Recovery.Action != "request_access" && p.Code != "invalid_argument" && api.ValidDeploymentResponseCheckID(target.DeploymentID) {
			// A GET can already have run after cancellation or an ambiguous
			// failure. Inspect the selected release; never suggest replay.
			p.Recovery = m.recoveryTool(Recovery{Action: "inspect"}, "gregale_get_deployment", map[string]any{"deployment_id": target.DeploymentID})
			if p.Status >= 500 || p.Code == "timeout" || p.Code == "cancelled" || p.Code == "request_failed" {
				p.Outcome = "outcome_unknown"
			}
		}
		return errorResult(p)
	}
	if name == "gregale_invoke_tool" || name == "gregale_get_tool_invocation" || name == "gregale_cancel_tool_invocation" {
		var invocation struct {
			RequestID    string `json:"request_id"`
			InvocationID string `json:"invocation_id"`
		}
		raw, _ := json.Marshal(args)
		_ = json.Unmarshal(raw, &invocation)
		id := invocation.InvocationID
		if name == "gregale_invoke_tool" {
			id = invocation.RequestID
		}
		if p.Recovery.Action != "request_access" && p.Code != "invalid_argument" && id != "" {
			p.Recovery = Recovery{Action: "inspect", Tool: "gregale_get_tool_invocation", Arguments: map[string]any{"invocation_id": id}}
			if name == "gregale_invoke_tool" && (p.Status >= 500 || p.Code == "timeout" || p.Code == "cancelled" || p.Code == "request_failed") {
				p.Outcome = "outcome_unknown"
			}
		}
		return errorResult(p)
	}
	if (name == "gregale_start_job" || name == "gregale_cancel_job_run") && p.Recovery.Action != "request_access" &&
		(p.Status == 429 || p.Status >= 500 || p.Code == "timeout" || p.Code == "cancelled" || p.Code == "request_failed") {
		// Dispatch keys belong to the caller and survive connection restarts.
		// Never echo task inputs or mint a replacement request ID on recovery.
		p.Outcome = "outcome_unknown"
		p.Recovery = Recovery{Action: "retry_same_request", Tool: name, ReuseInputs: true, AfterSeconds: p.RetryAfterSeconds}
		return errorResult(p)
	}
	if (name == applyPostgresBackupRefreshTool || name == applyEnvironmentBackupBatchTool) && p.Recovery.Action != "request_access" {
		switch {
		case p.Code == api.CodePostgresBackupRefreshPlanChanged:
			planner := planPostgresBackupRefreshTool
			if name == applyEnvironmentBackupBatchTool {
				planner = planEnvironmentBackupBatchTool
			}
			p.Recovery = m.recoveryTool(Recovery{Action: "replan"}, planner, nil)
		case p.Code == api.CodePostgresBackupRefreshBusy:
			p.Recovery = Recovery{Action: "retry_same_request", Tool: name, ReuseInputs: true}
		case p.Status >= 500 || p.Status == 429 || p.Code == "timeout" || p.Code == "cancelled" || p.Code == "request_failed":
			p.Outcome = "outcome_unknown"
			p.Recovery = Recovery{Action: "retry_same_request", Tool: name, ReuseInputs: true, AfterSeconds: p.RetryAfterSeconds}
		}
		return errorResult(p)
	}
	var lookup planLookupArgs
	raw, _ := json.Marshal(args)
	_ = json.Unmarshal(raw, &lookup)
	if name == "gregale_apply_environment_promotion" && lookup.PlanID != "" {
		switch p.Code {
		case api.CodePromotionPostgresWriterUnavailable, api.CodePromotionPostgresSchemaUnavailable:
			p.Outcome = "refused"
			p.Recovery = m.recoveryTool(Recovery{Action: "retry_same_plan", AfterSeconds: p.RetryAfterSeconds}, name, retryPlanArguments(lookup.PlanID, name))
			return errorResult(p)
		case api.CodePromotionPostgresSchemaNeedsReview:
			p.Outcome = "refused"
			p.Recovery = m.promotionSchemaReviewRecovery(lookup.PlanID)
			return errorResult(p)
		case api.CodePromotionPostgresWriterNeedsReview:
			p.Outcome = "refused"
			p.Recovery = m.recoveryTool(Recovery{Action: "replan"}, "gregale_plan_environment_promotion", nil)
			return errorResult(p)
		case api.CodePromotionBackupRequired, api.CodePromotionBackupUnavailable:
			var apiErr *api.APIError
			if errors.As(err, &apiErr) {
				p.PromotionBackupGate = apiErr.Problem.PromotionBackupGate
			}
			p.Outcome = "refused"
			p.Recovery = m.recoveryTool(Recovery{Action: "retry_same_plan", AfterSeconds: p.RetryAfterSeconds}, name, retryPlanArguments(lookup.PlanID, name))
			if plan, found := m.promotionBackupHandoffPlan(lookup.PlanID); found && plan.result == nil &&
				plan.backupRefusal == p.Code && plan.PromotionBackupPolicy != nil && m.toolNames[projectBackupScheduleIssuesTool] {
				p.Recovery = m.recoveryTool(Recovery{Action: "inspect"}, projectBackupScheduleIssuesTool,
					map[string]any{"project": plan.Project, "promotion_plan_id": plan.ID})
			}
			return errorResult(p)
		case api.CodePromotionBackupPolicyChanged:
			p.Outcome = "refused"
			p.Recovery = m.recoveryTool(Recovery{Action: "replan", ReuseInputs: true}, "gregale_plan_environment_promotion", nil)
			return errorResult(p)
		}
	}
	if name == "gregale_apply_tool_deploy" {
		if p.Recovery.Action != "request_access" {
			p.Recovery = Recovery{Action: "inspect", Tool: "gregale_get_tool_deploy", Arguments: map[string]any{"plan_id": lookup.PlanID}}
			if p.Code == "invalid_plan" || p.Code == "plan_stale" || p.Code == "source_changed" {
				p.Recovery = Recovery{Action: "replan", Tool: "gregale_plan_tool_deploy"}
				if m.remote() {
					p.Recovery.Tool = "gregale_plan_uploaded_tool_deploy"
				}
			}
		}
		return errorResult(p)
	}
	if p.Code == api.CodePlanLimitApps && (name == "gregale_plan_upload_deploy" || name == "gregale_plan_local_deploy" ||
		name == "gregale_apply_upload_deploy" || name == "gregale_apply_local_deploy") {
		// Replaying unchanged inputs cannot create capacity. Never recommend
		// a destructive cleanup or a different target automatically.
		p.Recovery = Recovery{Action: "stop"}
		if p.Hint == "" {
			p.Hint = "Have the owner make capacity available before planning this new app again."
		}
		return errorResult(p)
	}
	if lookup.PlanID != "" {
		m.mu.Lock()
		plan := m.plans[lookup.PlanID]
		if plan != nil && plan.failure != nil {
			p.Outcome = plan.failure.Status
			if p.Outcome == "refused" && p.Recovery.Action != "request_access" {
				p.Recovery = Recovery{Action: "replan", ReuseInputs: true}
			}
		}
		if name == "gregale_promote_deployment" && plan != nil && plan.AsyncRepairVerification &&
			plan.RepairVerification != nil && plan.RepairVerification.FromPromotion != "" &&
			(p.Recovery.Action == "replan" || p.Code == api.CodeReleaseReviewChanged || p.Code == api.CodeTrafficServingChanged) {
			p.Recovery = m.recoveryTool(Recovery{Action: "replan"}, "gregale_plan_promotion", map[string]any{
				"app": plan.App, "repair_promotion_attempt_id": plan.RepairVerification.FromPromotion,
				"reason": "Review the saved repair against current production traffic",
			})
		} else if p.Recovery.Action == "replan" && plan != nil {
			p.Recovery.ReuseInputs = true
			p.Recovery = m.recoveryTool(p.Recovery, plannerFor(plan), nil)
		} else if p.Recovery.Action != "request_access" && p.Recovery.Action != "replan" {
			if strings.HasPrefix(name, "gregale_apply_") || name == "gregale_promote_deployment" {
				if safePlanRetry(plan, name) && p.Code != "quota_exhausted" && (p.Status == 429 || p.Status >= 500 || p.Code == "timeout" || p.Code == "in_progress") {
					p.Recovery.Action = "retry_same_plan"
					p.Recovery = m.recoveryTool(p.Recovery, name, retryPlanArguments(lookup.PlanID, name))
				} else {
					p.Recovery = m.recoveryTool(p.Recovery, "gregale_get_plan", map[string]any{"plan_id": lookup.PlanID})
				}
			}
		}
		m.mu.Unlock()
	}
	if !m.toolWrites[name] && p.Recovery.Action == "inspect" && p.Code != api.CodeQuotaExhausted && (p.Status == 429 || p.Status >= 500 || p.Code == "timeout") {
		// Reads can be retried with their original selectors, which are not echoed.
		p.Recovery = Recovery{Action: "retry_read", Tool: name, ReuseInputs: true}
	}
	var recheck *verificationRecheckError
	if name == "gregale_verify_incident_recovery" && errors.As(err, &recheck) &&
		(p.Recovery.Action == "retry_read" || p.Recovery.Action == "inspect" && p.Code != api.CodeQuotaExhausted) {
		p.Recovery = *verificationRetry(recheck.rollout)
	}
	if p.Recovery.Action == "retry_same_plan" || p.Recovery.Action == "retry_read" {
		p.Recovery.AfterSeconds = p.RetryAfterSeconds
	}
	return errorResult(p)
}

func errorResult(p ToolError) *mcp.CallToolResult {
	data, _ := json.Marshal(p)
	return &mcp.CallToolResult{IsError: true, StructuredContent: p, Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}
}

// Caller holds m.mu. Completed work needs no retry; all other suggestions
// preserve the existing plan ID unless a known refusal requires a new review.
func (m *management) receiptRecovery(p *releasePlan, status string) Recovery {
	args := retryPlanArguments(p.ID, applyToolFor(p))
	if p.failure != nil && p.failure.Problem.Code == api.CodeQuotaExhausted {
		return Recovery{Action: "inspect"}
	}
	if p.failure != nil && status != "completed" && status != "promoted" && recoveryForError(p.failure.Problem).Action == "request_access" {
		return Recovery{Action: "request_access"}
	}
	if p.Provision != nil && p.Provision.Native != nil && status != "completed" && status != "cancelled" {
		native := p.Provision.Native
		if setup := native.PostgresSetup; setup != nil && (setup.Status == "blocked" || native.Problem != nil && native.Problem.Code == "plan_stale") {
			return m.recoveryTool(Recovery{Action: "replan", ReuseInputs: true}, "gregale_plan_postgres", nil)
		}
		if problem := native.Problem; problem != nil {
			if recoveryForError(*problem).Action == "request_access" {
				return Recovery{Action: "request_access"}
			}
			if problem.Code == "provision_failed" {
				return Recovery{Action: "inspect"}
			}
		}
	}
	switch status {
	case "completed", "promoted", "cancelled":
		return Recovery{Action: "none"}
	case "refused":
		r := recoveryForError(p.failure.Problem)
		if r.Action != "request_access" {
			r = Recovery{Action: "replan", ReuseInputs: true}
			r = m.recoveryTool(r, plannerFor(p), nil)
		}
		return r
	case "partial":
		if p.failure != nil && recoveryForError(p.failure.Problem).Action == "request_access" {
			return Recovery{Action: "request_access"}
		}
		return m.recoveryTool(Recovery{Action: "retry_same_plan"}, applyToolFor(p), args)
	case "cancellation_requested":
		return m.recoveryTool(Recovery{Action: "inspect"}, "gregale_get_provision", map[string]any{"plan_id": p.ID})
	case "interrupted", "outcome_unknown":
		// Source-bearing temporary CLI plans cannot safely be replayed blindly.
		if p.Operation != nil && p.Operation.Kind == "env" || p.Provision != nil && p.Provision.Native != nil || p.Action == "deploy" && p.Source == nil {
			return m.recoveryTool(Recovery{Action: "retry_same_plan"}, applyToolFor(p), args)
		}
		return Recovery{Action: "inspect"}
	default:
		return Recovery{Action: "inspect"}
	}
}

func (m *management) recoverableReceipt(p *releasePlan) planReceipt {
	r := receiptOf(p)
	verification, _ := m.planVerification(p)
	r.Verification = &verification
	r.Recovery = m.receiptRecovery(p, r.Status)
	if r.Problem != nil {
		problem := *r.Problem
		problem.Recovery = r.Recovery
		r.Problem = &problem
	}
	return r
}
