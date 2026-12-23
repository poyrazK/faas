package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	promotionCheckPoll   = 5 * time.Second
	promotionCheckWindow = 3 * time.Minute
	promotionCheckBatch  = 4
)

func (s *server) runPromotionCheckWorker(ctx context.Context) {
	store, ok := s.store.(state.PromotionCheckStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(promotionCheckPoll)
	defer ticker.Stop()
	for ctx.Err() == nil {
		s.runPromotionCheckPass(ctx, store)
		if activation, ok := s.store.(state.FirstGitActivationStore); ok && ctx.Err() == nil {
			s.runFirstGitActivationCheckPass(ctx, activation)
		}
		if rollback, ok := s.store.(state.RollbackCheckStore); ok && ctx.Err() == nil {
			s.runRollbackCheckPass(ctx, rollback)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) runPromotionCheckPass(ctx context.Context, store state.PromotionCheckStore) {
	claims, err := store.ClaimPromotionChecks(ctx, promotionCheckBatch)
	if err != nil {
		logCustomerFailure(s.log, "claim production promotion checks", err)
		return
	}
	for _, claim := range claims {
		if ctx.Err() != nil {
			return
		}
		if claim.ComparisonCanary || claim.Repair != nil && claim.Repair.Rollout == api.ReleaseAutomationBalanced {
			checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			if err := s.runComparisonCanaryCheck(checkCtx, store, claim); err != nil {
				logCustomerFailure(s.log, "check comparison canary", err)
			}
			cancel()
			continue
		}
		checkCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		proof := s.checkProductionServing(checkCtx, claim.AppID, claim.DeploymentID, claim.Path, claim.AcceptedAt, claim.Repair != nil || claim.StagedPreviewRoute)
		cancel()
		if proof.Status == api.PromotionServingPending {
			continue // The lease expires and lets another pass retry.
		}
		if err := store.CompletePromotionCheck(ctx, claim, proof); err != nil {
			logCustomerFailure(s.log, "record production promotion check", err)
		}
	}
}

func (s *server) runRollbackCheckPass(ctx context.Context, store state.RollbackCheckStore) {
	claims, err := store.ClaimRollbackChecks(ctx, promotionCheckBatch)
	if err != nil {
		logCustomerFailure(s.log, "claim rollback production checks", err)
		return
	}
	for _, claim := range claims {
		if ctx.Err() != nil {
			return
		}
		checkCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		proof := s.checkProductionServing(checkCtx, claim.AppID, claim.TargetID, claim.Path, claim.CompletedAt, true)
		cancel()
		if proof.Status == api.PromotionServingPending {
			continue
		}
		if err := store.CompleteRollbackCheck(ctx, claim, proof); err != nil {
			logCustomerFailure(s.log, "record rollback production check", err)
		}
	}
}

func (s *server) checkProductionServing(ctx context.Context, appID, deploymentID, path string, committedAt time.Time, exactPath bool) api.PromotionServingVerification {
	now := time.Now().UTC()
	expired := !now.Before(committedAt.Add(promotionCheckWindow))
	result := api.PromotionServingVerification{Status: api.PromotionServingPending, ExpectedDeploymentID: deploymentID, CheckedAt: now}
	if expired {
		result.Status = api.PromotionServingUnavailable
	}
	app, err := s.store.AppByID(ctx, appID)
	if err != nil {
		return result
	}
	validPath := api.ValidProbePath(path)
	if exactPath {
		validPath = validPath && api.ValidPreviewReviewPath(path)
	}
	if app.Status != state.AppActive || !supportsReleaseAutomation(app) || !validPath {
		result.Status = api.PromotionServingUnavailable
		return result
	}
	if expired {
		current, err := s.soleProductionDeployment(ctx, app.ID)
		if err == nil && !result.MatchesExpectedDeployment(current) {
			result.Status = api.PromotionServingSuperseded
		}
		return result
	}
	proof := s.observeProductionPath(ctx, app, deploymentID, path)
	if proof.Status == api.PromotionServingSuperseded {
		result.Status, result.CheckedAt = proof.Status, proof.CheckedAt
		return result
	}
	if (!exactPath || proof.ProductionVerificationPath() == path) &&
		proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) &&
		!proof.CheckedAt.Before(committedAt) &&
		(proof.Status == api.PromotionServingVerified && proof.VerifiesExpectedDeployment() ||
			proof.Status == api.PromotionServingFailed && proof.HTTPStatus >= 300 && proof.HTTPStatus <= 599) {
		return proof
	}
	// A successful response from a predecessor while routing propagates is
	// inconclusive, as are transient probe and attribution failures.
	return result
}
