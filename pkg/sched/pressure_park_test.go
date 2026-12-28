// adr: 643

package sched_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func pressureInstance(id, app string, idle time.Duration, now time.Time) sched.InstanceInfo {
	return sched.InstanceInfo{
		Instance: id, AppID: app, Plan: api.PlanPro, State: state.StateRunning, RAMMB: 1024,
		NodeID: "n1", Started: now.Add(-10 * time.Minute), LastRequest: now.Add(-idle),
	}
}

func TestSelectPressureParkCandidatesKeepsReapingExemptions(t *testing.T) {
	now := time.Now()
	floored := pressureInstance("floored", "floor-app", time.Hour, now)
	floored.MinInstances = 1
	busy := pressureInstance("busy", "busy-app", time.Hour, now)
	busy.InflightRequests = 1
	young := pressureInstance("young", "young-app", time.Hour, now)
	young.Started = now.Add(-10 * time.Second)
	reserved := pressureInstance("reserved", "reserved-app", time.Hour, now)
	reserved.EvictionPriority = string(api.EvictionPriorityReserved)
	service := pressureInstance("service", "service-app", time.Hour, now)
	service.Mode = string(state.InstanceModeService)
	scale := pressureInstance("scale", "scale-app", 2*time.Hour, now)
	scale.Plan = api.PlanScale
	got := sched.SelectPressureParkCandidates(now, []sched.InstanceInfo{
		floored, busy, young, reserved, service, scale,
		pressureInstance("recent", "recent-app", 5*time.Second, now),
		pressureInstance("idle-newer", "a", 2*time.Minute, now),
		pressureInstance("idle-older", "b", 20*time.Minute, now),
	})
	var ids []string
	for _, c := range got {
		ids = append(ids, c.Instance)
	}
	want := []string{"idle-older", "idle-newer", "scale"}
	if len(ids) != len(want) {
		t.Fatalf("candidates = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("candidates = %v, want %v (LRU, Scale plan last)", ids, want)
		}
	}
}

func TestSelectPressureParkCandidatesParksOnlyAboveTheFloor(t *testing.T) {
	now := time.Now()
	a := pressureInstance("a1", "app", time.Hour, now)
	a.MinInstances = 1
	b := pressureInstance("a2", "app", 2*time.Hour, now)
	b.MinInstances = 1
	got := sched.SelectPressureParkCandidates(now, []sched.InstanceInfo{a, b})
	if len(got) != 1 || got[0].Instance != "a2" {
		t.Fatalf("candidates = %+v, want only the older of two instances above a floor of 1", got)
	}
}

func TestClaimPressureParkCandidate(t *testing.T) {
	now := time.Now()
	e := &sched.Engine{}
	e.PublishPressureParkCandidates([]sched.PressureParkCandidate{
		{Instance: "own", AppID: "waking-app", RAMMB: 2048},
		{Instance: "small", AppID: "x", RAMMB: 256},
		{Instance: "large", AppID: "y", RAMMB: 1024},
	}, now)
	c, ok := e.ClaimPressureParkCandidate("waking-app", 1024, now)
	if !ok || c.Instance != "large" {
		t.Fatalf("first claim = %+v %v, want the candidate that fits the request, never the waking app's own", c, ok)
	}
	c, ok = e.ClaimPressureParkCandidate("waking-app", 1024, now)
	if !ok || c.Instance != "small" {
		t.Fatalf("second claim = %+v %v, want the remaining candidate", c, ok)
	}
	if _, ok := e.ClaimPressureParkCandidate("waking-app", 1024, now); ok {
		t.Fatal("a third claim succeeded; claimed candidates must not be handed out twice")
	}
	e.PublishPressureParkCandidates([]sched.PressureParkCandidate{{Instance: "z", AppID: "z", RAMMB: 1024}}, now)
	if _, ok := e.ClaimPressureParkCandidate("waking-app", 1024, now.Add(sched.PressureParkFreshness+time.Second)); ok {
		t.Fatal("a stale reaper view was used")
	}
}

func TestParkForCapacityOnlyForGatewayCapacityRefusals(t *testing.T) {
	e := &sched.Engine{}
	e.PublishPressureParkCandidates([]sched.PressureParkCandidate{{Instance: "idle", AppID: "other", RAMMB: 1024}}, time.Now())
	for _, tc := range []struct {
		trigger string
		err     error
	}{
		{sched.TriggerGateway, nil},
		{sched.TriggerGateway, api.NewProblem(429, api.CodePlanLimitConcur, "Concurrency limit", "at cap")},
		{sched.TriggerGateway, errors.New("vmm unreachable")},
		{"floor.deployment", api.ErrCapacity("placement: no active compute_node fits")},
	} {
		if e.ParkForCapacity(context.Background(), "app", tc.trigger, tc.err) {
			t.Fatalf("trigger=%s err=%v parked an instance", tc.trigger, tc.err)
		}
	}
}

