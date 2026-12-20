package sandboxes_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type revisionHistoryFixture struct {
	*definitionFixture
	history map[int][]agentstore.SandboxJobReliabilityRun
	reads   []int
	fail    int
}

func (s *revisionHistoryFixture) SandboxJobReliabilityHistory(_ context.Context, owner string, ref api.SandboxJobDefinitionRef) ([]agentstore.SandboxJobReliabilityRun, error) {
	if owner != account || ref.Name != "ci" || ref.Revision == 0 {
		return nil, agentstore.ErrNotFound
	}
	s.reads = append(s.reads, ref.Revision)
	if s.fail == ref.Revision {
		return nil, errors.New("private storage error")
	}
	return s.history[ref.Revision], nil
}

func newRevisionHistory(t *testing.T) (*stepFixture, *revisionHistoryFixture) {
	t.Helper()
	f := newStepFixture(t)
	s := &revisionHistoryFixture{definitionFixture: &definitionFixture{sandboxJobFixtureStore: f.jobs}, history: make(map[int][]agentstore.SandboxJobReliabilityRun)}
	f.h.Jobs = s
	spec := api.CreateSandboxJobRequest{TimeoutSeconds: 40, Steps: []api.SandboxJobStep{
		{Name: "test", Command: []string{"private-old"}, Retries: 1, TimeoutSeconds: 20},
		{Name: "legacy", Command: []string{"private-legacy"}},
	}}
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err != nil {
		t.Fatal(err)
	}
	spec.TimeoutSeconds = 60
	spec.RAMMB = 1024
	spec.Steps = []api.SandboxJobStep{
		{Name: "prepare", Command: []string{"private-prepare"}},
		{Name: "test", Command: []string{"private-new"}, Retries: 2, TimeoutSeconds: 30, RetryBackoffSeconds: 5, RetryMinRuntimeSeconds: 10, RetryReserveSeconds: 15},
	}
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err != nil {
		t.Fatal(err)
	}
	return f, s
}

func revisionRun(id string, ms int, codes ...int) agentstore.SandboxJobReliabilityRun {
	r := retryRun(id, codes...)
	start := *r.Progress.Steps[0].StartedAt
	end := start.Add(time.Duration(ms) * time.Millisecond)
	r.Progress.Timeline = []api.SandboxJobPhase{{Name: api.SandboxJobPhaseCommand, StartedAt: start, FinishedAt: &end}}
	r.Progress.Outcome = &api.SandboxJobOutcome{Category: api.SandboxJobOutcomeCommand}
	r.SnapshotSHA = strings.Repeat("a", 64)
	return r
}

