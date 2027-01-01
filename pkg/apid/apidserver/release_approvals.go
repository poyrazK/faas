// adr: 20261020085706 — release approvals.
package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/approval"
	"github.com/onebox-faas/faas/pkg/apid/freeze"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/apid/schedule"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/releasemetrics"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) releaseApprovalStore(w http.ResponseWriter) (state.ReleaseApprovalStore, bool) {
	store, ok := s.store.(state.ReleaseApprovalStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("release approvals are unavailable"))
	}
	return store, ok
}

// getReleaseApprovalPolicy serves GET /v1/apps/{slug}/release-approval-policy.
func (s *server) getReleaseApprovalPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.releaseApprovalStore(w)
	if !ok {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	p, err := store.ReleaseApprovalPolicy(r.Context(), app.ID)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrReleaseApprovalPolicyNotFound(app.Slug))
		return
	}
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "read release approval policy",
			"Gregale could not read this app's approval policy.", "Retry in a moment.", err)
		return
	}
	writeJSON(w, http.StatusOK, approval.PolicyView(p, app.Slug, s.releaseApprovalChannelNames(r.Context(), acct.ID, p.NotifyChannelIDs)))
}

// putReleaseApprovalPolicy serves PUT /v1/apps/{slug}/release-approval-policy.
func (s *server) putReleaseApprovalPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.releaseApprovalStore(w)
	if !ok {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var req api.SetReleaseApprovalPolicyRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	req, err := req.Normalize()
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	// ADR-20261020085706 amendment 6: someone must hear that a release
	// waits, or it waits unseen until its timeout aborts it.
	if len(req.NotifyChannels) == 0 {
		api.WriteProblem(w, api.ErrValidation("notify_channels must name at least one Slack or email channel, so the approvers learn a release is waiting").
			WithHint("Create one with `gregale alert channel create`, then pass `--notify CHANNEL` to `gregale release approval require`."))
		return
	}
	if p := s.releaseApprovalPolicyEligible(r.Context(), acct, app, &req); p != nil {
		api.WriteProblem(w, p)
		return
	}
	if req.RequirePassingSandboxSuite != nil && *req.RequirePassingSandboxSuite {
		if !s.checkRequiredSandboxSuitePolicy(w, r, acct, app) {
			return
		}
	}
	channelIDs, problem := s.releaseApprovalChannelIDs(r.Context(), acct.ID, req.NotifyChannels)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	saved, err := store.SetReleaseApprovalPolicy(r.Context(), state.ReleaseApprovalPolicy{
		AppID: app.ID, AccountID: app.AccountID, RequiredApprovals: req.RequiredApprovals, AfterStage: req.AfterStage,
		TimeoutMinutes: req.TimeoutMinutes, Approvers: req.Approvers, AllowSelfApproval: req.AllowSelfApproval,
		NotifyChannelIDs: channelIDs, UpdatedBy: releaseApprovalActorLabel(r, acct),
		RequirePassingSandboxSuite: req.RequirePassingSandboxSuite,
	}, time.Now())
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "save release approval policy",
			"Gregale could not save this app's approval policy.", "Retry in a moment.", err)
		return
	}
	view := approval.PolicyView(saved, app.Slug, req.NotifyChannels)
	s.audit.Emit(r.Context(), "release.approval_policy_set", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
		"app": app.Slug, "required_approvals": view.RequiredApprovals, "after_stage": view.AfterStage,
		"timeout_minutes": view.TimeoutMinutes, "approvers": view.Approvers, "allow_self_approval": view.AllowSelfApproval,
		"notify_channels": view.NotifyChannels, "actor": view.UpdatedBy,
		"require_passing_sandbox_suite": view.RequirePassingSandboxSuite,
	}))
	writeJSON(w, http.StatusOK, view)
}

func (s *server) checkRequiredSandboxSuitePolicy(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) bool {
	if !apiSandboxHTTPSourceApp(app) || app.PreviewOfSlug != "" || !s.apiSandboxWorkerEnabled() {
		api.WriteProblem(w, api.ErrValidation("required sandbox suites need an app with API sandbox support"))
		return false
	}
	if !s.allowAPISandboxProvisioning(w, r, acct, app) {
		return false
	}
	store, ok := s.sandboxSuiteStore(w)
	if !ok {
		return false
	}
	suite, err := store.GetAPISandboxSuite(r.Context(), app.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not verify the app's sandbox suite"))
		return false
	}
	if len(suite.ScenarioIDs) == 0 {
		api.WriteProblem(w, api.ErrValidation("save a regression suite for this app before requiring a passing suite"))
		return false
	}
	return true
}

// executionModeApprovalProblem refuses moving an app that requires release
// approvals out of request mode (ADR-20261020085706 amendment 5). Approvals
// wait in a canary stage, which services, workers and jobs do not have, so
// the policy would stay set and stop gating: anyone who may configure the app
// could release past it.
func (s *server) executionModeApprovalProblem(ctx context.Context, app state.App, req *api.UpdateAppRequest) *api.Problem {
	if p := s.immediateReleasePolicyApprovalProblem(ctx, app, req); p != nil {
		return p
	}
	if req.ExecutionMode == nil || !approval.RequestMode(app) {
		return nil
	}
	next := app
	next.Manifest.ExecutionMode = *req.ExecutionMode
	if approval.RequestMode(next) {
		return nil
	}
	store, ok := s.store.(state.ReleaseApprovalStore)
	if !ok {
		return nil
	}
	if _, err := store.ReleaseApprovalPolicy(ctx, app.ID); errors.Is(err, state.ErrNotFound) {
		return nil
	} else if err != nil {
		return api.ErrCapacity("could not read the app's release approval policy")
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "App requires release approvals",
		fmt.Sprintf("%s requires release approvals, which wait in a canary stage. A %s has none, so its releases would ship unapproved.",
			app.Slug, *req.ExecutionMode)).
		WithHint(fmt.Sprintf("An owner or admin removes the policy first with `gregale release approval disable --app %s`, then the mode can change.", app.Slug))
}