// production-us hunt #5 (H5-32): a full node refused a gateway wake while an
// idle instance of another app held the slot. The refused wake now parks
// that instance (snapshot, so its next wake restores) and places.
func TestGatewayWakeParksAnIdleInstanceWhenTheNodeIsFull(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	_, app, _ := sched.SeedApp(t, store, api.PlanPro, 128, 1)
	vacct, err := store.CreateAccount(ctx, "victim@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	victim, err := store.CreateApp(ctx, state.App{AccountID: vacct.ID, Slug: "victim", RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 600})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateDeployment(ctx, state.Deployment{AppID: victim.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:abc", Status: state.DeployLive}); err != nil {
		t.Fatal(err)
	}
	vmm := &sched.FakeVMM{}
	e := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
	idle, err := e.Wake(ctx, victim.ID, "", "", "")
	if err != nil {
		t.Fatalf("wake victim: %v", err)
	}
	idleSince := time.Now().Add(-10 * time.Minute)
	if _, err := store.TouchInstancesLastSeen(ctx, []state.InstanceTouch{{InstanceID: idle.InstanceID, LastRequest: idleSince}}); err != nil {
		t.Fatal(err)
	}
	// Fill the node's vCPU budget around the idle instance.
	for i := 0; e.Ledger().Admit(sched.Request{
		Instance: "fill-" + strconv.Itoa(i), AppID: "fill-app-" + strconv.Itoa(i),
		Plan: api.PlanFree, RAMMB: 8, VCPU: 1, MaxConcurrency: 1, NodeID: (*e.DefaultLocalNodeID()),
	}) == nil; i++ {
	}
	e.PublishPressureParkCandidates([]sched.PressureParkCandidate{{
		Instance: idle.InstanceID, AppID: victim.ID, NodeID: (*e.DefaultLocalNodeID()), Plan: api.PlanPro, RAMMB: 128, LastActivity: idleSince,
	}}, time.Now())

	if _, err := e.Wake(ctx, app.ID, "", "", "floor.deployment"); !sched.IsFleetCapacityRefusal(err) {
		t.Fatalf("background wake err = %v, want the capacity refusal (only gateway wakes park others)", err)
	}
	res, err := e.Wake(ctx, app.ID, "", "", sched.TriggerGateway)
	if err != nil {
		t.Fatalf("gateway wake: %v, want it placed after parking the idle instance", err)
	}
	if res.InstanceID == "" || (*vmm.Snapshots()) != 1 {
		t.Fatalf("result=%+v snapshots=%d, want a placed instance and one park snapshot", res, (*vmm.Snapshots()))
	}
	row, err := store.InstanceByID(ctx, idle.InstanceID)
	if err != nil || row.State != string(state.StateParked) {
		t.Fatalf("idle instance state = %q (%v), want parked", row.State, err)
	}
}

// production-us hunt #6 (H5-59): a new rollout moved the previous deployment
// of a traffic split to 0%, but its warm instance kept a slot. With the
// serving instance it filled max_concurrency plus the rollout grant, so every
// smoke wake of the candidate was refused and the deploy failed. The refused
// admission now parks the idle zero-traffic instance and admits.
func TestAdmissionAtCapParksAnIdleZeroTrafficSibling(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	_, app, serving := sched.SeedApp(t, store, api.PlanScale, 256, 1)
	staged, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:def", Status: state.DeployLive,
		TrafficPercent: 0, TrafficPercentExplicit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if staged, err = store.DeploymentByID(ctx, staged.ID); err != nil || staged.TrafficPercent != 0 {
		t.Fatalf("staged deployment traffic = %d (%v), want 0", staged.TrafficPercent, err)
	}
	candidate, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:123", Status: state.DeploySnapshotting,
		TrafficPercent: 0, TrafficPercentExplicit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	vmm := &sched.FakeVMM{}
	e := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
	servingIns, err := e.AdmitInstance(ctx, app.ID, serving.ID, "", sched.TriggerGateway)
	if err != nil || servingIns.InstanceID == "" {
		t.Fatalf("admit serving: %+v %v", servingIns, err)
	}
	stagedIns, err := e.AdmitInstance(ctx, app.ID, staged.ID, "", sched.TriggerGateway)
	if err != nil || stagedIns.InstanceID == "" {
		t.Fatalf("admit staged (rollout grant): %+v %v", stagedIns, err)
	}
	(*
	// Both instances are idle; the clock moves past the park guards.
	e.Now()) = func() time.Time { return time.Now().Add(10 * time.Minute) }

	res, err := e.AdmitInstance(ctx, app.ID, candidate.ID, "", sched.TriggerDeploymentSmoke)
	if err != nil || res.AtCapacity || res.InstanceID == "" {
		t.Fatalf("candidate admission = %+v, %v; want admitted after parking the zero-traffic instance", res, err)
	}
	if row, err := store.InstanceByID(ctx, stagedIns.InstanceID); err != nil || row.State != string(state.StateParked) {
		t.Fatalf("zero-traffic instance state = %q (%v), want parked", row.State, err)
	}
	if row, err := store.InstanceByID(ctx, servingIns.InstanceID); err != nil || row.State != string(state.StateRunning) {
		t.Fatalf("serving instance state = %q (%v), want running", row.State, err)
	}
}

