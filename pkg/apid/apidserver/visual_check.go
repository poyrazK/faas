// adr: 20261229210000 — visual checks of releases.
package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/approval"
	"github.com/onebox-faas/faas/pkg/apid/schedule"
	"github.com/onebox-faas/faas/pkg/apid/visualcheck"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

const visualChecksCapability = "visual-checks"

func (s *server) registerVisualCheckRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/apps/{slug}/visual-check", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getVisualCheckSettings)))
	mux.HandleFunc("PUT /v1/apps/{slug}/visual-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.putVisualCheckSettings))))
	mux.HandleFunc("DELETE /v1/apps/{slug}/visual-check", s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(s.deleteVisualCheckSettings))))
	mux.HandleFunc("GET /v1/deployments/{id}/visual-check", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getVisualCheck)))
	mux.HandleFunc("GET /v1/deployments/{id}/visual-check/pages/{page}/{picture}", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getVisualCheckPicture)))
	mux.HandleFunc("POST /v1/deployments/{id}/visual-check/accept", s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(s.acceptVisualCheck))))
}

func (s *server) visualCheckStore(w http.ResponseWriter) (state.VisualCheckStore, bool) {
	store, ok := optional.As[state.VisualCheckStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("visual checks are unavailable"))
	}
	return store, ok
}

func (s *server) visualCheckFailure(w http.ResponseWriter, operation string, err error) {
	logCustomerFailure(s.log, operation, err)
	api.WriteProblem(w, api.ErrInternal("Gregale could not read or change this visual check.").WithHint("Retry in a moment."))
}

// visualChecksAllowed reports whether acct may use visual checks of app now.
func (s *server) visualChecksAllowed(acct state.Account, app state.App) bool {
	return api.VisualChecksEnabled[acct.Plan.PlanIndex()] && s.capabilityEnabledFor(visualChecksCapability, acct, app)
}

func visualCheckSettings(c state.VisualCheck, app string) api.VisualCheckSettings {
	return api.VisualCheckSettings{App: app, Enabled: true, Paths: c.Paths, Width: c.Width, MaxDifferencePercent: float64(c.MaxDifference) / 100,
		Hold: c.HoldSince != nil, EnabledAt: &c.EnabledAt, UpdatedBy: c.UpdatedBy}
}

// getVisualCheckSettings serves GET /v1/apps/{slug}/visual-check.
func (s *server) getVisualCheckSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.visualCheckStore(w)
	if !ok {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	c, err := store.VisualCheck(r.Context(), app.ID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		writeJSON(w, http.StatusOK, api.VisualCheckSettings{App: app.Slug, Paths: []string{}})
	case err != nil:
		s.visualCheckFailure(w, "read visual check settings", err)
	default:
		writeJSON(w, http.StatusOK, visualCheckSettings(c, app.Slug))
	}
}

// putVisualCheckSettings serves PUT /v1/apps/{slug}/visual-check.
func (s *server) putVisualCheckSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.visualCheckStore(w)
	if !ok {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var req api.SetVisualCheckRequest
	if !decodeJSONLimit(w, r, &req, 16<<10) {
		return
	}
	maxDifference, err := req.Normalize()
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if p := s.visualCheckProblem(acct, app, req.Hold); p != nil {
		api.WriteProblem(w, p)
		return
	}
	saved, err := store.SetVisualCheck(r.Context(), state.VisualCheck{AppID: app.ID, AccountID: app.AccountID, Paths: req.Paths, Width: req.Width,
		MaxDifference: maxDifference, UpdatedBy: releaseApprovalActorLabel(r, acct)}, req.Hold, time.Now())
	if err != nil {
		s.visualCheckFailure(w, "save visual check settings", err)
		return
	}
	s.audit.Emit(r.Context(), "release.visual_check_set", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{"app": app.Slug,
		"paths": saved.Paths, "width": saved.Width, "max_difference": saved.MaxDifference, "hold": req.Hold, "actor": saved.UpdatedBy}))
	writeJSON(w, http.StatusOK, visualCheckSettings(saved, app.Slug))
}

