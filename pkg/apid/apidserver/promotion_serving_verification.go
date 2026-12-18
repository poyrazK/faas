package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) verifyDeploymentPromotion(w http.ResponseWriter, r *http.Request, account state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, account, r.PathValue("slug"))
	if !ok {
		return
	}
	attempt := r.PathValue("attempt_id")
	if !api.ValidDeploymentAttemptID(attempt) {
		api.WriteProblem(w, api.ErrValidation("attempt_id must be 32 lowercase hexadecimal characters"))
		return
	}
	var request api.PromotionServingVerificationRequest
	if !httpkit.DecodeJSONLimit(w, r, &request, 1024) {
		return
	}
	if request.Repair != nil && (request.Predecessor || !request.Repair.Valid() || request.Repair.FromPromotion == attempt) {
		api.WriteProblem(w, api.ErrValidation("a repair check needs one failed promotion, regression incident, or replay comparison and the exact fix commit"))
		return
	}
	if request.Repair != nil && request.Repair.FromIncident != "" {
		if _, problem := s.regressionIncidentLimits(r, account, app); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	receipts, ok := s.store.(state.DeploymentPromotionReceiptStore)
	recorder, supported := s.store.(state.PromotionServingVerificationStore)
	if !ok || !supported {
		api.WriteProblem(w, api.ErrCapacity("promotion verification is unavailable"))
		return
	}
	// Acceptance already happened. A bounded observation can finish and save
	// evidence if the CLI or MCP connection drops during its probe.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 15*time.Second)
	defer cancel()
	receipt, err := receipts.DeploymentPromotionReceipt(ctx, app.ID, attempt)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no retained promotion receipt; acceptance remains uncertain")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read promotion receipt"))
		return
	}
	if receipt.Scope != api.DefaultEnvScope || app.PreviewOfSlug != "" || api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityPublic ||
		!app.AcceptsRequestInvocations() || app.AppProtocol == api.AppProtocolGRPC {
		api.WriteProblem(w, api.ErrValidation("serving verification supports a public HTTP app's default production scope"))
		return
	}
	if request.Repair != nil {
		s.verifyPromotedRepair(ctx, w, app, receipt, receipts, *request.Repair)
		return
	}
	result := s.observeDeploymentPromotion(ctx, app, receipt, request.Predecessor)
	if result.Status == api.PromotionServingVerified || result.Status == api.PromotionServingFailed {
		result, err = recorder.SavePromotionServingVerification(ctx, receipt, request.Predecessor, result)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not record serving proof; resume verification with the same attempt"))
			return
		}
		s.recordRollbackServingProof(ctx, app, result)
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *server) verifyPromotedRepair(ctx context.Context, w http.ResponseWriter, app state.App, receipt api.DeploymentPromotionReceipt,
	receipts state.DeploymentPromotionReceiptStore, target api.ProductionRepairVerificationTarget) {
	if store, ok := s.store.(state.PromotionCheckStore); ok && target.QueuesVerification() {
		check, err := store.ReadIncidentRepairCheck(ctx, app.ID, receipt.AttemptID)
		if err == nil {
			if check.Target != target {
				s.writeRepairSelectionProblem(w, state.ErrNotFound)
				return
			}
			if saved := receipt.ServingVerification; saved != nil {
				if proof, found := saved.Repairs[target.ProofKey()]; found {
					writeJSON(w, http.StatusOK, proof)
					return
				}
			}
			api.WriteProblem(w, api.ErrCapacity("could not read the queued repair verification"))
			return
		}
		if !errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrCapacity("could not read the repair verification job"))
			return
		}
	}
	if target.FromComparison != "" || target.FromPromotion != "" && target.QueuesVerification() {
		s.writeRepairSelectionProblem(w, state.ErrNotFound)
		return
	}
	reviews, supportsReviews := s.store.(state.PreviewProductionReviewReader)
	recorder, supportsProof := s.store.(state.PromotionRepairVerificationStore)
	if !supportsReviews || !supportsProof {
		api.WriteProblem(w, api.ErrCapacity("production repair verification is unavailable"))
		return
	}
	var repo, path string
	if target.FromIncident != "" {
		key, _ := api.RegressionIncidentKey(target.FromIncident)
		row, problem := s.loadRegressionIncident(ctx, key)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if uuidFromPg(row.AppID) != app.ID {
			api.WriteProblem(w, api.ErrIncidentNotFound())
			return
		}
		evidence, problem := regressionIncidentEvidence(row)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		recorded := evidence.Repair
		path = evidence.RollbackPath()
		if recorded == nil || !api.ValidAgentRepository(recorded.Repository) || path == "" || recorded.PRNumber != target.PRNumber || recorded.FixCommit != target.FixCommitSHA {
			s.writeRepairSelectionProblem(w, state.ErrNotFound)
			return
		}
		repo = recorded.Repository
	} else {
		var err error
		repo, path, err = s.failedPromotionRepairSource(ctx, app, receipts, target)
		if err != nil {
			s.writeRepairSelectionProblem(w, err)
			return
		}
	}
	merge, err := reviews.PreviewProductionReviewForPullRequest(ctx, app, target.PRNumber, repo)
	if err != nil {
		s.writeRepairSelectionProblem(w, err)
		return
	}
	if merge.CandidateID != receipt.DeploymentID || merge.Handoff.PreviewCommitSHA != target.FixCommitSHA ||
		(target.FromIncident != "" && (merge.Handoff.PreviewVerifiedAt == nil || merge.Handoff.PreviewVerifiedAt.IsZero() || merge.VerifiedPath != path)) {
		s.writeRepairSelectionProblem(w, state.ErrNotFound)
		return
	}
	if saved := receipt.ServingVerification; saved != nil {
		if proof, ok := saved.Repairs[target.ProofKey()]; ok {
			writeJSON(w, http.StatusOK, proof)
			return
		}
	}
	result := s.observeProductionPath(ctx, app, receipt.DeploymentID, path)
	if result.Status == api.PromotionServingVerified || result.Status == api.PromotionServingFailed {
		if !result.MatchesExpectedDeployment(result.ObservedDeploymentID) || result.ProductionVerificationPath() != path ||
			(target.FromIncident != "" && result.CheckedAt.Before(receipt.AcceptedAt)) {
			result.Status = api.PromotionServingUnavailable
			writeJSON(w, http.StatusOK, result)
			return
		}
		result, err = recorder.SavePromotionRepairVerification(ctx, receipt, target.ProofKey(), result)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not record the production repair proof"))
			return
		}
		s.recordRollbackServingProof(ctx, app, result)
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *server) failedPromotionRepairSource(ctx context.Context, app state.App, receipts state.DeploymentPromotionReceiptStore, target api.ProductionRepairVerificationTarget) (string, string, error) {
	failed, err := receipts.DeploymentPromotionReceipt(ctx, app.ID, target.FromPromotion)
	if err != nil {
		return "", "", err
	}
	failure, err := s.promotionRepairFailure(ctx, failed, app.ID, target.FromPromotion)
	path := failure.ProductionVerificationPath()
	if err != nil {
		return "", "", err
	}
	if path == "" {
		return "", "", state.ErrNotFound
	}
	deployment, err := s.store.DeploymentByID(ctx, failed.DeploymentID)
	if err != nil {
		return "", "", err
	}
	repo, pinned := apihostingreceipt.PinnedPreviewRepository(api.DeploymentResponse{
		Kind: string(deployment.Kind), SourceURL: deployment.SourceURL, CommitSHA: deployment.CommitSHA,
	})
	if !pinned || deployment.AppID != app.ID || deployment.Kind != state.DeploymentKindGitHub || target.FixCommitSHA == deployment.CommitSHA {
		return "", "", state.ErrNotFound
	}
	return repo, path, nil
}

