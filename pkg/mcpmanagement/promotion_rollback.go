package mcpmanagement

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/promotionrollback"
)

func (m *management) planEvidenceRollback(ctx context.Context, args planRollbackArgs) (any, error) {
	if args.TargetDeploymentID != "" || args.ExpectedCurrentDeploymentID != "" ||
		args.IncidentID != "" && args.PromotionAttemptID != "" ||
		args.ComparisonID != "" && (args.PromotionAttemptID != "" || args.IncidentID != "" || args.LastPassingDeploymentID != "") {
		return nil, invalid("invalid_argument", "select one evidence source to pin both deployments")
	}
	if args.ComparisonID != "" && !api.ValidProductionReplayComparisonID(args.ComparisonID) {
		return nil, invalid("invalid_argument", "comparison_id must be a Gregale comparison UUID")
	}
	if args.IncidentID != "" {
		if _, valid := api.RegressionIncidentKey(args.IncidentID); !valid {
			return nil, invalid("invalid_argument", "incident_id must be a production regression incident ID")
		}
	}
	if args.IncidentID != "" || args.LastPassingDeploymentID != "" || args.ComparisonID != "" {
		if _, err := m.requestApp(ctx, args.App); err != nil {
			return nil, err
		}
	}
	p, err := m.capturePlan(ctx, args.App, args.Reason, "rollback")
	if err != nil {
		return nil, err
	}
	var selection promotionrollback.Selection
	if args.ComparisonID != "" {
		selection, err = promotionrollback.ResolveComparison(ctx, m.client, p.App, args.ComparisonID, p.Reason)
	} else if args.IncidentID != "" {
		selection, err = promotionrollback.ResolveIncident(ctx, m.client, p.App, args.IncidentID, p.Reason)
	} else if args.LastPassingDeploymentID != "" {
		selection, err = promotionrollback.ResolveLastPassing(ctx, m.client, p.App, args.PromotionAttemptID, args.LastPassingDeploymentID, p.Reason)
	} else {
		selection, err = promotionrollback.Resolve(ctx, m.client, p.App, args.PromotionAttemptID, p.Reason)
	}
	if err != nil {
		return nil, err
	}
	if selection.AppID != p.AppID || !promotionServingMatches(selection.CurrentID, p.ExpectedCurrentID) {
		return nil, invalid("rollback_current_changed", "the reviewed release must still serve all production traffic")
	}
	if selection.RestoreLastPassing {
		p.RollbackPassing, err = selection.ReviewLastPassing(ctx, m.client)
		if err != nil {
			return nil, err
		}
	}
	checks, err := selection.Review(ctx, m.client)
	if err != nil {
		return nil, err
	}
	p.PromotionAttemptID, p.TargetDeploymentID = selection.PromotionAttemptID, selection.TargetID
	p.RollbackPath = selection.Path
	p.TrafficEffect = "Restore the predecessor recorded by this promotion after rollback checks. The promoted release must still serve all traffic. Verify the restored production response after routing commits."
	if selection.RestoreLastPassing {
		p.RollbackChecks = checks
		p.TrafficEffect = "Restore the last passing release for the recorded GET after rollback checks. The failing release must still serve all traffic. Verify the same GET after routing commits."
	}
	if selection.IncidentID != "" {
		p.RegressionIncidentID, p.RollbackPath = selection.IncidentID, selection.Path
		p.RollbackChecks = checks
		p.TrafficEffect = "Restore the exact regression baseline after rollback checks. The failing release must still serve all traffic. Verify the recorded GET route after routing commits."
	}
	if selection.ComparisonID != "" {
		p.RollbackComparisonID, p.RollbackChecks = selection.ComparisonID, checks
		p.TrafficEffect = "Restore the exact predecessor of the failed comparison repair and verify its original GET. The failed release must still serve all production traffic."
	}
	return m.savePlan(p)
}