// visualCheckProblem refuses settings that could never work for the app.
func (s *server) visualCheckProblem(acct state.Account, app state.App, hold bool) *api.Problem {
	switch {
	case !api.VisualChecksEnabled[acct.Plan.PlanIndex()]:
		return api.ErrPlanVisualChecksNotAllowed(acct.Plan)
	case !s.visualChecksReady():
		return api.ErrCapacity("visual checks are not available on this platform yet")
	case app.PreviewOfSlug != "":
		return api.ErrValidation("visual checks compare production releases; a preview app has none")
	case visualcheck.Closed(app) != "":
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Pages cannot be opened",
			visualcheck.Closed(app)+", and the browser that opens its pages is not signed in.").
			WithHint("Visual checks are for pages anyone can open. To make this app public: `gregale app " + app.Slug + " --no-require-authn --public-auth open`.")
	case !approval.RequestMode(app):
		return api.ErrValidation("visual checks open pages, and this app does not answer web requests through releases with a canary")
	case hold && app.Manifest.ReleasePolicy == api.ReleasePolicyImmediate:
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Release policy is immediate",
			fmt.Sprintf("%s releases without a canary, so a changed release has no stage to wait in.", app.Slug)).
			WithHint("Set the release policy to safe or fast first: `gregale app " + app.Slug + " --release-policy safe`, or leave hold out to have changes reported.")
	}
	return nil
}

// deleteVisualCheckSettings serves DELETE /v1/apps/{slug}/visual-check.
func (s *server) deleteVisualCheckSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.visualCheckStore(w)
	if !ok {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if err := store.DeleteVisualCheck(r.Context(), app.ID); err != nil && !errors.Is(err, state.ErrNotFound) {
		s.visualCheckFailure(w, "turn visual check off", err)
		return
	}
	s.audit.Emit(r.Context(), "release.visual_check_removed", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
		"app": app.Slug, "actor": releaseApprovalActorLabel(r, acct)}))
	w.WriteHeader(http.StatusNoContent)
}

// loadReleaseVisualCheck loads the check of the release in the path.
func (s *server) loadReleaseVisualCheck(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.Deployment, state.ReleaseVisualCheck, bool) {
	store, ok := s.visualCheckStore(w)
	if !ok {
		return state.App{}, state.Deployment{}, state.ReleaseVisualCheck{}, false
	}
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return app, d, state.ReleaseVisualCheck{}, false
	}
	c, err := store.ReleaseVisualCheck(r.Context(), d.ID)
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "this release has no visual check")
		return app, d, c, false
	}
	if err != nil {
		s.visualCheckFailure(w, "read visual check", err)
		return app, d, c, false
	}
	return app, d, c, true
}

func (s *server) visualCheckView(ctx context.Context, app state.App, d state.Deployment, c state.ReleaseVisualCheck) api.VisualCheck {
	out := api.VisualCheck{DeploymentID: c.DeploymentID, App: app.Slug, State: c.State, Detail: c.Detail, BaseDeploymentID: c.BaseDeploymentID,
		Width: c.Width, MaxDifferencePercent: float64(c.MaxDifference) / 100, Pages: append([]api.VisualCheckPage{}, c.Pages...),
		FinishedAt: c.FinishedAt, AcceptedAt: c.AcceptedAt, AcceptedBy: c.AcceptedBy, AcceptComment: c.AcceptComment}
	for i := range out.Pages {
		if out.Pages[i].Pictures == nil || c.PicturesDeletedAt != nil {
			out.Pages[i].Pictures = []string{}
		}
	}
	p, err := s.visualCheckHold(ctx, app, d)
	if err != nil {
		logCustomerFailure(s.log, "read visual check hold", err)
	}
	out.Holding = p != nil
	return out
}

// getVisualCheck serves GET /v1/deployments/{id}/visual-check.
func (s *server) getVisualCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if app, d, c, ok := s.loadReleaseVisualCheck(w, r, acct); ok {
		writeJSON(w, http.StatusOK, s.visualCheckView(r.Context(), app, d, c))
	}
}

// getVisualCheckPicture serves one JPEG of a checked page.
func (s *server) getVisualCheckPicture(w http.ResponseWriter, r *http.Request, acct state.Account) {
	_, _, c, ok := s.loadReleaseVisualCheck(w, r, acct)
	if !ok {
		return
	}
	page, err := strconv.Atoi(r.PathValue("page"))
	picture := r.PathValue("picture")
	if err != nil || page < 1 || page > len(c.Pages) || !slices.Contains(c.Pages[page-1].Pictures, picture) || c.PicturesDeletedAt != nil {
		s.notFound(w, "no such picture")
		return
	}
	if !s.visualChecksReady() {
		api.WriteProblem(w, api.ErrCapacity("pictures are unavailable on this control-plane host"))
		return
	}
	body, err := s.sandboxAPI.Files.Get(r.Context(), visualcheck.PictureKey(c.AccountID, c.DeploymentID, page, picture))
	if err != nil {
		s.visualCheckFailure(w, "read visual check picture", err)
		return
	}
	defer func() { _ = body.Close() }()
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=3600")
	if _, err := io.Copy(w, body); err != nil {
		s.log.Debug("visual check: send picture", "deployment", c.DeploymentID, "err", err)
	}
}

