package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) planDeploymentRebuild(w http.ResponseWriter, r *http.Request, acct state.Account) {
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.store.(state.DeploymentRebuildStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("deployment rebuilds are unavailable"))
		return
	}
	var input api.DeploymentRebuildRequest
	if !httpkit.DecodeJSONLimit(w, r, &input, 1024) {
		return
	}
	if !api.ValidDeploymentRebuildCache(input.CacheMode) {
		api.WriteProblem(w, api.ErrValidation("cache_mode must be reuse or bypass"))
		return
	}
	plan, problem := s.reviewDeploymentRebuild(r.Context(), acct, app, d, input.CacheMode)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	plan, err := store.SaveDeploymentRebuild(r.Context(), plan)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not save the rebuild review"))
		return
	}
	writeDeploymentRebuild(w, http.StatusOK, plan.DeploymentRebuild)
}

func (s *server) reviewDeploymentRebuild(ctx context.Context, acct state.Account, app state.App, d state.Deployment, cacheMode string) (state.DeploymentRebuildPlan, *api.Problem) {
	var plan state.DeploymentRebuildPlan
	repo, supported := rebuildRepository(app, d)
	if !supported {
		return plan, api.ErrValidation("select a GitHub HTTP deployment with an exact commit in this production app")
	}
	if !acct.Plan.TrafficSplitAllowed() {
		return plan, api.ErrPlanTrafficSplitNotAllowed(acct.Plan)
	}
	if p := s.checkSingleAppRebuild(ctx, app); p != nil {
		return plan, p
	}
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, acct.ID)
	if err != nil || binding.InstallID <= 0 || binding.ProductionBranch == "" || !strings.EqualFold(repo, binding.RepoFullName) {
		return plan, rebuildStale("the deployment repository must match the app's current GitHub production binding")
	}
	source, problem := s.resolveSourceReview(ctx, acct, app, api.SourceReviewRequest{Repo: repo, Ref: d.CommitSHA})
	if problem != nil {
		return plan, problem
	}
	if source.SourceRoot != d.SourceRoot || source.InstallationID != binding.InstallID || binding.RepoID > 0 && binding.RepoID != source.RepositoryID {
		return plan, rebuildStale("the recorded source root or GitHub binding changed")
	}
	reviews, ok := s.store.(state.ReleaseReviewStore)
	if !ok {
		return plan, api.ErrCapacity("release review is unavailable")
	}
	source.ReleaseReview, err = reviews.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
	if err != nil {
		return plan, api.ErrCapacity("could not read current production releases")
	}
	if len(source.ReleaseReview.ServingDeploymentIDs) != 1 {
		return plan, rebuildStale("a rebuild requires one serving production release")
	}
	latest, err := s.store.DeploymentByID(ctx, source.ReleaseReview.LatestDeploymentID)
	if err != nil || !latest.Status.IsTerminal() && latest.Status != state.DeployLive {
		return plan, rebuildStale("wait for the current production build to finish and review again")
	}
	policy, err := s.readDeploymentCheckPolicy(ctx, app.ID)
	if err != nil {
		return plan, api.ErrCapacity("could not read deployment checks")
	}
	probe := d.StagedResponsePath()
	if probe != "" && !api.ValidStagedProductionVerificationPath(probe) {
		return plan, api.ErrValidation("stage the original release with a concrete app-relative GET path without a query or fragment before rebuilding")
	}
	if probe == "" && api.ValidStagedProductionVerificationPath(app.Manifest.Healthz) {
		probe = app.Manifest.Healthz
	}
	if probe == "" {
		probe = "/"
	}
	browser, _ := d.StagedBrowserVerification()
	plan.Source, plan.Branch = source, binding.ProductionBranch
	plan.DeploymentRebuild = api.DeploymentRebuild{
		DeploymentRebuildSource: api.DeploymentRebuildSource{OriginalDeploymentID: d.ID, CacheMode: cacheMode},
		App:                     app.Slug, Repository: source.Repo, CommitSHA: source.CommitSHA, SourceRoot: source.SourceRoot,
		ProbePath: probe, PredecessorID: source.ReleaseReview.ServingDeploymentIDs[0], PolicyRevision: policy.Revision,
		RequiredChecks: append([]string{}, policy.RequiredChecks...), BrowserCheckSpec: browser, Status: "planned",
	}
	if check := d.StagedGitHubRequirement(); len(plan.RequiredChecks) == 0 && check != nil && check.Policy == nil {
		selector := check.JobSelector()
		plan.RequiredChecks = append(plan.RequiredChecks, selector)
		if check.DeploymentScoped {
			plan.DeploymentCheck = selector
		} else {
			plan.CommitCheck = selector
		}
	}
	return plan, nil
}

