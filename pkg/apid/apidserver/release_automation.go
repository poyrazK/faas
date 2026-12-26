package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	releaseAutomationPoll        = 5 * time.Second
	releaseAutomationBatch       = 4
	releaseAutomationProofWindow = 10 * time.Minute
)

func supportsReleaseAutomation(app state.App) bool {
	return app.Type == state.AppTypeApp && app.PreviewOfSlug == "" && app.AcceptsRequestInvocations() &&
		api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityPublic && !strings.EqualFold(app.AppProtocol, api.AppProtocolGRPC)
}

func (s *server) releaseAutomationPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	store, ok := s.store.(state.ReleaseAutomationStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("release automation is unavailable"))
		return
	}
	if r.Method == http.MethodGet {
		policy, err := store.ReadReleaseAutomation(r.Context(), app.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read release automation"))
			return
		}
		if policy.DeploymentID != "" {
			d, err := s.store.DeploymentByID(r.Context(), policy.DeploymentID)
			if err == nil && sameReleaseEvidenceID(d.AppID, app.ID) {
				if observation := releaseAutomationCanaryStatus(d, policy); observation != nil {
					policy = *observation
				}
			}
		}
		writeJSON(w, http.StatusOK, policy)
		return
	}
	var body api.SetReleaseAutomationRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, 1024) {
		return
	}
	if body.Enabled == nil || body.ExpectedGeneration == nil || *body.ExpectedGeneration < 0 {
		api.WriteProblem(w, api.ErrValidation("enabled and a non-negative expected_generation are required"))
		return
	}
	if body.Rollout != "" && (!*body.Enabled || (body.Rollout != api.ReleaseAutomationDirect && body.Rollout != api.ReleaseAutomationBalanced)) {
		api.WriteProblem(w, api.ErrValidation("select direct or balanced when enabling release automation"))
		return
	}
	if *body.Enabled && (!supportsReleaseAutomation(app) || !acct.Plan.TrafficSplitAllowed()) {
		api.WriteProblem(w, api.ErrValidation("automatic promotion requires a public HTTP app with production traffic splitting"))
		return
	}
	if *body.Enabled {
		if _, err := s.store.GetGithubInstallBindingForApp(r.Context(), app.ID, acct.ID); err != nil {
			api.WriteProblem(w, api.ErrValidation("bind this app to a GitHub production branch before enabling automatic promotion"))
			return
		}
	}
	policy, err := store.SetReleaseAutomation(r.Context(), app.ID, *body.Enabled, *body.ExpectedGeneration, body.Rollout)
	switch {
	case errors.Is(err, state.ErrReleaseAutomationChanged):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "release_automation_changed", "Release automation changed", "Read the latest settings and retry your decision."))
	case errors.Is(err, state.ErrReleaseAutomationRollback):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "release_automation_rollback_pending", "Production rollback in progress", "Wait for the rollback to settle before resuming automatic promotion."))
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not update release automation"))
	default:
		if s.audit != nil && policy.Generation != *body.ExpectedGeneration {
			actor := actorAccount(r, acct)
			s.audit.Emit(r.Context(), "release.automation_policy_changed", &actor.ID, map[string]any{"app_id": app.ID, "mode": policy.Mode, "generation": policy.Generation})
		}
		writeJSON(w, http.StatusOK, policy)
	}
}

