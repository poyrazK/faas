package apidserver

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/githubpush"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

type firstGitTrackingReview struct {
	AttemptID    string                         `json:"attempt_id"`
	InstallID    int64                          `json:"installation_id"`
	RepositoryID int64                          `json:"repository_id"`
	OwnerID      int64                          `json:"owner_id"`
	Review       api.AppReleaseReview           `json:"review"`
	Target       api.FirstGitProductionTracking `json:"target"`
	ExpiresAt    time.Time                      `json:"expires_at"`
}

func firstGitTrackingMAC(key, data []byte) []byte {
	return firstGitPreviewMAC(key, append([]byte("production-tracking\x00"), data...))
}

func (review firstGitTrackingReview) sign(key []byte) string {
	data, _ := json.Marshal(review)
	return base64.RawURLEncoding.EncodeToString(data) + "." + hex.EncodeToString(firstGitTrackingMAC(key, data))
}

func openFirstGitTrackingReview(token string, key []byte) (firstGitTrackingReview, bool) {
	var review firstGitTrackingReview
	body, signature, ok := strings.Cut(token, ".")
	data, err := base64.RawURLEncoding.DecodeString(body)
	mac, macErr := hex.DecodeString(signature)
	if !ok || len(key) == 0 || err != nil || macErr != nil || !hmac.Equal(mac, firstGitTrackingMAC(key, data)) ||
		json.Unmarshal(data, &review) != nil || !time.Now().Before(review.ExpiresAt) {
		return review, false
	}
	return review, true
}

func (s *server) firstGitProductionTracking(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var req api.FirstGitTrackingRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, 128<<10) {
		return
	}
	if req.ReviewToken != "" && req.CommitSHA != "" || req.DeploymentID != "" && req.CommitSHA == "" {
		api.WriteProblem(w, api.ErrValidation("choose either approval or following a push"))
		return
	}
	p, problem := decodeFirstGitPreview(req.OperationID, hostHMACKeyBytes(), acct)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	out, problem := s.resolveFirstGitTracking(r, acct, p, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) resolveFirstGitTracking(r *http.Request, acct state.Account, p firstGitPreviewPlan, req api.FirstGitTrackingRequest) (api.FirstGitProductionTracking, *api.Problem) {
	var out api.FirstGitProductionTracking
	if p.PR != 0 {
		return out, api.ErrValidation("track production from a verified repository activation")
	}
	ctx := r.Context()
	app, err := s.store.AppByID(ctx, p.parentID().String())
	if err != nil || !p.matchesProductionAppIdentity(app) {
		return out, api.ErrSourceRefStale("the reviewed production app is unavailable")
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, acct, app, "POST /v1/apps/{slug}/github/bind"); problem != nil {
		return out, problem
	}
	dep, problem := s.firstGitProductionDeployment(ctx, p, app)
	if problem != nil {
		return out, problem
	}
	activation, err := dep.FirstGitActivation()
	if err != nil || activation.Status != api.FirstGitActivationVerified || activation.Proof == nil ||
		!activation.Proof.VerifiesExpectedDeployment() || !activation.Proof.MatchesExpectedDeployment(dep.ID) ||
		activation.Proof.URL != activation.URL {
		return out, api.ErrSourceRefStale("verify the exact public activation before enabling production tracking")
	}
	saved, problem := s.savedFirstGitTracking(ctx, dep, p)
	if problem != nil || saved.BindingID != "" {
		if problem == nil && req.CommitSHA != "" {
			return s.followFirstGitTracking(ctx, app, saved, req)
		}
		return saved, problem
	}
	// Expired preview operations still identify approved tracking receipts.
	// Only a current first-preview operation can enable a new binding.
	if !time.Now().Before(p.Receipt.ReviewExpires.Add(api.FirstGitPreviewReceiptTTL)) {
		return out, expiredFirstGitPreview()
	}
	if req.CommitSHA != "" {
		return out, api.ErrSourceRefStale("enable production tracking before following a push")
	}

	tracking, ok := s.store.(state.FirstGitTrackingStore)
	reviews, reviewed := s.store.(state.ReleaseReviewStore)
	if !ok || !reviewed {
		return out, api.ErrCapacity("first production tracking is unavailable")
	}
	repo, head, problem := s.firstGitPreviewRepositoryBranchHead(ctx, p)
	if problem != nil {
		return out, problem
	}
	lookup, ok := s.githubd.(githubdRepositoryClient)
	if !ok {
		return out, api.ErrCapacity("GitHub repository ownership metadata is unavailable")
	}
	identity, found, err := lookup.GetInstallationRepository(ctx, acct.ID, p.InstallID, repo.FullName)
	if err != nil {
		return out, api.ErrCapacity("could not verify the repository owner")
	}
	if !found || identity.ID != repo.ID || identity.OwnerID <= 0 || canonicalGitHubRepo(identity.FullName) != canonicalGitHubRepo(repo.FullName) {
		return out, api.ErrSourceRefStale("the reviewed repository ownership changed")
	}
	if _, err := s.store.GitHubInstallForAccountInstallation(ctx, acct.ID, p.InstallID); err != nil {
		return out, api.ErrSourceRefStale("the reviewed GitHub installation is unavailable")
	}
	review, err := reviews.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
	if err != nil {
		return out, api.ErrCapacity("could not review the production serving set")
	}
	if app.Visibility != api.AppVisibilityPublic || dep.TrafficPercent != 100 || len(review.ServingDeploymentIDs) != 1 ||
		review.ServingDeploymentIDs[0] != dep.ID {
		return out, api.ErrSourceRefStale("the activated release must still own production traffic")
	}
	out = api.FirstGitProductionTracking{Status: "review_required", App: app.Slug, Repository: repo.FullName,
		Branch: p.Base, HeadSHA: head, ServingCommitSHA: dep.CommitSHA, ActivationDeploymentID: dep.ID, ProductionURL: activation.URL}
	expires := time.Now().UTC().Add(firstGitActivationReviewTTL)
	key := hostHMACKeyBytes()
	if req.ReviewToken == "" {
		out.ReviewToken = firstGitTrackingReview{AttemptID: p.AttemptID, InstallID: p.InstallID, RepositoryID: repo.ID,
			OwnerID: identity.OwnerID, Review: review, Target: out, ExpiresAt: expires}.sign(key)
		out.ReviewExpiresAt = &expires
		return out, nil
	}
	v, valid := openFirstGitTrackingReview(req.ReviewToken, key)
	if !valid || v.AttemptID != p.AttemptID || v.InstallID != p.InstallID || v.RepositoryID != repo.ID ||
		v.OwnerID != identity.OwnerID || v.Target != out {
		return out, api.ErrSourceRefStale("review the current repository, branch tip and production release before approving tracking")
	}
	binding := state.GitHubBinding{AppID: app.ID, AccountID: acct.ID, InstallID: p.InstallID, RepoFullName: repo.FullName,
		OwnerID: identity.OwnerID, RepoID: repo.ID, ProductionBranch: p.Base}
	saved, err = tracking.EnableFirstGitTracking(ctx, binding, out, v.Review)
	if err != nil {
		// Recover a competing identical approval or a commit whose response was lost.
		if current, readErr := s.store.DeploymentByID(ctx, dep.ID); readErr == nil {
			if prior, problem := s.savedFirstGitTracking(ctx, current, p); problem == nil && prior.BindingID != "" {
				return prior, nil
			}
		}
		if errors.Is(err, state.ErrReleaseReviewChanged) || errors.Is(err, state.ErrNotFound) {
			return out, api.ErrSourceRefStale("the production release, configuration or GitHub binding changed before approval")
		}
		return out, api.ErrCapacity("could not save production branch tracking")
	}
	if s.audit != nil {
		s.audit.Emit(ctx, "auth.install.bound", &acct.ID, map[string]any{
			"app_id": app.ID, "install_id": p.InstallID, "repo_full_name": saved.Repository,
			"production_branch": saved.Branch, "binding_id": saved.BindingID, "surface": "first_git_production_tracking",
		})
	}
	return saved, nil
}