// immediateReleasePolicyApprovalProblem refuses switching an app that
// requires release approvals to the immediate release policy
// (ADR-20261020085706 amendment 14). A policy cannot be set on such an app,
// and switching after left every default production deploy refused for want
// of a canary to wait in.
func (s *server) immediateReleasePolicyApprovalProblem(ctx context.Context, app state.App, req *api.UpdateAppRequest) *api.Problem {
	if req.ReleasePolicy == nil || *req.ReleasePolicy != api.ReleasePolicyImmediate || app.Manifest.ReleasePolicy == api.ReleasePolicyImmediate {
		return nil
	}
	store, ok := s.store.(state.ReleaseApprovalStore)
	if !ok {
		return nil
	}
	if _, err := store.ReleaseApprovalPolicy(ctx, app.ID); errors.Is(err, state.ErrNotFound) {
		return nil
	} else if err != nil {
		return api.ErrCapacity("could not read the app's release approval policy")
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "App requires release approvals",
		fmt.Sprintf("%s requires release approvals, which wait in a canary stage; the immediate release policy has none.", app.Slug)).
		WithHint(fmt.Sprintf("An owner or admin removes the policy first with `gregale release approval disable --app %s`, then the release policy can change.", app.Slug))
}

// releaseApprovalPolicyEligible refuses a policy the app could never satisfy
// and forces self-approval for an app only one person can act on.
func (s *server) releaseApprovalPolicyEligible(ctx context.Context, acct state.Account, app state.App, req *api.SetReleaseApprovalPolicyRequest) *api.Problem {
	if !acct.Plan.TrafficSplitAllowed() {
		return api.ErrPlanTrafficSplitNotAllowed(acct.Plan)
	}
	if !approval.RequestMode(app) {
		return api.ErrValidation("release approvals wait in a canary stage; services, workers and jobs have none")
	}
	if app.Manifest.ReleasePolicy == api.ReleasePolicyImmediate {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Release policy is immediate",
			fmt.Sprintf("%s releases without a canary, so a release has no stage to wait in for approval.", app.Slug)).
			WithHint("Set the release policy to safe or fast first: `gregale app " + app.Slug + " --release-policy safe`.")
	}
	shared, err := s.appSharedInOrg(ctx, app)
	if err != nil {
		return api.ErrInternal("Gregale could not read this app's organization.").WithHint("Retry in a moment.")
	}
	if !shared {
		req.AllowSelfApproval = true
	}
	return nil
}

// releaseApprovalChannelIDs resolves notification channel names to IDs.
// Approvals notify Slack and email channels only.
func (s *server) releaseApprovalChannelIDs(ctx context.Context, accountID string, names []string) ([]string, *api.Problem) {
	ids := make([]string, 0, len(names))
	if len(names) == 0 {
		return ids, nil
	}
	store, ok := s.store.(state.NotificationChannelStore)
	if !ok {
		return nil, api.ErrCapacity("notification channels are unavailable")
	}
	channels, err := store.ListNotificationChannels(ctx, accountID)
	if err != nil {
		logCustomerFailure(s.log, "list notification channels", err)
		return nil, api.ErrInternal("Gregale could not read your notification channels.").WithHint("Retry in a moment.")
	}
	byName := make(map[string]state.NotificationChannel, len(channels))
	for _, c := range channels {
		byName[c.Name] = c
	}
	for _, name := range names {
		c, ok := byName[name]
		if !ok {
			return nil, api.ErrValidation(fmt.Sprintf("no notification channel is named %q; create it with `gregale channels add`", name))
		}
		if c.Kind == alertchannels.KindPagerDuty {
			return nil, api.ErrValidation(fmt.Sprintf("%q is a PagerDuty channel; release notifications go to Slack or email channels", name))
		}
		ids = append(ids, c.ID)
	}
	return ids, nil
}

// releaseApprovalChannelNames names the policy's channels that still exist.
func (s *server) releaseApprovalChannelNames(ctx context.Context, accountID string, ids []string) []string {
	names := []string{}
	store, ok := s.store.(state.NotificationChannelStore)
	if len(ids) == 0 || !ok {
		return names
	}
	channels, err := store.ListNotificationChannels(ctx, accountID)
	if err != nil {
		return names
	}
	byID := make(map[string]string, len(channels))
	for _, c := range channels {
		byID[c.ID] = c.Name
	}
	for _, id := range ids {
		if name, ok := byID[id]; ok {
			names = append(names, name)
		}
	}
	return names
}

// deleteReleaseApprovalPolicy serves DELETE /v1/apps/{slug}/release-approval-policy.
func (s *server) deleteReleaseApprovalPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.releaseApprovalStore(w)
	if !ok {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if _, err := store.DeleteReleaseApprovalPolicy(r.Context(), app.ID); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrReleaseApprovalPolicyNotFound(app.Slug))
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "remove release approval policy",
			"Gregale could not remove this app's approval policy.", "Retry in a moment.", err)
		return
	}
	s.audit.Emit(r.Context(), "release.approval_policy_removed", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
		"app": app.Slug, "actor": releaseApprovalActorLabel(r, acct),
	}))
	w.WriteHeader(http.StatusNoContent)
}

// listReleaseApprovals serves GET /v1/apps/{slug}/release-approvals: the
// app's releases that wait for approval.
func (s *server) listReleaseApprovals(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if _, ok := s.releaseApprovalStore(w); !ok {
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	items, err := s.waitingReleaseApprovals(r.Context(), app)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "list release approvals",
			"Gregale could not list this app's approvals.", "Retry in a moment.", err)
		return
	}
	writeJSON(w, http.StatusOK, api.ListReleaseApprovalsResponse{Items: items})
}