func (s *server) writeRepairSelectionProblem(w http.ResponseWriter, err error) {
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeReleaseReviewChanged,
			"Production repair proof unavailable", "The accepted promotion must match the recorded merge of this repair PR."))
		return
	}
	api.WriteProblem(w, api.ErrCapacity("could not resolve the recorded repair merge"))
}

func (s *server) observeDeploymentPromotion(ctx context.Context, app state.App, receipt api.DeploymentPromotionReceipt, predecessor bool) api.PromotionServingVerification {
	target := receipt.DeploymentID
	if predecessor {
		target = receipt.ExpectedServingDeploymentID
	}
	if saved := receipt.ServingVerification; saved != nil {
		proof := saved.Production
		if predecessor {
			proof = saved.Predecessor
		}
		if proof != nil {
			return *proof
		}
	}
	result := api.PromotionServingVerification{Status: api.PromotionServingUnavailable, ExpectedDeploymentID: target, CheckedAt: time.Now().UTC()}
	if target == "" {
		return result
	}
	candidate, err := s.store.DeploymentByID(ctx, receipt.DeploymentID)
	if err != nil || candidate.AppID != app.ID {
		return result
	}
	path := candidate.StagedResponsePath()
	if predecessor && receipt.ServingVerification != nil && receipt.ServingVerification.StagedPreviewCheckID != "" {
		path = receipt.RollbackVerificationPath()
		if path == "" {
			return result
		}
	}
	if path == "" {
		path = "/"
	}
	if !api.ValidStagedProductionVerificationPath(path) {
		return result
	}
	return s.observeProductionPath(ctx, app, target, path)
}

