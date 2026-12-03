package releaseevents

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// HandlerCheckDeps are the server pieces the contained event handler check
// needs to create its sandbox apps.
type HandlerCheckDeps struct {
	// NetworkEnabled reports whether rehearsal network containment is on.
	NetworkEnabled bool
	// BuildApp validates and builds a new app record without storing it.
	BuildApp func(state.Account, api.CreateAppRequest, api.Limits) (state.App, *api.Problem)
	// SandboxSlug names the sandbox app for an app slug and check run.
	SandboxSlug func(accountID, appSlug, runID string) string
}

func (h Handler) HandlerCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	d, app, ok := h.LoadDeployment(w, r, acct)
	if !ok {
		return
	}
	if problem := h.AuthorizeApp(r, acct, app); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	store, ok := h.Store.(state.ReleaseEventHandlerCheckStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("release event handler checks are unavailable"))
		return
	}
	report, err := store.ReadReleaseEventHandlerCheck(r.Context(), d.ID)
	if err != nil {
		h.writeHandlerCheckError(w, r, err)
		return
	}
	if report == nil {
		httpkit.NotFound(w, "this deployment has no declared event handler check")
		return
	}
	if r.Method == http.MethodGet || report.Status != "pending" {
		writeJSON(w, http.StatusOK, report)
		return
	}
	h.startHandlerCheck(w, r, acct, app, d, report.Subscriber, store)
}

