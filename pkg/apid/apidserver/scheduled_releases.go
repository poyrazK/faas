package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/approval"
	"github.com/onebox-faas/faas/pkg/apid/freeze"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/apid/schedule"
	"github.com/onebox-faas/faas/pkg/releasemetrics"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// Scheduled releases (ADR-20261021152201): a production release built ahead
// of time waits live without traffic, and apid starts its rollout when its
// time comes.

func (s *server) scheduledReleases() (state.ScheduledReleaseStore, bool) {
	store, ok := s.store.(state.ScheduledReleaseStore)
	return store, ok
}

func (s *server) scheduledReleaseStore(w http.ResponseWriter) (state.ScheduledReleaseStore, bool) {
	store, ok := s.scheduledReleases()
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("scheduled releases are unavailable"))
	}
	return store, ok
}

// releaseSchedule is a deploy request's scheduled start, prepared before the
// deployment exists.
type releaseSchedule struct {
	at          time.Time
	notifyIDs   []string
	override    string
	overrideIDs []string
	canary      *api.CanaryPresetSpec
	// hold is set on a deploy held in a protected environment
	// (ADR-20261205155648): the release is staged without traffic and
	// waits for approval. A held release has no scheduled time.
	hold       *heldDeploy
	holdResult *state.DeploymentHoldResult
}

// releaseFreezeOrSchedule checks a deploy against deploy freezes. An
// immediate release is checked now. A release with release_at is checked at
// that time, and the schedule to record once the deployment exists is
// returned.
func (s *server) releaseFreezeOrSchedule(r *http.Request, acct state.Account, app state.App, req *api.CreateDeploymentRequest) (*releaseSchedule, *api.Problem) {
	if p := s.platformReleasePauseProblem(); p != nil {
		return nil, p
	}
	hold, p := s.deploymentHold(r, app, req)
	if p != nil {
		return nil, p
	}
	if strings.TrimSpace(req.ReleaseAt) == "" {
		if len(req.ReleaseNotify) > 0 {
			return nil, api.ErrValidation("release_notify needs release_at")
		}
		p, overridden := s.checkReleaseFreeze(r, acct, app, req.Scope, req.OverrideFreeze)
		if p != nil {
			return nil, p
		}
		deferFreezeOverrideAudit(r, overridden)
		if hold == nil {
			return nil, nil
		}
		return &releaseSchedule{hold: hold}, nil
	}
	if hold != nil {
		return nil, api.ErrValidation("this release is held for approval in the protected " + hold.environment.Slug +
			" environment and starts once approved; drop release_at")
	}
	at, p := api.ParseReleaseAt("release_at", req.ReleaseAt, time.Now().UTC())
	if p != nil {
		return nil, p
	}
	if p := scheduledReleaseEligible(app, req.Scope); p != nil {
		return nil, p
	}
	if req.TrafficPercent != nil {
		return nil, api.ErrValidation("release_at parks the release without traffic until its time; drop traffic_percent")
	}
	if p := api.ValidateScheduleNotify("release_notify", req.ReleaseNotify); p != nil {
		return nil, p
	}
	ids, p := s.releaseApprovalChannelIDs(r.Context(), acct.ID, req.ReleaseNotify)
	if p != nil {
		return nil, p
	}
	// A scheduled release is built, and its release command runs, now; only
	// its traffic waits for release_at. A freeze active now refuses it as it
	// refuses an immediate release (ADR-20261019071733 amendment 8).
	nowProblem, overridden := s.checkReleaseFreeze(r, acct, app, req.Scope, req.OverrideFreeze)
	if nowProblem != nil {
		if nowProblem.Code == api.CodeReleaseFrozen {
			nowProblem = nowProblem.WithHint("A scheduled release is built and runs its release command now; only its traffic waits for release_at. " +
				"Wait for the freeze to end, lift it with `gregale release freeze lift`, or deploy with --override-freeze REASON; the override is audited.")
		}
		return nil, nowProblem
	}
	deferFreezeOverrideAudit(r, overridden)
	override, overrideIDs, p := s.scheduledFreezeOverride(r, acct, app, req.Scope, req.OverrideFreeze, at)
	if p != nil {
		return nil, p
	}
	return &releaseSchedule{at: at, notifyIDs: ids, override: override, overrideIDs: overrideIDs}, nil
}