// waitingReleaseApprovals lists the app's live releases that wait for
// approval or waited past their timeout.
func (s *server) waitingReleaseApprovals(ctx context.Context, app state.App) ([]api.ReleaseApprovalStatus, error) {
	rows, err := s.store.LiveDeployments(ctx, app.ID)
	if err != nil {
		return nil, fmt.Errorf("list live releases: %w", err)
	}
	out := []api.ReleaseApprovalStatus{}
	for _, d := range rows {
		_, status, err := s.releaseApprovalState(ctx, app, d)
		if err != nil {
			return nil, fmt.Errorf("read release approvals: %w", err)
		}
		if status.State == api.ReleaseApprovalStateWaiting || status.State == api.ReleaseApprovalStateExpired {
			out = append(out, status)
		}
	}
	held, err := s.releasesWaitingBeforeReleaseCommand(ctx, app)
	if err != nil {
		return nil, err
	}
	return append(out, held...), nil
}

// releasesWaitingBeforeReleaseCommand lists the app's releases waiting for
// approval before their release command runs (ADR-20261020085706 amendment
// 12): they are not live yet, but they wait for the same people.
func (s *server) releasesWaitingBeforeReleaseCommand(ctx context.Context, app state.App) ([]api.ReleaseApprovalStatus, error) {
	rows, err := s.store.ListDeploymentsForOperator(ctx, state.OperatorDeploymentFilter{
		AppID: app.ID, Statuses: []state.DeploymentStatus{state.DeploySnapshotting}, OldestFirst: true, Limit: 50,
	})
	if err != nil {
		return nil, fmt.Errorf("list releases in their release phase: %w", err)
	}
	out := []api.ReleaseApprovalStatus{}
	now := time.Now()
	for _, d := range rows {
		wait, err := approval.LoadReleaseCommandWait(ctx, s.store, app, d, now)
		if err != nil {
			return nil, fmt.Errorf("read release approvals: %w", err)
		}
		if wait.Waits && (wait.Status.State == api.ReleaseApprovalStateWaiting || wait.Status.State == api.ReleaseApprovalStateExpired) {
			out = append(out, wait.Status)
		}
	}
	return out, nil
}

// getReleaseApproval serves GET /v1/deployments/{id}/approvals.
func (s *server) getReleaseApproval(w http.ResponseWriter, r *http.Request, acct state.Account) {
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	_, status, err := s.releaseApprovalState(r.Context(), app, d)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "read release approval",
			"Gregale could not read this release's approvals.", "Retry in a moment.", err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// decideReleaseApproval serves POST /v1/deployments/{id}/approvals.
func (s *server) decideReleaseApproval(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.releaseApprovalStore(w)
	if !ok {
		return
	}
	d, app, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	var req api.DecideReleaseApprovalRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if err := req.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	decision, problem := s.releaseApprovalDecision(r, acct, app, d, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if _, err := store.RecordReleaseApproval(r.Context(), decision, time.Now()); err != nil {
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.ErrReleaseApprovalDecided("You already decided on this release."))
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "record release approval",
			"Gregale could not record your decision.", "Retry in a moment.", err)
		return
	}
	policy, status, err := s.releaseApprovalState(r.Context(), app, d)
	s.afterReleaseApprovalDecision(r, acct, app, d, decision, policy, status)
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "read release approval",
			"Your decision was recorded, but Gregale could not read the release's approvals.", "Retry the read in a moment.", err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// releaseApprovalDecision checks that the caller may decide on the release
// now and builds the decision to record.
func (s *server) releaseApprovalDecision(r *http.Request, acct state.Account, app state.App, d state.Deployment, req api.DecideReleaseApprovalRequest) (state.ReleaseApproval, *api.Problem) {
	policy, status, err := s.releaseApprovalState(r.Context(), app, d)
	if err != nil {
		return state.ReleaseApproval{}, api.ErrInternal("Gregale could not read this release's approvals.").WithHint("Retry in a moment.")
	}
	switch status.State {
	case api.ReleaseApprovalStateNotRequired:
		return state.ReleaseApproval{}, api.ErrReleaseApprovalDecided("This release does not need approval.")
	case api.ReleaseApprovalStateRejected:
		return state.ReleaseApproval{}, api.ErrReleaseApprovalDecided("This release was already rejected.")
	case api.ReleaseApprovalStateExpired:
		return state.ReleaseApproval{}, api.ErrReleaseApprovalDecided("This release waited past its approval timeout.")
	case api.ReleaseApprovalStateApproved:
		// An approved release is decided (ADR-20261020085706 amendment 3). A
		// later reject aborted it mid-rollout and each later approval
		// announced "approved" again; stopping it is an abort.
		return state.ReleaseApproval{}, api.ErrReleaseApprovalDecided("This release is already approved; abort its rollout to stop it.")
	}
	if d.RolloutAbortedAt != nil {
		return state.ReleaseApproval{}, api.ErrReleaseApprovalDecided("This release's rollout was aborted; deploy it again to start a new approval.")
	}
	// A release that failed, was cancelled or was superseded never ships, so
	// a decision on it decides nothing and must not announce "approved"
	// (ADR-20261020085706 amendment 14).
	switch d.Status {
	case state.DeployFailed, state.DeployCancelled, state.DeploySuperseded:
		return state.ReleaseApproval{}, api.ErrReleaseApprovalDecided(fmt.Sprintf("This release is %s; there is nothing left to approve.", d.Status))
	}
	// ADR-20261020085706 amendment 4: an approval comes from a person signed
	// in to the dashboard. A key or token, which skips MFA and is what CI
	// holds, may still reject: stopping a release needs no second person.
	if p, ok := principalFrom(r); req.Decision == api.ReleaseApprovalDecisionApprove && ok && p.Key != nil {
		return state.ReleaseApproval{}, api.ErrReleaseApprovalSessionRequired(s.releaseApprovalReviewURL(d.ID))
	}
	actor := actorAccount(r, acct)
	role, problem := s.releaseApproverRole(r, app, *policy)
	if problem != nil {
		return state.ReleaseApproval{}, problem
	}
	if req.Decision == api.ReleaseApprovalDecisionApprove && !policy.AllowSelfApproval && approval.SelfApproval(d, actor.ID) {
		return state.ReleaseApproval{}, api.ErrReleaseApprovalSelf()
	}
	if _, err := uuid.Parse(actor.ID); err != nil {
		return state.ReleaseApproval{}, api.ErrInternal("authenticated approval identity is unavailable")
	}
	return state.ReleaseApproval{
		AccountID: app.AccountID, AppID: app.ID, DeploymentID: d.ID, ApproverAccountID: actor.ID,
		Approver: releaseApprovalActorLabel(r, acct), ApproverRole: role, Decision: req.Decision, Comment: req.Comment,
	}, nil
}

// releaseApproverRole is the caller's role on the app, refused when the
// policy does not let that role decide.
func (s *server) releaseApproverRole(r *http.Request, app state.App, policy state.ReleaseApprovalPolicy) (string, *api.Problem) {
	shared, err := s.appSharedInOrg(r.Context(), app)
	if err != nil {
		return "", api.ErrInternal("Gregale could not read this app's organization.").WithHint("Retry in a moment.")
	}
	if !shared {
		return state.ReleaseApproverRolePersonal, nil
	}
	_, _, membership, _ := authmw.PrincipalFrom(r)
	if membership == nil || !approval.RoleAllowed(policy.Approvers, membership.Role) {
		return "", api.ErrOrgRoleForbidden("decide on releases of this app")
	}
	return string(membership.Role), nil
}

// afterReleaseApprovalDecision audits a decision and aborts a rejected
// release that is still rolling out.
func (s *server) afterReleaseApprovalDecision(r *http.Request, acct state.Account, app state.App, d state.Deployment, decision state.ReleaseApproval, policy *state.ReleaseApprovalPolicy, status api.ReleaseApprovalStatus) {
	kind := "release.approved"
	if decision.Decision == state.ReleaseApprovalReject {
		kind = "release.rejected"
	}
	s.audit.Emit(r.Context(), kind, &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
		"app": app.Slug, "deployment": d.ID, "approver": decision.Approver, "role": decision.ApproverRole,
		"comment": decision.Comment,
	}))
	switch {
	case decision.Decision == state.ReleaseApprovalReject:
		s.releaseMetrics.Decision(releasemetrics.GuardApproval, "rejected")
		s.abortForApproval(r.Context(), app, d, api.RolloutRuleAbortApprovalReject, "rejected by "+decision.Approver)
		s.notifyReleaseApproval(r.Context(), app, d, policy, state.ReleaseApprovalEventRejected, status, decision.Approver, decision.Comment)
	case status.State == api.ReleaseApprovalStateApproved:
		s.releaseMetrics.Decision(releasemetrics.GuardApproval, "approved")
		s.notifyReleaseApproval(r.Context(), app, d, policy, state.ReleaseApprovalEventApproved, status, decision.Approver, decision.Comment)
	}
}

