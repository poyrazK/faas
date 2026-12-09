package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type productionReplayComparisonStore interface {
	productionReplayStore
	state.APISandboxComparisonStore
}

func (s *server) startProductionReplayComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	parent, replayStore, ok := s.productionReplayAccess(w, r, acct, "comparison")
	if !ok {
		return
	}
	store, ok := replayStore.(productionReplayComparisonStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("production replay comparisons are unavailable"))
		return
	}
	ctx, attempt, id := r.Context(), r.PathValue("attempt_id"), r.PathValue("comparison")
	var input api.ProductionReplayComparisonRequest
	if decodeJSONSized(r, &input, api.APISandboxSeedMaxBytes+1024) != nil ||
		!api.ValidDeploymentResponseCheckID(input.DeploymentID) || !api.ValidDeploymentResponseCheckID(input.BaselineDeploymentID) {
		api.WriteProblem(w, api.ErrValidation("supply the exact baseline and candidate deployments and a JSON fixture object"))
		return
	}
	seed, digest, problem := productionReplayFixture(input.Fixture)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	existing, problem := s.readProductionReplayComparison(ctx, store, parent, attempt, id)
	if problem == nil {
		writeExistingProductionReplayComparison(w, existing, input, digest)
		return
	}
	if problem.Status != http.StatusNotFound {
		api.WriteProblem(w, problem)
		return
	}

	regression, problem := s.productionReplayDiagnosis(ctx, store, parent, attempt)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	baseline, candidate := regression.ReplayComparisonTargets()
	if baseline == "" || !proofForDeploymentMatches(baseline, input.BaselineDeploymentID) ||
		!proofForDeploymentMatches(candidate, input.DeploymentID) {
		api.WriteProblem(w, productionReplayConflict("production_replay_pair_changed", "Run diagnosis again to select the current last passing release and the check to replay."))
		return
	}

	scenario := productionReplayScenario(id, regression.CheckPath, seed)
	var apps [2]state.App
	for i, deploymentID := range [2]string{baseline, candidate} {
		source, err := s.store.DeploymentByID(ctx, deploymentID)
		if errors.Is(err, state.ErrNotFound) || err == nil && source.AppID != parent.ID {
			side := [2]string{"baseline", "candidate"}[i]
			api.WriteProblem(w, productionReplayConflict(productionReplayArtifactUnavailable, "The "+side+" deployment is unavailable."))
			return
		}
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read the retained releases"))
			return
		}
		apps[i], problem = s.buildProductionReplayApp(acct, parent, source, uuid.NewString(), scenario, state.APISandboxReplayBinding{
			AttemptID: attempt, ArtifactPin: state.APISandboxArtifactPin(source), FixtureSHA256: digest,
			ComparisonID: id, ParentAppID: parent.ID,
		})
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	created, err := store.CreateAPISandboxComparison(ctx, id, apps[0], apps[1], api.MustLimitsFor(acct.Plan))
	if err != nil {
		// The native transaction reserves both slots or neither. A concurrent
		// retry may have committed the pair before this request reached quota.
		if existing, problem := s.readProductionReplayComparison(ctx, store, parent, attempt, id); problem == nil {
			writeExistingProductionReplayComparison(w, existing, input, digest)
			return
		}
		if !writeAPISandboxQuota(w, acct, err) {
			api.WriteProblem(w, api.ErrCapacity("could not reserve both production replay sandboxes"))
		}
		return
	}
	for _, app := range created {
		s.emitAppCreated(ctx, app)
	}
	s.audit.Emit(ctx, "production_check.comparison_started", &acct.ID, map[string]any{
		"comparison_id": id, "baseline_deployment_id": baseline, "candidate_deployment_id": candidate,
	})
	s.writeProductionReplayComparison(w, r, store, parent, http.StatusAccepted)
}

func writeExistingProductionReplayComparison(w http.ResponseWriter, existing api.ProductionReplayComparison, input api.ProductionReplayComparisonRequest, digest string) {
	if !proofForDeploymentMatches(existing.Baseline.DeploymentID, input.BaselineDeploymentID) ||
		!proofForDeploymentMatches(existing.Candidate.DeploymentID, input.DeploymentID) || existing.FixtureSHA256 != digest {
		api.WriteProblem(w, productionReplayConflict("production_replay_comparison_id_conflict", "Retry with the original pair and fixture or choose a new comparison ID."))
		return
	}
	writeJSON(w, http.StatusOK, existing)
}