// scheduledReleaseEligible refuses releases that cannot be scheduled.
func scheduledReleaseEligible(app state.App, scope string) *api.Problem {
	switch {
	case app.PreviewOfSlug != "":
		return api.ErrValidation("preview and developer environments release immediately; release_at is for production releases")
	case !approval.RequestMode(app):
		return api.ErrValidation("services, workers and jobs roll out behind readiness checks; release_at is for request apps")
	case scope != "" && scope != api.DefaultEnvScope:
		return api.ErrValidation("release_at schedules production releases; drop the scope or environment")
	}
	return nil
}

// scheduledFreezeOverride evaluates deploy freezes at a release's time. A
// freeze active then refuses the schedule unless override gives a reason;
// the override then covers exactly those freezes. Overriding a company's
// freeze needs the right to lift it, as an immediate release's override does
// (ADR-20261019071733 amendments 5 and 7): release_at may be a minute from
// now, so a schedule must not be how a deploy-only key ships past one.
func (s *server) scheduledFreezeOverride(r *http.Request, acct state.Account, app state.App, scope, override string, at time.Time) (string, []string, *api.Problem) {
	ctx := r.Context()
	active, err := freeze.ActiveFor(ctx, s.store, app, scope, at)
	if err != nil {
		logCustomerFailure(s.log, "read deploy freezes", err)
		return "", nil, api.ErrInternal("Gregale could not read your deploy freezes.").WithHint("Retry in a moment.")
	}
	if len(active) == 0 {
		return "", nil, nil
	}
	override = strings.TrimSpace(override)
	if override == "" {
		p := api.ErrReleaseFrozen(app.Slug, s.freezeViews(ctx, active, at))
		p.Detail = "At " + at.Format(time.RFC3339) + ": " + p.Detail
		return "", nil, p
	}
	if p := freeze.ValidateReason("override_freeze", override); p != nil {
		return "", nil, p
	}
	for _, f := range active {
		if p := s.freezeOverrideProblem(r, acct, f); p != nil {
			s.releaseMetrics.Decision(releasemetrics.GuardFreeze, "refused")
			return "", nil, p
		}
	}
	ids := make([]string, 0, len(active))
	for _, f := range active {
		ids = append(ids, f.ID)
	}
	return override, ids, nil
}

// park keeps the rollout the deploy chose for the schedule and sends the
// release out without traffic.
func (sched *releaseSchedule) park(req *api.CreateDeploymentRequest) {
	if sched == nil {
		return
	}
	sched.canary = req.Canary
	req.Canary = nil
	zero := 0
	req.TrafficPercent = &zero
}

func (sched *releaseSchedule) input(r *http.Request, acct state.Account, app state.App) state.ScheduledRelease {
	return state.ScheduledRelease{
		AccountID: app.AccountID, AppID: app.ID, ReleaseAt: sched.at,
		Canary: schedule.Encode(sched.canary), NotifyChannelIDs: sched.notifyIDs, OverrideFreeze: sched.override,
		OverrideFreezeIDs: sched.overrideIDs, ScheduledBy: releaseApprovalActorLabel(r, acct),
		ScheduledByAccountID: schedulerAccountID(r, acct), ScheduledByKeyID: schedulerKeyID(r),
	}
}

// withDeploymentSchedule commits any schedule with the parked deployment.
func (s *server) withDeploymentSchedule(ctx context.Context, w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, sched *releaseSchedule) (context.Context, *state.DeploymentScheduleResult, bool) {
	if sched == nil {
		return ctx, nil, true
	}
	if sched.hold != nil {
		ctx, sched.holdResult = state.ContextWithDeploymentHold(ctx, sched.hold.change)
	}
	if sched.at.IsZero() {
		return ctx, nil, true
	}
	if _, ok := s.scheduledReleaseStore(w); !ok {
		return ctx, nil, false
	}
	ctx, result := state.ContextWithDeploymentSchedule(ctx, sched.input(r, acct, app), schedule.CodeReplaced, "a newer schedule replaced it")
	return ctx, result, true
}