// notifyReleaseApproval records an approval event for the policy's channels;
// meterd delivers it. A failure is logged: notifications never block a
// decision or a rollout.
func (s *server) notifyReleaseApproval(ctx context.Context, app state.App, d state.Deployment, policy *state.ReleaseApprovalPolicy, event string, status api.ReleaseApprovalStatus, actor, comment string) {
	if policy == nil || len(policy.NotifyChannelIDs) == 0 {
		return
	}
	store, ok := s.store.(state.ReleaseApprovalEventStore)
	if !ok {
		return
	}
	notice := approval.Notice(event, app, d, status, actor, comment, s.releaseApprovalReviewURL(d.ID))
	if event == state.ReleaseApprovalEventRequested {
		// ADR-20261021101117: tell approvers what the release changes. A
		// diff that cannot be computed leaves the line out.
		if from, baseline, problem := s.releaseDiffBase(ctx, app, d, "", ""); problem == nil {
			notice.Changes = s.computeReleaseDiff(ctx, app, from, d, baseline, false, nil).Summary
		}
	}
	payload, err := json.Marshal(notice)
	if err != nil {
		s.log.Warn("apid: encode release approval notice failed", "deployment", d.ID, "err", err)
		return
	}
	if _, err := store.EnqueueReleaseApprovalEvent(ctx, state.ReleaseApprovalEvent{
		AccountID: app.AccountID, AppID: app.ID, DeploymentID: d.ID, Event: event, ChannelIDs: policy.NotifyChannelIDs, Payload: payload,
	}, time.Now()); err != nil {
		s.log.Warn("apid: record release approval event failed", "deployment", d.ID, "event", event, "err", err)
	}
}

// releaseApprovalReviewURL is the approval page on the console host.
func (s *server) releaseApprovalReviewURL(deploymentID string) string {
	base := strings.TrimRight(s.cliAuthURLBase, "/")
	if base == "" {
		return ""
	}
	return base + "/dashboard/releases/" + url.PathEscape(deploymentID) + "/approval"
}