func (s *server) getProductionReplayComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	parent, replayStore, ok := s.productionReplayAccess(w, r, acct, "comparison")
	if !ok {
		return
	}
	store, ok := replayStore.(productionReplayComparisonStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("production replay comparisons are unavailable"))
		return
	}
	s.writeProductionReplayComparison(w, r, store, parent, http.StatusOK)
}

func (s *server) writeProductionReplayComparison(w http.ResponseWriter, r *http.Request, store productionReplayComparisonStore, parent state.App, status int) {
	out, problem := s.readProductionReplayComparison(r.Context(), store, parent, r.PathValue("attempt_id"), r.PathValue("comparison"))
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, status, out)
}

func (s *server) readProductionReplayComparison(ctx context.Context, store productionReplayComparisonStore, parent state.App, attempt, id string) (api.ProductionReplayComparison, *api.Problem) {
	resolved, problem := s.resolveProductionReplayComparison(ctx, store, parent, attempt, id)
	return resolved.receipt, problem
}

type resolvedProductionReplayComparison struct {
	receipt api.ProductionReplayComparison
	seeds   [2]json.RawMessage
}

func (s *server) resolveProductionReplayComparison(ctx context.Context, store productionReplayComparisonStore, parent state.App, attempt, id string) (resolvedProductionReplayComparison, *api.Problem) {
	var out resolvedProductionReplayComparison
	missing := api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Comparison unavailable", "no such production replay comparison")
	paired, err := store.GetAPISandboxComparison(ctx, id)
	if errors.Is(err, state.ErrNotFound) || err == nil && paired.ScenarioRevision != id {
		return out, missing
	}
	if err != nil {
		return out, api.ErrCapacity("could not read the production replay comparison")
	}
	var receipts [2]api.ProductionReplay
	var digest string
	for i, run := range [2]api.APISandboxRunReport{paired.Baseline, paired.Candidate} {
		app, err := s.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(run.ID))
		if errors.Is(err, state.ErrNotFound) {
			return out, missing
		}
		if err != nil {
			return out, api.ErrCapacity("could not read the isolated replay")
		}
		binding := app.Manifest.APISandboxReplay
		if binding == nil || binding.ComparisonID != id || binding.ParentAppID != parent.ID {
			return out, missing
		}
		if attempt == "" && i == 0 {
			attempt = binding.AttemptID
		}
		if !api.ValidDeploymentAttemptID(attempt) || !productionReplayMatches(app, parent, attempt) {
			return out, missing
		}
		if binding.FixtureSHA256 == "" || i > 0 && binding.FixtureSHA256 != digest ||
			app.Manifest.APISandboxSourceDeploymentID != run.SourceDeploymentID {
			return out, api.ErrCapacity("could not verify the pinned production replay comparison")
		}
		digest = binding.FixtureSHA256
		receipt, seed, problem := productionReplayReceipt(ctx, store, parent, app, run.ID, id)
		if problem != nil {
			return out, problem
		}
		receipts[i] = receipt
		out.seeds[i] = seed
	}
	baseline, candidate := receipts[0], receipts[1]
	if baseline.Path != candidate.Path {
		return out, api.ErrCapacity("could not verify the common production replay path")
	}
	out.receipt = api.ProductionReplayComparison{
		ID: id, App: parent.Slug, PromotionAttemptID: attempt, FixtureSHA256: digest,
		Baseline: baseline, Candidate: candidate, Status: "compared",
		ReleaseDiffPath:    fmt.Sprintf("/v1/deployments/%s/diff?against=%s", candidate.DeploymentID, baseline.DeploymentID),
		ReleaseDiffCommand: fmt.Sprintf("gregale release diff %s --against %s", candidate.DeploymentID, baseline.DeploymentID),
	}
	switch {
	case baseline.Status == "pending" || candidate.Status == "pending":
		out.receipt.Status = "pending"
	case baseline.Status == "unavailable" || candidate.Status == "unavailable":
		out.receipt.Status = "unavailable"
	}
	return out, nil
}