func (s *server) savedFirstGitTracking(ctx context.Context, dep state.Deployment, p firstGitPreviewPlan) (api.FirstGitProductionTracking, *api.Problem) {
	saved, err := dep.FirstGitTracking()
	if err != nil {
		return saved, api.ErrCapacity("could not read the first production tracking receipt")
	}
	b, err := s.store.GetGithubInstallBindingForApp(ctx, dep.AppID, p.AccountID)
	if errors.Is(err, state.ErrNotFound) && saved.BindingID == "" {
		return saved, nil
	}
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return saved, api.ErrCapacity("could not read the production binding")
	}
	if saved.BindingID == "" || b.BindingID != saved.BindingID || b.InstallID != p.InstallID || b.RepoID != p.RepoID ||
		canonicalGitHubRepo(b.RepoFullName) != canonicalGitHubRepo(saved.Repository) || b.ProductionBranch != saved.Branch {
		return saved, api.ErrSourceRefStale("the app's production binding was configured separately or has changed")
	}
	return saved, nil
}

func (s *server) followFirstGitTracking(ctx context.Context, app state.App, out api.FirstGitProductionTracking, req api.FirstGitTrackingRequest) (api.FirstGitProductionTracking, *api.Problem) {
	store, ok := s.store.(githubpush.Store)
	if !ok {
		return out, api.ErrCapacity("GitHub push tracking is unavailable")
	}
	workflow, _ := s.githubd.(githubdgrpc.PushWorkflowService)
	release, problem := githubpush.Read(ctx, store, workflow, app, req.CommitSHA, out.Branch, req.DeploymentID, api.GitHubPushRunSelection{})
	if problem != nil {
		return out, problem
	}
	binding, err := s.store.GetGithubInstallBindingForApp(ctx, app.ID, app.AccountID)
	if err != nil || binding.BindingID != out.BindingID || binding.ProductionBranch != out.Branch ||
		canonicalGitHubRepo(release.Repository) != canonicalGitHubRepo(out.Repository) {
		return out, api.ErrSourceRefStale("the production connection changed while reading the push")
	}
	out.Release = &release
	if release.DeploymentStatus == string(state.DeployLive) && release.Terminal {
		path := (api.PromotionServingVerification{URL: out.ProductionURL}).ProductionVerificationPath()
		if path != "" {
			proof := s.observeProductionPath(ctx, app, release.DeploymentID, path)
			if proof.URL != "" && proof.URL != out.ProductionURL {
				return out, api.ErrSourceRefStale("the canonical production hostname changed after tracking approval")
			}
			if proof.Status == api.PromotionServingUnavailable ||
				proof.Status == api.PromotionServingFailed && !proof.MatchesExpectedDeployment(proof.ObservedDeploymentID) {
				proof.Status = api.PromotionServingPending
			}
			out.PublicProof = &proof
		}
	}
	return out, nil
}
