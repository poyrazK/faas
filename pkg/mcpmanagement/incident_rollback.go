package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

// Partial inputs deliberately aren't a callable action. A reviewer supplies
// the remaining inputs while the client preserves the checked baseline.
type reviewToolInputs struct {
	Status          string            `json:"status"`
	Tool            string            `json:"tool"`
	PinnedArguments map[string]string `json:"pinned_arguments"`
	RequiredInputs  []string          `json:"required_inputs"`
}

type incidentRollbackReview struct {
	reviewToolInputs
	InspectTargets     *savedPlanReference `json:"inspect_targets,omitempty"`
	ApplyAfterApproval string              `json:"apply_after_approval,omitempty"`
}

func (m *management) reviewInputs(ctx context.Context, tool string, pinned map[string]string, required ...string) reviewToolInputs {
	status := "available"
	if !m.toolListedForContext(ctx, tool) {
		status = "select_" + toolsetOf[tool]
	} else if m.visibleTool(ctx, tool) == nil {
		status = "find_tool"
	}
	return reviewToolInputs{Status: status, Tool: tool, PinnedArguments: pinned, RequiredInputs: required}
}

func (b *recoveryBaseline) failingDeployment() string {
	if b == nil || b.Scope != api.DefaultEnvScope || b.EnvironmentID != "" {
		return ""
	}
	if b.Latency != nil {
		return b.Latency.Regressed.DeploymentID
	}
	if b.Observation == nil || len(b.Observation.ServingDeploymentIDs) != 1 {
		return ""
	}
	return b.Observation.ServingDeploymentIDs[0]
}

func (m *management) incidentRollbackApplyTool(ctx context.Context) string {
	const tool = "gregale_apply_rollback"
	if m.defaultAccess(true) != nil || m.visibleTool(ctx, tool) == nil {
		return ""
	}
	return tool
}

func (m *management) incidentRollbackReview(ctx context.Context, baseline *recoveryBaseline) *incidentRollbackReview {
	current := baseline.failingDeployment()
	if current == "" {
		return nil
	}
	review := &incidentRollbackReview{reviewToolInputs: m.reviewInputs(ctx, "gregale_plan_rollback", map[string]string{
		"app": baseline.App, "expected_app_id": baseline.AppID, "expected_current_deployment_id": current,
	}, "target_deployment_id", "reason")}
	const list = "gregale_list_app_deployments"
	if m.visibleTool(ctx, list) != nil {
		review.InspectTargets = &savedPlanReference{Tool: list, Arguments: appArgs{App: baseline.App}}
	}
	review.ApplyAfterApproval = m.incidentRollbackApplyTool(ctx)
	return review
}

// Resolve only the original, retained attempt. Never manufacture an operation
// from a target or fall back to whichever rollout happens to be serving.
func (m *management) recoveryRollbackPlan(ctx context.Context, args verifyRecoveryArgs) (*rollbackOutcomeLookup, *guardedRead, error) {
	current := args.Baseline.failingDeployment()
	if current == "" {
		return nil, nil, invalid("invalid_baseline", "rollback_plan_id requires one failing deployment in the default environment")
	}
	value, err := m.getAction(ctx, getActionArgs{App: args.App, PlanID: args.RollbackPlanID})
	if err != nil {
		return nil, nil, err
	}
	history := value.(*guardedRead)
	entry := history.value.(actionHistoryDetail).Action.actionRecord
	m.mu.Lock()
	ref, found := m.rollbackOutcomes[args.RollbackPlanID]
	m.mu.Unlock()
	if !found || !rollbackReferenceMatches(entry, ref) {
		return nil, nil, invalid("rollback_attempt_unavailable", "use the retained plan ID of an attempted request rollback on this connection")
	}
	if entry.AppID != args.Baseline.AppID || !promotionServingMatches(ref.CurrentID, current) {
		return nil, nil, invalid("rollback_scope_mismatch", "the rollback plan does not match the captured app and failing deployment")
	}
	return &ref, history, nil
}