// The serving deployment, the requested deployment and busy instances keep
// their slots: a refusal with nothing idle at 0% stays a refusal.
func TestParkZeroTrafficSiblingKeepsServingAndBusyInstances(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	_, app, serving := sched.SeedApp(t, store, api.PlanScale, 256, 2)
	vmm := &sched.FakeVMM{}
	e := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
	for range 2 {
		if res, err := e.AdmitInstance(ctx, app.ID, serving.ID, "", sched.TriggerGateway); err != nil || res.InstanceID == "" {
			t.Fatalf("admit serving: %+v %v", res, err)
		}
	}
	(*e.Now()) = func() time.Time { return time.Now().Add(10 * time.Minute) }
	if e.ParkZeroTrafficSibling(ctx, app.ID, "", true) {
		t.Fatal("parked an instance of the serving deployment")
	}
	if (*vmm.Snapshots()) != 0 {
		t.Fatalf("snapshots = %d, want none", (*vmm.Snapshots()))
	}
}

// prod 2026-11-21 (MCP redeploys): a promotion leaves the previous release
// live at 0%, and its instance kept answering long-lived sessions, so it was
// never idle. Every smoke wake of the next release was refused at the cap
// until verification gave up. A smoke admission now parks the busy
// zero-traffic instance; an ordinary gateway admission still leaves it.
// adr: 199 (rollout concurrency grant); spec: §6.2 invariant 1
func TestSmokeAdmissionParksABusyZeroTrafficSibling(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	_, app, serving := sched.SeedApp(t, store, api.PlanScale, 256, 1)
	previous, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:prev", Status: state.DeployLive,
		TrafficPercent: 0, TrafficPercentExplicit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:next", Status: state.DeploySnapshotting,
		TrafficPercent: 0, TrafficPercentExplicit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	vmm := &sched.FakeVMM{}
	e := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
	if res, err := e.AdmitInstance(ctx, app.ID, serving.ID, "", sched.TriggerGateway); err != nil || res.InstanceID == "" {
		t.Fatalf("admit serving: %+v %v", res, err)
	}
	busy, err := e.AdmitInstance(ctx, app.ID, previous.ID, "", sched.TriggerGateway)
	if err != nil || busy.InstanceID == "" {
		t.Fatalf("admit previous (rollout grant): %+v %v", busy, err)
	}
	later := time.Now().Add(10 * time.Minute)
	(*e.Now()) = func() time.Time { return later }
	// The previous release's instance answered a request a moment ago.
	if _, err := store.TouchInstancesLastSeen(ctx, []state.InstanceTouch{{InstanceID: busy.InstanceID, LastRequest: later.Add(-time.Second)}}); err != nil {
		t.Fatal(err)
	}
	if e.ParkZeroTrafficSibling(ctx, app.ID, candidate.ID, false) {
		t.Fatal("a gateway admission parked a busy zero-traffic instance")
	}
	res, err := e.AdmitInstance(ctx, app.ID, candidate.ID, "", sched.TriggerDeploymentSmoke)
	if err != nil || res.AtCapacity || res.InstanceID == "" {
		t.Fatalf("smoke admission = %+v, %v; want admitted after parking the busy zero-traffic instance", res, err)
	}
	if row, err := store.InstanceByID(ctx, busy.InstanceID); err != nil || row.State != string(state.StateParked) {
		t.Fatalf("zero-traffic instance state = %q (%v), want parked", row.State, err)
	}
}

// adr: 20261224150000 — a canary in its customer stage is live at 0% and
// serves its customers: no smoke of another deployment parks it.
func TestSmokeAdmissionKeepsACustomerStage(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	_, app, _ := sched.SeedApp(t, store, api.PlanScale, 256, 1)
	stage, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:stage", Status: state.DeployLive,
		TrafficPercent: 0, TrafficPercentExplicit: true, RolloutState: "rolling_out", CanaryPreset: "custom", CanaryTotalSteps: 3,
		CanaryStages: []byte(`[{"percent":0,"duration":"1h","audience":{"customers":["acme"]}},{"percent":10,"duration":"5m"},{"percent":100,"duration":"0s"}]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.DeploymentByID(ctx, stage.ID); err != nil || !got.InCanaryAudienceStage() {
		t.Fatalf("fixture is not in a customer stage: %+v, %v", got, err)
	}
	e := sched.XNewEngine(t, store, &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	if res, err := e.AdmitInstance(ctx, app.ID, stage.ID, "", sched.TriggerGateway); err != nil || res.InstanceID == "" {
		t.Fatalf("admit customer stage: %+v %v", res, err)
	}
	(*e.Now()) = func() time.Time { return time.Now().Add(10 * time.Minute) }
	if e.ParkZeroTrafficSibling(ctx, app.ID, "", true) {
		t.Fatal("a smoke parked the instance serving the chosen customers")
	}
}