func (s *server) auditDeploymentSchedule(r *http.Request, acct state.Account, app state.App, d state.Deployment, sched *releaseSchedule, result *state.DeploymentScheduleResult) {
	s.auditFreezeOverride(r, acct, d)
	if sched != nil && sched.holdResult != nil {
		s.auditDeploymentHeld(r, acct, app, *sched.holdResult)
	}
	if result != nil {
		s.auditScheduleRecorded(r, acct, app, result.Created, result.Replaced)
	}
}

func (s *server) auditScheduleRecorded(r *http.Request, acct state.Account, app state.App, created state.ScheduledRelease, replaced []state.ScheduledRelease) {
	if s.audit == nil {
		return
	}
	actor := configActor(r, acct)
	for _, old := range replaced {
		s.audit.Emit(r.Context(), "release.schedule_cancelled", &acct.ID, map[string]any{
			"app": app.ID, "deployment": old.DeploymentID, "schedule": old.ID, "code": old.OutcomeCode, "actor": actor,
		})
	}
	s.audit.Emit(r.Context(), "release.scheduled", &acct.ID, map[string]any{
		"app": app.ID, "deployment": created.DeploymentID, "schedule": created.ID,
		"release_at": created.ReleaseAt.Format(time.RFC3339), "freezes_overridden": created.OverrideFreezeIDs, "actor": actor,
	})
}

// deploymentScheduleView is the schedule shown on a parked release.
func (s *server) deploymentScheduleView(parent context.Context, d state.Deployment, app state.App) *api.ScheduledRelease {
	store, ok := s.scheduledReleases()
	if !ok || !d.TrafficPercentExplicit || d.TrafficPercent != 0 || d.Status.IsTerminal() {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	sr, err := store.LatestScheduledRelease(ctx, d.ID)
	if err != nil {
		if !errors.Is(err, state.ErrNotFound) {
			s.log.Warn("load scheduled release", "deployment_id", d.ID, "err", err)
		}
		return nil
	}
	view := schedule.View(sr, app.Slug, s.releaseApprovalChannelNames(ctx, app.AccountID, sr.NotifyChannelIDs))
	return &view
}

// scheduledTrafficProblem refuses to give a release traffic by hand
// while it waits for its scheduled start.
func (s *server) scheduledTrafficProblem(ctx context.Context, d state.Deployment) *api.Problem {
	store, ok := s.scheduledReleases()
	if !ok || !d.TrafficPercentExplicit || d.TrafficPercent != 0 {
		return nil
	}
	sr, err := store.LatestScheduledRelease(ctx, d.ID)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		logCustomerFailure(s.log, "read scheduled release", err)
		return api.ErrInternal("Gregale could not read this release's schedule.").WithHint("Retry in a moment.")
	}
	if sr.State != state.ScheduledReleasePending {
		return nil
	}
	return api.ErrReleaseScheduled(schedule.Ref(d), sr.ReleaseAt.UTC().Format(time.RFC3339))
}

// getDeploymentSchedule serves GET /v1/deployments/{id}/schedule.
func (s *server) getDeploymentSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.scheduledReleaseStore(w)
	if !ok {
		return
	}
	sr, err := store.LatestScheduledRelease(r.Context(), d.ID)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrScheduledReleaseNotFound(schedule.Ref(d)+" has no schedule."))
		return
	}
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "read scheduled release",
			"Gregale could not read this release's schedule.", "Retry in a moment.", err)
		return
	}
	view := schedule.View(sr, app.Slug, s.releaseApprovalChannelNames(r.Context(), app.AccountID, sr.NotifyChannelIDs))
	if sr.State == state.ScheduledReleasePending && view.CachePreparation != nil {
		if reader, ok := optional.As[scheduledCacheStageReader](store); ok {
			stage, err := reader.ReadScheduledCacheStage(r.Context(), sr)
			if err == nil {
				view.CacheStaging = scheduledCacheStagingView(sr, stage)
			}
		}
	}
	writeJSON(w, http.StatusOK, view)
}

