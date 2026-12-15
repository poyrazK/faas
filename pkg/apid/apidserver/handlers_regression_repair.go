package apidserver

import (
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) registerRegressionIncidentRepair(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if _, problem := s.regressionIncidentLimits(r, acct, app); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	key, ok := api.RegressionIncidentKey(r.PathValue("id"))
	if !ok {
		api.WriteProblem(w, api.ErrIncidentNotFound())
		return
	}
	var request api.RegressionRepairRegistration
	if !httpkit.DecodeJSONLimit(w, r, &request, 1024) {
		return
	}
	if !validRepairRegistration(request) {
		api.WriteProblem(w, api.ErrValidation("pass the draft PR number, reviewed base and fix commits, and tested Git tree"))
		return
	}
	ctx := r.Context()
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
	if evidence.RollbackPath() == "" || evidence.Sample == nil || evidence.Sample.HTTPStatus < 500 || evidence.Sample.HTTPStatus >= 600 {
		api.WriteProblem(w, api.ErrValidation("the incident must record a failed GET for the repair"))
		return
	}
	if saved := evidence.Repair; saved != nil {
		if saved.RegressionRepairRegistration == request {
			writeJSON(w, http.StatusOK, saved)
			return
		}
		if saved.PRNumber >= request.PRNumber {
			api.WriteProblem(w, regressionRepairChanged())
			return
		}
	}
	repository, problem := s.reviewedRepairRepository(r, app, evidence.DeploymentID, request, regressionRepairChanged())
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writer, ok := s.store.(state.DebugRegressionIncidentRepairWriter)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("incident repair recording is unavailable"))
		return
	}
	repair := api.RegressionIncidentRepair{RegressionRepairRegistration: request, Repository: repository}
	if err := writer.RecordDebugRegressionIncidentRepair(ctx, row.ID, row.AppID, repair); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, regressionRepairChanged())
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not record the draft repair on this incident"))
		}
		return
	}
	writeJSON(w, http.StatusOK, repair)
}

func validRepairRegistration(request api.RegressionRepairRegistration) bool {
	return request.PRNumber > 0 && request.PRNumber <= math.MaxInt32 &&
		api.ValidSourceConfigurationCommit(request.FixCommit) && api.ValidSourceConfigurationCommit(request.BaseCommit) &&
		request.BaseCommit != request.FixCommit && api.ValidSourceConfigurationCommit(request.TestedSourceTree)
}

func (s *server) reviewedRepairRepository(r *http.Request, app state.App, deploymentID string, request api.RegressionRepairRegistration, changed *api.Problem) (string, *api.Problem) {
	ctx := r.Context()
	failed, err := s.store.DeploymentByID(ctx, deploymentID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return "", changed
		}
		return "", api.ErrCapacity("could not read the failing release")
	}
	repository, pinned := apihostingreceipt.PinnedPreviewRepository(api.DeploymentResponse{
		Kind: string(failed.Kind), SourceURL: failed.SourceURL, CommitSHA: failed.CommitSHA,
	})
	if failed.AppID != app.ID || failed.Scope != api.DefaultEnvScope || !pinned || failed.Kind != state.DeploymentKindGitHub ||
		request.FixCommit == failed.CommitSHA {
		return "", changed
	}
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, app.AccountID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return "", changed
		}
		return "", api.ErrCapacity("could not read the app's GitHub binding")
	}
	if !strings.EqualFold(binding.RepoFullName, repository) || binding.ProductionBranch == "" {
		return "", changed
	}
	github, ok := s.githubd.(githubdgrpc.CIPullRequestService)
	if !ok {
		return "", api.ErrCapacity("draft pull request lookup is unavailable")
	}
	number := int64(request.PRNumber)
	pr, err := github.GetCIPullRequest(ctx, app.AccountID, binding.InstallID, repository, number)
	if err != nil {
		return "", api.ErrCapacity("could not confirm the reviewed draft pull request with GitHub")
	}
	if !pr.Valid(number) || pr.State != "open" || !pr.Draft || pr.HeadSHA != request.FixCommit ||
		pr.BaseBranch != binding.ProductionBranch || pr.BaseSHA != request.BaseCommit ||
		pr.HeadRepositoryID != pr.BaseRepositoryID || (binding.RepoID != 0 && pr.BaseRepositoryID != binding.RepoID) ||
		!strings.EqualFold(pr.HeadRepository, repository) || !strings.EqualFold(pr.BaseRepository, repository) {
		return "", changed
	}
	return repository, nil
}

func regressionRepairChanged() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeReleaseReviewChanged, "Incident repair changed",
		"The incident and GitHub draft must still match the reviewed source, base and fix commit. Reopen the repair before retrying.")
}
