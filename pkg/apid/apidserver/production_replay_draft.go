package apidserver

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

type replayDraftStore interface {
	productionReplayComparisonStore
	state.ProductionReplayDraftStore
	state.PRPreviewEnvironmentReader
}

func (s *server) replayDraftAccess(w http.ResponseWriter, r *http.Request, acct state.Account) (replayDraftStore, state.App, string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	parent, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return nil, parent, "", false
	}
	id := apiSandboxPathID(r, "comparison")
	if id == "" {
		api.WriteProblem(w, api.ErrValidation("select a production replay comparison UUID"))
		return nil, parent, "", false
	}
	store, ok := s.store.(replayDraftStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("comparison draft tracking is unavailable"))
	}
	return store, parent, id, ok
}

func (s *server) prepareProductionReplayDraft(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, parent, id, ok := s.replayDraftAccess(w, r, acct)
	if !ok {
		return
	}
	var plan api.ProductionReplayDraftPlan
	if decodeJSONSized(r, &plan, 2048) != nil ||
		!api.ValidSourceConfigurationCommit(plan.BaseCommit) || !api.ValidSourceConfigurationCommit(plan.FixCommit) ||
		!api.ValidSourceConfigurationCommit(plan.TestedSourceTree) || plan.BaseCommit == plan.FixCommit {
		api.WriteProblem(w, api.ErrValidation("supply the reviewed base, fix commit and tested Git tree"))
		return
	}
	ctx := r.Context()
	repair, problem := s.resolveProductionReplayRepair(ctx, store, parent, id, false)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	binding, problem := s.replayDraftGitHubBinding(ctx, parent, repair.Repository)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if plan.BaseBranch != binding.ProductionBranch || plan.FixCommit == repair.CommitSHA || plan.FixtureSHA256 != repair.Comparison.FixtureSHA256 {
		api.WriteProblem(w, replayDraftChanged("The reviewed plan must match the comparison, its fixture and the bound production branch."))
		return
	}
	if err := store.PrepareProductionReplayDraft(ctx, id, plan); err != nil {
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, replayDraftChanged("This comparison already has a different reviewed draft."))
		} else {
			api.WriteProblem(w, api.ErrCapacity("could not record the reviewed draft"))
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type resolvedReplayDraft struct {
	status   api.ProductionReplayDraft
	repair   api.ProductionReplayRepair
	preview  state.App
	source   state.Deployment
	verifyID string
	reviewID string
}

func (s *server) getProductionReplayDraft(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, parent, id, ok := s.replayDraftAccess(w, r, acct)
	if !ok {
		return
	}
	draft, problem := s.readProductionReplayDraft(r, acct, store, parent, id)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, draft.status)
}

func (s *server) readProductionReplayDraft(r *http.Request, acct state.Account, store replayDraftStore, parent state.App, id string) (resolvedReplayDraft, *api.Problem) {
	ctx := r.Context()
	out := resolvedReplayDraft{status: api.ProductionReplayDraft{ComparisonID: id, Status: "not_submitted"}}
	repair, problem := s.resolveProductionReplayRepair(ctx, store, parent, id, true)
	if problem != nil {
		return out, problem
	}
	out.repair = repair
	plan, err := store.GetProductionReplayDraft(ctx, id)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return out, api.ErrCapacity("could not read the reviewed draft")
	}
	if plan == nil {
		return out, nil
	}
	out.status.Plan, out.status.Status = plan, "submission_pending"
	binding, problem := s.replayDraftGitHubBinding(ctx, parent, repair.Repository)
	if problem != nil {
		return out, problem
	}
	if binding.ProductionBranch != plan.BaseBranch || plan.FixtureSHA256 != repair.Comparison.FixtureSHA256 {
		out.status.Status = "draft_changed"
		return out, nil
	}
	if merged, problem := s.readMergedComparisonRepair(ctx, store, parent, &out); merged || problem != nil {
		return out, problem
	}
	branch := api.ProductionReplayDraftBranch(id, plan.FixCommit)
	drafts, err := s.lookupReplayDraft(ctx, parent, binding, branch)
	if err != nil {
		return out, api.ErrCapacity("could not look up the reviewed draft on GitHub")
	}
	if len(drafts) == 0 {
		return out, nil
	}
	pr := drafts[0]
	if len(drafts) != 1 || pr.Number <= 0 || pr.Number > math.MaxInt32 || (pr.State != "open" && pr.State != "closed") ||
		pr.Head.Ref != branch || pr.Base.Ref != plan.BaseBranch || pr.Head.Repo.ID <= 0 || pr.Head.Repo.ID != pr.Base.Repo.ID ||
		(binding.RepoID != 0 && pr.Base.Repo.ID != binding.RepoID) || !strings.EqualFold(pr.Base.Repo.FullName, binding.RepoFullName) ||
		!strings.EqualFold(pr.Head.Repo.FullName, binding.RepoFullName) || pr.Body != api.ProductionReplayDraftBody(id, plan.TestedSourceTree) {
		out.status.Status = "draft_changed"
		return out, nil
	}
	out.status.PullRequestURL = "https://github.com/" + repair.Repository + "/pull/" + strconv.Itoa(pr.Number)
	switch {
	case pr.Head.SHA != plan.FixCommit:
		out.status.Status = "commit_changed"
		return out, nil
	case pr.State == "closed":
		out.status.Status = "waiting_for_merge_record"
		return out, nil
	case pr.Base.SHA != plan.BaseCommit:
		out.status.Status = "base_changed"
		return out, nil
	}

	out.status.Status = "pending_preview"
	preview, source, status, problem := s.replayDraftPreview(r, acct, store, parent, binding, pr.Number, repair.SourceRoot, plan.FixCommit)
	if problem != nil {
		return out, problem
	}
	out.status.Status = status
	if status != "awaiting_verification" {
		return out, nil
	}
	out.preview, out.source = preview, source
	out.status.Preview, out.status.DeploymentID = preview.Slug, source.ID
	out.verifyID = comparisonPreviewVerificationID(id, source.ID, plan.FixtureSHA256)
	return s.readReplayDraftVerification(ctx, store, parent, out)
}