func (s *server) observeProductionPath(ctx context.Context, app state.App, target, path string) api.PromotionServingVerification {
	result := api.PromotionServingVerification{Status: api.PromotionServingUnavailable, ExpectedDeploymentID: target, CheckedAt: time.Now().UTC()}
	current, err := s.soleProductionDeployment(ctx, app.ID)
	if err != nil {
		return result
	}
	if !result.MatchesExpectedDeployment(current) {
		result.Status = api.PromotionServingSuperseded
		return result
	}
	probe, err := s.probeProductionURL(ctx, app, path)
	result.URL, result.HTTPStatus, result.ObservedDeploymentID = probe.URL, probe.HTTPStatus, probe.DeploymentID
	result.CheckedAt = time.Now().UTC()
	if err != nil || probe.DeploymentID == "" {
		return result
	}
	if api.ValidPromotionServingRequestID(probe.RequestID) {
		result.RequestID = probe.RequestID
	}
	current, err = s.soleProductionDeployment(ctx, app.ID)
	if err != nil {
		return result
	}
	switch {
	case !result.MatchesExpectedDeployment(current):
		result.Status = api.PromotionServingSuperseded
	case !result.VerifiesExpectedDeployment():
		result.Status = api.PromotionServingFailed
	default:
		result.Status = api.PromotionServingVerified
	}
	return result
}

func (s *server) soleProductionDeployment(ctx context.Context, appID string) (string, error) {
	current, err := s.soleProductionRelease(ctx, appID)
	return current.ID, err
}

func (s *server) soleProductionRelease(ctx context.Context, appID string) (state.Deployment, error) {
	deployments, err := s.store.LiveDeployments(ctx, appID)
	if err != nil {
		return state.Deployment{}, err
	}
	var current state.Deployment
	for _, d := range deployments {
		if d.Scope != api.DefaultEnvScope || d.TrafficPercent == 0 {
			continue
		}
		if current.ID != "" || d.TrafficPercent != 100 || d.Status != state.DeployLive {
			return state.Deployment{}, nil
		}
		current = d
	}
	return current, nil
}

func (s *server) probeProductionURL(ctx context.Context, app state.App, path string) (routeprobe.ServingResult, error) {
	if s.notif == nil {
		return routeprobe.ServingResult{}, errors.New("serving proof notifications unavailable")
	}
	token, err := routeprobe.NewToken()
	if err != nil {
		return routeprobe.ServingResult{}, err
	}
	payload, err := json.Marshal(struct {
		AppID     string    `json:"app_id"`
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
		Serving   bool      `json:"serving"`
	}{app.ID, token, time.Now().UTC().Add(api.RouteHealthProbeChallengeTTL), true})
	if err != nil {
		return routeprobe.ServingResult{}, err
	}
	if err := s.notif.Notify(ctx, db.NotifyRouteProbeChallenge, string(payload)); err != nil {
		return routeprobe.ServingResult{}, err
	}
	select {
	case <-ctx.Done():
		return routeprobe.ServingResult{}, ctx.Err()
	case <-time.After(routeProbeChallengeDelay):
	}
	probe := routeprobe.Client{AppsDomain: hostidentity.Configured().Apps}
	if s.servingPromotionProbe != nil {
		return s.servingPromotionProbe(ctx, app.Slug, token, path)
	}
	return probe.ProbeServing(ctx, app.Slug, token, path)
}
