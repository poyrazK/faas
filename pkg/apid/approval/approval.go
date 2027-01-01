// Package approval decides whether a production release waits for people
// (ADR-20261020085706). It holds no state: apid loads an app's policy and a
// release's decisions and asks this package what they mean.
package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/alertchannels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// Gated reports whether a release needs approval before it takes more
// traffic. Releases whose rollout started before the policy, releases that
// completed a rollout and the app's serving release never wait, so a
// rollback never does. A scheduled release starts its rollout when its time
// comes (ADR-20261021152201), so a policy set while it waited gates it. Only
// production releases wait: the default scope and the production
// environment's are one lane (state.IsProductionScope), so naming the
// environment does not step around the policy.
func Gated(policy *state.ReleaseApprovalPolicy, app state.App, d state.Deployment) bool {
	if policy == nil || !RequestMode(app) || !state.IsProductionScope(d.Scope) {
		return false
	}
	if startedBefore(d, policy.CreatedAt) || d.RolloutCompletedAt != nil {
		return false
	}
	return d.Status != state.DeployLive || d.TrafficPercent != 100
}

// startedBefore reports whether d was created, and its rollout started,
// before t. A release not yet rolling out counts from its creation.
func startedBefore(d state.Deployment, t time.Time) bool {
	return d.CreatedAt.Before(t) && (d.RolloutStartedAt == nil || d.RolloutStartedAt.Before(t))
}

// ParkedNeedsCanary reports whether giving a parked release traffic by hand
// would skip the approvals its app requires: a production release waiting
// without traffic can only start through a schedule, whose canary can wait
// (ADR-20261021152201).
func ParkedNeedsCanary(policy *state.ReleaseApprovalPolicy, app state.App, d state.Deployment) bool {
	if policy == nil || !RequestMode(app) || !state.IsProductionScope(d.Scope) {
		return false
	}
	return d.Status == state.DeployLive && d.TrafficPercent == 0 && d.TrafficPercentExplicit && d.CanaryTotalSteps == 0
}

// RequestMode reports whether the app serves request traffic through a
// canary; services, workers and jobs have no stage to wait in.
func RequestMode(app state.App) bool {
	mode := app.Manifest.ExecutionMode
	return mode == "" || mode == api.ExecutionModeRequest
}

// WaitStep is the zero-based canary step a release waits in: the policy's
// stage, or the last stage before 100% when the ladder is shorter. A release
// without a canary waits before any traffic increase.
func WaitStep(policy state.ReleaseApprovalPolicy, d state.Deployment) int {
	step := policy.AfterStage - 1
	if last := d.CanaryTotalSteps - 2; d.CanaryTotalSteps >= 2 && step > last {
		step = last
	}
	if step < 0 || d.CanaryTotalSteps < 2 {
		return 0
	}
	return step
}

