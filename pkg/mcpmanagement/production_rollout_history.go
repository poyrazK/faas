package mcpmanagement

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
)

const listProductionRolloutOutcomesTool = "gregale_list_rollout_outcomes"

type productionRolloutHistoryArgs struct {
	App       string `json:"app" jsonschema:"Production app slug with diagnostic consent"`
	Status    string `json:"status,omitempty" jsonschema:"Filter by verified, failed or aborted"`
	AttemptID string `json:"attempt_id,omitempty" jsonschema:"Read one exact promotion attempt"`
	Before    string `json:"before,omitempty" jsonschema:"The next_before cursor from the previous page"`
	Limit     int    `json:"limit,omitempty" jsonschema:"Maximum results, from 1 to 100, default 20"`
}

type productionRolloutHistoryItem struct {
	api.ProductionRolloutHistoryEntry
	RollbackPlan    *savedPlanReference `json:"rollback_plan,omitempty"`
	RequestEvidence *savedPlanReference `json:"request_evidence,omitempty"`
	Repair          *savedPlanReference `json:"repair,omitempty"`
}

type productionRolloutHistoryResult struct {
	App            string                         `json:"app"`
	AppID          string                         `json:"app_id"`
	Scope          string                         `json:"scope"`
	Items          []productionRolloutHistoryItem `json:"items"`
	CurrentTraffic *api.ReleaseTrafficSnapshot    `json:"current_traffic,omitempty"`
	NextBefore     string                         `json:"next_before,omitempty"`
}

func (m *management) listProductionRolloutOutcomes(ctx context.Context, args productionRolloutHistoryArgs) (any, error) {
	app, err := m.requestApp(ctx, args.App)
	if err != nil {
		return nil, err
	}
	history, err := m.client.ListProductionRolloutOutcomes(ctx, args.App, api.ProductionRolloutHistoryOptions{
		Status: args.Status, AttemptID: args.AttemptID, Before: args.Before, Limit: args.Limit,
	})
	if err != nil {
		return nil, err
	}
	if history.App != args.App || history.AppID != app.ID || history.Scope != api.DefaultEnvScope {
		return nil, invalid("invalid_response", "rollout history did not match the authorized production app")
	}
	out := productionRolloutHistoryResult{
		App: history.App, AppID: history.AppID, Scope: history.Scope, NextBefore: history.NextBefore,
		CurrentTraffic: history.CurrentTraffic, Items: make([]productionRolloutHistoryItem, 0, len(history.Items)),
	}
	for _, row := range history.Items {
		if !api.ValidProductionRolloutOutcomeStatus(row.Status) || !api.ValidDeploymentAttemptID(row.PromotionAttemptID) ||
			!api.ValidDeploymentResponseCheckID(row.DeploymentID) || !api.ValidProductionReplayComparisonID(row.ComparisonID) ||
			args.Status != "" && row.Status != args.Status || args.AttemptID != "" && row.PromotionAttemptID != args.AttemptID {
			return nil, invalid("invalid_response", "rollout history contained an invalid or mismatched attempt")
		}
		item := productionRolloutHistoryItem{
			ProductionRolloutHistoryEntry: row,
			RollbackPlan:                  m.comparisonOutcomeRollbackReference(ctx, args.App, row.ProductionRolloutOutcome),
		}
		if row.SavedPreviewRepairFailure() != nil && m.toolListedForContext(ctx, getPromotionRepairTool) {
			item.Repair = &savedPlanReference{Tool: getPromotionRepairTool, Arguments: promotionRepairArgs{
				App: args.App, PromotionAttemptID: row.PromotionAttemptID,
			}}
		}
		if investigation := row.Investigation; investigation != nil {
			proof := row.InvestigationFailure()
			if proof == nil || !api.ValidDeploymentResponseCheckID(investigation.ID) {
				return nil, invalid("invalid_response", "rollout investigation did not match an attributed failure")
			}
			const evidenceTool = "gregale_get_request_evidence"
			if row.SavedPreview && investigation.Telemetry != nil && investigation.Telemetry.Status == "available" &&
				api.ValidPromotionServingRequestID(proof.RequestID) && m.toolListedForContext(ctx, evidenceTool) {
				item.RequestEvidence = &savedPlanReference{Tool: evidenceTool, Arguments: requestArgs{App: args.App, RequestID: proof.RequestID}}
			}
		}
		out.Items = append(out.Items, item)
	}
	return &guardedRead{value: out, check: func(ctx context.Context) error {
		return m.checkIncidentApp(ctx, args.App, app.ID)
	}}, nil
}
