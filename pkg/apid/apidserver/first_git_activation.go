package apidserver

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/state"
)

const firstGitActivationReviewTTL = 10 * time.Minute

type firstGitActivationReview struct {
	Target    state.FirstGitActivationTarget `json:"target"`
	AttemptID string                         `json:"attempt_id"`
	Review    api.AppReleaseReview           `json:"review"`
	ExpiresAt time.Time                      `json:"expires_at"`
}

func firstGitActivationMAC(key, payload []byte) []byte {
	return firstGitPreviewMAC(key, append([]byte("activation\x00"), payload...))
}

func (v firstGitActivationReview) sign(key []byte) string {
	payload, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + hex.EncodeToString(firstGitActivationMAC(key, payload))
}

func openFirstGitActivationReview(token string, key []byte) (firstGitActivationReview, bool) {
	var v firstGitActivationReview
	body, sig, ok := strings.Cut(token, ".")
	payload, err := base64.RawURLEncoding.DecodeString(body)
	mac, macErr := hex.DecodeString(sig)
	if !ok || len(key) == 0 || err != nil || macErr != nil || !hmac.Equal(mac, firstGitActivationMAC(key, payload)) ||
		json.Unmarshal(payload, &v) != nil || !time.Now().Before(v.ExpiresAt) {
		return v, false
	}
	return v, true
}

func (s *server) firstGitProductionActivation(w http.ResponseWriter, r *http.Request, acct state.Account, p firstGitPreviewPlan, apply, verify bool) {
	if p.PR != 0 || !api.ValidStagedProductionVerificationPath(p.Receipt.CheckPath) {
		api.WriteProblem(w, api.ErrValidation("activate production from a verified repository production stage"))
		return
	}
	ctx := r.Context()
	app, err := s.store.AppByID(ctx, p.parentID().String())
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not read the production app"))
		return
	}
	if !p.matchesProductionAppIdentity(app) {
		api.WriteProblem(w, api.ErrSourceRefStale("the reviewed production app is unavailable"))
		return
	}
	for _, route := range []string{"PATCH /v1/apps/{slug}", "PATCH /v1/deployments/{id}/traffic"} {
		if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, acct, app, route); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	dep, problem := s.firstGitProductionDeployment(ctx, p, app)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if dep.ID == "" {
		api.WriteProblem(w, api.ErrSourceRefStale("stage and verify the production build before reviewing activation"))
		return
	}
	store, ok := s.store.(state.FirstGitActivationStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("first production activation is unavailable"))
		return
	}
	accepted, err := dep.FirstGitActivation()
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the production activation receipt"))
		return
	}
	if accepted.Status != "" {
		if verify && accepted.Status == api.FirstGitActivationPending {
			accepted, err = s.checkFirstGitActivation(ctx, store, accepted)
			if err != nil {
				api.WriteProblem(w, api.ErrCapacity("could not save the production activation check"))
				return
			}
		}
		writeFirstGitReceipt(w, firstGitActivationReceipt(p, dep, accepted, app.Visibility))
		return
	}

	target, review, problem := s.reviewFirstGitActivation(r, acct, p, app, dep)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if !apply {
		expires := time.Now().UTC().Add(firstGitActivationReviewTTL)
		out := firstGitActivationReceipt(p, dep, state.FirstGitActivation{
			FirstGitActivationTarget: target, Status: api.FirstGitActivationReviewRequired,
		}, app.Visibility)
		out.Activation.ReviewExpiresAt = &expires
		out.Activation.ReviewToken = firstGitActivationReview{Target: target, AttemptID: p.AttemptID, Review: review, ExpiresAt: expires}.sign(hostHMACKeyBytes())
		writeFirstGitReceipt(w, out)
		return
	}
	v, ok := openFirstGitActivationReview(p.activationReview, hostHMACKeyBytes())
	if !ok || v.AttemptID != p.AttemptID || v.Target != target {
		api.WriteProblem(w, api.ErrSourceRefStale("review the exact public hostname and production release again before approving activation"))
		return
	}
	gateProblem, err := s.withBindingReleaseTraffic(r, acct, app, dep, 100, func(ctx context.Context) error {
		var writeErr error
		dep, writeErr = store.ActivateFirstGitProduction(ctx, target, v.Review)
		return writeErr
	})
	if gateProblem != nil {
		api.WriteProblem(w, gateProblem)
		return
	}
	if err != nil {
		// A concurrent approval or a lost response can leave an accepted
		// receipt even if this caller did not observe the commit.
		current, readErr := s.store.DeploymentByID(ctx, target.DeploymentID)
		if readErr == nil {
			if prior, readErr := current.FirstGitActivation(); readErr == nil && prior.Status != "" && prior.FirstGitActivationTarget == target {
				writeFirstGitReceipt(w, firstGitActivationReceipt(p, current, prior, app.Visibility))
				return
			}
		}
		if writeReleaseReviewError(w, err) {
			return
		}
		api.WriteProblem(w, api.ErrSourceRefStale("production activation was blocked by the current release or app policy"))
		return
	}
	accepted, err = dep.FirstGitActivation()
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the accepted activation receipt"))
		return
	}
	if s.audit != nil {
		s.audit.Emit(ctx, "app.first_production_activation", &acct.ID, map[string]any{
			"app_id": app.ID, "slug": app.Slug, "deployment_id": dep.ID, "production_url": accepted.URL,
		})
	}
	writeFirstGitReceipt(w, firstGitActivationReceipt(p, dep, accepted, app.Visibility))
}