func rebuildRepository(app state.App, d state.Deployment) (string, bool) {
	if d.Kind != state.DeploymentKindGitHub || d.Scope != api.DefaultEnvScope || app.Type != state.AppTypeApp ||
		app.PreviewOfSlug != "" || !app.AcceptsRequestInvocations() || strings.EqualFold(app.AppProtocol, api.AppProtocolGRPC) ||
		api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityInternal ||
		!api.ValidSourceConfigurationCommit(d.CommitSHA) {
		return "", false
	}
	source, github := strings.CutPrefix(d.SourceURL, "github://")
	repo, commit, pinned := strings.Cut(source, "@")
	return repo, github && pinned && api.ValidAgentRepository(repo) && commit == d.CommitSHA
}

func (s *server) checkSingleAppRebuild(ctx context.Context, app state.App) *api.Problem {
	if app.ProjectID == "" {
		return nil
	}
	apps, err := s.store.AppsForProject(ctx, app.AccountID, app.ProjectID)
	if err != nil {
		return api.ErrCapacity("could not verify the project's workload count")
	}
	for _, other := range apps {
		if other.ID != app.ID && other.PreviewOfSlug == "" && other.Status != state.AppDeleted {
			return api.ErrValidation("deployment rebuilds currently support single-app projects")
		}
	}
	return nil
}

func (s *server) getDeploymentRebuild(w http.ResponseWriter, r *http.Request, acct state.Account) {
	plan, _, _, ok := s.loadDeploymentRebuild(w, r, acct)
	if ok {
		writeDeploymentRebuild(w, http.StatusOK, plan.DeploymentRebuild)
	}
}

func (s *server) applyDeploymentRebuild(w http.ResponseWriter, r *http.Request, acct state.Account) {
	plan, app, store, ok := s.loadDeploymentRebuild(w, r, acct)
	if !ok {
		return
	}
	switch plan.Status {
	case "accepted", "submitting":
		writeDeploymentRebuild(w, http.StatusAccepted, plan.DeploymentRebuild)
		return
	case "expired":
		api.WriteProblem(w, rebuildStale("the review expired, so a new review is required"))
		return
	}
	claim := uuid.NewString()
	claimed, err := store.ClaimDeploymentRebuild(r.Context(), plan.OriginalDeploymentID, plan.ID, claim)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not claim the rebuild"))
		return
	}
	if !claimed {
		s.getDeploymentRebuild(w, r, acct)
		return
	}
	defer func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = store.ReleaseDeploymentRebuildClaim(ctx, plan.ID, claim)
	}(r.Context())
	if plan.StartedAt.IsZero() {
		plan.StartedAt = time.Now()
	}
	// Another claimant may have finished between our read and our claim.
	if accepted, err := s.observeDeploymentRebuild(r.Context(), app, plan); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not inspect the rebuild's exact deployment and build"))
		return
	} else if accepted.Status == "accepted" {
		writeDeploymentRebuild(w, http.StatusAccepted, accepted.DeploymentRebuild)
		return
	}
	if p := s.checkSingleAppRebuild(r.Context(), app); p != nil {
		api.WriteProblem(w, p)
		return
	}
	r.SetPathValue("slug", app.Slug)
	zero := 0
	request := api.SourceRefDeployRequest{
		ExpectedSource: &plan.Source, Repo: plan.Repository, Ref: plan.CommitSHA, SourceBranch: plan.Branch,
		StageVerificationPath: plan.ProbePath, StageBrowserCheckSpec: plan.BrowserCheckSpec,
		StageGitHubCheck: plan.CommitCheck, StageDeploymentCheck: plan.DeploymentCheck, TrafficPercent: &zero, NoTriggers: true,
	}
	s.deploySourceRef(w, r, acct, request, &plan)
}

