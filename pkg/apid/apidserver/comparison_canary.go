package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/deploystaging"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) runComparisonCanaryCheck(ctx context.Context, promotions state.PromotionCheckStore, claim state.PromotionCheckClaim) error {
	checks, ok := s.store.(state.ComparisonCanaryStore)
	if !ok {
		return state.ErrInvalidArgument
	}
	receipt, err := checks.DeploymentPromotionReceipt(ctx, claim.AppID, claim.AttemptID)
	if err != nil {
		return err
	}
	if receipt.DeploymentID != claim.DeploymentID || receipt.ExpectedServingDeploymentID != claim.PredecessorID ||
		receipt.ServingVerification == nil || receipt.ServingVerification.ComparisonCanary == nil ||
		!api.ValidPreviewReviewPath(claim.Path) {
		return state.ErrReleaseReviewChanged
	}
	check := *receipt.ServingVerification.ComparisonCanary
	candidate, err := s.store.DeploymentByID(ctx, claim.DeploymentID)
	if err != nil {
		return err
	}
	switch candidate.RolloutState {
	case "complete":
		if candidate.RolloutCompletedAt == nil {
			return state.ErrCanaryStateInvalid
		}
		proof := s.checkProductionServing(ctx, claim.AppID, candidate.ID, claim.Path, *candidate.RolloutCompletedAt, true)
		if proof.Status != api.PromotionServingPending {
			return promotions.CompletePromotionCheck(ctx, claim, proof)
		}
	case "aborted":
		if candidate.RolloutAbortedAt == nil {
			return state.ErrCanaryStateInvalid
		}
		proof := s.checkProductionServing(ctx, claim.AppID, claim.PredecessorID, claim.Path, *candidate.RolloutAbortedAt, true)
		if proof.Status != api.PromotionServingPending {
			check.Restoration = &proof
			_, err := checks.SaveComparisonCanaryCheck(ctx, claim, &check, true)
			return err
		}
	case "pending", "rolling_out":
		if candidate.CanaryStep != 0 {
			break
		}
		if candidate.TrafficPercent != state.BalancedStagedRollout().FirstPercent {
			return state.ErrCanaryStateInvalid
		}
		switch check.Status {
		case api.PromotionServingFailed:
			if err := s.abortFailedComparisonCanary(ctx, claim, candidate); err != nil {
				return err
			}
		case api.PromotionServingPending:
			app, err := s.store.AppByID(ctx, claim.AppID)
			if err != nil {
				return err
			}
			if proof := s.probeComparisonCanary(ctx, app, claim); proof != nil {
				_, err := checks.SaveComparisonCanaryCheck(ctx, claim, proof, false)
				return err
			}
		}
	default:
		proof := api.PromotionServingVerification{Status: api.PromotionServingSuperseded, ExpectedDeploymentID: candidate.ID, CheckedAt: time.Now().UTC()}
		return promotions.CompletePromotionCheck(ctx, claim, proof)
	}
	_, err = checks.SaveComparisonCanaryCheck(ctx, claim, nil, false)
	return err
}

func (s *server) probeComparisonCanary(ctx context.Context, app state.App, claim state.PromotionCheckClaim) *api.ComparisonCanaryVerification {
	stable := s.probeComparisonRevision(ctx, app, claim.PredecessorID, claim.Path, false)
	if !stable.VerifiesExpectedDeployment() {
		return nil
	}
	candidate := s.probeComparisonRevision(ctx, app, claim.DeploymentID, claim.Path, false)
	if candidate.HTTPStatus >= 500 && candidate.HTTPStatus <= 599 {
		// Confirm an attributed 5xx before treating it as a regression.
		candidate = s.probeComparisonRevision(ctx, app, claim.DeploymentID, claim.Path, claim.StagedPreviewRoute)
		if candidate.HTTPStatus < 500 || candidate.HTTPStatus > 599 {
			return nil
		}
	} else if !candidate.VerifiesExpectedDeployment() {
		return nil
	}
	return &api.ComparisonCanaryVerification{Status: candidate.Status, Candidate: &candidate, Predecessor: &stable}
}