func (s *server) reviewFirstGitActivation(r *http.Request, acct state.Account, p firstGitPreviewPlan, app state.App, dep state.Deployment) (state.FirstGitActivationTarget, api.AppReleaseReview, *api.Problem) {
	var target state.FirstGitActivationTarget
	var review api.AppReleaseReview
	ctx := r.Context()
	var stages state.StageState
	if dep.Status != state.DeployLive || !dep.TrafficPercentExplicit || dep.TrafficPercent != 0 || dep.ServingEndedAt != nil || dep.PromotedAt != nil ||
		json.Unmarshal(dep.StageState, &stages) != nil || stages.FirstGitProductionProof == nil ||
		!stages.FirstGitProductionProof.Verified || stages.FirstGitProductionProof.CheckedPath != p.Receipt.CheckPath ||
		!stages.FirstGitProductionProof.Matches(app.Slug, dep.CommitSHA, dep.ID) {
		return target, review, api.ErrSourceRefStale("activation requires the exact verified zero-traffic stage")
	}
	if !state.FirstGitActivationAppReady(app) {
		return target, review, api.ErrSourceRefStale("first production activation requires a private HTTP app that can serve the reviewed public GET anonymously")
	}
	if !acct.Plan.TrafficSplitAllowed() {
		return target, review, api.ErrPlanTrafficSplitNotAllowed(acct.Plan)
	}
	visibility := string(api.AppVisibilityPublic)
	if problem := s.appUpdateSettingsProblem(r, acct, app, api.UpdateAppRequest{Visibility: &visibility}); problem != nil {
		return target, review, problem
	}
	if problem := s.enforceSecurityPostureGate(ctx, app); problem != nil {
		return target, review, problem
	}
	if problem := s.releaseApprovalTrafficProblem(r, app, dep); problem != nil {
		return target, review, problem
	}
	domains, err := s.store.ListDomainsForApp(ctx, app.ID)
	if err != nil {
		return target, review, api.ErrCapacity("could not review production domains")
	}
	if len(domains) != 0 {
		return target, review, api.ErrSourceRefStale("first activation requires the canonical Gregale hostname without custom domains")
	}
	store, ok := s.store.(state.ReleaseReviewStore)
	if !ok || s.notif == nil || len(hostHMACKeyBytes()) == 0 {
		return target, review, api.ErrCapacity("exact public production verification is unavailable")
	}
	review, err = store.ReadReleaseReview(ctx, app.ID, api.DefaultEnvScope)
	if err != nil {
		return target, review, api.ErrCapacity("could not review the production serving set")
	}
	if review.LatestDeploymentID != dep.ID || len(review.ServingDeploymentIDs) != 0 || review.Protected || review.EnvironmentID != "" {
		return target, review, api.ErrSourceRefStale("first activation requires the latest reviewed stage and an empty production serving set")
	}
	domain := strings.Trim(hostidentity.Configured().Apps, ".")
	if domain == "" {
		return target, review, api.ErrCapacity("canonical production hostname is unavailable")
	}
	checkedPath, err := url.Parse(p.Receipt.CheckPath)
	if err != nil {
		return target, review, api.ErrValidation("activation requires a concrete app-relative verification path")
	}
	origin := url.URL{Scheme: "https", Host: app.Slug + "." + domain}
	target = state.FirstGitActivationTarget{
		AccountID: acct.ID, AppID: app.ID, AppSlug: app.Slug, DeploymentID: dep.ID,
		CommitSHA: dep.CommitSHA, Path: p.Receipt.CheckPath, URL: origin.String() + checkedPath.EscapedPath(),
	}
	return target, review, nil
}