// putDeploymentSchedule serves PUT /v1/deployments/{id}/schedule: schedule,
// or move, the start of a release that waits without traffic.
func (s *server) putDeploymentSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.scheduledReleaseStore(w)
	if !ok {
		return
	}
	var req api.ScheduleReleaseRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	sr, p := s.prepareDeploymentSchedule(r, acct, app, d, store, req)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	created, replaced, err := store.ScheduleRelease(r.Context(), sr, schedule.CodeReplaced, "a newer schedule replaced it", time.Now())
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "record scheduled release",
			"Gregale could not record this schedule.", "Retry in a moment.", err)
		return
	}
	s.auditScheduleRecorded(r, acct, app, created, replaced)
	writeJSON(w, http.StatusOK, schedule.View(created, app.Slug, s.releaseApprovalChannelNames(r.Context(), app.AccountID, created.NotifyChannelIDs)))
}

// prepareDeploymentSchedule validates a schedule for an existing release.
func (s *server) prepareDeploymentSchedule(r *http.Request, acct state.Account, app state.App, d state.Deployment, store state.ScheduledReleaseStore, req api.ScheduleReleaseRequest) (state.ScheduledRelease, *api.Problem) {
	at, p := api.ParseReleaseAt("release_at", req.ReleaseAt, time.Now().UTC())
	if p != nil {
		return state.ScheduledRelease{}, p
	}
	if p := scheduledReleaseEligible(app, d.Scope); p != nil {
		return state.ScheduledRelease{}, p
	}
	if why := notSchedulable(d); why != "" {
		return state.ScheduledRelease{}, api.ErrReleaseNotParked(schedule.Ref(d), why)
	}
	if p := api.ValidateScheduleNotify("notify_channels", req.NotifyChannels); p != nil {
		return state.ScheduledRelease{}, p
	}
	ids, p := s.releaseApprovalChannelIDs(r.Context(), acct.ID, req.NotifyChannels)
	if p != nil {
		return state.ScheduledRelease{}, p
	}
	pending, err := store.LatestScheduledRelease(r.Context(), d.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return state.ScheduledRelease{}, api.ErrCapacity("scheduled release")
	}
	spec, p := s.scheduleCanary(r.Context(), acct, app, d, pending, req.Canary)
	if p != nil {
		return state.ScheduledRelease{}, p
	}
	cache, p := s.scheduledCachePreparation(r, acct, app, pending, req.CachePreparation, spec)
	if p != nil {
		return state.ScheduledRelease{}, p
	}
	override, overrideIDs, p := s.scheduledFreezeOverride(r, acct, app, d.Scope, req.OverrideFreeze, at)
	if p != nil {
		return state.ScheduledRelease{}, p
	}
	return state.ScheduledRelease{
		AccountID: app.AccountID, AppID: app.ID, DeploymentID: d.ID, ReleaseAt: at, Canary: schedule.Encode(spec),
		CachePreparation: cache,
		NotifyChannelIDs: ids, OverrideFreeze: override, OverrideFreezeIDs: overrideIDs,
		ScheduledBy:          releaseApprovalActorLabel(r, acct),
		ScheduledByAccountID: schedulerAccountID(r, acct), ScheduledByKeyID: schedulerKeyID(r),
	}, nil
}