// releaseApprovalState loads d's approval status. A store without approvals
// or an app without a policy needs none.
func (s *server) releaseApprovalState(ctx context.Context, app state.App, d state.Deployment) (*state.ReleaseApprovalPolicy, api.ReleaseApprovalStatus, error) {
	now := time.Now()
	store, ok := s.store.(state.ReleaseApprovalStore)
	if !ok {
		return nil, approval.Status(nil, app, d, nil, now), nil
	}
	policy, err := store.ReleaseApprovalPolicy(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, approval.Status(nil, app, d, nil, now), nil
	}
	if err != nil {
		return nil, api.ReleaseApprovalStatus{}, fmt.Errorf("read release approval policy: %w", err)
	}
	// A release waiting before its release command waits from its release
	// phase, for the policy's timeout (ADR-20261020085706 amendment 12).
	if wait, err := approval.LoadReleaseCommandWait(ctx, s.store, app, d, now); err != nil {
		return nil, api.ReleaseApprovalStatus{}, err
	} else if wait.Waits {
		return wait.Policy, wait.Status, nil
	}
	var decisions []state.ReleaseApproval
	if approval.Gated(&policy, app, d) {
		if decisions, err = store.ListReleaseApprovals(ctx, d.ID); err != nil {
			return nil, api.ReleaseApprovalStatus{}, fmt.Errorf("list release approvals: %w", err)
		}
	}
	status, err := approval.StatusFromStore(ctx, s.store, &policy, app, d, decisions, now)
	if err != nil {
		return nil, api.ReleaseApprovalStatus{}, err
	}
	return &policy, status, nil
}

// releaseApprovalTrafficProblem refuses more traffic for a release that
// waits for approval or was rejected (ADR-20261020085706).
func (s *server) releaseApprovalTrafficProblem(r *http.Request, app state.App, d state.Deployment) *api.Problem {
	return s.approvalTrafficProblem(r.Context(), app, d)
}

// rollbackTargetApprovalProblem holds a rollback whose target is still live
// at 0% to the approvals a traffic increase meets: a release deployed with
// no traffic, or parked for its schedule, is a forward release, not a
// known-good one, and rolling back to it must not ship it past its approvals
// or its schedule. A superseded target is held by
// supersededRollbackTargetProblem.
func (s *server) rollbackTargetApprovalProblem(ctx context.Context, app state.App, target state.Deployment) *api.Problem {
	if target.Status != state.DeployLive {
		return s.supersededRollbackTargetProblem(ctx, app, target)
	}
	return s.approvalTrafficProblem(ctx, app, target)
}

// supersededRollbackTargetProblem holds a rollback to a superseded release
// (amendment 10). A rejected release never ships by rollback, whether or not
// its canary served. One that never served (staged without traffic, or
// waiting for approval, then replaced) is a forward release, not a
// known-good one: it meets the break-glass pause, the freezes and the
// approvals a new release meets, and a rollback carries no override. A
// release that served before is a rollback target, which those never hold.
func (s *server) supersededRollbackTargetProblem(ctx context.Context, app state.App, target state.Deployment) *api.Problem {
	_, status, err := s.releaseApprovalState(ctx, app, target)
	if err != nil {
		logCustomerFailure(s.log, "read release approvals for rollback target", err)
		return api.ErrInternal("Gregale could not read this release's approvals.").WithHint("Retry in a moment.")
	}
	if status.State == api.ReleaseApprovalStateRejected {
		s.releaseMetrics.Decision(releasemetrics.GuardApproval, "rejected")
		return approval.Problem(status)
	}
	history, ok := s.store.(state.DeploymentServingHistoryStore)
	if !ok {
		return nil
	}
	served, err := history.DeploymentServedBefore(ctx, target.ID)
	if err != nil {
		logCustomerFailure(s.log, "read rollback target serving history", err)
		return api.ErrInternal("Gregale could not check whether this release served before.").WithHint("Retry in a moment.")
	}
	if served {
		return nil
	}
	if p := s.platformReleasePauseProblem(); p != nil {
		return p
	}
	now := time.Now().UTC()
	active, err := freeze.ActiveFor(ctx, s.store, app, target.Scope, now)
	if err != nil {
		s.log.Warn("deploy freeze: could not read freezes for a never-served rollback target", "app", app.ID, "err", err)
		return api.ErrCapacity("could not read release freezes for this rollback target")
	} else if len(active) > 0 {
		s.releaseMetrics.Decision(releasemetrics.GuardFreeze, "refused")
		return api.ErrReleaseFrozen(app.Slug, s.freezeViews(ctx, active, now)).
			WithHint("This release never served, so rolling back to it ships it as a new release. Wait for the freeze to end, lift it with `gregale release freeze lift`, or deploy it again with --override-freeze REASON; the override is audited.")
	}
	if approval.Blocks(status) {
		s.releaseMetrics.Decision(releasemetrics.GuardApproval, "held")
		return approval.Problem(status)
	}
	return nil
}

func (s *server) approvalTrafficProblem(ctx context.Context, app state.App, d state.Deployment) *api.Problem {
	dark, err := s.neverServedDark(ctx, app, d)
	if err != nil {
		logCustomerFailure(s.log, "read release serving history", err)
		return api.ErrInternal("Gregale could not check whether this release served before.").WithHint("Retry in a moment.")
	}
	// The pause refuses creating releases, but one built before it could
	// otherwise ship during it through `traffic`, promote or a rollback to it
	// (ADR-20261022140000 amendment 1).
	if dark {
		if p := s.platformReleasePauseProblem(); p != nil {
			return p
		}
	}
	// A release staged without traffic in a protected environment reaches
	// traffic only through an approved plan or promotion (ADR-20261019071733
	// amendment 9), or, with protected environment approvals on, once its
	// held change is approved or an owner or admin gives it traffic
	// (ADR-20261205155648).
	if dark {
		if p := s.heldTrafficProblem(ctx, app, d); p != nil {
			return p
		}
	}
	// ADR-20261021152201: a release waiting for its scheduled start takes
	// no traffic by hand.
	if p := s.scheduledTrafficProblem(ctx, d); p != nil {
		return p
	}
	if dark {
		if p := s.darkReleaseFreezeProblem(ctx, app, d); p != nil {
			return p
		}
	}
	policy, status, err := s.releaseApprovalState(ctx, app, d)
	if err != nil {
		logCustomerFailure(s.log, "read release approvals", err)
		return api.ErrInternal("Gregale could not read this release's approvals.").WithHint("Retry in a moment.")
	}
	if approval.Blocks(status) {
		return approval.Problem(status)
	}
	if approval.ParkedNeedsCanary(policy, app, d) {
		return api.ErrReleaseApprovalParked(app.Slug, schedule.Ref(d))
	}
	return s.visualCheckTrafficProblem(ctx, app, d)
}

