package approval

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261020085706 — which releases wait, where, and when they may go on.

var t0 = time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC)

func testPolicy() *state.ReleaseApprovalPolicy {
	return &state.ReleaseApprovalPolicy{AppID: "app", RequiredApprovals: 2, AfterStage: 1, TimeoutMinutes: 60,
		Approvers: state.ReleaseApproversAdmin, CreatedAt: t0}
}

func candidate() state.Deployment {
	started := t0.Add(2 * time.Hour)
	return state.Deployment{ID: "dep", AppID: "app", Scope: api.DefaultEnvScope, Status: state.DeployLive, TrafficPercent: 1,
		CanaryStep: 0, CanaryTotalSteps: 4, CanaryStepStartedAt: &started, RolloutState: "rolling_out",
		CreatedAt: t0.Add(time.Hour), DeployedByUserID: "deployer"}
}

func TestGated(t *testing.T) {
	app := state.App{ID: "app", Slug: "shop"}
	completed := t0.Add(3 * time.Hour)
	for _, tc := range []struct {
		name   string
		policy *state.ReleaseApprovalPolicy
		app    state.App
		edit   func(*state.Deployment)
		want   bool
	}{
		{name: "candidate after the policy", policy: testPolicy(), app: app, want: true},
		{name: "no policy", app: app},
		{name: "created before the policy", policy: testPolicy(), app: app, edit: func(d *state.Deployment) { d.CreatedAt = t0.Add(-time.Minute) }},
		// adr: 20261021152201 — a scheduled release starts its rollout at its
		// time, so a policy set while it waited gates it.
		{name: "scheduled before the policy, started after it", policy: testPolicy(), app: app, edit: func(d *state.Deployment) {
			started := t0.Add(time.Minute)
			d.CreatedAt, d.RolloutStartedAt = t0.Add(-time.Hour), &started
		}, want: true},
		{name: "rolling out before the policy", policy: testPolicy(), app: app, edit: func(d *state.Deployment) {
			started := t0.Add(-time.Minute)
			d.CreatedAt, d.RolloutStartedAt = t0.Add(-time.Hour), &started
		}},
		{name: "completed a rollout", policy: testPolicy(), app: app, edit: func(d *state.Deployment) { d.RolloutCompletedAt = &completed }},
		{name: "serving release", policy: testPolicy(), app: app, edit: func(d *state.Deployment) { d.TrafficPercent = 100 }},
		{name: "named scope", policy: testPolicy(), app: app, edit: func(d *state.Deployment) { d.Scope = "staging" }},
		// The production environment's scope is the production lane, as for
		// routing and release freezes: a release there waits like a default one.
		{name: "production environment scope", policy: testPolicy(), app: app, edit: func(d *state.Deployment) { d.Scope = "production" }, want: true},
		{name: "legacy empty scope", policy: testPolicy(), app: app, edit: func(d *state.Deployment) { d.Scope = "" }, want: true},
		{name: "dark candidate", policy: testPolicy(), app: app, edit: func(d *state.Deployment) { d.TrafficPercent = 0; d.CanaryTotalSteps = 0 }, want: true},
		{name: "worker app", policy: testPolicy(), app: state.App{ID: "app", Manifest: state.AppManifest{ExecutionMode: api.ExecutionModeWorker}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := candidate()
			if tc.edit != nil {
				tc.edit(&d)
			}
			if got := Gated(tc.policy, tc.app, d); got != tc.want {
				t.Fatalf("Gated = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWaitStep(t *testing.T) {
	for _, tc := range []struct {
		afterStage, totalSteps, want int
	}{
		{1, 4, 0}, {2, 4, 1}, {3, 4, 2}, {9, 4, 2}, {5, 2, 0}, {1, 0, 0},
	} {
		d := candidate()
		d.CanaryTotalSteps = tc.totalSteps
		if got := WaitStep(state.ReleaseApprovalPolicy{AfterStage: tc.afterStage}, d); got != tc.want {
			t.Fatalf("WaitStep(after %d, %d steps) = %d, want %d", tc.afterStage, tc.totalSteps, got, tc.want)
		}
	}
}

func TestStatusCountsEligibleApprovals(t *testing.T) {
	app := state.App{ID: "app", Slug: "shop"}
	approve := func(who string) state.ReleaseApproval {
		return state.ReleaseApproval{ApproverAccountID: who, Approver: who + "@example.com", ApproverRole: "admin",
			Decision: state.ReleaseApprovalApprove, CreatedAt: t0.Add(150 * time.Minute)}
	}
	now := t0.Add(150 * time.Minute)
	for _, tc := range []struct {
		name      string
		policy    func(*state.ReleaseApprovalPolicy)
		decisions []state.ReleaseApproval
		now       time.Time
		state     string
		approvals int
	}{
		{name: "nobody yet", now: now, state: api.ReleaseApprovalStateWaiting},
		{name: "deployer does not count", decisions: []state.ReleaseApproval{approve("deployer"), approve("ana")}, now: now,
			state: api.ReleaseApprovalStateWaiting, approvals: 1},
		{name: "deployer counts with self-approval", policy: func(p *state.ReleaseApprovalPolicy) { p.AllowSelfApproval = true },
			decisions: []state.ReleaseApproval{approve("deployer"), approve("ana")}, now: now, state: api.ReleaseApprovalStateApproved, approvals: 2},
		{name: "two others approve", decisions: []state.ReleaseApproval{approve("ana"), approve("bo")}, now: now,
			state: api.ReleaseApprovalStateApproved, approvals: 2},
		{name: "a rejection wins", decisions: []state.ReleaseApproval{approve("ana"), approve("bo"),
			{ApproverAccountID: "cy", Decision: state.ReleaseApprovalReject, Comment: "latency"}}, now: now,
			state: api.ReleaseApprovalStateRejected, approvals: 2},
		{name: "timeout passed", now: t0.Add(3 * time.Hour), state: api.ReleaseApprovalStateExpired},
		{name: "approved before the timeout passed stays approved", decisions: []state.ReleaseApproval{approve("ana"), approve("bo")},
			now: t0.Add(5 * time.Hour), state: api.ReleaseApprovalStateApproved, approvals: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := testPolicy()
			if tc.policy != nil {
				tc.policy(policy)
			}
			got := Status(policy, app, candidate(), tc.decisions, tc.now)
			if got.State != tc.state || got.Approvals != tc.approvals || got.RequiredApprovals != 2 || len(got.Decisions) != len(tc.decisions) {
				t.Fatalf("status = %+v, want state %s with %d approvals", got, tc.state, tc.approvals)
			}
			if got.WaitingSince != "2026-10-20T11:00:00Z" || got.ExpiresAt != "2026-10-20T12:00:00Z" {
				t.Fatalf("wait = %s .. %s", got.WaitingSince, got.ExpiresAt)
			}
		})
	}
}

// adr: 20261020085706 amendment 3 — a GitHub push has no recorded deployer,
// so its author could approve it. Without self-approval it needs one more
// approval, so someone other than its author approves it.
func TestStatusAsksOneMoreApprovalWhenTheDeployerIsUnknown(t *testing.T) {
	app := state.App{ID: "app", Slug: "shop"}
	pushed := candidate()
	pushed.DeployedByUserID = ""
	two := []state.ReleaseApproval{
		{ApproverAccountID: "ana", Decision: state.ReleaseApprovalApprove, CreatedAt: t0},
		{ApproverAccountID: "bo", Decision: state.ReleaseApprovalApprove, CreatedAt: t0},
	}
	now := t0.Add(150 * time.Minute)
	if got := Status(testPolicy(), app, pushed, two, now); got.State != api.ReleaseApprovalStateWaiting || got.RequiredApprovals != 3 || got.Remaining() != 1 {
		t.Fatalf("pushed release with two approvals = %+v, want waiting for a third", got)
	}
	selfAllowed := testPolicy()
	selfAllowed.AllowSelfApproval = true
	if got := Status(selfAllowed, app, pushed, two, now); got.State != api.ReleaseApprovalStateApproved || got.RequiredApprovals != 2 {
		t.Fatalf("pushed release under self-approval = %+v, want approved by two", got)
	}
	if got := Status(testPolicy(), app, candidate(), two, now); got.State != api.ReleaseApprovalStateApproved || got.RequiredApprovals != 2 {
		t.Fatalf("release with a known deployer = %+v, want approved by two", got)
	}
}

func TestStatusBeforeTheWaitingStage(t *testing.T) {
	policy := testPolicy()
	policy.AfterStage = 2
	got := Status(policy, state.App{ID: "app"}, candidate(), nil, t0.Add(10*time.Hour))
	if got.State != api.ReleaseApprovalStateWaiting || got.WaitingSince != "" || got.ExpiresAt != "" {
		t.Fatalf("status = %+v; a release before its waiting stage has no timeout yet", got)
	}
	if AdvanceBlocked(policy, candidate(), 0, got) {
		t.Fatal("advancing from stage 1 must not wait when the policy waits in stage 2")
	}
	if !AdvanceBlocked(policy, candidate(), 1, got) {
		t.Fatal("advancing from stage 2 must wait")
	}
	if Blocks(Status(nil, state.App{ID: "app"}, candidate(), nil, t0)) {
		t.Fatal("no policy must not block")
	}
}

func TestTakesTrafficWithoutCanary(t *testing.T) {
	zero, half := 0, 50
	for _, tc := range []struct {
		name string
		req  api.CreateDeploymentRequest
		want bool
	}{
		{name: "default immediate", want: true},
		{name: "canary", req: api.CreateDeploymentRequest{Canary: &api.CanaryPresetSpec{Preset: "adaptive"}}},
		{name: "canary none", req: api.CreateDeploymentRequest{Canary: &api.CanaryPresetSpec{Preset: "none"}}, want: true},
		{name: "dark", req: api.CreateDeploymentRequest{TrafficPercent: &zero}},
		{name: "manual split", req: api.CreateDeploymentRequest{TrafficPercent: &half}, want: true},
	} {
		if got := TakesTrafficWithoutCanary(&tc.req); got != tc.want {
			t.Fatalf("%s: TakesTrafficWithoutCanary = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRoleAllowed(t *testing.T) {
	if !RoleAllowed(api.ReleaseApproversAdmin, state.OrgRoleAdmin) || RoleAllowed(api.ReleaseApproversAdmin, state.OrgRoleDeveloper) {
		t.Fatal("admin approvers: owners and admins only")
	}
	if !RoleAllowed(api.ReleaseApproversDeveloper, state.OrgRoleDeveloper) || RoleAllowed(api.ReleaseApproversDeveloper, state.OrgRoleViewer) {
		t.Fatal("developer approvers: developers too, never viewers")
	}
}

// adr: 20261021152201 — a release waiting without traffic cannot be given
// traffic by hand past an approval policy; it starts through a schedule.
func TestParkedNeedsCanary(t *testing.T) {
	app := state.App{ID: "app", Slug: "shop"}
	parked := state.Deployment{ID: "dep", Scope: api.DefaultEnvScope, Status: state.DeployLive, TrafficPercentExplicit: true}
	if !ParkedNeedsCanary(testPolicy(), app, parked) {
		t.Fatal("a parked production release of an app with a policy needs a canary")
	}
	inProduction := parked
	inProduction.Scope = "production"
	if !ParkedNeedsCanary(testPolicy(), app, inProduction) {
		t.Fatal("a parked release in the production environment's scope needs a canary too")
	}
	if ParkedNeedsCanary(nil, app, parked) {
		t.Fatal("no policy, no requirement")
	}
	serving := parked
	serving.TrafficPercent = 100
	staging := parked
	staging.Scope = "staging"
	demoted := parked
	demoted.TrafficPercentExplicit = false
	for name, d := range map[string]state.Deployment{"serving": serving, "named scope": staging, "a release demoted to 0%": demoted} {
		if ParkedNeedsCanary(testPolicy(), app, d) {
			t.Fatalf("%s needs no canary", name)
		}
	}
}

// releases is CanaryRequired's store: an app's policy and live deployments.
type releases struct {
	policy    bool
	live      map[string]bool // scope → a live deployment
	decisions []state.ReleaseApproval
}

func (r releases) ListReleaseApprovals(context.Context, string) ([]state.ReleaseApproval, error) {
	return r.decisions, nil
}

func (r releases) ReleaseApprovalPolicy(context.Context, string) (state.ReleaseApprovalPolicy, error) {
	if !r.policy {
		return state.ReleaseApprovalPolicy{}, state.ErrNotFound
	}
	return *testPolicy(), nil
}

func (r releases) LiveDeploymentForScope(_ context.Context, _ string, scope string) (state.Deployment, error) {
	if !r.live[scope] {
		return state.Deployment{}, state.ErrNotFound
	}
	return state.Deployment{Scope: scope, Status: state.DeployLive}, nil
}

// A production release must wait in a canary whichever production scope it
// names, and it is the app's first release only when no production scope has
// one live.
func TestCanaryRequired(t *testing.T) {
	app := state.App{ID: "app", Slug: "shop"}
	serving := releases{policy: true, live: map[string]bool{api.DefaultEnvScope: true}}
	inProduction := releases{policy: true, live: map[string]bool{"production": true}}
	for _, tc := range []struct {
		name               string
		store              releases
		scope, environment string
		want               bool
	}{
		{name: "default scope", store: serving, want: true},
		{name: "production scope", store: serving, scope: "production", want: true},
		{name: "production environment", store: serving, environment: "production", want: true},
		{name: "production after production releases", store: inProduction, environment: "production", want: true},
		{name: "default after production releases", store: inProduction, want: true},
		{name: "named environment", store: serving, environment: "staging"},
		{name: "named scope", store: serving, scope: "staging"},
		{name: "first release", store: releases{policy: true}, scope: "production"},
		{name: "no policy", store: releases{live: map[string]bool{api.DefaultEnvScope: true}}, scope: "production"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CanaryRequired(context.Background(), tc.store, app, tc.scope, tc.environment)
			if err != nil || got != tc.want {
				t.Fatalf("CanaryRequired(%q, %q) = %v, %v; want %v", tc.scope, tc.environment, got, err, tc.want)
			}
		})
	}
}

// heldRelease is a production release reaching its release phase with a
// release command (ADR-20261020085706 amendment 12).
func heldRelease() state.Deployment {
	return state.Deployment{ID: "dep", AppID: "app", Scope: api.DefaultEnvScope, Status: state.DeploySnapshotting,
		ReleaseCommand: []string{"bin/migrate"}, CreatedAt: t0.Add(time.Hour), DeployedByUserID: "deployer"}
}

// A gated release waits for its approvals before its release command, from
// its release phase for the policy's timeout. Releases that would not wait
// in a canary run their command at once.
func TestLoadReleaseCommandWait(t *testing.T) {
	app := state.App{ID: "app", Slug: "shop"}
	serving := releases{policy: true, live: map[string]bool{api.DefaultEnvScope: true}}
	approve := func(who string) state.ReleaseApproval {
		return state.ReleaseApproval{ApproverAccountID: who, Decision: state.ReleaseApprovalApprove, CreatedAt: t0.Add(2 * time.Hour)}
	}
	noCommand := heldRelease()
	noCommand.ReleaseCommand = nil
	staging := heldRelease()
	staging.Scope = "staging"
	live := heldRelease()
	live.Status = state.DeployLive
	held := heldRelease()
	held.StageState = []byte(`{"current":"snapshot_prepare","current_started_at":"2026-10-20T11:00:00Z"}`)
	for _, tc := range []struct {
		name    string
		store   releases
		d       state.Deployment
		now     time.Time
		waits   bool
		state   string
		expires string
	}{
		{name: "waiting", store: serving, d: held, now: t0.Add(2 * time.Hour), waits: true,
			state: api.ReleaseApprovalStateWaiting, expires: "2026-10-20T12:00:00Z"},
		{name: "expired", store: serving, d: held, now: t0.Add(3 * time.Hour), waits: true,
			state: api.ReleaseApprovalStateExpired, expires: "2026-10-20T12:00:00Z"},
		{name: "approved", store: releases{policy: true, live: serving.live, decisions: []state.ReleaseApproval{approve("a"), approve("b")}},
			d: held, now: t0.Add(3 * time.Hour), waits: true, state: api.ReleaseApprovalStateApproved},
		{name: "rejected", store: releases{policy: true, live: serving.live, decisions: []state.ReleaseApproval{{ApproverAccountID: "a", Decision: state.ReleaseApprovalReject}}},
			d: held, now: t0.Add(2 * time.Hour), waits: true, state: api.ReleaseApprovalStateRejected},
		{name: "first release", store: releases{policy: true}, d: held, now: t0.Add(2 * time.Hour)},
		{name: "no policy", store: releases{live: serving.live}, d: held, now: t0.Add(2 * time.Hour)},
		{name: "no release command", store: serving, d: noCommand, now: t0.Add(2 * time.Hour)},
		{name: "staging", store: serving, d: staging, now: t0.Add(2 * time.Hour)},
		{name: "past its release phase", store: serving, d: live, now: t0.Add(2 * time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wait, err := LoadReleaseCommandWait(context.Background(), tc.store, app, tc.d, tc.now)
			if err != nil || wait.Waits != tc.waits {
				t.Fatalf("LoadReleaseCommandWait = %+v, %v; want waits=%v", wait, err, tc.waits)
			}
			if !tc.waits {
				return
			}
			if wait.Status.State != tc.state || (tc.expires != "" && wait.Status.ExpiresAt != tc.expires) {
				t.Fatalf("status = %s expires %q; want %s expires %q", wait.Status.State, wait.Status.ExpiresAt, tc.state, tc.expires)
			}
			if wait.Pending() != (tc.state == api.ReleaseApprovalStateWaiting) {
				t.Fatalf("Pending() = %v for %s", wait.Pending(), tc.state)
			}
		})
	}
}

type holdStart struct {
	at   time.Time
	held bool
}

func (h holdStart) FirstRolloutHoldAt(context.Context, string, string) (time.Time, bool, error) {
	return h.at, h.held, nil
}

// adr: 20261224150000 — a customer stage ends on its requests, so its approval
// timeout runs from the first recorded wait, not from the stage's start.
func TestStatusFromStoreCountsFromTheFirstWaitInACustomerStage(t *testing.T) {
	d := candidate()
	d.TrafficPercent, d.CanaryPreset = 0, "custom"
	d.CanaryStages = []byte(`[{"percent":0,"duration":"1h","audience":{"customers":["acme"]}},{"percent":10,"duration":"5m"},{"percent":100,"duration":"0s"}]`)
	asked := d.CanaryStepStartedAt.Add(30 * time.Hour)
	for _, tc := range []struct {
		name  string
		store holdStart
		now   time.Time
		want  string
	}{
		{"nobody asked yet", holdStart{}, asked, api.ReleaseApprovalStateWaiting},
		{"just asked", holdStart{asked, true}, asked.Add(59 * time.Minute), api.ReleaseApprovalStateWaiting},
		{"asked longer than the timeout ago", holdStart{asked, true}, asked.Add(time.Hour), api.ReleaseApprovalStateExpired},
	} {
		got, err := StatusFromStore(t.Context(), tc.store, testPolicy(), state.App{ID: "app"}, d, nil, tc.now)
		if err != nil || got.State != tc.want || (got.ExpiresAt != "") != tc.store.held {
			t.Errorf("%s: %+v, %v; want %s", tc.name, got, err, tc.want)
		}
	}
	// Any other stage keeps counting from its own start.
	other := candidate()
	got, err := StatusFromStore(t.Context(), holdStart{asked, true}, testPolicy(), state.App{ID: "app"}, other, nil, other.CanaryStepStartedAt.Add(time.Hour))
	if err != nil || got.State != api.ReleaseApprovalStateExpired {
		t.Fatalf("percentage stage: %+v, %v; want expired", got, err)
	}
}
