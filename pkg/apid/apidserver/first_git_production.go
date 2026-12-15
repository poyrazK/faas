package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/state"
)

type firstGitProductionContextKey struct{}

type firstGitProductionSource struct {
	plan          firstGitPreviewPlan
	previewID     string
	releaseReview api.AppReleaseReview
}

func (p firstGitPreviewPlan) matchesProductionApp(app state.App) bool {
	return p.matchesProductionAppIdentity(app) && app.Visibility == api.AppVisibilityInternal
}

func (p firstGitPreviewPlan) matchesProductionAppIdentity(app state.App) bool {
	return app.ID == p.parentID().String() && app.AccountID == p.AccountID && app.Slug == p.Receipt.App &&
		app.Type == state.AppTypeApp && app.ProjectID == "" && app.PreviewOfSlug == "" && app.RootDir == p.Receipt.SourceRoot &&
		app.Status == state.AppActive && app.AcceptsRequestInvocations()
}

func (s *server) firstGitProduction(w http.ResponseWriter, r *http.Request, acct state.Account, p firstGitPreviewPlan, apply, verify bool) {
	if p.PR != 0 || !api.ValidStagedProductionVerificationPath(p.Receipt.CheckPath) {
		api.WriteProblem(w, api.ErrValidation("stage production from a verified repository preview with an app-relative GET path"))
		return
	}
	ctx := r.Context()
	app, err := s.store.AppByID(ctx, p.parentID().String())
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not read the first production app"))
		return
	}
	if !p.matchesProductionApp(app) {
		api.WriteProblem(w, api.ErrSourceRefStale("the reviewed private production app is unavailable"))
		return
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, acct, app, "POST /v1/apps/{slug}/deployments/source-ref"); problem != nil {
		api.WriteProblem(w, problem)
		return
	}

	stage, problem := s.acceptedFirstGitProduction(ctx, p, app)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if stage.ID != "" {
		s.respondFirstGitProduction(w, r, p, app, stage, verify)
		return
	}
	preview, release, problem := s.acceptedFirstGitPreview(r, acct, p)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var stages state.StageState
	if release.Kind != state.DeploymentKindPreview || release.Status != state.DeployLive ||
		json.Unmarshal(release.StageState, &stages) != nil || stages.PreviewVerification == nil ||
		!stages.PreviewVerification.Verified || stages.PreviewVerification.CheckedPath != p.Receipt.CheckPath ||
		!stages.PreviewVerification.Matches(preview.Slug, p.Receipt.CommitSHA, release.ID) {
		api.WriteProblem(w, firstGitPreviewVerificationRequired())
		return
	}
	s.reviewFirstGitProduction(w, r, acct, p, app, release.ID, apply)
}

func (s *server) firstGitProductionBaseline(ctx context.Context, acct state.Account, app state.App) (api.AppReleaseReview, *api.Problem) {
	if !acct.Plan.TrafficSplitAllowed() {
		return api.AppReleaseReview{}, api.ErrPlanTrafficSplitNotAllowed(acct.Plan)
	}
	_, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, acct.ID)
	if err == nil {
		return api.AppReleaseReview{}, api.ErrSourceRefStale("this app already tracks a production branch")
	}
	if !errors.Is(err, state.ErrNotFound) {
		return api.AppReleaseReview{}, api.ErrCapacity("could not read the production GitHub binding")
	}
	store, ok := s.store.(state.ReleaseReviewStore)
	if !ok {
		return api.AppReleaseReview{}, api.ErrCapacity("production staging review is unavailable")
	}
	review, err := store.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
	if err != nil {
		return review, api.ErrCapacity("could not review production configuration")
	}
	if len(review.ServingDeploymentIDs) != 0 || review.EnvironmentID != "" || review.Protected {
		return review, api.ErrSourceRefStale("first production staging requires an empty, unprotected production serving set")
	}
	if review.LatestDeploymentID == "" {
		return review, nil
	}
	latest, err := s.store.DeploymentByID(ctx, review.LatestDeploymentID)
	if err != nil {
		return review, api.ErrCapacity("could not read the previous production stage")
	}
	if !canRestageFirstGitProduction(app, latest) {
		return review, api.ErrSourceRefStale("the latest production release is not a failed or withdrawn first Git stage")
	}
	return review, nil
}

