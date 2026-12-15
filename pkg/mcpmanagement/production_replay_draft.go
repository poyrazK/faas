package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	getComparisonDraftTool      = "gregale_get_production_comparison_draft"
	verifyComparisonPreviewTool = "gregale_verify_production_comparison_preview"
)

type productionComparisonPreviewArgs struct {
	App          string `json:"app" jsonschema:"Parent app with diagnostic consent"`
	ComparisonID string `json:"comparison_id" jsonschema:"Comparison UUID from draft status"`
	Preview      string `json:"preview" jsonschema:"Exact private preview slug from draft status"`
	DeploymentID string `json:"deployment_id" jsonschema:"Exact deployment ID from draft status"`
}

type productionComparisonDraftResult struct {
	api.ProductionReplayDraft
	Lookup      *savedPlanReference `json:"lookup"`
	Verify      *savedPlanReference `json:"verify,omitempty"`
	AdvancePlan *savedPlanReference `json:"advance_plan,omitempty"`
	AbortPlan   *savedPlanReference `json:"abort_plan,omitempty"`
	RolloutPlan *savedPlanReference `json:"rollout_plan,omitempty"`
	Next        *savedPlanReference `json:"next,omitempty"`
}

func (m *management) getProductionComparisonDraft(ctx context.Context, a productionComparisonRepairArgs) (any, error) {
	if !api.ValidProductionReplayComparisonID(a.ComparisonID) {
		return nil, invalid("invalid_argument", "pass a lowercase production replay comparison UUID")
	}
	app, err := m.requestApp(ctx, a.App)
	if err != nil {
		return nil, err
	}
	draft, err := m.client.GetProductionReplayDraft(ctx, a.App, a.ComparisonID)
	if err != nil {
		return nil, err
	}
	return m.productionComparisonDraftResult(ctx, a, app.ID, draft), nil
}

func (m *management) verifyProductionComparisonPreview(ctx context.Context, a productionComparisonPreviewArgs) (any, error) {
	if !api.ValidProductionReplayComparisonID(a.ComparisonID) || !api.ValidAppSlug(a.Preview) ||
		!api.ValidDeploymentResponseCheckID(a.DeploymentID) {
		return nil, invalid("invalid_argument", "pass the comparison UUID and exact preview values from draft status")
	}
	app, err := m.requestApp(ctx, a.App)
	if err != nil {
		return nil, err
	}
	draft, err := m.client.GetProductionReplayDraft(ctx, a.App, a.ComparisonID)
	if err != nil {
		return nil, err
	}
	if draft.Preview != a.Preview || draft.DeploymentID != a.DeploymentID {
		return nil, invalid("repair_preview_mismatch", "read draft status again to select the current exact private preview")
	}
	draft, err = m.client.VerifyProductionReplayDraft(ctx, a.App, a.ComparisonID, api.ProductionReplayDraftCheck{DeploymentID: a.DeploymentID})
	if err != nil {
		return nil, err
	}
	return m.productionComparisonDraftResult(ctx, productionComparisonRepairArgs{App: a.App, ComparisonID: a.ComparisonID}, app.ID, draft), nil
}

func (m *management) productionComparisonDraftResult(ctx context.Context, a productionComparisonRepairArgs, appID string, draft api.ProductionReplayDraft) *guardedRead {
	out := productionComparisonDraftResult{
		ProductionReplayDraft: draft, Lookup: &savedPlanReference{Tool: getComparisonDraftTool, Arguments: a},
	}
	if draft.Status == "awaiting_verification" && m.opts.AllowWrites && m.toolListedForContext(ctx, verifyComparisonPreviewTool) {
		args := productionComparisonPreviewArgs{App: a.App, ComparisonID: a.ComparisonID, Preview: draft.Preview, DeploymentID: draft.DeploymentID}
		if err := m.authorizeToolArgs(ctx, args, true); err == nil {
			out.Verify = &savedPlanReference{Tool: verifyComparisonPreviewTool, Arguments: args}
		}
	}
	if release := draft.Production; release != nil && release.Status == "awaiting_promotion" &&
		m.opts.AllowWrites && m.defaultAccess(true) == nil && m.toolListedForContext(ctx, "gregale_plan_promotion") {
		out.Next = &savedPlanReference{Tool: "gregale_plan_promotion", Arguments: planPromotionArgs{
			App: a.App, ComparisonID: a.ComparisonID, Reason: "Promote the verified comparison repair",
		}}
		out.RolloutPlan = &savedPlanReference{Tool: "gregale_plan_promotion", Arguments: planPromotionArgs{
			App: a.App, ComparisonID: a.ComparisonID, Rollout: api.ReleaseAutomationBalanced, Reason: "Canary the verified comparison repair",
		}}
	}
	if release := draft.Production; release != nil {
		out.AbortPlan = m.comparisonAbortPlanReference(ctx, a.App, appID, draft.ComparisonID, "", release.Rollout)
		if release.Status == "rolling_out" {
			out.AdvancePlan = m.comparisonAdvancePlanReference(ctx, a.App, appID, draft.ComparisonID, "", release.DeploymentID, release.Path, release.Rollout)
		}
		switch {
		case release.Rollback != nil && m.toolListedForContext(ctx, "gregale_get_rollback"):
			out.Next = &savedPlanReference{Tool: "gregale_get_rollback", Arguments: rollbackArgs{App: a.App, OperationID: release.Rollback.ID}}
		case release.RollbackAvailable && m.opts.AllowWrites && m.defaultAccess(true) == nil && m.toolListedForContext(ctx, "gregale_plan_rollback"):
			out.Next = &savedPlanReference{Tool: "gregale_plan_rollback", Arguments: planRollbackArgs{
				App: a.App, ComparisonID: a.ComparisonID, Reason: api.ComparisonRollbackReason(a.ComparisonID),
			}}
		}
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		return m.checkIncidentApp(ctx, a.App, appID)
	}}
}
