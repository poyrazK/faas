package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

type firstGitPreviewContextKey struct{}

const firstGitPreviewConfigurationChanged = "first_preview_configuration_changed"

func (s *server) firstGitPreviewOperation(w http.ResponseWriter, r *http.Request, acct state.Account, verify bool) (firstGitPreviewPlan, bool) {
	var input api.FirstGitPreviewOperation
	p, ok := s.readFirstGitPreviewOperation(w, r, acct, &input)
	if ok && input.FreshProbe && (!verify || input.StageProduction || input.ActivateProduction) {
		api.WriteProblem(w, api.ErrValidation("fresh_probe is only available when verifying a private preview"))
		return firstGitPreviewPlan{}, false
	}
	p.freshProbe = input.FreshProbe
	if ok && input.RepositoryScope {
		api.WriteProblem(w, api.ErrValidation("repository_scope is only available when enabling previews"))
		return firstGitPreviewPlan{}, false
	}
	if ok && (input.StageProduction && input.ActivateProduction || input.ActivationReview != "" && !input.ActivateProduction) {
		api.WriteProblem(w, api.ErrValidation("choose either production staging or activation"))
		return firstGitPreviewPlan{}, false
	}
	p.production = input.StageProduction
	p.activateProduction, p.activationReview = input.ActivateProduction, input.ActivationReview
	return p, ok
}

func (s *server) readFirstGitPreviewOperation(w http.ResponseWriter, r *http.Request, acct state.Account, input *api.FirstGitPreviewOperation) (firstGitPreviewPlan, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !httpkit.DecodeJSONLimit(w, r, input, 128<<10) {
		return firstGitPreviewPlan{}, false
	}
	p, problem := decodeFirstGitPreview(input.OperationID, hostHMACKeyBytes(), acct)
	if problem == nil && !input.StageProduction && !input.ActivateProduction && p.receiptExpired(time.Now()) {
		problem = expiredFirstGitPreview()
	}
	if problem != nil {
		api.WriteProblem(w, problem)
	}
	return p, problem == nil
}

func (s *server) applyFirstGitPreview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	p, ok := s.firstGitPreviewOperation(w, r, acct, false)
	if !ok {
		return
	}
	if p.activateProduction {
		if p.activationReview == "" {
			api.WriteProblem(w, api.ErrValidation("apply requires an activation_review from the reviewed public release"))
			return
		}
		s.firstGitProductionActivation(w, r, acct, p, true, false)
		return
	}
	if p.production {
		s.firstGitProduction(w, r, acct, p, true, false)
		return
	}
	app, dep, problem := s.acceptedFirstGitPreview(r, acct, p)
	switch {
	case problem != nil:
		api.WriteProblem(w, problem)
	case dep.ID != "":
		if problem := s.resumeFirstGitBuild(r, acct, p, app, dep, state.DeploymentKindPreview); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		writeJSON(w, http.StatusAccepted, s.deploymentResponse(r.Context(), dep, app))
	default:
		s.enqueueFirstGitPreview(w, r, acct, p)
	}
}

func (s *server) enqueueFirstGitPreview(w http.ResponseWriter, r *http.Request, acct state.Account, p firstGitPreviewPlan) {
	if !time.Now().Before(*p.Receipt.ReviewExpires) {
		api.WriteProblem(w, api.NewProblem(http.StatusGone, "first_preview_review_expired", "First preview review expired", "review the current GitHub source before applying"))
		return
	}
	if problem := s.checkFirstGitPreviewHead(r.Context(), p); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.firstGitPreviewConfiguration(r.Context(), &p); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.firstGitRepositoryPreviewQuota(r.Context(), acct, &p); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if p.Receipt.Status == "quota_blocked" {
		api.WriteProblem(w, repositoryPreviewQuotaProblem(p.Receipt))
		return
	}
	if len(p.Receipt.MissingKeys) != 0 {
		s.offerFirstGitPreviewSecretEntry(w, r, acct, p)
		return
	}
	if caps := (responsecheck.Service{GatewayURL: s.gatewayControlURL(r.Context())}).Capabilities(r.Context()); !caps.SupportsCurrentProtocol() {
		api.WriteProblem(w, api.ErrCapacity("exact deployment response checks are unavailable"))
		return
	}
	if problem := s.prepareFirstGitPreview(r, acct, p); problem != nil {
		api.WriteProblem(w, problem)
		return
	}

	body, _ := json.Marshal(api.SourceRefDeployRequest{Repo: p.Repo, Ref: p.Receipt.CommitSHA, Format: "tarball", PRNumber: p.PR, NoTriggers: true})
	submit := r.Clone(context.WithValue(r.Context(), firstGitPreviewContextKey{}, &p))
	submit.SetPathValue("slug", p.Receipt.PreviewApp)
	submit.Body = io.NopCloser(bytes.NewReader(body))
	submit.ContentLength = int64(len(body))
	submit.Header.Set(api.DeploymentAttemptHeader, p.AttemptID)
	submit.Header.Set("Idempotency-Key", p.buildOperationID(state.DeploymentKindPreview))
	if problem := s.submitFirstGitReview(r.Context(), acct, p); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// The native attempt is attached in the deployment transaction. Even a
	// missed HTTP reply or failed build therefore retains one accepted ID.
	s.withDeploymentSubmission(s.idempotent(s.handleSourceRefDeploy))(w, submit, acct)
}