// acceptVisualCheck serves POST /v1/deployments/{id}/visual-check/accept: a
// changed release goes on.
func (s *server) acceptVisualCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.AcceptVisualCheckRequest
	if r.ContentLength != 0 && !decodeJSONLimit(w, r, &req, 8<<10) {
		return
	}
	if err := req.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	app, d, before, ok := s.loadReleaseVisualCheck(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.visualCheckStore(w)
	if !ok {
		return
	}
	c, err := store.AcceptReleaseVisualCheck(r.Context(), d.ID, releaseApprovalActorLabel(r, acct), req.Comment, time.Now())
	if errors.Is(err, state.ErrVisualCheckPending) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeVisualCheckNotReady, "Visual check still running",
			"The pages are still being compared, so there is nothing to accept yet.").WithHint("Try again in a minute."))
		return
	}
	if err != nil {
		s.visualCheckFailure(w, "accept visual check", err)
		return
	}
	if before.AcceptedAt == nil {
		s.audit.Emit(r.Context(), "release.visual_check_accepted", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
			"app": app.Slug, "deployment": d.ID, "state": c.State, "actor": c.AcceptedBy, "comment": c.AcceptComment}))
	}
	writeJSON(w, http.StatusOK, s.visualCheckView(r.Context(), app, d, c))
}

// visualCheckHold is why d may take no more traffic until its pages are
// compared or accepted; nil when nothing holds it. Only a release the app
// asked to hold waits, and only while the check can run.
func (s *server) visualCheckHold(ctx context.Context, app state.App, d state.Deployment) (*api.Problem, error) {
	store, ok := optional.As[state.VisualCheckStore](s.store)
	if !ok || !s.visualChecksReady() {
		return nil, nil
	}
	settings, err := store.VisualCheck(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read visual check settings: %w", err)
	}
	// A release made before the check was turned on is never checked.
	if settings.HoldSince == nil || d.CreatedAt.Before(settings.EnabledAt) || visualcheck.Closed(app) != "" {
		return nil, nil
	}
	if !approval.Gated(&state.ReleaseApprovalPolicy{CreatedAt: *settings.HoldSince}, app, d) {
		staged, err := s.stagedByHand(ctx, app, d, *settings.HoldSince)
		if err != nil || !staged {
			return nil, err
		}
	}
	owner, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return nil, fmt.Errorf("read app owner: %w", err)
	}
	if !s.visualChecksAllowed(owner, app) {
		return nil, nil
	}
	c, err := store.ReleaseVisualCheck(ctx, d.ID)
	if errors.Is(err, state.ErrNotFound) {
		return api.ErrVisualCheckPending(schedule.Ref(d), api.VisualCheckPending, ""), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read visual check: %w", err)
	}
	if c.AcceptedAt != nil || c.State == api.VisualCheckUnchanged || c.State == api.VisualCheckFirst {
		return nil, nil
	}
	return api.ErrVisualCheckPending(schedule.Ref(d), c.State, c.Detail), nil
}

// stagedByHand reports whether d, created after since, was deployed with no
// traffic or a share of it and never had all of it. Its rollout counts as
// complete once it is live, so approval.Gated does not see it.
func (s *server) stagedByHand(ctx context.Context, app state.App, d state.Deployment, since time.Time) (bool, error) {
	if !approval.RequestMode(app) || !state.IsProductionScope(d.Scope) || d.CreatedAt.Before(since) || d.Status != state.DeployLive ||
		!d.TrafficPercentExplicit || d.TrafficPercent == 100 || d.CanaryTotalSteps > 0 || d.PromotedAt != nil {
		return false, nil
	}
	if d.TrafficPercent == 0 {
		history, ok := optional.As[state.DeploymentServingHistoryStore](s.store)
		if !ok {
			return true, nil
		}
		served, err := history.DeploymentServedBefore(ctx, d.ID)
		if err != nil {
			return false, fmt.Errorf("read serving history: %w", err)
		}
		return !served, nil
	}
	traffic, ok := optional.As[state.DeploymentFirstTrafficStore](s.store)
	if !ok {
		return true, nil
	}
	first, err := traffic.DeploymentFirstTraffic(ctx, d.ID)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read first traffic: %w", err)
	}
	return !first.EnteredAtFullTraffic, nil
}