func (s *server) runReleaseAutomationWorker(ctx context.Context) {
	store, ok := s.store.(state.ReleaseAutomationStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(releaseAutomationPoll)
	defer ticker.Stop()
	for {
		s.runReleaseAutomationPass(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) runReleaseAutomationPass(ctx context.Context, store state.ReleaseAutomationStore) {
	claims, err := store.ClaimReleaseAutomation(ctx, time.Now().Add(time.Minute), releaseAutomationBatch)
	if err != nil {
		logCustomerFailure(s.log, "claim automatic production promotions", err)
	}
	for _, claim := range claims {
		checkCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		result := s.checkReleaseAutomationCandidate(checkCtx, store, claim)
		cancel()
		next := time.Now().Add(15 * time.Second)
		if result.DeploymentID == "" {
			next = time.Now().Add(30 * time.Second)
		}
		if err := store.CompleteReleaseAutomationCheck(ctx, claim, result, next); err != nil {
			logCustomerFailure(s.log, "record automatic production promotion status", err)
		}
	}
	s.verifyAutomaticPromotions(ctx, store)
}

func (s *server) checkReleaseAutomationCandidate(ctx context.Context, store state.ReleaseAutomationStore, claim state.ReleaseAutomationClaim) api.ReleaseAutomation {
	d, err := store.LatestReleaseAutomationCandidate(ctx, claim.AppID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && (int64(d.Revision) <= claim.AfterRevision || d.Kind != state.DeploymentKindGitHub || d.StagedResponsePath() == "" || d.RebuildSource() != nil)) {
		return api.ReleaseAutomation{Phase: "waiting_for_release", Message: "Waiting for a new staged production release."}
	}
	if err != nil {
		return api.ReleaseAutomation{Phase: "blocked", Blocker: "candidate_unavailable", Message: "Could not read the latest staged release."}
	}
	if observation := releaseAutomationCanaryStatus(d, claim.ReleaseAutomation); observation != nil {
		return *observation
	}
	if claim.Phase == "superseded" && sameReleaseEvidenceID(claim.DeploymentID, d.ID) {
		return claim.ReleaseAutomation
	}
	receipts, ok := s.store.(state.DeploymentPromotionReceiptLookupStore)
	if !ok {
		return automaticPromotionBlocked(d.ID, api.ErrCapacity("deployment promotion receipts are unavailable"))
	}
	if d.Status == state.DeployLive && d.TrafficPercent == 100 {
		receipt, err := receipts.LatestDefaultDeploymentPromotion(ctx, d.AppID, d.ID)
		if err == nil && receipt.Automatic {
			return automaticPromotionReceiptStatus(receipt, claim.ReleaseAutomation, d)
		}
		return api.ReleaseAutomation{DeploymentID: d.ID, Phase: "serving", Message: "The staged release is already serving production."}
	}
	app, err := s.store.AppByID(ctx, d.AppID)
	if err != nil {
		return automaticPromotionBlocked(d.ID, api.ErrCapacity("could not read the app"))
	}
	acct, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil || !acct.MayDeploy() || !acct.Plan.TrafficSplitAllowed() || !supportsReleaseAutomation(app) || app.Status != state.AppActive {
		return automaticPromotionBlocked(d.ID, api.NewProblem(http.StatusConflict, "automatic_promotion_ineligible", "Automatic promotion is unavailable for this app", "Check the app and account status."))
	}
	response := api.DeploymentResponse{ID: d.ID, AppID: d.AppID, Status: string(d.Status), TrafficPercent: d.TrafficPercent,
		CommitSHA: d.CommitSHA, SourceURL: d.SourceURL, StageState: d.StageState, APIHostingReceipt: d.APIHostingReceipt}
	staged := apihostingreceipt.StagedDeploymentResponse(response)
	if d.Status != state.DeployLive || d.TrafficPercent != 0 || d.ServingEndedAt != nil || staged == nil || staged.Status != "verified" {
		return automaticPromotionBlocked(d.ID, api.NewProblem(http.StatusConflict, "staged_response_not_verified", "Waiting for a verified staged response", "The exact release must pass its staged HTTP check at zero traffic."))
	}
	if p := s.approvalTrafficProblem(ctx, app, d); p != nil {
		return automaticPromotionBlocked(d.ID, p)
	}
	reviews, ok := s.store.(state.ReleaseReviewStore)
	if !ok {
		return automaticPromotionBlocked(d.ID, api.ErrCapacity("release review is unavailable"))
	}
	review, err := reviews.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
	if err != nil {
		return automaticPromotionBlocked(d.ID, api.ErrCapacity("could not read the current production release"))
	}
	if !sameReleaseEvidenceID(review.LatestDeploymentID, d.ID) {
		return api.ReleaseAutomation{DeploymentID: d.ID, Phase: "superseded", Blocker: "newer_release", Message: "A newer production release was accepted."}
	}
	if len(review.ServingDeploymentIDs) != 1 || !sameReleaseEvidenceID(review.ServingDeploymentIDs[0], staged.PredecessorDeploymentID) {
		return automaticPromotionBlocked(d.ID, api.ErrTrafficServingChanged())
	}
	if p := s.enforceSecurityPostureGate(ctx, app); p != nil {
		return automaticPromotionBlocked(d.ID, p)
	}

	attempt, err := state.AutomaticPromotionAttemptID(d.ID)
	if err != nil {
		return automaticPromotionBlocked(d.ID, api.ErrInternal("invalid staged release identity"))
	}
	predecessor := review.ServingDeploymentIDs[0]
	percent := 100
	if claim.Rollout == api.ReleaseAutomationBalanced {
		if !s.canaryWorkerReady(ctx) {
			return automaticPromotionBlocked(d.ID, automaticStagedCanaryWorkerProblem())
		}
		percent = state.BalancedStagedRollout().FirstPercent
	} else {
		req := api.UpdateDeploymentTrafficRequest{TrafficPercent: 100, ExpectedServingDeploymentID: &predecessor}
		ctx = state.ContextWithDeploymentPromotion(ctx, attempt, req)
	}
	if p := s.trafficIngressProblem(ctx, app, d, percent); p != nil {
		return automaticPromotionBlocked(d.ID, p)
	}
	ctx = state.WithReleaseAutomationFence(ctx, claim, d, review)
	ctx = context.WithValue(ctx, bindingReleaseWorkerReadsKey{}, true)
	request := (&http.Request{}).WithContext(ctx)
	var updated state.Deployment
	problem, err := s.withBindingReleaseTraffic(request, acct, app, d, percent, func(ctx context.Context) error {
		if p := s.verifyAutomaticPromotionBranch(ctx, app, d); p != nil {
			return p
		}
		// Approval, the platform pause and release freezes are checked again
		// after remote evidence reads, immediately before the guarded write.
		if p := s.approvalTrafficProblem(ctx, app, d); p != nil {
			return p
		}
		if p, _ := s.checkReleaseFreeze(request.WithContext(ctx), acct, app, api.DefaultEnvScope, ""); p != nil {
			return p
		}
		ctx = state.WithTrafficSplitReleaseLimit(ctx, api.TrafficSplitMaxReleases(app.MaxConcurrency, acct.Plan))
		var writeErr error
		updated, writeErr = s.store.UpdateDeploymentTraffic(ctx, d.ID, percent, predecessor)
		return writeErr
	})
	if problem != nil {
		return automaticPromotionBlocked(d.ID, problem)
	}
	if err != nil && !errors.Is(err, state.ErrDeploymentPromotionAttemptAccepted) {
		if p := api.AsProblem(err); p != nil {
			return automaticPromotionBlocked(d.ID, p)
		}
		if errors.Is(err, state.ErrSafeReleaseLeaseUnavailable) {
			return automaticPromotionBlocked(d.ID, automaticStagedCanaryWorkerProblem())
		}
		if errors.Is(err, state.ErrTrafficChangeDuringCanary) {
			return automaticPromotionBlocked(d.ID, api.NewProblem(http.StatusConflict, "another_canary_active", "Another canary is receiving traffic", "Wait for the active production canary to settle."))
		}
		if errors.Is(err, state.ErrReleaseAutomationChanged) || errors.Is(err, state.ErrReleaseReviewChanged) ||
			errors.Is(err, state.ErrTrafficServingChanged) {
			return automaticPromotionBlocked(d.ID, api.NewProblem(http.StatusConflict, "automatic_promotion_changed", "The reviewed production release changed", "The automatic promotion did not change traffic."))
		}
		logCustomerFailure(s.log, "automatic production promotion", err)
		return automaticPromotionBlocked(d.ID, api.ErrCapacity("could not apply the guarded production promotion"))
	}
	if err == nil && s.audit != nil {
		action := "release.automatically_promoted"
		if claim.Rollout == api.ReleaseAutomationBalanced {
			action = "release.automatic_canary_started"
		}
		s.audit.Emit(ctx, action, &acct.ID,
			map[string]any{"app_id": app.ID, "deployment_id": d.ID, "attempt_id": attempt, "predecessor_deployment_id": predecessor})
	}
	if observation := releaseAutomationCanaryStatus(updated, claim.ReleaseAutomation); observation != nil {
		return *observation
	}
	return api.ReleaseAutomation{DeploymentID: d.ID, Phase: "verifying", Message: "Production traffic switched. Verifying the canonical URL."}
}

func (s *server) verifyAutomaticPromotionBranch(ctx context.Context, app state.App, d state.Deployment) *api.Problem {
	src, github := strings.CutPrefix(d.SourceURL, "github://")
	repo, sha, pinned := strings.Cut(src, "@")
	if !github || !pinned || sha != d.CommitSHA || !api.ValidAgentRepository(repo) ||
		!api.ValidSourceConfigurationCommit(d.CommitSHA) || d.GitHubSourceRef == "" || d.GitHubInstallationID <= 0 {
		return api.ErrSourceRefStale("the staged release has no verifiable bound production source")
	}
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, app.AccountID)
	if err != nil || binding.InstallID != d.GitHubInstallationID || binding.ProductionBranch != d.GitHubSourceRef ||
		!strings.EqualFold(binding.RepoFullName, repo) {
		return api.ErrSourceRefStale("the app's bound production source changed since staging")
	}
	checkCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return s.verifyPinnedSourceBranch(checkCtx, app.AccountID, binding.InstallID, repo, binding.ProductionBranch, d.CommitSHA)
}

func automaticPromotionBlocked(id string, p *api.Problem) api.ReleaseAutomation {
	if p.Code == api.CodeSourceRefStale {
		return api.ReleaseAutomation{DeploymentID: id, Phase: "superseded", Blocker: p.Code, Message: p.Title}
	}
	return api.ReleaseAutomation{DeploymentID: id, Phase: "blocked", Blocker: p.Code, Message: p.Title}
}

func automaticStagedCanaryWorkerProblem() *api.Problem {
	return api.NewProblem(http.StatusServiceUnavailable, "canary_worker_unavailable", "Waiting for the canary worker", "The staged release stays at zero traffic until rollout monitoring is ready.")
}

func releaseAutomationCanaryStatus(d state.Deployment, policy api.ReleaseAutomation) *api.ReleaseAutomation {
	if d.CanaryPreset != api.ReleaseAutomationBalanced || d.CanaryTotalSteps == 0 || !d.IsAutomaticStagedCanary() {
		return nil
	}
	out := api.ReleaseAutomation{
		Mode: policy.Mode, Generation: policy.Generation, Rollout: api.ReleaseAutomationBalanced,
		DeploymentID: d.ID, CanaryTotalSteps: d.CanaryTotalSteps, CanaryStep: min(d.CanaryStep+1, d.CanaryTotalSteps),
	}
	decision := release.DecodeDecision(d.RolloutDecision)
	switch d.RolloutState {
	case "pending", "rolling_out":
		out.Phase, out.Message = "rolling_out", fmt.Sprintf("Canary is receiving %d%% of production traffic.", d.TrafficPercent)
		if decision != nil && decision.Kind == api.RolloutDecisionHold && decision.Step == d.CanaryStep {
			out.Phase, out.Blocker = "held", decision.Rule
			if decision.Summary != "" {
				out.Message = decision.Summary
			}
		}
	case "aborted":
		out.Phase, out.Blocker, out.Message = "aborted", "canary_aborted", d.RolloutAbortedReason
		if decision != nil && decision.Kind == api.RolloutDecisionAbort && decision.Rule != "" {
			out.Blocker = decision.Rule
		}
		if out.Message == "" {
			out.Message = "The staged canary was aborted."
		}
	default:
		return nil
	}
	return &out
}

func automaticPromotionReceiptStatus(receipt api.DeploymentPromotionReceipt, policy api.ReleaseAutomation, d state.Deployment) api.ReleaseAutomation {
	out := api.ReleaseAutomation{Mode: policy.Mode, Generation: policy.Generation, Rollout: api.ReleaseAutomationDirect, DeploymentID: receipt.DeploymentID}
	if d.IsAutomaticStagedCanary() {
		out.Rollout = api.ReleaseAutomationBalanced
		out.CanaryTotalSteps = state.BalancedStagedRollout().TotalSteps
		out.CanaryStep = out.CanaryTotalSteps
	}
	if receipt.ServingVerification != nil && receipt.ServingVerification.Production != nil {
		if receipt.ServingVerification.Production.Status == api.PromotionServingVerified {
			out.Phase, out.Message = "verified", "Production responded from this release."
		} else {
			out.Phase, out.Blocker, out.Message = "verification_failed", "production_response_failed", "The production response check failed."
		}
	} else if time.Since(receipt.AcceptedAt) < releaseAutomationProofWindow {
		out.Phase, out.Message = "verifying", "Production traffic switched. Verifying the canonical URL."
	} else {
		out.Phase, out.Blocker, out.Message = "verification_unavailable", "production_response_unavailable", "Production verification needs another attempt."
	}
	return out
}

func (s *server) verifyAutomaticPromotions(ctx context.Context, store state.ReleaseAutomationStore) {
	receipts, receivable := s.store.(state.DeploymentPromotionReceiptStore)
	recorder, recordable := s.store.(state.PromotionServingVerificationStore)
	if !receivable || !recordable {
		return
	}
	now := time.Now()
	due, err := store.ClaimAutomaticPromotionProofs(ctx, now.Add(-releaseAutomationProofWindow), now.Add(40*time.Second), releaseAutomationBatch)
	if err != nil {
		logCustomerFailure(s.log, "read pending automatic production verifications", err)
		return
	}
	for _, ref := range due {
		func() {
			probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			app, err := s.store.AppByID(probeCtx, ref.AppID)
			if err != nil || !supportsReleaseAutomation(app) {
				return
			}
			receipt, err := receipts.DeploymentPromotionReceipt(probeCtx, app.ID, ref.AttemptID)
			if err != nil || !receipt.Automatic {
				return
			}
			proof := s.observeDeploymentPromotion(probeCtx, app, receipt, false)
			// A gateway can briefly still route to the predecessor while
			// it consumes the committed traffic notification. Retry that
			// observation instead of persisting it as a candidate failure.
			if (proof.Status == api.PromotionServingVerified || proof.Status == api.PromotionServingFailed) &&
				sameReleaseEvidenceID(proof.ObservedDeploymentID, receipt.DeploymentID) {
				if saved, err := recorder.SavePromotionServingVerification(probeCtx, receipt, false, proof); err != nil {
					logCustomerFailure(s.log, "record automatic production verification", err)
				} else {
					s.recordRollbackServingProof(probeCtx, app, saved)
				}
			}
		}()
	}
}
