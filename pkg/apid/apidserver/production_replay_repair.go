package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getProductionReplayRepair(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	parent, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	id := apiSandboxPathID(r, "comparison")
	if id == "" {
		api.WriteProblem(w, api.ErrValidation("select a production replay comparison UUID"))
		return
	}
	store, ok := s.store.(productionReplayComparisonStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("production replay comparisons are unavailable"))
		return
	}
	out, problem := s.resolveProductionReplayRepair(r.Context(), store, parent, id, r.URL.Query().Get("include_fixture") == "true")
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) resolveProductionReplayRepair(ctx context.Context, store productionReplayComparisonStore, parent state.App, id string, includeFixture bool) (api.ProductionReplayRepair, *api.Problem) {
	var empty api.ProductionReplayRepair
	resolved, problem := s.resolveProductionReplayComparison(ctx, store, parent, "", id)
	if problem != nil {
		return empty, problem
	}
	comparison := resolved.receipt
	if !comparison.ReproducesRegression() {
		return empty, replayRepairUnavailable("Local repair requires the same GET to pass on the baseline and return HTTP 5xx on the candidate.")
	}
	candidate, err := s.store.DeploymentByID(ctx, comparison.Candidate.DeploymentID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (candidate.AppID != parent.ID ||
		state.APISandboxArtifactPin(candidate) != comparison.Candidate.ArtifactPin) {
		return empty, replayRepairUnavailable("The candidate no longer matches the artifact that was replayed.")
	}
	if err != nil {
		return empty, api.ErrCapacity("could not read the replayed release source")
	}
	root := candidate.SourceRoot
	if root == "" {
		root = "."
	}
	repo, pinned := apihostingreceipt.PinnedPreviewRepository(api.DeploymentResponse{
		SourceURL: candidate.SourceURL, CommitSHA: candidate.CommitSHA,
	})
	if candidate.Kind != state.DeploymentKindGitHub || !pinned || !api.ValidSourceConfigurationCommit(candidate.CommitSHA) ||
		!api.ValidPreviewReproductionRoot(root) || !state.APISandboxReplayShape(candidate) {
		return empty, replayRepairUnavailable("The replayed candidate must identify one GitHub-backed HTTP workload and an exact source revision.")
	}
	out := api.ProductionReplayRepair{
		Comparison: comparison, AppID: parent.ID, Repository: repo, CommitSHA: candidate.CommitSHA, SourceRoot: root,
	}
	for _, recorded := range resolved.seeds {
		seed, digest, problem := productionReplayFixture(recorded)
		if problem != nil || digest != comparison.FixtureSHA256 {
			return empty, replayRepairUnavailable("The comparison's pinned synthetic fixture is unavailable.")
		}
		if includeFixture {
			out.Fixture = seed
		}
	}
	return out, nil
}

func replayRepairUnavailable(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, "production_replay_repair_unavailable", "Replay repair unavailable", detail)
}