func (s *server) scheduledCachePreparation(r *http.Request, acct state.Account, app state.App,
	pending state.ScheduledRelease, requested *api.ScheduledCachePreparation, spec *api.CanaryPresetSpec) (api.ScheduledCachePreparation, *api.Problem) {
	var empty api.ScheduledCachePreparation
	ctx := r.Context()
	if requested == nil {
		if pending.State != state.ScheduledReleasePending || pending.CachePreparation.PlanVersion == "" {
			return empty, nil
		}
		requested = &pending.CachePreparation
	}
	choice := *requested
	switch choice.FailurePolicy {
	case api.ScheduledCacheOff:
		if choice.PlanVersion != "" || choice.StartCandidate {
			return empty, api.ErrValidation("leave out the cache plan version and candidate start when turning off preparation")
		}
		return empty, nil
	case "", api.ScheduledCacheHold:
		choice.FailurePolicy = api.ScheduledCacheHold
	case api.ScheduledCacheRegularRefresh:
	default:
		return empty, api.ErrValidation("choose hold, regular_refresh or off for the cache preparation failure policy")
	}
	ladder, p := schedule.Ladder(spec)
	if p != nil {
		return empty, p
	}
	if ladder.TotalSteps != 0 {
		return empty, api.ErrValidation("cache preparation requires an all-traffic-at-once schedule")
	}
	if !api.ValidCachePreflightPlanVersion(choice.PlanVersion) {
		return empty, api.ErrValidation("supply the saved cache plan version")
	}
	version, _ := time.Parse(time.RFC3339Nano, choice.PlanVersion)
	choice.PlanVersion = version.UTC().Format(time.RFC3339Nano)
	if _, p := appaccess.AuthorizeRoute(r, s.store, loadOrgAuditFrom(s.audit), actorAccount(r, acct), app,
		"POST /v1/apps/{slug}/deployments/{deployment}/cache-preflight/prepare"); p != nil {
		return empty, p
	}
	if acct.Plan == api.PlanFree {
		return empty, api.ErrPlanFeatureGated("declarative-response-caching", acct.Plan)
	}
	if choice.StartCandidate {
		if _, ok := optional.As[scheduledCacheCandidates](s.store); !ok {
			return empty, api.ErrCapacity("scheduled cache candidate start")
		}
	}
	plans, ok := optional.As[cacheDeployPlanSnapshotStore](s.store)
	if !ok {
		return empty, api.ErrCapacity("scheduled cache preparation")
	}
	plan, routes, err := plans.GetCacheDeployPlanSnapshot(ctx, app.ID)
	if err != nil {
		return empty, api.ErrCapacity("scheduled cache preparation")
	}
	if !plan.Enabled || plan.Version != choice.PlanVersion {
		return empty, api.NewProblem(http.StatusConflict, api.CodeConflict, "Cache refresh plan changed",
			"Review the selected routes and schedule again.")
	}
	if p := s.checkCachePreflightPlan(ctx, app, plan, routes); p != nil {
		return empty, p
	}
	return choice, nil
}

// schedulerAccountID is the account the release worker checks at release
// time (schedule.SchedulerStanding): an API key's holder, or the signed-in
// person.
func schedulerAccountID(r *http.Request, acct state.Account) string {
	if p, ok := principalFrom(r); ok && p.Key != nil && p.Key.AccountID != "" {
		return p.Key.AccountID
	}
	return actorAccount(r, acct).ID
}

// schedulerKeyID is the API key a schedule was made with, or "".
func schedulerKeyID(r *http.Request) string {
	if p, ok := principalFrom(r); ok && p.Key != nil {
		return p.Key.ID
	}
	return ""
}

// notSchedulable says why d cannot be scheduled, or "" when it can: it is
// live without traffic, or still building to go live without traffic.
func notSchedulable(d state.Deployment) string {
	switch {
	case d.Status.IsTerminal():
		return "is " + string(d.Status)
	case d.CanaryTotalSteps > 0:
		return "already rolls out through a canary"
	case d.TrafficPercent > 0:
		return fmt.Sprintf("takes %d%% of traffic", d.TrafficPercent)
	case d.Status != state.DeployLive && !d.TrafficPercentExplicit:
		return "will take traffic when its build finishes"
	}
	return ""
}

// scheduleCanary picks the canary a schedule starts with: the request's, the
// release's pending schedule's, or what the default release policy gives a
// deploy now. An app that requires approvals needs one.
func (s *server) scheduleCanary(ctx context.Context, acct state.Account, app state.App, d state.Deployment, pending state.ScheduledRelease, requested *api.CanaryPresetSpec) (*api.CanaryPresetSpec, *api.Problem) {
	spec := requested
	if spec != nil {
		prepared := &api.CreateDeploymentRequest{Scope: d.Scope, Canary: spec}
		if p := s.prepareCanaryAudience(ctx, acct, app, prepared); p != nil {
			return nil, p
		}
		spec = prepared.Canary
		if p := validateDeploymentTrafficOptions(&api.CreateDeploymentRequest{Canary: spec}, acct.Plan); p != nil {
			return nil, p
		}
	} else if pending.State == state.ScheduledReleasePending {
		spec, _ = schedule.Spec(pending.Canary)
	} else {
		defaults := &api.CreateDeploymentRequest{Scope: d.Scope}
		release.ApplyDefault(ctx, s.store, s.log, app, acct.Plan, defaults)
		spec = defaults.Canary
	}
	if _, p := schedule.Ladder(spec); p != nil {
		return nil, p
	}
	if ladder, _ := schedule.Ladder(spec); ladder.TotalSteps == 0 {
		required, err := approval.CanaryRequired(ctx, s.store, app, d.Scope, "")
		if err != nil {
			logCustomerFailure(s.log, "read release approval policy", err)
			return nil, api.ErrInternal("Gregale could not read this app's release approval policy.").WithHint("Retry in a moment.")
		}
		if required {
			return nil, api.ErrReleaseApprovalCanaryRequired(app.Slug)
		}
	} else if p := s.trafficIngressProblem(ctx, app, d, 1); p != nil {
		return nil, p
	}
	return spec, nil
}

