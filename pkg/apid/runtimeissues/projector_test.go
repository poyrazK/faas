package runtimeissues_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/runtimeissues"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
)

// fakeStore reads events, apps and owners from a MemStore and records the
// occurrences RecordIssue receives (MemStore has no Issues tables).
type fakeStore struct {
	mem      *state.MemStore
	recorded []state.RecordIssueParams
	seen     map[string]bool
}

func (f *fakeStore) ListRuntimeFailureEventsAfter(ctx context.Context, at time.Time, id int64, until time.Time, limit int) ([]state.Event, error) {
	return f.mem.ListRuntimeFailureEventsAfter(ctx, at, id, until, limit)
}

func (f *fakeStore) RuntimeFailureNodeServedOtherDeployment(ctx context.Context, node, instance, deployment string, since, until time.Time) (bool, error) {
	return f.mem.RuntimeFailureNodeServedOtherDeployment(ctx, node, instance, deployment, since, until)
}

func (f *fakeStore) ListDeploymentLivenessFailures(ctx context.Context, deployment string, since, until time.Time, limit int) ([]state.Event, error) {
	return f.mem.ListDeploymentLivenessFailures(ctx, deployment, since, until, limit)
}

func (f *fakeStore) AccountByID(ctx context.Context, id string) (state.Account, error) {
	return f.mem.AccountByID(ctx, id)
}

func (f *fakeStore) OrgByID(ctx context.Context, id string) (state.Org, error) {
	return f.mem.OrgByID(ctx, id)
}

func (f *fakeStore) AppByID(ctx context.Context, id string) (state.App, error) {
	return f.mem.AppByID(ctx, id)
}

func (f *fakeStore) RecordIssue(_ context.Context, p state.RecordIssueParams) (api.IssueEventResponse, error) {
	if f.seen[p.Event.EventID] {
		return api.IssueEventResponse{Duplicate: true}, nil
	}
	f.seen[p.Event.EventID] = true
	f.recorded = append(f.recorded, p)
	return api.IssueEventResponse{}, nil
}

type fixture struct {
	t     *testing.T
	ctx   context.Context
	store *fakeStore
	app   state.App
	now   time.Time
}

func newFixture(t *testing.T, plan api.Plan) *fixture {
	t.Helper()
	ctx := context.Background()
	mem := state.NewMemStore()
	acct, err := mem.CreateAccount(ctx, "owner@example.test", plan)
	if err != nil {
		t.Fatal(err)
	}
	app, err := mem.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "crashy"})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, ctx: ctx, store: &fakeStore{mem: mem, seen: map[string]bool{}}, app: app, now: time.Now().UTC()}
}

func (f *fixture) event(kind string, at time.Time, data map[string]any) {
	f.t.Helper()
	raw, _ := json.Marshal(data)
	if err := f.store.mem.AppendEventAt(f.ctx, "schedd", kind, nil, raw, at); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) instance(node string) string {
	f.t.Helper()
	ins, err := f.store.mem.CreateInstance(f.ctx, f.app.ID, "", "stopped", 512, node, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return ins.ID
}

// otherBootOn records that node completed a boot of another deployment.
func (f *fixture) otherBootOn(node string, at time.Time) {
	f.event("wake.boot_completed", at, map[string]any{"app_id": "other-app", "deployment_id": "other-dep", "node_id": node})
}

func (f *fixture) tick(released bool) *runtimeissues.Projector {
	f.t.Helper()
	gate := func(state.Account, state.App) bool { return released }
	p := runtimeissues.NewProjector(f.store, gate, func() time.Time { return f.now.Add(time.Minute) }, nil, nil)
	if err := p.Tick(f.ctx); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) kinds() []string {
	var out []string
	for _, r := range f.store.recorded {
		out = append(out, r.Event.ExceptionType)
	}
	return out
}

func TestProjectorOpensRuntimeIssuesForAppFailures(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	at := f.now.Add(-5 * time.Minute)
	insA := f.instance("node-a")
	f.otherBootOn("node-a", at.Add(-2*time.Minute))
	f.event("instances.workload_oom_failed", at, map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "instance_id": insA, "peak_mb": 530, "plan_mb": 512})
	f.event("wake.boot_failed", at.Add(time.Second), map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "node_id": "node-a", "reason": "vmm_boot_failed"})
	f.event("instances.liveness_failed", at.Add(2*time.Second), map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "instance_id": insA, "reason": "liveness_timeout"})
	f.event("instances.parked_liveness_exhausted", at.Add(3*time.Second), map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "parked_reason": "liveness_exhausted"})

	f.tick(true)
	got := f.kinds()
	want := []string{issues.RuntimeOutOfMemory, issues.RuntimeBootFailed, issues.RuntimeLivenessFailed, issues.RuntimeRestartLoop}
	if len(got) != len(want) {
		t.Fatalf("recorded %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("recorded %v, want %v", got, want)
		}
	}
	oom := f.store.recorded[0]
	if oom.Title != "Out of memory: the app used 530 MB of its 512 MB plan" || oom.Event.SourceKind != "runtime" ||
		oom.Credential.DeploymentID != "dep-1" || oom.Credential.AppID != f.app.ID || oom.GroupingVersion != issues.RuntimeGroupingVersion {
		t.Fatalf("OOM occurrence = %+v", oom)
	}
	if f.store.recorded[2].Event.ErrorCode != "liveness_timeout" {
		t.Fatalf("liveness error code = %q", f.store.recorded[2].Event.ErrorCode)
	}

	// A restart's look-back reads the same rows again: same event ids.
	f.tick(true)
	if len(f.store.recorded) != len(want) {
		t.Fatalf("a second projector recorded %d occurrences, want the %d duplicates refused", len(f.store.recorded), len(want))
	}
}

