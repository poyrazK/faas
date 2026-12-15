package mcpmanagement

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

const productionPromotionVerifyTool = "gregale_verify_production_promotion"

type productionPromotionVerifyArgs struct {
	App         string                                  `json:"app" jsonschema:"App slug"`
	AttemptID   string                                  `json:"attempt_id" jsonschema:"Guarded promotion attempt ID"`
	Predecessor bool                                    `json:"predecessor,omitempty" jsonschema:"Use after guarded rollback"`
	Repair      *api.ProductionRepairVerificationTarget `json:"repair,omitempty" jsonschema:"Check the merged repair's original GET"`
}

func registerProductionPromotionVerification(s *mcp.Server, m *management) {
	if m.opts.AllowWrites {
		registerTool(s, m, productionPromotionVerifyTool, "Resume the exact production URL check for an accepted promotion. Requires deploy access and may wake the app. Follow the rollback plan if it fails.", false, m.verifyProductionPromotion)
	}
}

func (m *management) verifyProductionPromotion(ctx context.Context, args productionPromotionVerifyArgs) (any, error) {
	if !m.opts.AllowWrites {
		return nil, invalid("writes_disabled", "production verification needs an app connection with deploy access")
	}
	if !api.ValidAppSlug(args.App) || !api.ValidDeploymentAttemptID(args.AttemptID) ||
		args.Repair != nil && (args.Predecessor || !args.Repair.Valid() || args.Repair.FromPromotion == args.AttemptID) {
		return nil, invalid("invalid_argument", "use the app and original guarded promotion attempt ID")
	}
	app, _, err := m.appEnvironment(ctx, args.App, "", "", true)
	if err != nil {
		return nil, err
	}
	receipt, err := m.client.GetDeploymentPromotionReceipt(ctx, args.App, args.AttemptID)
	if err != nil {
		return nil, err
	}
	if receipt.AttemptID != args.AttemptID || receipt.AppID != app.ID || receipt.Scope != api.DefaultEnvScope || receipt.AcceptedAt.IsZero() ||
		!api.ValidDeploymentResponseCheckID(receipt.DeploymentID) {
		return nil, invalid("invalid_response", "the receipt does not identify the selected app and production promotion")
	}
	result, err := m.checkProductionServing(ctx, args.App, receipt, api.PromotionServingVerificationRequest{Predecessor: args.Predecessor, Repair: args.Repair})
	if err != nil {
		return nil, err
	}
	return &guardedRead{value: result, check: func(ctx context.Context) error {
		fresh, _, err := m.appEnvironment(ctx, args.App, "", "", true)
		if err == nil && fresh.ID != app.ID {
			err = invalid("invalid_response", "app identity changed during production verification")
		}
		if err == nil && args.Repair != nil {
			err = m.checkIncidentApp(ctx, args.App, app.ID)
		}
		return err
	}}, nil
}

func (m *management) checkProductionServing(ctx context.Context, app string, receipt api.DeploymentPromotionReceipt, request api.PromotionServingVerificationRequest) (map[string]any, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var repairPath string
	if request.Repair != nil {
		parent, err := m.requestApp(probeCtx, app)
		if err != nil {
			return nil, err
		}
		if parent.ID != receipt.AppID {
			return nil, invalid("request_access_denied", "the repair belongs to a different app")
		}
		if request.Repair.FromComparison != "" {
			fix, target, err := previewrepro.ReadComparisonFix(probeCtx, m.client, parent, request.Repair.FromComparison)
			if err != nil {
				return nil, err
			}
			if target != *request.Repair || fix.DeploymentID != receipt.DeploymentID || fix.PromotionAttemptID != receipt.AttemptID {
				return nil, invalid("repair_preview_mismatch", "the comparison must match the accepted repair promotion")
			}
			repairPath = fix.Path
		} else if request.Repair.FromIncident != "" {
			repair, target, err := previewrepro.ResolveIncidentFix(probeCtx, m.client, parent, request.Repair.FromIncident)
			if err != nil {
				return nil, err
			}
			if target.VerificationTarget() != *request.Repair {
				return nil, invalid("repair_preview_mismatch", "the repair must match the registered incident draft")
			}
			repairPath = repair.Path
		} else {
			failure, err := m.client.GetPromotionRepairFailure(probeCtx, app, parent.ID, request.Repair.FromPromotion)
			if err != nil {
				return nil, err
			}
			repairPath = failure.ProductionVerificationPath()
		}
		if repairPath == "" {
			return nil, invalid("invalid_response", "the failed response has no exact GET path")
		}
	}
	result, err := m.client.VerifyDeploymentPromotion(probeCtx, app, receipt.AttemptID, request)
	if err != nil {
		return nil, err
	}
	expected := receipt.DeploymentID
	if request.Predecessor {
		expected = receipt.ExpectedServingDeploymentID
	}
	if result.ExpectedDeploymentID != expected || result.Status == api.PromotionServingVerified &&
		(!result.VerifiesExpectedDeployment() || request.Repair != nil && result.ProductionVerificationPath() != repairPath) {
		return nil, invalid("invalid_response", "the response did not verify the selected deployment")
	}
	out := map[string]any{"serving_verification": result}
	switch {
	case request.Repair != nil && request.Repair.FromIncident != "" && (result.Status == api.PromotionServingPending ||
		result.Status == api.PromotionServingUnavailable || result.Status == api.PromotionServingSuperseded):
		out["incident_repair_status"] = savedPlanReference{Tool: incidentRepairStatusTool,
			Arguments: incidentRepairStatusArgs{IncidentID: request.Repair.FromIncident}}
	case request.Repair != nil && request.Repair.FromComparison != "" && result.Status != api.PromotionServingVerified:
		out["comparison_status"] = savedPlanReference{Tool: getComparisonDraftTool,
			Arguments: productionComparisonRepairArgs{App: app, ComparisonID: request.Repair.FromComparison}}
	case request.Repair == nil && !request.Predecessor && (result.Status == api.PromotionServingPending ||
		result.Status == api.PromotionServingSuperseded || result.Status == api.PromotionServingUnavailable &&
		receipt.ServingVerification != nil && receipt.ServingVerification.Production != nil):
		out["deployment_status"] = savedPlanReference{Tool: "gregale_get_deployment", Arguments: deploymentArgs{DeploymentID: receipt.DeploymentID}}
	case result.Status == api.PromotionServingUnavailable:
		out["resume_production_verification"] = productionVerificationReferenceFor(app, receipt.AttemptID, request)
	}
	if !request.Predecessor && result.Status == api.PromotionServingFailed && result.MatchesExpectedDeployment(result.ObservedDeploymentID) && api.ValidDeploymentResponseCheckID(receipt.ExpectedServingDeploymentID) {
		args := planRollbackArgs{App: app, PromotionAttemptID: receipt.AttemptID, Reason: "Production URL verification failed for the promoted deployment"}
		if request.Repair != nil && request.Repair.FromComparison != "" {
			args.PromotionAttemptID, args.ComparisonID = "", request.Repair.FromComparison
			args.Reason = api.ComparisonRollbackReason(args.ComparisonID)
		}
		out["rollback_review"] = savedPlanReference{Tool: "gregale_plan_rollback", Arguments: args}
	}
	if !request.Predecessor && request.Repair == nil {
		if ref := promotionFailureReference(app, receipt.DeploymentID, receipt.AttemptID, &result); ref != nil {
			out["diagnose_failure"] = ref
		}
	}
	return out, nil
}