// visualCheckTrafficProblem refuses more traffic for a held release.
func (s *server) visualCheckTrafficProblem(ctx context.Context, app state.App, d state.Deployment) *api.Problem {
	p, err := s.visualCheckHold(ctx, app, d)
	if err != nil {
		logCustomerFailure(s.log, "read visual check", err)
		return api.ErrInternal("Gregale could not read this release's visual check.").WithHint("Retry in a moment.")
	}
	return p
}

// visualCheckAdvanceProblem is visualCheckTrafficProblem for a canary step.
// On the worker's request it records why the release waits, or aborts one
// nobody accepted in time.
func (s *server) visualCheckAdvanceProblem(ctx context.Context, app state.App, d state.Deployment, worker bool) *api.Problem {
	p := s.visualCheckTrafficProblem(ctx, app, d)
	if p == nil || !worker || p.Code != api.CodeVisualCheckRequired {
		return p
	}
	if holds, ok := optional.As[state.RolloutHoldStartReader](s.store); ok {
		since, held, err := holds.FirstRolloutHoldAt(ctx, d.ID, api.RolloutRuleHoldVisualCheck)
		if err != nil {
			s.log.Warn("apid: read visual check hold failed", "deployment", d.ID, "err", err)
		} else if held && time.Since(since) >= api.VisualCheckHoldHours*time.Hour {
			s.abortRelease(ctx, app, d, api.RolloutRuleAbortVisualCheckTimeout, "visual check",
				fmt.Sprintf("nobody accepted the release within %d hours", api.VisualCheckHoldHours))
			return p
		}
	}
	s.recordVisualCheckHold(ctx, app, d, p.Detail)
	return p
}

func (s *server) recordVisualCheckHold(ctx context.Context, app state.App, d state.Deployment, summary string) {
	holds, ok := s.store.(state.RolloutDecisionStore)
	if !ok {
		return
	}
	var accountID *uuid.UUID
	if parsed, err := uuid.Parse(app.AccountID); err == nil {
		accountID = &parsed
	}
	now := time.Now().UTC()
	decision, err := json.Marshal(api.ManualRolloutDecision(api.RolloutRuleHoldVisualCheck, summary, d.CanaryStep, d.TrafficPercent, now))
	if err == nil {
		_, _, err = holds.RecordRolloutHold(ctx, state.RolloutHoldParams{DeploymentID: d.ID, AccountID: accountID, ExpectedStep: d.CanaryStep,
			Rule: api.RolloutRuleHoldVisualCheck, Decision: decision, Actor: canaryProgressionActor, At: now})
	}
	if err != nil {
		s.log.Warn("apid: record visual check hold failed", "deployment", d.ID, "err", err)
	}
}

// visualChecksReady says whether this host can picture pages and reach
// releases at their own addresses.
func (s *server) visualChecksReady() bool {
	return s.sandboxAPI.PageShotsReady() && hostidentity.DeploySuffix() != ""
}

// runVisualChecks checks each production release of the apps that asked.
func (s *server) runVisualChecks(ctx context.Context) {
	store, ok := optional.As[state.VisualCheckStore](s.store)
	if !ok || !s.visualChecksReady() {
		return
	}
	w := &visualcheck.Worker{Store: struct {
		state.VisualCheckStore
		visualCheckReader
	}{store, s.store}, Files: s.sandboxAPI.Files, Shoot: s.sandboxAPI.ShootPages, Origin: s.mcpReadinessPreview, Allowed: s.visualChecksAllowed,
		Account: func(ctx context.Context, app state.App) (state.Account, error) {
			return state.AppResourceAccount(ctx, s.store, app)
		}, Log: s.log, Now: time.Now}
	tick := time.NewTicker(api.VisualCheckIntervalSecs * time.Second)
	defer tick.Stop()
	for {
		w.Tick(ctx)
		select {
		case <-ctx.Done():
			w.Wait()
			return
		case <-tick.C:
		}
	}
}

type visualCheckReader interface {
	AppByID(ctx context.Context, id string) (state.App, error)
	DeploymentByID(ctx context.Context, id string) (state.Deployment, error)
}