func comparisonPreviewVerificationID(id, deployment, fixture string) string {
	return uuid.NewSHA1(uuid.MustParse(id), []byte("private-preview:"+deployment+":"+fixture)).String()
}

func (s *server) replayDraftGitHubBinding(ctx context.Context, parent state.App, repository string) (state.GitHubBinding, *api.Problem) {
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, parent.ID, parent.AccountID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (!strings.EqualFold(binding.RepoFullName, repository) || binding.ProductionBranch == "") {
		return binding, replayDraftChanged("Connect the app to the replayed release's GitHub repository and production branch.")
	}
	if err != nil {
		return binding, api.ErrCapacity("could not read the app's GitHub binding")
	}
	return binding, nil
}

func (s *server) replayDraftPreview(r *http.Request, acct state.Account, store replayDraftStore, parent state.App, binding state.GitHubBinding,
	number int, sourceRoot, commit string) (state.App, state.Deployment, string, *api.Problem) {
	ctx := r.Context()
	var preview state.App
	var source state.Deployment
	slug, err := api.PRPreviewSlug(parent.Slug, number)
	if err != nil {
		return preview, source, "pending_preview", api.ErrValidation("the draft has no valid preview slug")
	}
	preview, err = s.store.AppBySlug(ctx, slug)
	if errors.Is(err, state.ErrNotFound) {
		return preview, source, "pending_preview", nil
	}
	if err != nil {
		return preview, source, "", api.ErrCapacity("could not read the private preview")
	}
	if preview.PreviewOfSlug != parent.Slug || preview.AccountID != parent.AccountID || preview.OrgID != parent.OrgID ||
		preview.PreviewPrNumber != number || !preview.RequireAuthn || preview.PreviewPrState != state.PreviewPrStateOpen {
		return preview, source, "", replayDraftChanged("The draft needs an open private preview under the repair app.")
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actorAccount(r, acct), preview, "GET /v1/preview/{slug}/production"); problem != nil {
		return preview, source, "", problem
	}
	env, err := store.PRPreviewEnvironmentByRoot(ctx, preview.ID)
	if errors.Is(err, state.ErrNotFound) {
		return preview, source, "pending_preview", nil
	}
	if err != nil {
		return preview, source, "", api.ErrCapacity("could not read the recorded preview environment")
	}
	if env.Set.RootAppID != preview.ID || env.Set.InstallationID != binding.InstallID || env.Set.PRNumber != number ||
		env.Set.Closed || env.Set.BranchFallback != "" || !strings.EqualFold(env.Set.RepoFullName, binding.RepoFullName) ||
		len(env.Members) != 1 || env.Members[0].AppID != preview.ID {
		return preview, source, "", replayDraftChanged("The draft needs a single-workload preview in the reviewed repository.")
	}
	if env.Set.CommitSHA != commit {
		return preview, source, "pending_preview", nil
	}
	deploymentID := env.Members[0].DeploymentID
	if !api.ValidDeploymentResponseCheckID(deploymentID) || env.Members[0].DeploymentStatus != string(state.DeployLive) {
		return preview, source, "pending_preview", nil
	}
	source, err = s.store.DeploymentByID(ctx, deploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return preview, source, "pending_preview", nil
	}
	if err != nil {
		return preview, source, "", api.ErrCapacity("could not read the exact preview deployment")
	}
	root := source.SourceRoot
	if root == "" {
		root = "."
	}
	if source.AppID != preview.ID || source.CommitSHA != commit || source.PRNumber != number ||
		source.Kind != state.DeploymentKindPreview || source.Status != state.DeployLive || root != sourceRoot ||
		(source.Scope != "" && source.Scope != api.DefaultEnvScope) {
		return preview, source, "", replayDraftChanged("The preview deployment must match the reviewed commit and workload directory.")
	}
	return preview, source, "awaiting_verification", nil
}

func replayDraftChanged(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeReleaseReviewChanged, "Comparison repair changed", detail)
}