func (s *server) loadDeploymentRebuild(w http.ResponseWriter, r *http.Request, acct state.Account) (state.DeploymentRebuildPlan, state.App, state.DeploymentRebuildStore, bool) {
	var plan state.DeploymentRebuildPlan
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return plan, app, nil, false
	}
	rawID := r.PathValue("rebuild_id")
	if !api.ValidDeploymentResponseCheckID(rawID) {
		api.WriteProblem(w, api.ErrValidation("provide a rebuild receipt ID"))
		return plan, app, nil, false
	}
	store, ok := s.store.(state.DeploymentRebuildStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("deployment rebuilds are unavailable"))
		return plan, app, nil, false
	}
	id := uuid.MustParse(rawID).String()
	plan, err := store.GetDeploymentRebuild(r.Context(), d.ID, id)
	switch {
	case errors.Is(err, state.ErrNotFound) || err == nil && (plan.Source.AppID != app.ID || plan.OriginalDeploymentID != d.ID || plan.ID != id):
		s.notFound(w, "no such rebuild receipt")
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not read the rebuild receipt"))
	default:
		// Older reviews stored both legacy check scopes in DeploymentCheck.
		if check := d.StagedGitHubRequirement(); plan.CommitCheck == "" && plan.DeploymentCheck != "" &&
			check != nil && check.Policy == nil && !check.DeploymentScoped && check.JobSelector() == plan.DeploymentCheck {
			plan.CommitCheck, plan.DeploymentCheck = plan.DeploymentCheck, ""
		}
		plan, err = s.observeDeploymentRebuild(r.Context(), app, plan)
		if err == nil {
			return plan, app, store, true
		}
		api.WriteProblem(w, api.ErrCapacity("could not inspect the rebuild's exact deployment and build"))
	}
	return plan, app, nil, false
}

func (s *server) observeDeploymentRebuild(ctx context.Context, app state.App, plan state.DeploymentRebuildPlan) (state.DeploymentRebuildPlan, error) {
	now := time.Now()
	switch {
	case plan.ClaimUntil.After(now):
		plan.Status = "submitting"
	case plan.StartedAt.After(now.Add(-24 * time.Hour)):
		plan.Status = "resume_available"
	case !plan.ExpiresAt.After(now):
		plan.Status = "expired"
	}
	if plan.StartedAt.IsZero() {
		return plan, nil
	}
	deploymentID, buildID := apidsource.OperationIDs(rebuildOperationID(plan.ID), app.ID)
	d, err := s.store.DeploymentByID(ctx, deploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	rebuild := d.RebuildSource()
	if d.AppID != app.ID || d.Scope != api.DefaultEnvScope || d.CommitSHA != plan.CommitSHA || rebuild == nil || *rebuild != plan.DeploymentRebuildSource {
		return plan, state.ErrConflict
	}
	plan.DeploymentID, plan.DeploymentStatus = d.ID, string(d.Status)
	b, err := s.store.BuildByID(ctx, buildID)
	if errors.Is(err, state.ErrNotFound) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	if b.DeploymentID != d.ID {
		return plan, state.ErrConflict
	}
	plan.Status, plan.BuildID, plan.BuildStatus, plan.BuildCacheStatus = "accepted", b.ID, string(b.Status), b.CacheStatus
	return plan, nil
}

func rebuildOperationID(id string) string {
	return "deployment-rebuild:" + id
}

func rebuildStale(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, "deployment_rebuild_stale", "Deployment rebuild needs a new review", detail)
}

func writeDeploymentRebuild(w http.ResponseWriter, status int, rebuild api.DeploymentRebuild) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, rebuild)
}