func firstGitActivationReceipt(p firstGitPreviewPlan, dep state.Deployment, a state.FirstGitActivation, visibility api.AppVisibility) api.FirstGitPreview {
	out := p.Receipt
	out.Status, out.DeploymentID, out.DeploymentState, out.Quota = a.Status, dep.ID, string(dep.Status), nil
	out.Visibility = api.AppVisibilityInternal
	out.MissingKeys = nil
	out.Verified = a.Status == api.FirstGitActivationVerified
	out.Activation = &api.FirstGitProductionActivation{
		ProductionURL: a.URL, Visibility: api.AppVisibilityPublic, TrafficPercent: 100, Proof: a.Proof,
	}
	if !a.AcceptedAt.IsZero() {
		out.Activation.AcceptedAt = &a.AcceptedAt
	}
	switch a.Status {
	case api.FirstGitActivationVerified, api.FirstGitActivationPending:
		out.Visibility = api.AppVisibilityPublic
	case api.FirstGitActivationWithdrawn:
		out.Activation.Visibility, out.Activation.TrafficPercent = api.AppVisibilityInternal, 0
	case api.FirstGitActivationSuperseded:
		out.Activation.Visibility = ""
		out.Visibility = api.NormalizeAppVisibility(visibility)
	}
	return out
}

func (s *server) checkFirstGitActivation(ctx context.Context, store state.FirstGitActivationStore, a state.FirstGitActivation) (state.FirstGitActivation, error) {
	checkCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	path := (api.PromotionServingVerification{URL: a.URL}).ProductionVerificationPath()
	proof := s.checkProductionServing(checkCtx, a.AppID, a.DeploymentID, path, a.AcceptedAt, true)
	cancel()
	if proof.URL != "" && proof.URL != a.URL {
		proof.URL, proof.ObservedDeploymentID, proof.RequestID, proof.HTTPStatus = "", "", "", 0
		proof.Status = api.PromotionServingPending
	}
	if proof.Status == api.PromotionServingPending {
		return a, nil
	}
	return store.CompleteFirstGitActivation(ctx, a, proof)
}

func (s *server) runFirstGitActivationCheckPass(ctx context.Context, store state.FirstGitActivationStore) {
	claims, err := store.ClaimFirstGitActivations(ctx, promotionCheckBatch)
	if err != nil {
		logCustomerFailure(s.log, "claim first production activations", err)
		return
	}
	for _, claim := range claims {
		if ctx.Err() != nil {
			return
		}
		if _, err := s.checkFirstGitActivation(ctx, store, claim); err != nil {
			logCustomerFailure(s.log, "check first production activation", err)
		}
	}
}