// A fresh approved preview can replace a failed first stage. The old
// operation retains its original deployment and any activation receipt.
func canRestageFirstGitProduction(app state.App, dep state.Deployment) bool {
	var stage state.StageState
	if dep.AppID != app.ID || dep.Scope != api.DefaultEnvScope || dep.Kind != state.DeploymentKindGitHub ||
		dep.DeletedAt != nil || !dep.TrafficPercentExplicit || dep.TrafficPercent != 0 ||
		json.Unmarshal(dep.StageState, &stage) != nil || !api.ValidDeploymentResponseCheckID(stage.FirstGitProductionPreviewID) {
		return false
	}
	if activation := stage.FirstGitProductionActivation; activation != nil {
		return activation.Status == api.FirstGitActivationWithdrawn && activation.DeploymentID == dep.ID
	}
	if dep.PromotedAt != nil || dep.ServingEndedAt != nil {
		return false
	}
	if dep.Status == state.DeployFailed || dep.Status == state.DeployCancelled {
		return true
	}
	proof := stage.FirstGitProductionProof
	return dep.Status == state.DeployLive && proof != nil && !proof.Verified && proof.HTTPStatus >= 300 &&
		proof.HTTPStatus <= 599 && proof.Matches(app.Slug, dep.CommitSHA, dep.ID)
}

func (s *server) reviewFirstGitProduction(w http.ResponseWriter, r *http.Request, acct state.Account, p firstGitPreviewPlan, app state.App, previewID string, apply bool) {
	ctx := r.Context()
	out := firstGitProductionReceipt(p, previewID)
	s.observeFirstGitPreviewHead(ctx, p, &out)
	if out.HeadStatus != "current" {
		out.Status = "review_stale"
		writeJSON(w, http.StatusOK, out)
		return
	}
	review, problem := s.firstGitProductionBaseline(ctx, acct, app)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	out.MissingKeys, problem = s.missingFirstGitPreviewSecrets(ctx, acct.ID, app.ID, api.DefaultEnvScope, p.RequiredKeys)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	out.Status = "review_required"
	if len(out.MissingKeys) != 0 {
		out.Status = "configuration_required"
		if apply {
			p.Receipt = out
			s.offerFirstGitPreviewSecretEntry(w, r, acct, p)
			return
		}
	}
	if !apply {
		writeJSON(w, http.StatusOK, out)
		return
	}
	if caps := (responsecheck.Service{GatewayURL: s.gatewayControlURL(ctx)}).Capabilities(ctx); !caps.SupportsCurrentProtocol() {
		api.WriteProblem(w, api.ErrCapacity("exact deployment response checks are unavailable"))
		return
	}
	zero := 0
	body, _ := json.Marshal(api.SourceRefDeployRequest{
		Repo: p.Repo, Ref: p.Receipt.CommitSHA, Format: "tarball", TrafficPercent: &zero, NoTriggers: true,
	})
	production := firstGitProductionSource{plan: p, previewID: previewID, releaseReview: review}
	submit := r.Clone(context.WithValue(ctx, firstGitProductionContextKey{}, &production))
	submit.SetPathValue("slug", app.Slug)
	submit.Body = io.NopCloser(bytes.NewReader(body))
	submit.ContentLength = int64(len(body))
	submit.Header.Set(api.DeploymentAttemptHeader, p.AttemptID)
	submit.Header.Set("Idempotency-Key", "first-git-production-"+p.AttemptID)
	s.withDeploymentSubmission(s.idempotent(s.handleSourceRefDeploy))(w, submit, acct)
}

func firstGitProductionReceipt(p firstGitPreviewPlan, previewID string) api.FirstGitPreview {
	out := p.Receipt
	out.Production = &api.FirstGitProductionStage{PreviewDeploymentID: previewID, Scope: api.DefaultEnvScope, TrafficPercent: 0}
	out.Quota = nil
	return out
}

func (s *server) acceptedFirstGitProduction(ctx context.Context, p firstGitPreviewPlan, app state.App) (state.Deployment, *api.Problem) {
	dep, problem := s.firstGitProductionDeployment(ctx, p, app)
	if problem == nil && dep.ID != "" && (dep.DeletedAt != nil || dep.TrafficPercent != 0 || !dep.TrafficPercentExplicit) {
		return state.Deployment{}, api.ErrSourceRefStale("the accepted deployment no longer matches the reviewed zero-traffic production stage")
	}
	return dep, problem
}