func TestSandboxJobRevisionComparison(t *testing.T) {
	f, s := newRevisionHistory(t)
	s.history[1] = []agentstore.SandboxJobReliabilityRun{revisionRun("old-fail", 4000, 7), revisionRun("old-retry", 6000, 7, 0)}
	s.history[2] = []agentstore.SandboxJobReliabilityRun{revisionRun("new-pass", 1000, 0), revisionRun("new-fail", 3000, 75), revisionRun("cancel", 20000, 7, 7)}
	s.history[2][2].State = api.SandboxJobCancelled
	got, err := f.client.CompareSandboxJobRevisions(t.Context(), "ci", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.reads, []int{2, 1}) || len(f.store.sessions) != 0 || len(s.defs) != 2 || got.Window != 20 ||
		got.Current.Definition.Revision != 2 || got.Baseline.Definition.Revision != 1 || got.Current.Cancelled != 1 || got.Current.Jobs != 3 ||
		got.Current.Successes != 1 || got.Baseline.RetriedJobs != 1 || got.ComparablePairs != 2 || got.Confidence != "insufficient" {
		t.Fatalf("unexpected history %+v reads %v", got, s.reads)
	}
	a, b, d := got.Current, got.Baseline, got.Delta
	for _, v := range []struct {
		value *float64
		want  float64
	}{
		{a.MedianCommandMS, 2000}, {b.MedianCommandMS, 5000}, {d.MedianCommandMS, -3000},
		{a.MeanComputeMBSeconds, 2048}, {b.MeanComputeMBSeconds, 5120}, {d.MeanComputeMBSeconds, -3072},
		{a.SuccessRate, 0.5}, {d.SuccessRate, 0}, {a.RetryRate, 0}, {d.RetryRate, -0.5},
	} {
		if v.value == nil || *v.value != v.want {
			t.Fatalf("expected %v in %+v", v.want, got)
		}
	}
	if !slices.Equal(got.ChangedFields, []string{"ram_mb", "timeout_seconds"}) || len(got.Steps) != 3 || got.Steps[0].Change != "added" ||
		got.Steps[1].Change != "modified" || got.Steps[2].Change != "removed" || got.Steps[1].Current.RetryReserveSeconds != 15 ||
		got.Steps[1].Baseline.TimeoutSeconds != 20 || !slices.Equal(got.Steps[1].ChangedFields, []string{"command", "retries", "retry_backoff_seconds", "retry_min_runtime_seconds", "retry_reserve_seconds", "timeout_seconds"}) {
		t.Fatalf("configuration %+v", got)
	}
	changes := map[int]string{}
	for _, g := range got.FailureChanges {
		changes[g.ExitCode] = g.Change
	}
	if len(changes) != 2 || changes[75] != "new" || changes[7] != "resolved" {
		t.Fatalf("failure changes %+v", got.FailureChanges)
	}
	data, _ := json.Marshal(got)
	if strings.Contains(string(data), "private-") || strings.Contains(string(data), s.history[1][0].SnapshotSHA) {
		t.Fatal("comparison exposed input values")
	}
	// Explicit selectors retain their direction even after another save.
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", api.CreateSandboxJobRequest{Command: []string{"other"}}); err != nil {
		t.Fatal(err)
	}
	back, err := f.client.CompareSandboxJobRevisions(t.Context(), "ci", 1, 2)
	if err != nil || back.Delta.MedianCommandMS == nil || *back.Delta.MedianCommandMS != 3000 || !slices.Equal(s.reads, []int{2, 1, 1, 2}) {
		t.Fatalf("reverse %+v %v", back, err)
	}
}

func TestSandboxJobRevisionComparisonValidation(t *testing.T) {
	f, s := newRevisionHistory(t)
	for _, tc := range []struct {
		query  string
		status int
	}{
		{"revision=0", 400}, {"baseline=-1", 400}, {"revision=1", 400}, {"revision=2&baseline=2", 400}, {"baseline=2", 400},
		{"revision=2&revision=2", 400}, {"baseline=1&baseline=1", 400}, {"baseline=1;revision=2", 400}, {"baseline=abc", 400},
		{"revision=257", 400}, {"baseline=257", 400}, {"other=1", 400}, {"revision=3", 404}, {"baseline=3", 404},
	} {
		r := httptest.NewRequest(http.MethodGet, "/compare?"+tc.query, nil)
		r.SetPathValue("name", "ci")
		w := httptest.NewRecorder()
		f.h.CompareJobRevisions(w, r, pro())
		if w.Code != tc.status || len(s.reads) != 0 {
			t.Fatalf("%s gave %d %s, reads %v", tc.query, w.Code, w.Body, s.reads)
		}
	}
	got, err := f.client.CompareSandboxJobRevisions(t.Context(), "ci", 2, 1)
	if err != nil || got.Confidence != "insufficient" || got.Current.SuccessRate != nil || got.Delta.MedianCommandMS != nil ||
		got.Delta.MeanComputeMBSeconds != nil || got.FailureChanges == nil || len(got.Steps) != 3 {
		t.Fatalf("empty history %+v %v", got, err)
	}
	s.fail = 1
	if _, err := f.client.CompareSandboxJobRevisions(t.Context(), "ci", 2, 1); err == nil || strings.Contains(err.Error(), "private storage error") {
		t.Fatalf("failed history read %v", err)
	}
}