func (h Handler) startHandlerCheck(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, d state.Deployment, subscriber *api.ReleaseEventHandlerSubscriber, store state.ReleaseEventHandlerCheckStore) {
	if h.Sandboxes == nil || !h.Sandboxes.NetworkEnabled {
		api.WriteProblem(w, api.ErrRehearsalNotEnabled("Release event handler check containment"))
		return
	}
	if d.Status != state.DeployLive || d.TrafficPercent != 0 || d.RootfsKey == "" || !app.AcceptsRequestInvocations() || d.EnvironmentWorkloadRuntime != "" ||
		(len(d.Sidecars) != 0 && string(d.Sidecars) != "[]" && string(d.Sidecars) != "null") {
		api.WriteProblem(w, handlerCheckUnavailable())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	sources := []state.App{app}
	if subscriber != nil {
		sub, problem := h.handlerCheckSubscriberApp(r.WithContext(ctx), acct, app, *subscriber)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		sources = append(sources, sub)
	}
	sandboxes, problem := h.prepareHandlerCheckSandboxes(ctx, acct, d.ID, sources)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	report, err := store.StartReleaseEventHandlerCheck(ctx, acct.ID, d.ID, sandboxes[0], sandboxes[1:]...)
	if err != nil {
		h.writeHandlerCheckError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, report)
}

func (h Handler) handlerCheckSubscriberApp(r *http.Request, acct state.Account, publisher state.App, sub api.ReleaseEventHandlerSubscriber) (state.App, *api.Problem) {
	d, err := h.Store.DeploymentByID(r.Context(), sub.DeploymentID)
	if err != nil {
		return state.App{}, handlerCheckUnavailable()
	}
	app, err := h.Store.AppByID(r.Context(), d.AppID)
	if err != nil || app.AccountID != acct.ID || app.OrgID != publisher.OrgID || app.ID == publisher.ID || app.Slug != sub.App {
		return state.App{}, handlerCheckUnavailable()
	}
	if problem := h.AuthorizeApp(r, acct, app); problem != nil {
		return state.App{}, problem
	}
	if !app.AcceptsRequestInvocations() || app.PreviewOfSlug != "" || d.Status != state.DeployLive ||
		!state.IsProductionScope(d.Scope) || d.RootfsKey == "" || d.EnvironmentWorkloadRuntime != "" ||
		(len(d.Sidecars) != 0 && string(d.Sidecars) != "[]" && string(d.Sidecars) != "null") {
		return state.App{}, handlerCheckUnavailable()
	}
	return app, nil
}

func (h Handler) prepareHandlerCheckSandboxes(ctx context.Context, acct state.Account, deploymentID string, sources []state.App) ([]string, *api.Problem) {
	runID := strings.ReplaceAll(deploymentID, "-", "")
	names := []string{"event-handler", "event-subscriber"}
	members := make([]state.ScenarioTestMember, 0, len(sources))
	ids := make([]string, 0, len(sources))
	enroll := false
	for i, app := range sources {
		sandbox, problem := h.reserveHandlerCheckSandbox(ctx, acct, app, runID)
		if problem != nil {
			return nil, problem
		}
		_, err := h.Store.ScenarioTestMemberByApp(ctx, sandbox.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return nil, handlerCheckUnavailable()
		}
		enroll = enroll || errors.Is(err, state.ErrNotFound)
		members = append(members, state.ScenarioTestMember{Workload: names[i], AppID: sandbox.ID,
			NetworkMode: state.ScenarioNetworkContained, WebhookMode: state.ScenarioWebhookCaptureMode})
		ids = append(ids, sandbox.ID)
	}
	if enroll {
		if err := h.Store.RegisterScenarioTestMembers(ctx, acct.ID, runID, members); err != nil && !errors.Is(err, state.ErrConflict) {
			return nil, api.ErrCapacity("could not enroll the contained event handler check apps")
		}
	}
	for _, member := range members {
		actual, err := h.Store.ScenarioTestMemberByApp(ctx, member.AppID)
		if err != nil || actual.RunID != runID || actual.Workload != member.Workload ||
			actual.NetworkMode != member.NetworkMode || actual.WebhookMode != member.WebhookMode {
			return nil, handlerCheckUnavailable()
		}
	}
	return ids, nil
}

func (h Handler) reserveHandlerCheckSandbox(ctx context.Context, acct state.Account, app state.App, runID string) (state.App, *api.Problem) {
	slug := h.Sandboxes.SandboxSlug(acct.ID, app.Slug, runID)
	sandbox, err := h.Store.AppBySlug(ctx, slug)
	if errors.Is(err, state.ErrNotFound) {
		sandbox, err = h.createHandlerCheckSandbox(ctx, acct, app, slug)
	}
	var quota *state.QuotaError
	if errors.As(err, &quota) {
		return sandbox, api.ErrPlanLimitDeveloperApps(api.MustLimitsFor(acct.Plan), quota.Observed)
	}
	if err != nil {
		h.Log.Warn("prepare release event handler sandbox", "run", runID, "err", err)
		return sandbox, api.ErrCapacity("could not allocate the contained event handler check app")
	}
	if sandbox.AccountID != acct.ID || sandbox.PreviewOfSlug != app.Slug || sandbox.PreviewPrNumber != 0 ||
		sandbox.PublicAuthMode != state.AppPublicAuthModeInternalOnly || sandbox.PreviewExpiresAt == nil || !sandbox.PreviewExpiresAt.After(time.Now()) {
		return sandbox, handlerCheckUnavailable()
	}
	return sandbox, nil
}

func (h Handler) createHandlerCheckSandbox(ctx context.Context, acct state.Account, app state.App, slug string) (state.App, error) {
	limits := api.MustLimitsFor(acct.Plan)
	sandbox, problem := h.Sandboxes.BuildApp(acct, api.CreateAppRequest{Slug: slug, Type: string(app.Type), Runtime: string(app.Runtime)}, limits)
	if problem != nil {
		return sandbox, problem
	}
	expires := time.Now().UTC().Add(api.DeveloperLeaseMin + api.ReleaseEventHandlerCheckTimeoutMax*time.Second)
	sandbox.PreviewOfSlug, sandbox.PreviewPrState, sandbox.PreviewExpiresAt = app.Slug, state.PreviewPrStateOpen, &expires
	sandbox.PublicAuthMode = state.AppPublicAuthModeInternalOnly
	sandbox.AppProtocol = app.AppProtocol
	sandbox.Manifest.Entrypoint = app.Manifest.Entrypoint
	created, err := h.Store.CreateAppIfUnderQuota(ctx, sandbox, limits)
	if errors.Is(err, state.ErrConflict) {
		return h.Store.AppBySlug(ctx, slug)
	}
	return created, err
}

func handlerCheckUnavailable() *api.Problem {
	return api.NewProblem(http.StatusConflict, "release_event_handler_check_unavailable", "Event handler check unavailable",
		"The check requires a live, staged 0% standalone request-serving candidate with a retained artifact and no sidecars. "+
			"If declared, the subscriber must be a ready standalone release in the same account and organization with retained subscriptions.")
}

func (h Handler) writeHandlerCheckError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, "no such release event handler check")
	case errors.Is(err, state.ErrInvalidArgument):
		api.WriteProblem(w, api.ErrValidation(err.Error()))
	case errors.Is(err, state.ErrConflict), errors.Is(err, state.ErrLayerArtifactRetired):
		api.WriteProblem(w, handlerCheckUnavailable())
	default:
		httpkit.WriteCustomerInternalProblem(w, r, h.Log, "release event handler check", "Gregale could not prepare the event handler check.", "Retry in a moment.", err)
	}
}