func (s *server) firstGitProductionDeployment(ctx context.Context, p firstGitPreviewPlan, app state.App) (state.Deployment, *api.Problem) {
	store, ok := s.store.(state.DeploymentSubmissionStore)
	if !ok {
		return state.Deployment{}, api.ErrCapacity("production submission receipts are unavailable")
	}
	receipt, err := store.DeploymentSubmission(ctx, app.ID, p.AttemptID)
	if errors.Is(err, state.ErrNotFound) {
		return state.Deployment{}, nil
	}
	if err != nil {
		return state.Deployment{}, api.ErrCapacity("could not read the accepted production stage")
	}
	dep, err := s.store.DeploymentByID(ctx, receipt.DeploymentID)
	if err != nil {
		return state.Deployment{}, api.ErrCapacity("could not read the staged production deployment")
	}
	var stages state.StageState
	if dep.AppID != app.ID || dep.CommitSHA != p.Receipt.CommitSHA || dep.Kind != state.DeploymentKindGitHub ||
		dep.Scope != api.DefaultEnvScope ||
		json.Unmarshal(dep.StageState, &stages) != nil || !api.ValidDeploymentResponseCheckID(stages.FirstGitProductionPreviewID) {
		return state.Deployment{}, api.ErrSourceRefStale("the accepted deployment no longer matches the reviewed zero-traffic production stage")
	}
	return dep, nil
}

func (s *server) respondFirstGitProduction(w http.ResponseWriter, r *http.Request, p firstGitPreviewPlan, app state.App, dep state.Deployment, verify bool) {
	var stages state.StageState
	_ = json.Unmarshal(dep.StageState, &stages)
	out := firstGitProductionReceipt(p, stages.FirstGitProductionPreviewID)
	out.DeploymentID, out.DeploymentState, out.Status = dep.ID, string(dep.Status), "pending"
	link := url.URL{Scheme: "https", Host: dashboardAPIHost(s.platformHost()), Path: "/dashboard/apps/" + app.Slug + "/deployments/" + dep.ID}
	out.ReviewURL = link.String()
	switch dep.Status {
	case state.DeployFailed, state.DeployCancelled, state.DeploySuperseded:
		out.Status = "deployment_failed"
	case state.DeployLive:
		saved := stages.FirstGitProductionProof
		if saved != nil && saved.Verified && saved.CheckedPath == out.CheckPath && saved.Matches(app.Slug, dep.CommitSHA, dep.ID) {
			out.Status, out.Verified, out.Proof = "verified", true, saved
		} else if api.DeploymentReadinessComplete(dep.StageState) {
			out.Status = "ready_for_verification"
			if verify {
				if problem := s.verifyFirstGitProduction(r.Context(), app, dep, &out); problem != nil {
					api.WriteProblem(w, problem)
					return
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) verifyFirstGitProduction(ctx context.Context, app state.App, dep state.Deployment, out *api.FirstGitPreview) *api.Problem {
	store, ok := s.store.(state.FirstGitProductionVerificationStore)
	if !ok {
		return api.ErrCapacity("production response receipts are unavailable")
	}
	result, problem := s.probePreviewDeployment(ctx, app, dep, out.CheckPath, "", false)
	if problem != nil {
		return problem
	}
	proof := api.PreviewVerificationResponse{
		RootSlug: app.Slug, DeploymentID: dep.ID, CommitSHA: dep.CommitSHA,
		HTTPStatus: result.HTTPStatus, CheckedAt: time.Now().UTC(), CheckedPath: out.CheckPath,
		Verified: result.HTTPStatus >= 200 && result.HTTPStatus < 300,
	}
	saved, err := store.RecordFirstGitProductionVerification(ctx, app.AccountID, app.ID, out.Production.PreviewDeploymentID, proof)
	if errors.Is(err, state.ErrConflict) {
		return api.ErrSourceRefStale("the staged deployment no longer has zero traffic")
	}
	if err != nil {
		return api.ErrCapacity("could not save the staged production response check")
	}
	out.Status = "response_failed"
	if saved.Verified {
		out.Status, out.Verified = "verified", true
	}
	out.Proof = &saved
	// Return check metadata. A production route can return private data.
	return nil
}