func (s *server) checkFirstGitPreviewHead(ctx context.Context, p firstGitPreviewPlan) *api.Problem {
	if p.PR == 0 {
		head, problem := s.firstGitPreviewBranchHead(ctx, p)
		if problem != nil {
			return problem
		}
		if head != p.Receipt.CommitSHA {
			return api.ErrSourceRefStale("the default branch head changed after review; review the current commit")
		}
		return nil
	}
	pr, problem := s.firstGitPreviewHead(ctx, p)
	if problem != nil {
		return problem
	}
	if pr.HeadSHA != p.Receipt.CommitSHA || pr.BaseBranch != p.Base {
		return api.ErrSourceRefStale("pull request head or base changed after review; review the current pull request")
	}
	return nil
}

func (s *server) prepareFirstGitPreview(r *http.Request, acct state.Account, p firstGitPreviewPlan) *api.Problem {
	parent, problem := s.firstGitPreviewParent(r, acct, p)
	if problem != nil {
		return problem
	}
	limits := api.MustLimitsFor(acct.Plan)
	ttl := previewCreateDefaultTTL
	if p.PR == 0 && limits.DeveloperLeaseMaxHours > 0 {
		ttl = min(ttl, time.Duration(limits.DeveloperLeaseMaxHours)*time.Hour)
	}
	preview := previewAppFromParent(parent, p.Receipt.PreviewApp, p.PR, time.Now().UTC().Add(ttl))
	preview.ID = p.previewID().String()
	preview.Visibility, preview.PreviewPrivate = api.AppVisibilityInternal, true
	preview, problem = s.firstGitPreviewApp(r, acct, preview, limits, p.ReopenPRPreview)
	if problem != nil {
		return problem
	}
	if problem := s.syncPreviewConfiguration(r.Context(), parent, preview); problem != nil {
		return problem
	}
	return s.checkFirstGitPreviewRuntimeSecrets(r.Context(), p, preview)
}

func (s *server) firstGitPreviewParent(r *http.Request, acct state.Account, p firstGitPreviewPlan) (state.App, *api.Problem) {
	org, err := s.store.OrgByPersonalAccount(r.Context(), acct.ID)
	if err != nil {
		return state.App{}, api.ErrCapacity("could not resolve the personal workspace")
	}
	limits := api.MustLimitsFor(acct.Plan)
	none := []string{}
	policy := api.ServiceBindingPolicyDeclared
	req := api.CreateAppRequest{Slug: p.Receipt.App, Visibility: string(api.AppVisibilityInternal),
		ServiceBindingPolicy: &policy, AllowedServiceCallers: &none}
	if problem := s.appCreateSettingsProblem(r, acct, req); problem != nil {
		return state.App{}, problem
	}
	parent, problem := s.buildApp(acct, req, limits)
	if problem != nil {
		return state.App{}, problem
	}
	if problem := s.blockedAppNameProblem(acct.ID, parent.Slug); problem != nil {
		return state.App{}, problem
	}
	parent.ID, parent.RootDir, parent.OrgID = p.parentID().String(), p.Receipt.SourceRoot, org.ID
	// A reviewed pin becomes the app's start command, which imaged enforces
	// for previews, production staging and later Git pushes alike.
	parent.StartCommand = p.PinnedStart
	s.defaultIssueCapture(&parent, appFlagSubject(acct, parent), acct.Plan)
	return s.firstGitPreviewApp(r, acct, parent, limits, false)
}

