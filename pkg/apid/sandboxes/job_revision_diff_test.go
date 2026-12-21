package sandboxes

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobRevisionEvidence(t *testing.T) {
	def := api.SandboxJobDefinition{Spec: api.CreateSandboxJobRequest{Steps: []api.SandboxJobStep{{Name: "test"}}}}
	var runs []agentstore.SandboxJobReliabilityRun
	for i := range api.SandboxJobRecommendationMinRuns {
		r := failureReceipt(fmt.Sprint(i), "test", 0)
		r.SnapshotSHA = strings.Repeat("a", 64)
		start := *r.Progress.Steps[0].StartedAt
		end := start.Add(time.Duration(i) * time.Second)
		r.Progress.Timeline = []api.SandboxJobPhase{{Name: api.SandboxJobPhaseCommand, StartedAt: start, FinishedAt: &end}}
		runs = append(runs, r)
	}
	other := slices.Clone(runs)
	other[0].Progress.Quality = &api.SandboxJobQuality{Passed: false}
	other[1].InfrastructureRetry = 1
	out := compareJobRevisions(def, def, other, runs)
	if out.Confidence != "sufficient" || out.ComparablePairs != len(runs) || out.Current.Successes != len(runs)-1 ||
		out.Current.RetriedJobs != 1 || out.Current.TimedJobs != len(runs) || *out.Current.MedianCommandMS != 2000 {
		t.Fatalf("quality and retry counts %+v", out)
	}
	for _, tc := range []struct {
		name   string
		change func(*agentstore.SandboxJobReliabilityRun)
	}{
		{"source", func(r *agentstore.SandboxJobReliabilityRun) { r.SnapshotSHA = strings.Repeat("b", 64) }},
		{"build", func(r *agentstore.SandboxJobReliabilityRun) { r.BuildID = "different" }},
		{"memory", func(r *agentstore.SandboxJobReliabilityRun) { r.RAMMB *= 2 }},
		{"network", func(r *agentstore.SandboxJobReliabilityRun) { r.Network = "different" }},
		{"inputs", func(r *agentstore.SandboxJobReliabilityRun) { r.ExtraInputs = true }},
	} {
		current := slices.Clone(runs)
		tc.change(&current[0])
		got := compareJobRevisions(def, def, current, runs)
		if got.Confidence != "incomparable" || got.ComparablePairs != len(runs)-1 || !slices.Contains(got.Reasons, "unmatched_runs") {
			t.Fatalf("ignored %s mismatch %+v", tc.name, got)
		}
	}
	other[0].Progress.Timeline = nil
	got := compareJobRevisions(def, def, other, runs)
	if got.Confidence != "insufficient" || !slices.Contains(got.Reasons, "incomplete_measurements") ||
		got.Current.ComputeJobs != len(runs)-1 || *got.Current.MedianCommandMS != 2500 {
		t.Fatalf("missing timing counted as zero %+v", got)
	}
}

func TestSandboxJobRevisionStepOrder(t *testing.T) {
	a, b, c := api.SandboxJobStep{Name: "a"}, api.SandboxJobStep{Name: "b"}, api.SandboxJobStep{Name: "c"}
	base := []api.SandboxJobStep{a, b}
	if got := revisionStepChanges([]api.SandboxJobStep{c, a, b}, base); len(got) != 1 || got[0].Name != "c" || got[0].Change != "added" {
		t.Fatalf("insertion %+v", got)
	}
	got := revisionStepChanges([]api.SandboxJobStep{b, a}, base)
	if len(got) != 2 || got[0].Name != "b" || got[0].Baseline.Position != 2 || got[0].Current.Position != 1 ||
		!slices.Equal(got[1].ChangedFields, []string{"position"}) {
		t.Fatalf("movement %+v", got)
	}
}

func TestSandboxJobRevisionFailureEvidence(t *testing.T) {
	spec := api.CreateSandboxJobRequest{JUnitFile: "tests.xml", Steps: []api.SandboxJobStep{{Name: "retired"}}}
	run := failureReceipt("old", "retired", 7)
	run.Progress.JUnit = &agentstore.SandboxJobJUnit{Status: "parsed", Cases: []agentstore.SandboxJobTestCase{
		{Name: "absent", Failed: true}, {Name: "recovered", Failed: true}, {Name: "persistent", Failed: true},
	}}
	base := indexJobFailures(spec, []agentstore.SandboxJobReliabilityRun{run})
	next := failureReceipt("new", "replacement", 0)
	next.Progress.JUnit = &agentstore.SandboxJobJUnit{Status: "parsed", Cases: []agentstore.SandboxJobTestCase{
		{Name: "recovered"}, {Name: "persistent", Failed: true},
	}}
	changes, omitted := revisionFailureChanges(indexJobFailures(spec, []agentstore.SandboxJobReliabilityRun{next}), base)
	got := map[string]string{}
	for _, c := range changes {
		got[c.Step+c.TestName] = c.Change
	}
	if len(changes) != 3 || omitted != 0 || got["absent"] != "only_baseline" || got["retired"] != "only_baseline" || got["recovered"] != "resolved" {
		t.Fatalf("unsupported resolution %+v", changes)
	}
	// Match all retained signatures before truncating the response.
	next.Progress.JUnit.Cases = nil
	for i := range api.SandboxJobFailureGroupsMax + 3 {
		next.Progress.JUnit.Cases = append(next.Progress.JUnit.Cases, agentstore.SandboxJobTestCase{Name: fmt.Sprint(i), Failed: true})
	}
	many := indexJobFailures(spec, []agentstore.SandboxJobReliabilityRun{next})
	rows, omitted := revisionFailureChanges(many, indexJobFailures(spec, nil))
	if len(rows) != api.SandboxJobFailureGroupsMax || omitted != 3 || rows[0].Change != "only_current" {
		t.Fatalf("limit %d omitted %d", len(rows), omitted)
	}
	next.Progress.JUnit.Cases = next.Progress.JUnit.Cases[:1]
	rows, omitted = revisionFailureChanges(indexJobFailures(spec, []agentstore.SandboxJobReliabilityRun{next}), many)
	if omitted != 2 || slices.ContainsFunc(rows, func(c api.SandboxJobRevisionFailureChange) bool { return c.TestName == "0" }) {
		t.Fatalf("missed shared fingerprint, omitted %d", omitted)
	}
}