// recoverRolloutApprovalProblem refuses the advance and promote recoveries
// of an in-flight release that waits for approval.
func (s *server) recoverRolloutApprovalProblem(r *http.Request, app state.App, action string) *api.Problem {
	if action != "advance" && action != "promote" {
		return nil
	}
	rows, err := s.store.LiveDeployments(r.Context(), app.ID)
	if err != nil {
		logCustomerFailure(s.log, "read rollout for approvals", err)
		return api.ErrInternal("Gregale could not read this app's rollout.").WithHint("Retry in a moment.")
	}
	for _, d := range rows {
		if rollout := state.NormalizeRolloutState(d.RolloutState); rollout != "pending" && rollout != "rolling_out" {
			continue
		}
		policy, status, err := s.releaseApprovalState(r.Context(), app, d)
		if err != nil {
			logCustomerFailure(s.log, "read release approvals", err)
			return api.ErrInternal("Gregale could not read this release's approvals.").WithHint("Retry in a moment.")
		}
		if action == "promote" && approval.Blocks(status) || action == "advance" && approval.AdvanceBlocked(policy, d, d.CanaryStep, status) {
			return approval.Problem(status)
		}
		if p := s.visualCheckTrafficProblem(r.Context(), app, d); p != nil {
			return p
		}
	}
	return nil
}

// releaseApprovalAdvanceProblem refuses a canary step past the waiting stage
// until the release is approved, and any step while its visual check holds
// it. On the worker's request it records why the
// release waits, or aborts it once it waited past the timeout.
func (s *server) releaseApprovalAdvanceProblem(r *http.Request, app state.App, d state.Deployment, expectedStep int, worker bool) *api.Problem {
	policy, status, err := s.releaseApprovalState(r.Context(), app, d)
	if err != nil {
		logCustomerFailure(s.log, "read release approvals", err)
		return api.ErrInternal("Gregale could not read this release's approvals.").WithHint("Retry in a moment.")
	}
	if !approval.AdvanceBlocked(policy, d, expectedStep, status) {
		return s.visualCheckAdvanceProblem(r.Context(), app, d, worker)
	}
	if worker {
		s.recordApprovalWait(r.Context(), app, d, policy, status)
	}
	return approval.Problem(status)
}

// recordApprovalWait records a hold_awaiting_approval decision, or aborts a
// release that was rejected or waited past its timeout.
func (s *server) recordApprovalWait(ctx context.Context, app state.App, d state.Deployment, policy *state.ReleaseApprovalPolicy, status api.ReleaseApprovalStatus) {
	switch status.State {
	case api.ReleaseApprovalStateExpired:
		s.releaseMetrics.Decision(releasemetrics.GuardApproval, "expired")
		s.abortForApproval(ctx, app, d, api.RolloutRuleAbortApprovalTimeout, "waited past its approval timeout")
		s.notifyReleaseApproval(ctx, app, d, policy, state.ReleaseApprovalEventExpired, status, "", "")
		return
	case api.ReleaseApprovalStateRejected:
		s.abortForApproval(ctx, app, d, api.RolloutRuleAbortApprovalReject, "rejected")
		return
	}
	holds, ok := s.store.(state.RolloutDecisionStore)
	if !ok {
		return
	}
	var accountID *uuid.UUID
	if parsed, err := uuid.Parse(app.AccountID); err == nil {
		accountID = &parsed
	}
	now := time.Now().UTC()
	recorded, _, err := holds.RecordRolloutHold(ctx, state.RolloutHoldParams{
		DeploymentID: d.ID, AccountID: accountID, ExpectedStep: d.CanaryStep, Rule: api.RolloutRuleHoldAwaitingApproval,
		Decision: approval.HoldDecision(status, d, now), Actor: canaryProgressionActor, At: now,
	})
	if err != nil {
		s.log.Warn("apid: record approval hold failed", "deployment", d.ID, "err", err)
	}
	// A repeated hold within the refresh interval is not recorded; the
	// request it would announce was already recorded with it.
	if err == nil && !recorded {
		return
	}
	s.releaseMetrics.Decision(releasemetrics.GuardApproval, "held")
	s.notifyReleaseApproval(ctx, app, d, policy, state.ReleaseApprovalEventRequested, status, "", "")
}

// abortForApproval aborts a rejected or timed-out release that is still
// rolling out, restoring its predecessor through the manual-abort path.
func (s *server) abortForApproval(ctx context.Context, app state.App, d state.Deployment, rule, summary string) {
	s.abortRelease(ctx, app, d, rule, "release approval", summary)
}

// abortRelease aborts d for the guard named by, if it is still rolling out.
func (s *server) abortRelease(ctx context.Context, app state.App, d state.Deployment, rule, by, summary string) {
	rollout := state.NormalizeRolloutState(d.RolloutState)
	if rollout != "pending" && rollout != "rolling_out" {
		return
	}
	decisions, ok := s.store.(state.RolloutDecisionStore)
	if !ok {
		return
	}
	reason := by + ": " + summary
	decision := approval.AbortDecision(rule, summary, d, time.Now())
	// Abort this release, not the app's newest rollout: with another
	// environment rolling out, an app-level abort is ambiguous and refused,
	// and the rejected release would keep its canary traffic (approvals ADR
	// amendment 11).
	var err error
	ctx = state.WithRolloutRecoveryActor(ctx, state.RolloutRecoveryActorReleaseApproval)
	if predecessor, ok := s.rolloutPredecessor(ctx, d); ok {
		_, _, err = decisions.RecoverRolloutForDeploymentWithDecision(ctx, app.ID, d.ID, predecessor.ID, "abort", reason, decision)
	} else {
		_, _, err = decisions.RecoverRolloutWithDecision(ctx, app.ID, "abort", reason, decision)
	}
	if err != nil {
		s.log.Warn("apid: abort held release failed", "deployment", d.ID, "rule", rule, "err", err)
	}
}