func (s *server) checkFirstGitPreviewRuntimeSecrets(ctx context.Context, p firstGitPreviewPlan, app state.App) *api.Problem {
	missing, problem := s.missingFirstGitPreviewSecrets(ctx, p.AccountID, app.ID, api.DefaultEnvScope, p.RequiredKeys)
	if problem != nil {
		return problem
	}
	if len(missing) != 0 {
		return api.NewProblem(http.StatusConflict, firstGitPreviewConfigurationChanged, "Preview configuration changed", "resume this operation to recheck the required preview secrets")
	}
	return nil
}

func (s *server) firstGitPreviewApp(r *http.Request, acct state.Account, desired state.App, limits api.Limits, reopen bool) (state.App, *api.Problem) {
	ctx := r.Context()
	app, err := s.store.AppBySlug(ctx, desired.Slug)
	if errors.Is(err, state.ErrNotFound) {
		app, err = s.createAppIfUnderQuotaWithActivity(ctx, r, acct, desired, limits)
		if errors.Is(err, state.ErrConflict) && desired.PreviewPrNumber > 0 {
			if store, ok := s.store.(state.PreviewTombstoneStore); ok {
				released, releaseErr := store.ReleaseDeletedPreviewSlug(ctx, desired)
				if releaseErr != nil {
					return state.App{}, api.ErrCapacity("could not release the expired preview's hostname")
				}
				if released {
					app, err = s.createAppIfUnderQuotaWithActivity(ctx, r, acct, desired, limits)
				}
			}
		}
		if err == nil {
			s.emitAppCreated(ctx, app)
		} else if errors.Is(err, state.ErrConflict) {
			app, err = s.store.AppBySlug(ctx, desired.Slug)
		}
	}
	var quota *state.QuotaError
	if errors.As(err, &quota) {
		return app, previewQuotaProblem(quota, acct.Plan)
	}
	if err != nil {
		return app, api.ErrCapacity("could not provision the first preview app")
	}
	visible := app.Visibility == api.AppVisibilityInternal || desired.PreviewOfSlug == "" && app.Visibility == api.AppVisibilityPublic
	if app.ID != desired.ID || app.AccountID != acct.ID || app.OrgID != desired.OrgID ||
		app.Type != state.AppTypeApp || app.RootDir != desired.RootDir || app.ProjectID != "" ||
		strings.TrimSpace(app.StartCommand) != desired.StartCommand ||
		!visible || app.PreviewOfSlug != desired.PreviewOfSlug ||
		app.PreviewPrNumber != desired.PreviewPrNumber || app.Status != state.AppActive ||
		!app.AcceptsRequestInvocations() || app.Manifest.ExecutionMode != desired.Manifest.ExecutionMode {
		return app, api.ErrSourceRefStale("the private first preview app or its settings changed after review")
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, acct, app, "POST /v1/apps/{slug}/deployments/source-ref"); problem != nil {
		return app, problem
	}
	if app.PreviewOfSlug != "" && !firstGitPreviewCanSubmit(app, reopen) {
		return app, api.ErrSourceRefStale("the first preview has closed or expired; review the pull request again")
	}
	return app, nil
}

func firstGitPreviewCanSubmit(app state.App, reopen bool) bool {
	return firstGitPreviewOpen(app, time.Now()) || reopen && canReopenFirstGitPRPreview(app)
}

func firstGitPreviewOpen(app state.App, now time.Time) bool {
	return app.PreviewPrState == state.PreviewPrStateOpen && app.PreviewExpiresAt != nil && now.Before(*app.PreviewExpiresAt)
}

