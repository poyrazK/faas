package deploytiming

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectOverlappingStages(t *testing.T) {
	base := time.Date(2026, 11, 13, 0, 0, 0, 0, time.UTC)
	at := func(ms int) *time.Time { return new(base.Add(time.Duration(ms) * time.Millisecond)) }
	raw, err := json.Marshal(state.StageState{
		HostingVerification: &state.HostingVerificationProgress{StartedAt: *at(4000), CompletedAt: at(4800), Attempts: 2},
		History: []state.StageStateItem{
			{Name: state.StageImageBuild, StartedAt: at(500), EndedAt: at(3000), Status: "completed"},
			{Name: state.StageImageBuild, StartedAt: at(3100), EndedAt: at(3300), Status: "completed"},
			{Name: state.StageSnapshotPrepare, StartedAt: at(3300), EndedAt: at(4999), Status: "completed"},
			{Name: state.StageReadiness, StartedAt: at(4999), EndedAt: at(5000), Status: "completed"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	d := state.Deployment{ID: "d", BuildID: "b", CreatedAt: base, StageState: raw}
	b := state.Build{ID: "b", DeploymentID: "d", Status: state.BuildSucceeded,
		EnqueuedAt: *at(100), StartedAt: *at(500), FinishedAt: *at(2500)}
	got := Project(d, b)
	if got == nil || got.BuildQueueMS == nil || *got.BuildQueueMS != 400 ||
		got.BuildExecutionMS == nil || *got.BuildExecutionMS != 2000 ||
		got.PostBuildImageMS == nil || *got.PostBuildImageMS != 500 ||
		got.HostingVerificationMS == nil || *got.HostingVerificationMS != 800 ||
		got.TimeToReadyMS == nil || *got.TimeToReadyMS != 5000 {
		body, _ := json.Marshal(got)
		t.Fatalf("unexpected intervals: %s", body)
	}
	b.DeploymentID = "another"
	got = Project(d, b)
	if got == nil || got.TimeToReadyMS == nil || got.BuildExecutionMS != nil || got.PostBuildImageMS != nil || got.BuildQueueMS != nil {
		t.Fatal("attributed a different deployment's build or lost stage timings")
	}
}

func TestProjectPartialData(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	d := state.Deployment{ID: "d", CreatedAt: base, BuildID: "b"}
	for _, raw := range []string{"", "{", "{}", `{"history":[
		{"name":"readiness","status":"failed","ended_at":"2026-01-01T00:00:00Z"},
		{"name":"readiness","status":"completed","ended_at":"2020-01-01T00:00:00Z"},
		{"name":"readiness","status":"completed"}],
		"hosting_verification":{"started_at":"2026-01-01T00:00:00Z"}}`} {
		d.StageState = json.RawMessage(raw)
		if Project(d, state.Build{}) != nil {
			t.Errorf("invented measurements for %q", raw)
		}
	}
	d.StageState = json.RawMessage("{")
	b := state.Build{ID: "b", DeploymentID: "d", EnqueuedAt: base, StartedAt: base, FinishedAt: base.Add(-time.Second)}
	wire, err := json.Marshal(Project(d, b))
	if err != nil || string(wire) != `{"build_queue_ms":0}` {
		t.Fatalf("zero queue vs unavailable execution: %s, %v", wire, err)
	}
}

func TestProjectPreemptedBuild(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	d := state.Deployment{ID: "d", BuildID: "b"}
	b := state.Build{ID: "b", DeploymentID: "d", Preemptions: 1, EnqueuedAt: base,
		StartedAt: base.Add(32 * time.Second), FinishedAt: base.Add(35 * time.Second)}
	got := Project(d, b)
	if got == nil || got.BuildQueueMS != nil || got.BuildExecutionMS == nil || *got.BuildExecutionMS != 3000 {
		t.Fatalf("expected only the last execution, got %+v", got)
	}
}

func TestInterruptedWorkerDoesNotInflateQueue(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	d := state.Deployment{ID: "d", BuildID: "b"}
	b := state.Build{ID: "b", DeploymentID: "d", WasRequeued: true, EnqueuedAt: base,
		StartedAt: base.Add(time.Minute), FinishedAt: base.Add(61 * time.Second)}
	if got := Project(d, b); got == nil || got.BuildQueueMS != nil || got.BuildExecutionMS == nil || *got.BuildExecutionMS != 1000 {
		t.Fatalf("reclaimed build timing = %+v", got)
	}
}
