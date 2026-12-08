package apidserver

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) releaseEvidence(ctx context.Context, app state.App, d state.Deployment, response api.DeploymentResponse, approval *api.ReleaseApprovalStatus, rollback *api.RollbackOperation, audit []state.DeploymentAudit, now time.Time) *api.ReleaseEvidence {
	if deploymentScope(d.Scope) != api.DefaultEnvScope || app.PreviewOfSlug != "" ||
		api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityPublic || !app.AcceptsRequestInvocations() || app.AppProtocol == api.AppProtocolGRPC {
		return nil
	}
	evidence := &api.ReleaseEvidence{App: app.Slug, AppID: app.ID}
	if approval != nil {
		evidence.ApprovalState = approval.State
	}
	if reader, ok := s.store.(state.GitHubProductionCheckReader); ok && d.Kind == state.DeploymentKindGitHub && d.StagedResponsePath() != "" {
		check, err := reader.ReadGitHubProductionCheck(ctx, d.ID)
		if err == nil {
			evidence.GitHubProductionCheck = &check.ReleaseGitHubProductionCheck
		} else if !errors.Is(err, state.ErrNotFound) {
			logCustomerFailure(s.log, "read GitHub production check", err)
		}
	}
	staged := apihostingreceipt.StagedDeploymentResponse(response)
	if staged != nil {
		evidence.Automation = s.releaseAutomationEvidence(ctx, app, d)
		evidence.Staging = &api.ReleaseStagingEvidence{Path: staged.Path, Status: staged.Status, HTTPStatus: staged.HTTPStatus, BrowserRunURL: staged.BrowserRunURL}
		check := d.StagedGitHubRequirement()
		evidence.Staging.CheckPolicy = s.deploymentCheckEvidence(ctx, app, d, check)
		if check != nil && check.Policy == nil {
			result := s.stagedGitHubCheck(ctx, app, d, *check, check.JobSelector())
			evidence.Staging.GitHubCheck = &result
		}
		if staged.BrowserCheckRequired {
			evidence.Staging.BrowserStatus = staged.BrowserCheckStatus()
			if staged.BrowserCheck != nil && api.ValidPreviewBrowserCheckTitle(staged.BrowserCheck.FirstFailure) {
				evidence.Staging.FirstFailure = staged.BrowserCheck.FirstFailure
			}
		}
	}
	var receipt api.DeploymentPromotionReceipt
	var receiptErr error
	store, ok := s.store.(state.DeploymentPromotionReceiptLookupStore)
	if ok {
		receipt, receiptErr = store.LatestDefaultDeploymentPromotion(ctx, app.ID, d.ID)
	}
	// Read traffic after the receipt so a cutover during this lookup cannot
	// pair a new promotion with traffic observed before its acceptance.
	deployments, trafficErr := s.store.LiveDeployments(ctx, app.ID)
	if trafficErr == nil {
		evidence.CurrentTraffic = releaseTrafficSnapshot(deployments, time.Now().UTC())
	} else {
		logCustomerFailure(s.log, "read current release traffic", trafficErr)
	}
	if !ok {
		return evidence
	}
	if receiptErr == nil {
		evidence.Promotion = &api.ReleasePromotionEvidence{AttemptID: receipt.AttemptID, AcceptedAt: receipt.AcceptedAt,
			PredecessorDeploymentID: receipt.ExpectedServingDeploymentID, Verification: receipt.ServingVerification}
		if path := receipt.RollbackVerificationPath(); path != "" && api.ValidDeploymentResponseCheckID(receipt.ExpectedServingDeploymentID) {
			if reader, ok := s.store.(state.PromotionRollbackReader); ok {
				op, err := reader.LatestPromotionRollback(ctx, app.ID, d.ID, receipt.ExpectedServingDeploymentID, receipt.AttemptID)
				if err == nil && op.VerificationPath == path {
					evidence.Promotion.Rollback = &op
					rollback = &op
				} else if err != nil && !errors.Is(err, state.ErrNotFound) {
					logCustomerFailure(s.log, "read checked rollback for release timeline", err)
				}
			}
		}
		evidence.ComparisonRepair = s.comparisonReleaseEvidence(ctx, d, receipt, soleReleaseEvidenceTarget(evidence.CurrentTraffic))
		if comparison := evidence.ComparisonRepair; comparison != nil {
			if comparison.Rollout != nil {
				comparison.Rollout.Health = comparisonCanaryHealth(d, receipt, evidence.CurrentTraffic, audit, now)
			}
			evidence.NextAction = comparisonReleaseAction(comparison, receipt, d.ID)
		} else {
			evidence.NextAction = promotionEvidenceAction(evidence, d.ID, rollback)
		}
		if receipt.Automatic {
			policy := api.ReleaseAutomation{Mode: api.ReleaseAutomationDisabled}
			if current := s.releaseAutomationEvidence(ctx, app, d); current != nil {
				policy = *current
			}
			observation := automaticPromotionReceiptStatus(receipt, policy, d)
			evidence.Automation = &observation
			if observation.Phase == "verifying" && evidence.NextAction != nil && evidence.NextAction.Kind == api.ReleaseActionResumeVerification {
				evidence.NextAction = nil
			}
		}
		return evidence
	}
	if !errors.Is(receiptErr, state.ErrNotFound) {
		logCustomerFailure(s.log, "read release promotion evidence", receiptErr)
		return evidence
	}
	if staged != nil && !d.IsAutomaticStagedCanary() {
		evidence.NextAction = s.stagingEvidenceAction(ctx, app, d, response, staged, evidence)
	}
	return evidence
}