func (s *server) acceptedFirstGitPreview(r *http.Request, acct state.Account, p firstGitPreviewPlan) (state.App, state.Deployment, *api.Problem) {
	ctx := r.Context()
	var d state.Deployment
	store, ok := s.store.(state.DeploymentSubmissionStore)
	if !ok {
		return state.App{}, d, api.ErrCapacity("deployment submission receipts are unavailable")
	}
	app, err := s.store.AppByID(ctx, p.previewID().String())
	if errors.Is(err, state.ErrNotFound) {
		return app, d, nil
	}
	if err != nil {
		return app, d, api.ErrCapacity("could not read the first preview app")
	}
	if !p.matchesPreviewIdentity(app) {
		return app, d, api.ErrSourceRefStale("the first preview changed, closed or expired")
	}
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, acct, app, "POST /v1/apps/{slug}/deployments/source-ref"); problem != nil {
		return app, d, problem
	}
	receipt, err := store.DeploymentSubmission(ctx, app.ID, p.AttemptID)
	open := firstGitPreviewOpen(app, time.Now())
	if errors.Is(err, state.ErrNotFound) && (open || p.ReopenPRPreview && canReopenFirstGitPRPreview(app)) {
		return app, d, nil
	}
	if !open {
		return app, d, api.ErrSourceRefStale("the first preview has closed or expired; review the pull request again")
	}
	if err != nil {
		return app, d, api.ErrCapacity("could not read the accepted first preview")
	}
	d, err = s.store.DeploymentByID(ctx, receipt.DeploymentID)
	if err != nil || d.ID != receipt.DeploymentID || d.AppID != app.ID || d.CommitSHA != p.Receipt.CommitSHA ||
		d.PRNumber != p.PR || d.DeletedAt != nil || d.Scope != api.DefaultEnvScope {
		return app, d, api.ErrSourceRefStale("the accepted deployment does not match the reviewed first preview")
	}
	return app, d, nil
}

func (p firstGitPreviewPlan) matchesPreviewIdentity(app state.App) bool {
	id, err := uuid.Parse(app.ID)
	return err == nil && id == p.previewID() && p.ownsPreviewApp(app) &&
		app.Status == state.AppActive && app.Visibility == api.AppVisibilityInternal && app.AcceptsRequestInvocations()
}

func (p firstGitPreviewPlan) ownsPreviewApp(app state.App) bool {
	return app.AccountID == p.AccountID && app.Slug == p.Receipt.PreviewApp && app.PreviewOfSlug == p.Receipt.App &&
		app.PreviewPrNumber == p.PR && app.RootDir == p.Receipt.SourceRoot && app.ProjectID == ""
}

func (s *server) statusFirstGitPreview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.respondFirstGitPreview(w, r, acct, false)
}

func (s *server) verifyFirstGitPreview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.respondFirstGitPreview(w, r, acct, true)
}