type comparisonProbeSender interface {
	ProbeComparison(ctx context.Context, slug, deploymentID, token, path string) (routeprobe.ServingResult, error)
}

func (s *server) probeComparisonRevision(ctx context.Context, app state.App, id, path string, captureFailure bool) api.PromotionServingVerification {
	out := api.PromotionServingVerification{Status: api.PromotionServingPending, ExpectedDeploymentID: id}
	sender, ok := s.routeProbes.(routeProbeStatusSender)
	if !ok || s.notif == nil {
		return out
	}
	notify := func(ctx context.Context, payload string) error {
		return s.notif.Notify(ctx, db.NotifyRouteProbeChallenge, payload)
	}
	comparison, supportsEvidence := s.routeProbes.(comparisonProbeSender)
	captureFailure = captureFailure && supportsEvidence
	var token string
	var err error
	if captureFailure {
		token, err = deploystaging.PublishComparisonProbeChallenge(ctx, app.ID, id, path, notify)
	} else {
		token, err = deploystaging.PublishRouteProbeChallenge(ctx, api.DefaultEnvScope, app.ID, id, notify)
	}
	if err != nil {
		return out
	}
	select {
	case <-ctx.Done():
		return out
	case <-time.After(routeProbeChallengeDelay):
	}
	probe, cancel := context.WithTimeout(ctx, api.RouteHealthProbeRequestTimeout)
	defer cancel()
	var code int
	var attributed bool
	if captureFailure {
		result, err := comparison.ProbeComparison(probe, app.Slug, id, token, path)
		if err != nil || !out.MatchesExpectedDeployment(result.DeploymentID) {
			return out
		}
		code, attributed = result.HTTPStatus, true
		if code >= 500 && code <= 599 && api.ValidPromotionServingRequestID(result.RequestID) {
			out.RequestID = result.RequestID
		}
	} else {
		code, attributed, err = sender.ProbeStatus(probe, app.Slug, id, token, http.MethodGet, path)
	}
	if err != nil || !attributed || code < 200 || code > 599 {
		return out
	}
	out.ObservedDeploymentID, out.HTTPStatus, out.CheckedAt = id, code, time.Now().UTC()
	out.URL = "https://" + app.Slug + "." + s.platformHost() + path
	out.Status = api.PromotionServingFailed
	if code < 300 {
		out.Status = api.PromotionServingVerified
	}
	return out
}

func (s *server) abortFailedComparisonCanary(ctx context.Context, claim state.PromotionCheckClaim, candidate state.Deployment) error {
	app, err := s.store.AppByID(ctx, claim.AppID)
	if err != nil {
		return err
	}
	acct, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return err
	}
	predecessor, err := s.store.DeploymentByID(ctx, claim.PredecessorID)
	if err != nil {
		return err
	}
	if predecessor.AppID != app.ID || predecessor.Status != state.DeployLive || predecessor.TrafficPercent != 100-state.BalancedStagedRollout().FirstPercent ||
		deploymentScope(predecessor.Scope) != api.DefaultEnvScope {
		return state.ErrTrafficServingChanged
	}
	if problem := s.durable.ValidatorReleaseProblem(ctx, app, predecessor); problem != nil {
		return errors.New(problem.Detail)
	}
	recoverer, ok := s.store.(exactDeploymentRolloutRecoverer)
	if !ok {
		return state.ErrInvalidArgument
	}
	ctx = context.WithValue(ctx, internalSafeDeployRequestKey{}, true)
	ctx = context.WithValue(ctx, bindingReleaseWorkerReadsKey{}, true)
	r := (&http.Request{}).WithContext(ctx)
	_, problem, err := s.abortPinnedRequestCanary(r, acct, app, candidate, predecessor, "The comparison GET returned repeated 5xx responses on the canary", nil, recoverer)
	if problem != nil {
		return errors.New(problem.Detail)
	}
	return err
}