func releaseTrafficSnapshot(deployments []state.Deployment, observedAt time.Time) *api.ReleaseTrafficSnapshot {
	traffic := &api.ReleaseTrafficSnapshot{ObservedAt: observedAt, Deployments: []api.ReleaseTrafficDeployment{}}
	for _, d := range deployments {
		if deploymentScope(d.Scope) == api.DefaultEnvScope && d.TrafficPercent > 0 {
			traffic.Deployments = append(traffic.Deployments, api.ReleaseTrafficDeployment{DeploymentID: d.ID, TrafficPercent: d.TrafficPercent})
		}
	}
	return traffic
}

func (s *server) comparisonReleaseEvidence(ctx context.Context, d state.Deployment, receipt api.DeploymentPromotionReceipt, serving string) *api.ReleaseComparisonEvidence {
	checks, ok := s.store.(state.PromotionCheckStore)
	if !ok || receipt.ServingVerification == nil ||
		(len(receipt.ServingVerification.Repairs) == 0 && receipt.ServingVerification.ComparisonCanary == nil) {
		return nil
	}
	check, err := checks.ReadIncidentRepairCheck(ctx, d.AppID, receipt.AttemptID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			logCustomerFailure(s.log, "read comparison release verification", err)
		}
		return nil
	}
	return state.ProjectComparisonRelease(d, receipt, check, serving)
}

func comparisonReleaseAction(e *api.ReleaseComparisonEvidence, receipt api.DeploymentPromotionReceipt, candidate string) *api.ReleaseNextAction {
	if e.SavedPreview {
		if e.Status == api.ReleaseGitHubCheckFailed && api.ValidDeploymentResponseCheckID(receipt.ExpectedServingDeploymentID) {
			return &api.ReleaseNextAction{Kind: api.ReleaseActionReviewRollback, Message: "The saved preview GET failed in production. Review the predecessor rollback.",
				TargetDeploymentID: receipt.ExpectedServingDeploymentID, ExpectedCurrentDeploymentID: candidate}
		}
		if e.PreviewComparisonURL != "" && e.Status != api.ReleaseGitHubCheckVerified && e.Status != api.ReleaseGitHubCheckSuperseded {
			return &api.ReleaseNextAction{Kind: api.ReleaseActionFollowComparisonRepair, URL: e.PreviewComparisonURL, Message: "Open the saved preview comparison to review the rollout and its original GET."}
		}
		return nil
	}
	switch e.Status {
	case api.ReleaseGitHubCheckRollingOut, api.ReleaseGitHubCheckVerifying, api.ReleaseGitHubCheckAborted:
		return &api.ReleaseNextAction{Kind: api.ReleaseActionFollowComparisonRepair, Message: "Follow the comparison repair and its original GET."}
	case api.ReleaseGitHubCheckFailed:
		if api.ValidDeploymentResponseCheckID(receipt.ExpectedServingDeploymentID) {
			return &api.ReleaseNextAction{Kind: api.ReleaseActionReviewRollback, Message: "The comparison GET failed in production. Review the predecessor rollback.",
				TargetDeploymentID: receipt.ExpectedServingDeploymentID, ExpectedCurrentDeploymentID: candidate}
		}
	}
	return nil
}

func (s *server) releaseAutomationEvidence(ctx context.Context, app state.App, d state.Deployment) *api.ReleaseAutomation {
	store, ok := s.store.(state.ReleaseAutomationStore)
	if !ok {
		return nil
	}
	policy, err := store.ReadReleaseAutomation(ctx, app.ID)
	if err != nil || policy.Generation == 0 {
		return nil
	}
	if observation := releaseAutomationCanaryStatus(d, policy); observation != nil {
		return observation
	}
	if policy.Mode == api.ReleaseAutomationEnabled && policy.DeploymentID != "" && !sameReleaseEvidenceID(policy.DeploymentID, d.ID) {
		policy.DeploymentID, policy.Phase, policy.Blocker, policy.Message = "", "", "", ""
	}
	return &policy
}

func soleReleaseEvidenceTarget(traffic *api.ReleaseTrafficSnapshot) string {
	if traffic == nil || len(traffic.Deployments) != 1 || traffic.Deployments[0].TrafficPercent != 100 {
		return ""
	}
	return traffic.Deployments[0].DeploymentID
}

func sameReleaseEvidenceID(a, b string) bool {
	left, err := uuid.Parse(a)
	right, otherErr := uuid.Parse(b)
	return err == nil && otherErr == nil && left != uuid.Nil && left == right
}

