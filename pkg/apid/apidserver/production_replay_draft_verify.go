package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) verifyProductionReplayDraft(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, parent, id, ok := s.replayDraftAccess(w, r, acct)
	if !ok {
		return
	}
	var request api.ProductionReplayDraftCheck
	if decodeJSONSized(r, &request, 1024) != nil || !api.ValidDeploymentResponseCheckID(request.DeploymentID) {
		api.WriteProblem(w, api.ErrValidation("select the exact private preview deployment from draft status"))
		return
	}
	draft, problem := s.readProductionReplayDraft(r, acct, store, parent, id)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if draft.verifyID == "" || !proofForDeploymentMatches(draft.source.ID, request.DeploymentID) {
		api.WriteProblem(w, replayDraftChanged("Read draft status again to select the current exact private preview."))
		return
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actorAccount(r, acct), draft.preview, "POST /v1/preview/{slug}/verify"); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if draft.status.Status != "awaiting_verification" {
		writeJSON(w, http.StatusOK, draft.status)
		return
	}
	ctx := r.Context()
	if !s.apiSandboxWorkerEnabled() || s.gatewayControlURL(ctx) == "" {
		api.WriteProblem(w, api.ErrCapacity("isolated preview verification is unavailable"))
		return
	}
	scenario := productionReplayScenario(draft.verifyID, draft.repair.Comparison.Candidate.Path, draft.repair.Fixture)
	app, problem := s.buildProductionReplayApp(acct, parent, draft.source, draft.verifyID, scenario, state.APISandboxReplayBinding{
		AttemptID: draft.repair.Comparison.PromotionAttemptID, ParentAppID: parent.ID, PreviewAppID: draft.preview.ID,
		ComparisonID: id, ArtifactPin: state.APISandboxArtifactPin(draft.source), FixtureSHA256: draft.status.Plan.FixtureSHA256,
	})
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	created, err := s.store.CreateAppIfUnderQuota(ctx, app, api.MustLimitsFor(acct.Plan))
	if err != nil {
		if existing, problem := s.readReplayDraftVerification(ctx, store, parent, draft); problem == nil &&
			existing.status.Status != "awaiting_verification" {
			writeJSON(w, http.StatusOK, existing.status)
			return
		}
		if !writeAPISandboxQuota(w, acct, err) {
			api.WriteProblem(w, api.ErrCapacity("could not reserve an isolated preview check"))
		}
		return
	}
	s.emitAppCreated(ctx, created)
	s.audit.Emit(ctx, "production_replay.draft_verification_started", &acct.ID, map[string]any{
		"comparison_id": id, "preview_deployment_id": draft.source.ID, "run_id": draft.verifyID,
	})
	draft.status.Status = "verifying"
	writeJSON(w, http.StatusAccepted, draft.status)
}

func (s *server) readReplayDraftVerification(ctx context.Context, store replayDraftStore, parent state.App, draft resolvedReplayDraft) (resolvedReplayDraft, *api.Problem) {
	app, err := s.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(draft.verifyID))
	if errors.Is(err, state.ErrNotFound) {
		return draft, nil
	}
	if err != nil {
		return draft, api.ErrCapacity("could not read the isolated preview verification")
	}
	binding := app.Manifest.APISandboxReplay
	if !productionReplayMatches(app, parent, draft.repair.Comparison.PromotionAttemptID) ||
		binding.ParentAppID != parent.ID || binding.PreviewAppID != draft.preview.ID ||
		binding.ComparisonID != draft.status.ComparisonID || binding.FixtureSHA256 != draft.status.Plan.FixtureSHA256 ||
		app.Manifest.APISandboxSourceDeploymentID != draft.status.DeploymentID || binding.ArtifactPin == "" ||
		(draft.source.ID != "" && binding.ArtifactPin != state.APISandboxArtifactPin(draft.source)) {
		return draft, replayDraftChanged("The saved verification no longer matches this exact preview artifact.")
	}
	result, seed, problem := productionReplayReceipt(ctx, store, parent, app, draft.verifyID, draft.verifyID)
	if problem != nil {
		return draft, problem
	}
	_, digest, invalidFixture := productionReplayFixture(seed)
	if invalidFixture != nil || digest != draft.status.Plan.FixtureSHA256 ||
		result.Path != draft.repair.Comparison.Candidate.Path || result.Method != http.MethodGet {
		return draft, replayDraftChanged("The saved verification must match the original GET and synthetic fixture.")
	}
	draft.status.Verification = &result
	switch {
	case result.Status == "pending":
		draft.status.Status = "verifying"
	case result.Status == "unavailable":
		draft.status.Status = "unavailable"
	case result.HTTPStatus >= 200 && result.HTTPStatus < 300:
		draft.status.Status = "verified"
	default:
		draft.status.Status = "failed"
	}
	return draft, nil
}