// ADR-605 amendment 2: a failure on a node that served no other deployment
// in the window is the node's fault; OOM kills always count.
func TestProjectorFiltersPlatformFailures(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	at := f.now.Add(-5 * time.Minute)
	insB := f.instance("node-b")
	f.otherBootOn("node-b", at.Add(-11*time.Minute)) // outside the window
	f.otherBootOn("node-c", at)                      // another node
	f.event("wake.boot_failed", at, map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "node_id": "node-b", "reason": "vmm_boot_failed"})
	f.event("wake.boot_failed", at, map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "node_id": "node-c", "reason": "record_runtime_failed"})
	f.event("wake.boot_failed", at, map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "node_id": "node-c", "reason": "vmm_boot_failed", "mirror": true})
	f.event("instances.liveness_failed", at, map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "instance_id": insB, "reason": "liveness_timeout"})
	f.event("instances.parked_liveness_exhausted", at.Add(time.Second), map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1"})
	f.event("instances.workload_oom_failed", at, map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "instance_id": insB, "peak_mb": 600, "plan_mb": 512})

	f.tick(true)
	if got := f.kinds(); len(got) != 1 || got[0] != issues.RuntimeOutOfMemory {
		t.Fatalf("recorded %v, want only the OOM kill", got)
	}
}

func TestProjectorNeverCountsConnErr(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	at := f.now.Add(-5 * time.Minute)
	ins := f.instance("node-a")
	f.otherBootOn("node-a", at)
	f.event("instances.liveness_failed", at, map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "instance_id": ins, "reason": "liveness_conn_err"})
	f.event("instances.parked_liveness_exhausted", at.Add(time.Second), map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1"})
	f.tick(true)
	if got := f.kinds(); len(got) != 0 {
		t.Fatalf("recorded %v for the platform's own probe errors", got)
	}
}

func TestProjectorRespectsPlanAndFlag(t *testing.T) {
	for name, tc := range map[string]struct {
		plan     api.Plan
		released bool
	}{
		"free plan":   {api.PlanFree, true},
		"flag not on": {api.PlanPro, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, tc.plan)
			f.event("instances.workload_oom_failed", f.now.Add(-time.Minute), map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "peak_mb": 600, "plan_mb": 512})
			f.tick(tc.released)
			if len(f.store.recorded) != 0 {
				t.Fatalf("recorded %d occurrences", len(f.store.recorded))
			}
		})
	}
}

// While the kill switch is off the cursor moves without reading, so turning
// the flag on later never replays the backlog.
func TestProjectorSkipsBacklogWhileKillSwitchOff(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	f.event("instances.workload_oom_failed", f.now.Add(-time.Minute), map[string]any{"app_id": f.app.ID, "deployment_id": "dep-1", "peak_mb": 600, "plan_mb": 512})
	gate := func(state.Account, state.App) bool { return true }
	clock := f.now.Add(time.Minute)
	p := runtimeissues.NewProjector(f.store, gate, func() time.Time { return clock }, nil, nil)
	on := false
	p.Released = func() bool { return on }
	if err := p.Tick(f.ctx); err != nil {
		t.Fatal(err)
	}
	on = true
	clock = clock.Add(time.Minute)
	if err := p.Tick(f.ctx); err != nil {
		t.Fatal(err)
	}
	if len(f.store.recorded) != 0 {
		t.Fatalf("recorded %d occurrences from before the switch turned on", len(f.store.recorded))
	}
}