// Called with the plan lock held. Look for committed intent before evaluating
// the current release, which can legitimately change during a completed rollback.
func (m *management) applyEvidenceRollback(ctx context.Context, p *releasePlan) (any, error) {
	selection := promotionrollback.Selection{
		App: p.App, AppID: p.AppID, PromotionAttemptID: p.PromotionAttemptID,
		IncidentID: p.RegressionIncidentID, ComparisonID: p.RollbackComparisonID, Path: p.RollbackPath, RestoreLastPassing: p.RollbackPassing != nil,
		TargetID: p.TargetDeploymentID, CurrentID: p.ExpectedCurrentID, Reason: p.Reason,
	}
	if p.RegressionIncidentID != "" || p.RollbackPassing != nil || p.RollbackComparisonID != "" {
		app, err := m.requestApp(ctx, p.App)
		if err != nil {
			return nil, err
		}
		if app.ID != p.AppID {
			return nil, invalid("plan_stale", "the original app is no longer authorized")
		}
	}
	var operation api.RollbackOperation
	ref, attempted := m.rollbackOutcomes[p.ID]
	if p.attempted {
		if !attempted || !validRollbackOutcomeLookup(ref) {
			return nil, invalid("invalid_plan", "the original rollback attempt is unavailable")
		}
		var err error
		operation, err = selection.Read(ctx, m.client, ref.AttemptID)
		if err != nil {
			return nil, err
		}
	}
	if operation.ID == "" {
		if err := m.verifyBaseline(ctx, p); err != nil {
			return nil, err
		}
		if _, err := m.prepareRollbackOutcome(ctx, p); err != nil {
			return nil, err
		}
		p.attempted = true
		if err := m.persistPlans(); err != nil {
			return nil, err
		}
		var err error
		operation, err = selection.Submit(ctx, m.client, m.rollbackOutcomes[p.ID].AttemptID)
		if err != nil {
			var problem *api.APIError
			if errors.As(err, &problem) && problem.Problem.Status == http.StatusPreconditionRequired &&
				problem.Problem.Code == api.CodeApprovalRequired && problem.Problem.AgentApproval != nil {
				if expiry, parseErr := time.Parse(time.RFC3339, problem.Problem.AgentApproval.ExpiresAt); parseErr == nil &&
					expiry.After(p.ExpiresAt) && !expiry.After(time.Now().Add(api.AgentApprovalTTL)) {
					p.ExpiresAt = expiry
					if persistErr := m.persistPlans(); persistErr != nil {
						return nil, persistErr
					}
				}
			}
			return nil, err
		}
	}
	deployment, err := m.client.GetDeployment(ctx, p.TargetDeploymentID)
	if err != nil {
		return nil, err
	}
	if deployment.AppID != p.AppID || deployment.ID != p.TargetDeploymentID || normalizedScope(deployment.Scope) != p.Scope {
		return nil, invalid("invalid_response", "the rollback target changed")
	}
	deployment.RollbackOperation = &operation
	if p.result == nil {
		p.result = &deployment
		if err := m.persistPlans(); err != nil {
			return nil, err
		}
	}
	out := releaseResult(p, &deployment)
	if p.RegressionIncidentID != "" {
		out["incident_id"] = p.RegressionIncidentID
	} else {
		out["promotion_attempt_id"] = p.PromotionAttemptID
	}
	if p.RollbackComparisonID != "" {
		out["comparison_id"] = p.RollbackComparisonID
	}
	resume := savedPlanReference{Tool: "gregale_apply_rollback", Arguments: applyArgs{PlanID: p.ID}}
	if operation.PromotionAttemptID != "" {
		out["rollback_status"] = savedPlanReference{Tool: "gregale_get_rollback", Arguments: rollbackArgs{App: p.App, OperationID: operation.ID}}
		if operation.ServingVerification != nil {
			proof, err := selection.Verify(ctx, m.client, operation)
			if err != nil {
				return nil, err
			}
			out["serving_verification"] = proof
		}
		return out, nil
	}
	switch operation.Status {
	case "failed":
		return out, nil
	case "complete":
		proof, err := selection.Verify(ctx, m.client, operation)
		if err != nil {
			out["production_verification_status"] = api.PromotionServingUnavailable
			out["resume_rollback"] = resume
			return out, nil //nolint:nilerr // The accepted rollback is retained and exposes a verification retry.
		}
		out["serving_verification"] = proof
		if proof.Status == api.PromotionServingUnavailable {
			out["resume_rollback"] = resume
		}
	default:
		out["resume_rollback"] = resume
	}
	return out, nil
}