func (s *server) respondFirstGitPreview(w http.ResponseWriter, r *http.Request, acct state.Account, verify bool) {
	p, ok := s.firstGitPreviewOperation(w, r, acct, verify)
	if !ok {
		return
	}
	if p.activationReview != "" {
		api.WriteProblem(w, api.ErrValidation("activation_review is only accepted when applying activation"))
		return
	}
	if p.activateProduction {
		s.firstGitProductionActivation(w, r, acct, p, false, verify)
		return
	}
	if p.production {
		s.firstGitProduction(w, r, acct, p, false, verify)
		return
	}
	app, dep, problem := s.acceptedFirstGitPreview(r, acct, p)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if dep.ID == "" {
		s.respondUnsubmittedFirstGitPreview(w, r, acct, p)
		return
	}
	out := s.firstGitDeploymentReceipt(p, app, dep)
	s.observeFirstGitPreviewHead(r.Context(), p, &out)
	if verify && (out.Status == "ready_for_verification" || p.freshProbe && out.Status == "verified") {
		if problem := s.checkFirstGitPreviewResponse(r, acct, p, app, dep, &out); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	s.firstGitRecoveryActions(r, acct, p, &out)
	writeJSON(w, http.StatusOK, out)
}

// Render both discovery and status from the same accepted release. This is
// deliberately independent of current GitHub head and runtime probes.
func (s *server) firstGitDeploymentReceipt(p firstGitPreviewPlan, app state.App, dep state.Deployment) api.FirstGitPreview {
	out := p.Receipt
	out.MissingKeys = nil
	out.Quota = nil
	out.Status, out.DeploymentID, out.DeploymentState = "pending", dep.ID, string(dep.Status)
	out.PreviewURL = appURLForDomain(app.Slug, s.domain)
	out.ReviewURL = api.PreviewDeploymentReviewURL(dashboardAPIHost(s.platformHost()), app.Slug, dep.ID)
	if p.PR == 0 {
		var stages state.StageState
		if json.Unmarshal(dep.StageState, &stages) == nil && stages.PreviewVerification != nil &&
			stages.PreviewVerification.Verified && stages.PreviewVerification.Matches(app.Slug, dep.CommitSHA, dep.ID) {
			out.Verified, out.Status, out.Proof = true, "verified", stages.PreviewVerification
			return out
		}
	}
	switch dep.Status {
	case state.DeployFailed, state.DeployCancelled, state.DeploySuperseded:
		out.Status = "deployment_failed"
	case state.DeployLive:
		if api.DeploymentReadinessComplete(dep.StageState) {
			out.Status = "ready_for_verification"
		}
	}
	return out
}

func (s *server) respondUnsubmittedFirstGitPreview(w http.ResponseWriter, r *http.Request, acct state.Account, p firstGitPreviewPlan) {
	if !time.Now().Before(*p.Receipt.ReviewExpires) {
		p.Receipt.Status = "review_expired"
		writeFirstGitReceipt(w, p.Receipt)
		return
	}
	if problem := s.firstGitPreviewConfiguration(r.Context(), &p); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.firstGitRepositoryPreviewQuota(r.Context(), acct, &p); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.observeFirstGitPreviewHead(r.Context(), p, &p.Receipt)
	if p.Receipt.HeadStatus == "changed" || p.Receipt.HeadStatus == "closed" {
		p.Receipt.Status = "review_stale"
	}
	writeFirstGitReceipt(w, p.Receipt)
}

func (s *server) observeFirstGitPreviewHead(ctx context.Context, p firstGitPreviewPlan, out *api.FirstGitPreview) {
	if p.PR == 0 {
		head, problem := s.firstGitPreviewBranchHead(ctx, p)
		out.CurrentHeadSHA = head
		switch {
		case problem != nil && problem.Code == api.CodeSourceRefStale:
			out.HeadStatus = "changed"
		case problem != nil:
			out.HeadStatus = "unavailable"
		case head == out.CommitSHA:
			out.HeadStatus = "current"
		default:
			out.HeadStatus = "changed"
		}
		return
	}
	pr, problem := s.firstGitPreviewHead(ctx, p)
	switch {
	case problem == nil:
		out.CurrentHeadSHA = pr.HeadSHA
		out.HeadStatus = "current"
		if pr.HeadSHA != out.CommitSHA || pr.BaseBranch != p.Base {
			out.HeadStatus = "changed"
		}
	case pr.State == "closed":
		out.HeadStatus = "closed"
	case problem.Code == api.CodeSourceRefStale:
		out.HeadStatus = "changed"
	default:
		out.HeadStatus = "unavailable"
	}
}

func (s *server) checkFirstGitPreviewResponse(r *http.Request, acct state.Account, p firstGitPreviewPlan, app state.App, dep state.Deployment, out *api.FirstGitPreview) *api.Problem {
	result, problem := s.probePreviewDeployment(r.Context(), app, dep, p.Receipt.CheckPath, "", false)
	if problem != nil {
		return problem
	}
	current, observed, problem := s.acceptedFirstGitPreview(r, acct, p)
	if problem != nil {
		return problem
	}
	if current.ID != app.ID || observed.ID != dep.ID || observed.Status != state.DeployLive {
		return api.ErrSourceRefStale("the accepted preview changed during verification")
	}
	out.Proof, out.Verified = nil, false
	checkedAt := time.Now().UTC()
	out.Verification, out.VerificationCheckedAt, out.Status = &result, &checkedAt, "response_failed"
	if result.HTTPStatus >= 200 && result.HTTPStatus < 300 {
		out.Verified, out.Status = true, "verified"
	}
	if p.PR == 0 {
		return s.repositoryPreviewResponseProof(r.Context(), acct, p.parentID().String(), app, dep, out)
	}
	return nil
}

func (s *server) firstGitPreviewAuth(handler accountHandler) http.HandlerFunc {
	return s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.requireVerifiedEmail(s.requireFirstGitPreviewAccount(handler)))))
}

func (s *server) requireFirstGitPreviewAccount(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		_, key, _, _ := middleware.PrincipalFrom(r)
		if key != nil {
			if key.AppID != "" || key.ProjectLimited || key.PlatformTenantID != "" || key.AgentRunTokenID != "" || key.HostingSiteID != "" {
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "first_preview_scope_required", "Account deploy consent required", "use a connection with deploy access to the personal workspace"))
				return
			}
			if key.OrgID != "" {
				org, err := s.store.OrgByPersonalAccount(r.Context(), acct.ID)
				if err != nil || org.ID != key.OrgID {
					api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "first_preview_scope_required", "Personal workspace required", "use a deploy credential from the personal workspace"))
					return
				}
			}
		}
		next(w, r, acct)
	}
}