// Status computes a release's approval state at now.
func Status(policy *state.ReleaseApprovalPolicy, app state.App, d state.Deployment, decisions []state.ReleaseApproval, now time.Time) api.ReleaseApprovalStatus {
	out := api.ReleaseApprovalStatus{DeploymentID: d.ID, App: app.Slug, State: api.ReleaseApprovalStateNotRequired,
		DeployedBy: d.DeployedBy, Decisions: []api.ReleaseApprovalDecision{}}
	if !Gated(policy, app, d) {
		return out
	}
	out.RequiredApprovals = RequiredApprovals(*policy, d)
	out.AfterStage = policy.AfterStage
	rejected := false
	for _, a := range decisions {
		counted := a.Decision == state.ReleaseApprovalApprove && (policy.AllowSelfApproval || !SelfApproval(d, a.ApproverAccountID))
		if counted {
			out.Approvals++
		}
		rejected = rejected || a.Decision == state.ReleaseApprovalReject
		out.Decisions = append(out.Decisions, api.ReleaseApprovalDecision{
			Approver: a.Approver, Role: a.ApproverRole, Decision: a.Decision, Comment: a.Comment,
			Counted: counted, DecidedAt: a.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	since, waiting := waitingSince(*policy, d)
	if waiting {
		out.WaitingSince = since.UTC().Format(time.RFC3339)
		out.ExpiresAt = since.Add(time.Duration(policy.TimeoutMinutes) * time.Minute).UTC().Format(time.RFC3339)
	}
	switch {
	case rejected:
		out.State = api.ReleaseApprovalStateRejected
	case out.Approvals >= out.RequiredApprovals:
		out.State = api.ReleaseApprovalStateApproved
	case waiting && !now.Before(since.Add(time.Duration(policy.TimeoutMinutes)*time.Minute)):
		out.State = api.ReleaseApprovalStateExpired
	default:
		out.State = api.ReleaseApprovalStateWaiting
	}
	return out
}

// RequiredApprovals is the approvals d needs. When the policy forbids
// self-approval but Gregale cannot name the release's deployer (a GitHub
// push carries a GitHub login, not an account), one of the approvals could be
// the author's own, so the release needs one more: at least one approver is
// then someone else (ADR-20261020085706 amendment 3).
func RequiredApprovals(policy state.ReleaseApprovalPolicy, d state.Deployment) int {
	if !policy.AllowSelfApproval && d.DeployedByUserID == "" {
		return policy.RequiredApprovals + 1
	}
	return policy.RequiredApprovals
}

// SelfApproval reports whether approverAccountID deployed the release. A
// release with no recorded deployer (a GitHub push) has no self; it needs an
// extra approval instead (RequiredApprovals).
func SelfApproval(d state.Deployment, approverAccountID string) bool {
	return d.DeployedByUserID != "" && d.DeployedByUserID == approverAccountID
}

// StatusFromStore is Status, with the timeout of a release waiting in its
// customer stage counted from the first recorded wait. That stage ends on its
// requests, not on a timer, so approval is first asked for at an unknown time
// after the stage started (ADR-20261224150000).
func StatusFromStore(ctx context.Context, store any, policy *state.ReleaseApprovalPolicy, app state.App, d state.Deployment, decisions []state.ReleaseApproval, now time.Time) (api.ReleaseApprovalStatus, error) {
	status := Status(policy, app, d, decisions, now)
	if status.State != api.ReleaseApprovalStateWaiting || !d.InCanaryAudienceStage() || d.CanaryStep < WaitStep(*policy, d) {
		return status, nil
	}
	holds, ok := optional.As[state.RolloutHoldStartReader](store)
	if !ok {
		return status, nil
	}
	since, held, err := holds.FirstRolloutHoldAt(ctx, d.ID, api.RolloutRuleHoldAwaitingApproval)
	if err != nil || !held {
		return status, err
	}
	expires := since.Add(time.Duration(policy.TimeoutMinutes) * time.Minute)
	status.WaitingSince, status.ExpiresAt = since.UTC().Format(time.RFC3339), expires.UTC().Format(time.RFC3339)
	if !now.Before(expires) {
		status.State = api.ReleaseApprovalStateExpired
	}
	return status, nil
}

// waitingSince is when an in-flight canary entered its waiting stage. A
// customer stage starts no wait by itself: see StatusFromStore.
func waitingSince(policy state.ReleaseApprovalPolicy, d state.Deployment) (time.Time, bool) {
	rollout := state.NormalizeRolloutState(d.RolloutState)
	if d.CanaryTotalSteps < 2 || d.CanaryStepStartedAt == nil || (rollout != "pending" && rollout != "rolling_out") {
		return time.Time{}, false
	}
	if d.CanaryStep < WaitStep(policy, d) || d.InCanaryAudienceStage() {
		return time.Time{}, false
	}
	return *d.CanaryStepStartedAt, true
}

// Blocks reports whether status stops the release from taking more traffic.
func Blocks(status api.ReleaseApprovalStatus) bool {
	return status.State != api.ReleaseApprovalStateNotRequired && status.State != api.ReleaseApprovalStateApproved
}

// AdvanceBlocked reports whether advancing a canary from expectedStep needs
// approval the release does not have yet.
func AdvanceBlocked(policy *state.ReleaseApprovalPolicy, d state.Deployment, expectedStep int, status api.ReleaseApprovalStatus) bool {
	return policy != nil && Blocks(status) && expectedStep >= WaitStep(*policy, d)
}

// Problem is the refusal for a blocked release.
func Problem(status api.ReleaseApprovalStatus) *api.Problem {
	if status.State == api.ReleaseApprovalStateRejected {
		return api.ErrReleaseApprovalRejected(status)
	}
	return api.ErrReleaseApprovalRequired(status)
}

// HoldDecision is the hold_awaiting_approval rollout decision.
func HoldDecision(status api.ReleaseApprovalStatus, d state.Deployment, now time.Time) json.RawMessage {
	summary := fmt.Sprintf("waiting for %d more approval(s)", status.Remaining())
	return encode(api.ManualRolloutDecision(api.RolloutRuleHoldAwaitingApproval, summary, d.CanaryStep, d.TrafficPercent, now))
}

// AbortDecision is the rollout decision for a rejected or timed-out release.
func AbortDecision(rule, summary string, d state.Deployment, now time.Time) json.RawMessage {
	return encode(api.ManualRolloutDecision(rule, summary, d.CanaryStep, d.TrafficPercent, now))
}

func encode(d api.RolloutDecision) json.RawMessage {
	encoded, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	return encoded
}

// PolicyView renders a policy for the API with its channels' names.
func PolicyView(p state.ReleaseApprovalPolicy, app string, channelNames []string) api.ReleaseApprovalPolicy {
	if channelNames == nil {
		channelNames = []string{}
	}
	return api.ReleaseApprovalPolicy{
		App: app, RequiredApprovals: p.RequiredApprovals, AfterStage: p.AfterStage, TimeoutMinutes: p.TimeoutMinutes,
		Approvers: p.Approvers, AllowSelfApproval: p.AllowSelfApproval, NotifyChannels: channelNames, UpdatedBy: p.UpdatedBy,
		CreatedAt: p.CreatedAt.UTC().Format(time.RFC3339), UpdatedAt: p.UpdatedAt.UTC().Format(time.RFC3339),
		RequirePassingSandboxSuite: p.RequiresSandboxSuite(),
	}
}

// noticeEvents maps an outbox event to the channel event it renders as.
var noticeEvents = map[string]string{
	state.ReleaseApprovalEventRequested: alertchannels.EventApprovalRequested,
	state.ReleaseApprovalEventApproved:  alertchannels.EventApprovalApproved,
	state.ReleaseApprovalEventRejected:  alertchannels.EventApprovalRejected,
	state.ReleaseApprovalEventExpired:   alertchannels.EventApprovalExpired,
}

// Notice snapshots what the channels are told about one approval event.
// actor and comment name the decision behind approved and rejected events.
func Notice(event string, app state.App, d state.Deployment, status api.ReleaseApprovalStatus, actor, comment, reviewURL string) alertchannels.ReleaseNotice {
	commit := d.CommitSHA
	if len(commit) > 12 {
		commit = commit[:12]
	}
	return alertchannels.ReleaseNotice{
		Event: noticeEvents[event], App: app.Slug, DeploymentID: d.ID, Revision: d.Revision, DeployedBy: d.DeployedBy,
		Commit: commit, Reason: d.Reason, Stage: d.CanaryStep + 1, TotalStages: d.CanaryTotalSteps,
		TrafficPercent: d.TrafficPercent, Approvals: status.Approvals, Required: status.RequiredApprovals,
		ExpiresAt: status.ExpiresAt, Actor: actor, Comment: comment, ReviewURL: reviewURL,
	}
}

// RoleAllowed reports whether an organization role may decide under the
// policy's approvers setting.
func RoleAllowed(approvers string, role state.OrgRole) bool {
	switch role {
	case state.OrgRoleOwner, state.OrgRoleAdmin:
		return true
	case state.OrgRoleDeveloper:
		return approvers == api.ReleaseApproversDeveloper
	default:
		return false
	}
}

// releaseReader is the read surface the release-time check needs.
type releaseReader interface {
	ReleaseApprovalPolicy(ctx context.Context, appID string) (state.ReleaseApprovalPolicy, error)
	LiveDeploymentForScope(ctx context.Context, appID, scope string) (state.Deployment, error)
}

// productionLanes are the scopes a production release lands in: the legacy
// default scope and the production environment's (state.IsProductionScope).
var productionLanes = []string{api.DefaultEnvScope, "production"}

// CanaryRequired reports whether a production release of app must roll out
// through a canary because the app requires approvals. A release names
// production by the default scope or by the production environment, which
// routing and release freezes treat as one lane, so both wait alike. The
// app's first production release, other environments and scopes, and
// non-request apps never need one. Stores without approvals need none.
func CanaryRequired(ctx context.Context, store any, app state.App, scope, environment string) (bool, error) {
	target := scope
	if environment != "" {
		target = environment
	}
	if !state.IsProductionScope(target) || !RequestMode(app) {
		return false, nil
	}
	reader, ok := store.(releaseReader)
	if !ok {
		return false, nil
	}
	if _, err := reader.ReleaseApprovalPolicy(ctx, app.ID); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("read release approval policy: %w", err)
	}
	for _, lane := range productionLanes {
		_, err := reader.LiveDeploymentForScope(ctx, app.ID, lane)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, state.ErrNotFound) {
			return false, fmt.Errorf("read live deployment: %w", err)
		}
	}
	return false, nil
}

// TakesTrafficWithoutCanary reports whether a deploy request would give the
// release traffic without a canary to wait in. A dark deployment
// (traffic_percent 0) takes none.
func TakesTrafficWithoutCanary(req *api.CreateDeploymentRequest) bool {
	if req.Canary != nil && req.Canary.Preset != "none" {
		return false
	}
	return req.TrafficPercent == nil || *req.TrafficPercent > 0
}

// WaitsBeforeReleaseCommand reports whether d's pinned release command must
// wait for the app's approvals before it runs (ADR-20261020085706 amendment
// 12). A release command (a migration) changes production data the moment it
// runs, so a release that will wait for approval in its canary waits before
// its release command instead: the approval covers the command and the
// traffic. Releases the policy does not gate, and the app's first production
// release, which has no canary to wait in, run their command at once.
func WaitsBeforeReleaseCommand(ctx context.Context, store any, policy *state.ReleaseApprovalPolicy, app state.App, d state.Deployment) (bool, error) {
	if len(d.ReleaseCommand) == 0 || d.Status != state.DeploySnapshotting || d.EnvironmentWorkloadHeld() {
		return false, nil
	}
	if !Gated(policy, app, d) {
		return false, nil
	}
	return CanaryRequired(ctx, store, app, d.Scope, "")
}

// ReleaseCommandStatus is the approval state of a release waiting before its
// release command. It waits from when it reached its release phase (since)
// for the policy's timeout, like a canary waits in its stage.
func ReleaseCommandStatus(policy *state.ReleaseApprovalPolicy, app state.App, d state.Deployment, decisions []state.ReleaseApproval, since, now time.Time) api.ReleaseApprovalStatus {
	status := Status(policy, app, d, decisions, now)
	status.BeforeReleaseCommand = true
	if policy == nil {
		return status
	}
	status.RequirePassingSandboxSuite = policy.RequiresSandboxSuite()
	if status.State != api.ReleaseApprovalStateWaiting &&
		(!status.RequirePassingSandboxSuite || status.State != api.ReleaseApprovalStateApproved) {
		return status
	}
	expires := since.Add(time.Duration(policy.TimeoutMinutes) * time.Minute)
	status.WaitingSince = since.UTC().Format(time.RFC3339)
	status.ExpiresAt = expires.UTC().Format(time.RFC3339)
	if status.State == api.ReleaseApprovalStateWaiting && !now.Before(expires) {
		status.State = api.ReleaseApprovalStateExpired
	}
	return status
}

// releaseCommandReader is what LoadReleaseCommandWait reads.
type releaseCommandReader interface {
	ReleaseApprovalPolicy(ctx context.Context, appID string) (state.ReleaseApprovalPolicy, error)
	ListReleaseApprovals(ctx context.Context, deploymentID string) ([]state.ReleaseApproval, error)
}

// ReleaseCommandWait is a release's wait for approval before its release
// command (ADR-20261020085706 amendment 12). Waits is false when the release
// does not wait; Status is its approval state when it does.
type ReleaseCommandWait struct {
	Waits  bool
	Policy *state.ReleaseApprovalPolicy
	Status api.ReleaseApprovalStatus
}

// Pending reports whether the release still waits for its approvals.
func (w ReleaseCommandWait) Pending() bool {
	return w.Waits && w.Status.State == api.ReleaseApprovalStateWaiting
}

// SandboxSuiteWindowOpen also allows fresh evidence after human approval.
func (w ReleaseCommandWait) SandboxSuiteWindowOpen(d state.Deployment, now time.Time) bool {
	return w.Waits && w.Status.RequirePassingSandboxSuite &&
		(w.Pending() || w.Status.State == api.ReleaseApprovalStateApproved) &&
		now.Before(state.ReleasePhaseStartedAt(d).Add(time.Duration(w.Policy.TimeoutMinutes)*time.Minute))
}

// LoadReleaseCommandWait reads whether d waits for approval before its
// release command, and its approval state at now. imaged holds the command
// on it; apid's watchdog and imaged's stale sweep leave a pending wait alone.
// Stores without approvals never wait.
func LoadReleaseCommandWait(ctx context.Context, store any, app state.App, d state.Deployment, now time.Time) (ReleaseCommandWait, error) {
	if len(d.ReleaseCommand) == 0 || d.Status != state.DeploySnapshotting {
		return ReleaseCommandWait{}, nil
	}
	reader, ok := store.(releaseCommandReader)
	if !ok {
		return ReleaseCommandWait{}, nil
	}
	policy, err := reader.ReleaseApprovalPolicy(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return ReleaseCommandWait{}, nil
	}
	if err != nil {
		return ReleaseCommandWait{}, fmt.Errorf("read release approval policy: %w", err)
	}
	waits, err := WaitsBeforeReleaseCommand(ctx, store, &policy, app, d)
	if err != nil || !waits {
		return ReleaseCommandWait{}, err
	}
	decisions, err := reader.ListReleaseApprovals(ctx, d.ID)
	if err != nil {
		return ReleaseCommandWait{}, fmt.Errorf("list release approvals: %w", err)
	}
	status := ReleaseCommandStatus(&policy, app, d, decisions, state.ReleasePhaseStartedAt(d), now)
	return ReleaseCommandWait{Waits: true, Policy: &policy, Status: status}, nil
}
