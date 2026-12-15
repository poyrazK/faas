package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const activeProductionRolloutTool = "gregale_get_active_rollout"

type activeProductionRolloutArgs struct {
	App string `json:"app" jsonschema:"Production app slug with diagnostic consent"`
}

type activeProductionRolloutResult struct {
	api.ActiveProductionRollout
	Lookup            *savedPlanReference `json:"lookup,omitempty"`
	AdvancePlan       *savedPlanReference `json:"advance_plan,omitempty"`
	AbortPlan         *savedPlanReference `json:"abort_plan,omitempty"`
	LastOutcomeLookup *savedPlanReference `json:"last_outcome_lookup,omitempty"`
	RollbackPlan      *savedPlanReference `json:"rollback_plan,omitempty"`
}

func (m *management) getActiveProductionRollout(ctx context.Context, args activeProductionRolloutArgs) (any, error) {
	app, err := m.requestApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	rollout, err := m.client.GetActiveProductionRollout(ctx, args.App)
	if err != nil {
		return nil, err
	}
	if rollout.App != args.App || rollout.AppID != app.ID || rollout.Scope != api.DefaultEnvScope ||
		!rollout.InProgress() && rollout.Status != api.ActiveProductionRolloutIdle {
		return nil, invalid("invalid_response", "active rollout did not match the authorized production app")
	}
	out := activeProductionRolloutResult{ActiveProductionRollout: rollout}
	if c := rollout.Comparison; rollout.InProgress() {
		if c == nil || c.Rollout == nil || !api.ValidProductionReplayComparisonID(c.ComparisonID) ||
			!api.ValidDeploymentResponseCheckID(rollout.DeploymentID) || c.Status != rollout.Status {
			return nil, invalid("invalid_response", "active rollout omitted its exact comparison release")
		}
		if c.SavedPreview {
			if c.PreviewComparisonURL != "" && m.toolListedForContext(ctx, getPreviewRouteComparisonTool) {
				ref := savedPreviewRolloutReference(c.PreviewComparisonURL)
				out.Lookup = &ref
			}
		} else if m.toolListedForContext(ctx, getComparisonDraftTool) {
			out.Lookup = &savedPlanReference{Tool: getComparisonDraftTool, Arguments: productionComparisonRepairArgs{App: args.App, ComparisonID: c.ComparisonID}}
		}
		if rollout.Status == api.ReleaseGitHubCheckRollingOut && (!c.SavedPreview || c.PreviewComparisonURL != "") {
			out.AdvancePlan = m.comparisonAdvancePlanReference(ctx, args.App, app.ID, c.ComparisonID, c.PreviewComparisonURL, rollout.DeploymentID, c.Path, c.Rollout)
			out.AbortPlan = m.comparisonAbortPlanReference(ctx, args.App, app.ID, c.ComparisonID, c.PreviewComparisonURL, c.Rollout)
		}
	}
	if last := rollout.LastOutcome; last != nil && api.ValidProductionReplayComparisonID(last.ComparisonID) {
		if last.SavedPreview {
			if api.ValidDeploymentAttemptID(last.PromotionAttemptID) && m.toolListedForContext(ctx, listProductionRolloutOutcomesTool) {
				out.LastOutcomeLookup = &savedPlanReference{Tool: listProductionRolloutOutcomesTool, Arguments: productionRolloutHistoryArgs{App: args.App, AttemptID: last.PromotionAttemptID}}
			}
		} else if m.toolListedForContext(ctx, getComparisonDraftTool) {
			out.LastOutcomeLookup = &savedPlanReference{Tool: getComparisonDraftTool, Arguments: productionComparisonRepairArgs{App: args.App, ComparisonID: last.ComparisonID}}
		}
		out.RollbackPlan = m.comparisonOutcomeRollbackReference(ctx, args.App, *last)
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		return m.checkIncidentApp(ctx, args.App, app.ID)
	}}, nil
}

func (m *management) comparisonOutcomeRollbackReference(ctx context.Context, app string, outcome api.ProductionRolloutOutcome) *savedPlanReference {
	if !outcome.RollbackAvailable || outcome.Status != api.ReleaseGitHubCheckFailed || !m.opts.AllowWrites || m.defaultAccess(true) != nil ||
		!m.toolListedForContext(ctx, "gregale_plan_rollback") {
		return nil
	}
	if outcome.SavedPreview {
		if !api.ValidDeploymentAttemptID(outcome.PromotionAttemptID) {
			return nil
		}
		return &savedPlanReference{Tool: "gregale_plan_rollback", Arguments: planRollbackArgs{
			App: app, PromotionAttemptID: outcome.PromotionAttemptID, Reason: "Restore the predecessor after the saved preview rollout failed its production check.",
		}}
	}
	return &savedPlanReference{Tool: "gregale_plan_rollback", Arguments: planRollbackArgs{
		App: app, ComparisonID: outcome.ComparisonID, Reason: api.ComparisonRollbackReason(outcome.ComparisonID),
	}}
}