func promotionEvidenceAction(e *api.ReleaseEvidence, candidate string, rollback *api.RollbackOperation) *api.ReleaseNextAction {
	current := soleReleaseEvidenceTarget(e.CurrentTraffic)
	p := e.Promotion
	if sameReleaseEvidenceID(current, candidate) {
		if rollback != nil && (rollback.Status == "preparing" || rollback.Status == "ready" || rollback.Status == "blocked" || rollback.Status == "routing") {
			return nil
		}
		if p.Verification == nil || p.Verification.Production == nil {
			return &api.ReleaseNextAction{Kind: api.ReleaseActionResumeVerification, Message: "Resume verification of this promotion on the production URL."}
		}
		if p.Verification.Production.Status == api.PromotionServingFailed && api.ValidDeploymentResponseCheckID(p.PredecessorDeploymentID) {
			return &api.ReleaseNextAction{Kind: api.ReleaseActionReviewRollback, Message: "The production check failed. Review a guarded rollback to the previous serving release.",
				TargetDeploymentID: p.PredecessorDeploymentID, ExpectedCurrentDeploymentID: candidate}
		}
	}
	// The verification endpoint checks whether the captured predecessor is
	// serving. This applies to both guarded rollbacks and other traffic changes.
	if sameReleaseEvidenceID(current, p.PredecessorDeploymentID) &&
		(p.Verification == nil || p.Verification.Predecessor == nil) {
		return &api.ReleaseNextAction{Kind: api.ReleaseActionVerifyPredecessor, Message: "Verify the restored release on the production URL."}
	}
	return nil
}

func (s *server) stagingEvidenceAction(ctx context.Context, app state.App, d state.Deployment, response api.DeploymentResponse, staged *apihostingreceipt.StagedResponse, evidence *api.ReleaseEvidence) *api.ReleaseNextAction {
	if staged.Status == "failed" || response.Status == "failed" {
		return &api.ReleaseNextAction{Kind: api.ReleaseActionOpenStagingCheck, Message: "Inspect the staged application response and build logs.",
			URL: "/dashboard/apps/" + url.PathEscape(app.Slug) + "/deployments/" + url.PathEscape(d.ID)}
	}
	if staged.Status != "verified" || response.Status != "live" || response.TrafficPercent != 0 || state.AbortedCanaryCandidate(d) {
		return nil
	}
	if !api.ValidStagedProductionVerificationPath(staged.Path) {
		return &api.ReleaseNextAction{Kind: api.ReleaseActionOpenStagingCheck,
			Message: "Stage this release with a concrete app-relative GET path without a query or fragment before verified promotion."}
	}
	if d.StagedPreviewRouteBlocked() {
		return &api.ReleaseNextAction{Kind: api.ReleaseActionOpenStagingCheck, Message: "The saved preview route must pass on this exact staged release before promotion."}
	}
	if staged.BrowserCheckRequired && !staged.BrowserCheck.PassedFor(response.CommitSHA, response.ID) {
		return &api.ReleaseNextAction{Kind: api.ReleaseActionOpenStagingCheck, Message: staged.BrowserCheckDetail(), URL: staged.BrowserRunURL}
	}
	if policy := evidence.Staging.CheckPolicy; policy != nil && policy.Status != api.GitHubReleaseCheckPassed {
		status := deploymentCheckBlocker(policy)
		return &api.ReleaseNextAction{Kind: api.ReleaseActionOpenStagingCheck, Message: status.Message, URL: status.URL}
	}
	if check := evidence.Staging.GitHubCheck; check != nil && check.Status != api.GitHubReleaseCheckPassed {
		return &api.ReleaseNextAction{Kind: api.ReleaseActionOpenStagingCheck, Message: check.Detail(), URL: check.RunURL}
	}
	if evidence.ApprovalState == api.ReleaseApprovalStateWaiting {
		return &api.ReleaseNextAction{Kind: api.ReleaseActionReviewApproval, Message: "Review this release's pending approval.", URL: "/dashboard/releases/" + url.PathEscape(d.ID) + "/approval"}
	}
	if evidence.ApprovalState != api.ReleaseApprovalStateApproved && evidence.ApprovalState != api.ReleaseApprovalStateNotRequired {
		return nil
	}
	current := soleReleaseEvidenceTarget(evidence.CurrentTraffic)
	if !sameReleaseEvidenceID(current, staged.PredecessorDeploymentID) {
		return nil
	}
	latest, err := s.store.LatestDeployment(ctx, app.ID)
	if err != nil || !sameReleaseEvidenceID(latest.ID, d.ID) {
		return nil
	}
	if a := evidence.Automation; a != nil && a.Mode == api.ReleaseAutomationEnabled &&
		sameReleaseEvidenceID(a.DeploymentID, d.ID) {
		return nil
	}
	return &api.ReleaseNextAction{Kind: api.ReleaseActionReviewPromotion, Message: "Staging checks passed. Review this release for guarded promotion.",
		TargetDeploymentID: d.ID, ExpectedCurrentDeploymentID: current}
}