// rolloutPredecessor is the release a canary in flight returns its traffic
// to on abort: the newest earlier live release of its scope that serves.
func (s *server) rolloutPredecessor(ctx context.Context, d state.Deployment) (state.Deployment, bool) {
	live, err := s.store.LiveDeployments(ctx, d.AppID)
	if err != nil {
		s.log.Warn("apid: read rollout predecessor", "deployment", d.ID, "err", err)
		return state.Deployment{}, false
	}
	var best state.Deployment
	found := false
	for _, other := range live {
		if other.ID == d.ID || other.TrafficPercent <= 0 || recoveryScope(other.Scope) != recoveryScope(d.Scope) ||
			!other.CreatedAt.Before(d.CreatedAt) {
			continue
		}
		if !found || other.CreatedAt.After(best.CreatedAt) {
			best, found = other, true
		}
	}
	return best, found
}

// appSharedInOrg reports whether more than one person can act on app.
func (s *server) appSharedInOrg(ctx context.Context, app state.App) (bool, error) {
	if app.OrgID == "" {
		return false, nil
	}
	org, err := s.store.OrgByID(ctx, app.OrgID)
	if err != nil {
		return false, err
	}
	return !org.Personal, nil
}

// releaseApprovalActorLabel names the person or key behind a request.
func releaseApprovalActorLabel(r *http.Request, acct state.Account) string {
	if p, ok := principalFrom(r); ok && p.Key != nil && p.Key.ID != "" {
		return "api_key:" + p.Key.ID
	}
	actor := actorAccount(r, acct)
	if actor.Email != "" {
		return actor.Email
	}
	return "account:" + actor.ID
}

// promotionApprovalProblem refuses a promotion into an unprotected
// production environment that would release an app requiring approvals
// (ADR-20261020085706 amendment 1). A promotion has no canary to wait in,
// so only the protected environment's promotion approval stands in for the
// app's policy (protectedPromotionApprovalProblem holds that approval to the
// policy). Apps are checked in slug order.
func (s *server) promotionApprovalProblem(ctx context.Context, plan projectEnvironmentPromotionPlan, toEnvironment string) *api.Problem {
	if plan.Preview.ApprovalRequired || !freeze.IsProductionScope(toEnvironment) {
		return nil
	}
	apps := promotionAppsBySlug(plan)
	for _, app := range apps {
		required, err := approval.CanaryRequired(ctx, s.store, app, toEnvironment, "")
		if err != nil {
			logCustomerFailure(s.log, "read release approval policy", err)
			return api.ErrInternal("Gregale could not read an app's release approval policy.").WithHint("Retry in a moment.")
		}
		if required {
			s.releaseMetrics.Decision(releasemetrics.GuardApproval, "canary_required")
			return api.ErrReleaseApprovalPromotionUnprotected(app.Slug, plan.Preview.ProjectSlug, toEnvironment)
		}
	}
	return nil
}

func promotionAppsBySlug(plan projectEnvironmentPromotionPlan) []state.App {
	apps := make([]state.App, 0, len(plan.Apps))
	for _, app := range plan.Apps {
		apps = append(apps, app)
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Slug < apps[j].Slug })
	return apps
}

// protectedPromotionApprovalProblem holds a protected production
// environment's promotion approval, which stands in for each promoted app's
// release approval policy (amendment 1), to that policy (amendment 2,
// security audit 2026-10-27): it is one decision, so it cannot meet a policy
// of more than one approval, and a policy that forbids self-approval needs
// it given by someone other than the promoter. approver is "" for an
// approval made before approvers were recorded. On a company app the
// approver must hold a role the policy lets approve (amendment 9).
func (s *server) protectedPromotionApprovalProblem(ctx context.Context, plan projectEnvironmentPromotionPlan, toEnvironment, approver, promoter string) *api.Problem {
	policies, problem := s.promotionApprovalPolicies(ctx, plan, toEnvironment)
	if problem != nil {
		return problem
	}
	for _, p := range policies {
		app, policy := p.app, p.policy
		if policy.RequiredApprovals > 1 {
			s.releaseMetrics.Decision(releasemetrics.GuardApproval, "canary_required")
			return api.ErrReleaseApprovalPromotionInsufficient(app.Slug, toEnvironment, policy.RequiredApprovals)
		}
		if !policy.AllowSelfApproval && (approver == "" || approver == promoter) {
			s.releaseMetrics.Decision(releasemetrics.GuardApproval, "canary_required")
			return api.ErrReleaseApprovalPromotionSelf(app.Slug, toEnvironment)
		}
		if problem := s.promotionApproverRoleProblem(ctx, app, policy, toEnvironment, approver); problem != nil {
			return problem
		}
	}
	return nil
}