// deleteDeploymentSchedule serves DELETE /v1/deployments/{id}/schedule. The
// release stays live without traffic.
func (s *server) deleteDeploymentSchedule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	store, ok := s.scheduledReleaseStore(w)
	if !ok {
		return
	}
	notFound := api.ErrScheduledReleaseNotFound(schedule.Ref(d) + " has no pending schedule.")
	sr, err := store.LatestScheduledRelease(r.Context(), d.ID)
	if errors.Is(err, state.ErrNotFound) || err == nil && sr.State != state.ScheduledReleasePending {
		api.WriteProblem(w, notFound)
		return
	}
	actor := configActor(r, acct)
	if err == nil {
		sr, err = store.FinishScheduledRelease(r.Context(), sr.ID, state.ScheduledReleaseCancelled, schedule.CodeCancelled, "cancelled by "+actor, time.Now())
	}
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, notFound)
		return
	}
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "cancel scheduled release",
			"Gregale could not cancel this schedule.", "Retry in a moment.", err)
		return
	}
	if s.audit != nil {
		s.audit.Emit(r.Context(), "release.schedule_cancelled", &acct.ID, map[string]any{
			"app": app.ID, "deployment": d.ID, "schedule": sr.ID, "code": schedule.CodeCancelled, "actor": actor,
		})
	}
	writeJSON(w, http.StatusOK, schedule.View(sr, app.Slug, s.releaseApprovalChannelNames(r.Context(), app.AccountID, sr.NotifyChannelIDs)))
}

// listScheduledReleases serves GET /v1/scheduled-releases[?app=SLUG].
func (s *server) listScheduledReleases(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.scheduledReleaseStore(w)
	if !ok {
		return
	}
	appID := ""
	if slug := strings.TrimSpace(r.URL.Query().Get("app")); slug != "" {
		app, ok := s.loadApp(w, r, acct, slug)
		if !ok {
			return
		}
		appID = app.ID
	}
	rows, err := store.ListScheduledReleases(r.Context(), acct.ID, appID, api.ScheduledReleaseListMax)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "list scheduled releases",
			"Gregale could not list your scheduled releases.", "Retry in a moment.", err)
		return
	}
	hidden, err := s.hiddenAccountApps(r, acct)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "list scheduled releases",
			"Gregale could not list your scheduled releases.", "Retry in a moment.", err)
		return
	}
	rows = slices.DeleteFunc(rows, func(row state.ScheduledRelease) bool { return hidden[row.AppID] })
	writeJSON(w, http.StatusOK, api.ScheduledReleaseListResponse{Items: s.scheduleViews(r.Context(), acct.ID, rows)})
}

// scheduleViews renders schedules with their apps' slugs and channel names.
func (s *server) scheduleViews(ctx context.Context, accountID string, rows []state.ScheduledRelease) []api.ScheduledRelease {
	channelNames := map[string]string{}
	if store, ok := s.store.(state.NotificationChannelStore); ok {
		if channels, err := store.ListNotificationChannels(ctx, accountID); err == nil {
			for _, c := range channels {
				channelNames[c.ID] = c.Name
			}
		}
	}
	slugs := map[string]string{}
	items := make([]api.ScheduledRelease, 0, len(rows))
	for _, sr := range rows {
		slug, seen := slugs[sr.AppID]
		if !seen {
			if app, err := s.store.AppByID(ctx, sr.AppID); err == nil {
				slug = app.Slug
			}
			slugs[sr.AppID] = slug
		}
		names := []string{}
		for _, id := range sr.NotifyChannelIDs {
			if name, ok := channelNames[id]; ok {
				names = append(names, name)
			}
		}
		items = append(items, schedule.View(sr, slug, names))
	}
	return items
}