func promotionFailureReference(app, candidate, attempt string, proof *api.PromotionServingVerification) *savedPlanReference {
	if proof == nil || proof.Status != api.PromotionServingFailed || !proof.MatchesExpectedDeployment(candidate) ||
		!proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) || !api.ValidPromotionServingRequestID(proof.RequestID) ||
		!api.ValidDeploymentAttemptID(attempt) {
		return nil
	}
	return &savedPlanReference{Tool: incidentBundleTool, Arguments: incidentBundleArgs{App: app, PromotionAttemptID: attempt}}
}

func productionRollbackReference(app, predecessor, candidate string) savedPlanReference {
	return savedPlanReference{Tool: "gregale_plan_rollback", Arguments: planRollbackArgs{
		App: app, TargetDeploymentID: predecessor, ExpectedCurrentDeploymentID: candidate,
		Reason: "Production URL verification failed for the promoted deployment",
	}}
}

func productionVerificationReference(app, attempt string, predecessor bool) savedPlanReference {
	return productionVerificationReferenceFor(app, attempt, api.PromotionServingVerificationRequest{Predecessor: predecessor})
}

func productionVerificationReferenceFor(app, attempt string, request api.PromotionServingVerificationRequest) savedPlanReference {
	return savedPlanReference{Tool: productionPromotionVerifyTool, Arguments: productionPromotionVerifyArgs{
		App: app, AttemptID: attempt, Predecessor: request.Predecessor, Repair: request.Repair,
	}}
}

// Recover only acceptance of the exact original request. The serving check
// observes traffic separately and never retries the traffic write.
func (m *management) productionPromotionReceipt(ctx context.Context, p *releasePlan) (api.DeploymentPromotionReceipt, bool) {
	ref, ok := m.promotionOutcomes[p.ID]
	if !ok || p.Scope != api.DefaultEnvScope {
		return api.DeploymentPromotionReceipt{}, false
	}
	receipt, err := m.client.GetDeploymentPromotionReceipt(ctx, p.App, ref.AttemptID)
	return receipt, err == nil && receipt.AttemptID == ref.AttemptID && receipt.AppID == p.AppID &&
		receipt.DeploymentID == ref.CandidateID && receipt.Scope == api.DefaultEnvScope &&
		receipt.RequestHash == ref.RequestHash && !receipt.AcceptedAt.IsZero() && promotionServingMatches(receipt.ExpectedServingDeploymentID, ref.ExpectedServingID)
}

func (m *management) productionPromotionResult(ctx context.Context, p *releasePlan, d *api.DeploymentResponse) any {
	out := releaseResult(p, d)
	if !p.VerifyProduction {
		return out
	}
	if p.StagedPreviewRoute != nil && p.StagedPreviewRoute.Rollout == api.ReleaseAutomationBalanced {
		out["rollout_status"] = savedPreviewRolloutReference(p.StagedPreviewRoute.ComparisonURL)
		return out
	}
	out["production_verification_status"] = api.PromotionServingUnavailable
	request := api.PromotionServingVerificationRequest{Repair: p.RepairVerification}
	if ref, found := m.promotionOutcomes[p.ID]; found {
		out["resume_production_verification"] = productionVerificationReferenceFor(p.App, ref.AttemptID, request)
	}
	receipt, known := m.productionPromotionReceipt(ctx, p)
	if known {
		proof, err := m.checkProductionServing(ctx, p.App, receipt, request)
		if err == nil {
			delete(out, "production_verification_status")
			if proof["incident_repair_status"] != nil || proof["deployment_status"] != nil {
				delete(out, "resume_production_verification")
			}
			for k, v := range proof {
				out[k] = v
			}
		}
	}
	return out
}