// promotionApproverRoleProblem refuses a promotion approval given by someone
// a company app's policy does not let approve its releases: a member with
// another role, or one who has left the organization (amendment 9).
func (s *server) promotionApproverRoleProblem(ctx context.Context, app state.App, policy state.ReleaseApprovalPolicy, toEnvironment, approver string) *api.Problem {
	shared, err := s.appSharedInOrg(ctx, app)
	if err == nil && (!shared || approver == "") {
		return nil
	}
	var member state.OrgMembership
	if err == nil {
		member, err = s.store.OrgMemberByAccount(ctx, app.OrgID, approver)
	}
	if errors.Is(err, state.ErrNotFound) || err == nil && (member.RemovedAt != nil || !approval.RoleAllowed(policy.Approvers, member.Role)) {
		s.releaseMetrics.Decision(releasemetrics.GuardApproval, "canary_required")
		return api.ErrReleaseApprovalPromotionApprover(app.Slug, toEnvironment)
	}
	if err != nil {
		logCustomerFailure(s.log, "read promotion approver role", err)
		return api.ErrInternal("Gregale could not check who approved this promotion.").WithHint("Retry in a moment.")
	}
	return nil
}

// promotionApprovalKeyProblem refuses a protected production promotion's
// approval sent with an API key or token when it would stand in for an app's
// release approval policy: a person approves a release (amendment 4), and
// CI holds keys (amendment 9).
func (s *server) promotionApprovalKeyProblem(r *http.Request, plan projectEnvironmentPromotionPlan, toEnvironment string) *api.Problem {
	if p, ok := principalFrom(r); !ok || p.Key == nil {
		return nil
	}
	policies, problem := s.promotionApprovalPolicies(r.Context(), plan, toEnvironment)
	if problem != nil {
		return problem
	}
	if len(policies) > 0 {
		s.releaseMetrics.Decision(releasemetrics.GuardApproval, "canary_required")
		return api.ErrReleaseApprovalPromotionSessionRequired(policies[0].app.Slug, toEnvironment)
	}
	return nil
}

type promotionApprovalPolicy struct {
	app    state.App
	policy state.ReleaseApprovalPolicy
}

// promotionApprovalPolicies lists the release approval policies a protected
// production promotion's approval stands in for, by app slug.
func (s *server) promotionApprovalPolicies(ctx context.Context, plan projectEnvironmentPromotionPlan, toEnvironment string) ([]promotionApprovalPolicy, *api.Problem) {
	if !plan.Preview.ApprovalRequired || !freeze.IsProductionScope(toEnvironment) {
		return nil, nil
	}
	store, ok := s.store.(state.ReleaseApprovalStore)
	if !ok {
		return nil, nil
	}
	var out []promotionApprovalPolicy
	for _, app := range promotionAppsBySlug(plan) {
		required, err := approval.CanaryRequired(ctx, s.store, app, toEnvironment, "")
		if err != nil {
			logCustomerFailure(s.log, "read release approval policy", err)
			return nil, api.ErrInternal("Gregale could not read an app's release approval policy.").WithHint("Retry in a moment.")
		}
		if !required {
			continue
		}
		policy, err := store.ReleaseApprovalPolicy(ctx, app.ID)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			logCustomerFailure(s.log, "read release approval policy", err)
			return nil, api.ErrInternal("Gregale could not read an app's release approval policy.").WithHint("Retry in a moment.")
		}
		out = append(out, promotionApprovalPolicy{app: app, policy: policy})
	}
	return out, nil
}

// releaseGateWatchProblem refuses a production release of an app with release
// gates that would take traffic without a canary and with the post-release
// watch turned off: no gate would ever judge it (ADR-20261020085706 amendment
// 14). Gates are judged by the canary and, after the release completes, by
// the post-release watch, which needs rollback_on_5xx. Deleting a gate takes
// an admin; turning both judges off per deploy took only deploy:write. The
// caller has already seen that the request takes traffic without a canary.
func (s *server) releaseGateWatchProblem(ctx context.Context, app state.App, req *api.CreateDeploymentRequest) *api.Problem {
	if req.RollbackOn5xx == nil || *req.RollbackOn5xx {
		return nil
	}
	target := req.Scope
	if req.Environment != "" {
		target = req.Environment
	}
	if !state.IsProductionScope(target) {
		return nil
	}
	gates, ok := s.store.(state.ReleaseGateStore)
	if !ok {
		return nil
	}
	rows, err := gates.ListReleaseGates(ctx, app.ID)
	if err != nil {
		logCustomerFailure(s.log, "read release gates", err)
		return api.ErrInternal("Gregale could not read this app's release gates.").WithHint("Retry in a moment.")
	}
	if len(rows) == 0 {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Release gates need a judged release",
		fmt.Sprintf("%s has %d release gate(s). A production release without a canary and with rollback_on_5xx off would never be judged by them.", app.Slug, len(rows))).
		WithHint("Deploy with a canary (--rollout safe), or leave --rollback-on-5xx on so the post-release watch judges the gates. An admin can remove a gate with `gregale release gate rm`.")
}

// releaseApprovalCanaryProblem refuses a production release that would take
// traffic without a canary while the app requires approvals.
func (s *server) releaseApprovalCanaryProblem(ctx context.Context, app state.App, req *api.CreateDeploymentRequest) *api.Problem {
	if !approval.TakesTrafficWithoutCanary(req) {
		return nil
	}
	problem := s.releaseGateWatchProblem(ctx, app, req)
	if problem == nil {
		required, err := approval.CanaryRequired(ctx, s.store, app, req.Scope, req.Environment)
		if err != nil {
			logCustomerFailure(s.log, "read release approval policy", err)
			return api.ErrInternal("Gregale could not read this app's release approval policy.").WithHint("Retry in a moment.")
		}
		if !required {
			return nil
		}
		problem = api.ErrReleaseApprovalCanaryRequired(app.Slug)
	}
	// A managed cache's resize or update must cut over at once (ADR-1446
	// amendment of 2026-11-23), so neither gates nor approvals can demand a
	// canary of it. Checked last so ordinary deploys pay no extra lookup.
	if release.IsManagedCache(ctx, s.store, s.log, app.ID) {
		return nil
	}
	if problem.Code == api.CodeReleaseApprovalCanaryRequired {
		s.releaseMetrics.Decision(releasemetrics.GuardApproval, "canary_required")
	}
	return problem
}
