package sandboxes_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobMatchedGateUsesNewestComparableJobs(t *testing.T) {
	f, s := newRevisionHistory(t)
	// The first baseline is unrelated. Five comparable successes follow,
	// then fourteen older failed jobs with much longer commands and retries.
	unrelated := revisionRun("other", 100, 0)
	unrelated.BuildID = "private-build"
	s.history[1] = []agentstore.SandboxJobReliabilityRun{unrelated}
	var want []api.SandboxJobGatePair
	for i := range 5 {
		id := strconv.Itoa(i)
		s.history[1] = append(s.history[1], revisionRun("base"+id, 10000, 0))
		s.history[2] = append(s.history[2], revisionRun("target"+id, 12000, 0))
		want = append(want, api.SandboxJobGatePair{CurrentJobID: "target" + id, BaselineJobID: "base" + id})
	}
	s.history[2][0] = revisionRun("target0", 12000, 7, 0)
	s.history[2][4] = revisionRun("target4", 12000, 7)
	for i := range 14 {
		s.history[1] = append(s.history[1], revisionRun("old"+strconv.Itoa(i), 60000, 7, 7))
	}
	limit := 20
	req := api.SandboxJobDefinitionGateRequest{MaxRuntimeGrowthPercent: &limit, MaxComputeGrowthPercent: &limit, MaxSuccessRateDropPoints: &limit, MaxRetryRateGrowthPoints: &limit}
	evaluate := func() api.SandboxJobDefinitionGateResult {
		t.Helper()
		s.reads = nil
		got, err := f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
		if err != nil || got.Baseline == nil || !slices.Equal(s.reads, []int{2, 1}) || len(f.store.sessions) != 0 {
			t.Fatalf("gate %+v reads %v err %v", got, s.reads, err)
		}
		return got
	}
	for _, mode := range []string{"", "strict"} {
		req.ComparisonMode = mode
		got := evaluate()
		if got.ComparisonMode != "strict" || got.Matching != nil || got.Outcome != "not_evaluated" || got.Reason != "incomparable_work" || got.Baseline.Jobs != 20 || got.ComparablePairs != 5 {
			t.Fatalf("strict mode %+v", got)
		}
	}
	req.ComparisonMode = "matched"
	got := evaluate()
	if got.ComparisonMode != "matched" || got.Matching == nil || got.Outcome != "passed" || got.MinRuns != 5 || got.ComparablePairs != 5 || got.Baseline.Jobs != 5 ||
		got.Baseline.Successes != 5 || got.Baseline.RetriedJobs != 0 || len(got.Checks) != 4 || !slices.Equal(got.Matching.Pairs, want) ||
		len(got.Matching.ExcludedBaseline) != 15 || got.Matching.ExcludedBaseline[0] != "other" || len(got.Matching.UnmatchedCurrent) != 0 {
		t.Fatalf("matched %+v baseline %+v matching %+v", got, got.Baseline, got.Matching)
	}
	for _, check := range got.Checks {
		if check.Outcome != "passed" || check.Observed == nil || *check.Observed != 20 {
			t.Fatalf("selected metrics %+v", check)
		}
	}
	body, _ := json.Marshal(got)
	if strings.Contains(string(body), "private-") || strings.Contains(string(body), unrelated.SnapshotSHA) {
		t.Fatal("disclosed workload inputs")
	}
	limit = 19
	req.Mode = "warn"
	got = evaluate()
	if got.Outcome != "warning" || got.SuggestedRollback == nil || got.Matching == nil || !slices.Equal(got.Matching.Pairs, want) {
		t.Fatalf("warning %+v", got)
	}
	// The ordinary comparison still describes the entire retained window.
	full, err := f.client.CompareSandboxJobRevisions(t.Context(), "ci", 0, 0)
	if err != nil || full.Baseline.Jobs != 20 || full.ComparablePairs != 5 || full.Confidence != "incomparable" {
		t.Fatalf("comparison %+v %v", full, err)
	}
}

func TestSandboxJobMatchedGateMinimumAndWorkloadOrder(t *testing.T) {
	f, s := newRevisionHistory(t)
	run := func(id, build string) agentstore.SandboxJobReliabilityRun {
		r := revisionRun(id, 1000, 0)
		r.BuildID = build
		return r
	}
	s.history[1] = []agentstore.SandboxJobReliabilityRun{run("b1", "b"), run("a1", "a"), run("b2", "b"), run("a2", "a")}
	s.history[2] = []agentstore.SandboxJobReliabilityRun{run("target-a", "a"), run("target-b", "b")}
	minimum, zero := 3, 0
	req := api.SandboxJobDefinitionGateRequest{ComparisonMode: "matched", MinRuns: &minimum, MaxRuntimeGrowthPercent: &zero}
	got, err := f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
	if err != nil || got.Outcome != "not_evaluated" || got.Reason != "too_few_runs" || got.ComparablePairs != 2 {
		t.Fatalf("surplus baseline met the minimum %+v %v", got, err)
	}
	s.history[2] = append(s.history[2], run("target-b-again", "b"))
	got, err = f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
	want := []api.SandboxJobGatePair{
		{CurrentJobID: "target-a", BaselineJobID: "a1"},
		{CurrentJobID: "target-b", BaselineJobID: "b1"},
		{CurrentJobID: "target-b-again", BaselineJobID: "b2"},
	}
	if err != nil || got.Outcome != "passed" || got.Matching == nil || !slices.Equal(got.Matching.Pairs, want) || !slices.Equal(got.Matching.ExcludedBaseline, []string{"a2"}) {
		t.Fatalf("mixed workloads %+v %v", got.Matching, err)
	}
}

func TestSandboxJobMatchedGateRequiresEveryTarget(t *testing.T) {
	f, s := newRevisionHistory(t)
	one, zero := 1, 0
	req := api.SandboxJobDefinitionGateRequest{ComparisonMode: "matched", MinRuns: &one, MaxRuntimeGrowthPercent: &zero}
	cancel := revisionRun("cancelled-base", 20000, 0)
	cancel.State = api.SandboxJobCancelled
	s.history[1] = []agentstore.SandboxJobReliabilityRun{cancel, revisionRun("only", 10000, 0), revisionRun("wrong-build", 10000, 0)}
	s.history[1][2].BuildID = "other"
	cancel.ID = "cancelled-target"
	s.history[2] = []agentstore.SandboxJobReliabilityRun{revisionRun("first", 10000, 0), cancel, revisionRun("failure", 30000, 7)}
	got, err := f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
	m := got.Matching
	if err != nil || got.Outcome != "not_evaluated" || got.Reason != "incomparable_work" || got.ComparablePairs != 1 || got.Current.Jobs != 3 || got.Current.Successes != 1 ||
		m == nil || len(m.Pairs) != 1 || m.Pairs[0].CurrentJobID != "first" || m.Pairs[0].BaselineJobID != "only" ||
		!slices.Equal(m.UnmatchedCurrent, []string{"failure"}) || !slices.Equal(m.ExcludedBaseline, []string{"wrong-build"}) ||
		!slices.Equal(m.CancelledCurrent, []string{"cancelled-target"}) || !slices.Equal(m.CancelledBaseline, []string{"cancelled-base"}) ||
		len(got.Checks) != 1 || got.Checks[0].Observed != nil || got.SuggestedRollback != nil {
		t.Fatalf("partial gate %+v matching %+v %v", got, m, err)
	}
	s.history[2] = s.history[2][:2]
	s.history[1][2].BuildID = ""
	s.history[1][1].Progress.Timeline = nil
	got, err = f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
	if err != nil || got.Outcome != "not_evaluated" || got.Reason != "missing_measurement" || got.Matching == nil || len(got.Matching.Pairs) != 1 || got.Matching.Pairs[0].BaselineJobID != "only" {
		t.Fatalf("skipped a recent missing measurement %+v %v", got, err)
	}
	s.history[1][1] = revisionRun("newest-failure", 1000, 7)
	got, err = f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
	if err != nil || got.Outcome != "failed" || got.Baseline == nil || got.Baseline.Successes != 0 || got.SuggestedRollback != nil {
		t.Fatalf("unused success affected rollback %+v %v", got, err)
	}
}

func TestSandboxJobMatchedGateEnvironment(t *testing.T) {
	f, s := newRevisionHistory(t)
	one, zero := 1, 0
	req := api.SandboxJobDefinitionGateRequest{ComparisonMode: "matched", MinRuns: &one, MaxSuccessRateDropPoints: &zero}
	run := revisionRun("draft", 1000, 0)
	run.SnapshotSHA = ""
	run.Repository = "Org/Repo"
	run.Progress.Checkout = &api.SandboxCheckout{Repository: "org/repo", CommitSHA: strings.Repeat("c", 40)}
	s.history[2] = []agentstore.SandboxJobReliabilityRun{run}
	run.ID = "active"
	run.Repository = "org/repo"
	s.history[1] = []agentstore.SandboxJobReliabilityRun{run}
	check := func(outcome string) {
		t.Helper()
		got, err := f.client.EvaluateSandboxJobDefinitionGate(t.Context(), "ci", req)
		if err != nil || got.Outcome != outcome || got.Matching == nil || got.Matching.Pairs == nil {
			t.Fatalf("gate %+v %v", got, err)
		}
		if outcome == "not_evaluated" && (got.ComparablePairs != 0 || got.Reason != "incomparable_work" || !slices.Equal(got.Matching.UnmatchedCurrent, []string{"draft"})) {
			t.Fatalf("mismatch %+v", got.Matching)
		}
	}
	check("passed")
	for _, change := range []func(*agentstore.SandboxJobReliabilityRun){
		func(r *agentstore.SandboxJobReliabilityRun) {
			r.Progress.Checkout = &api.SandboxCheckout{CommitSHA: strings.Repeat("b", 40)}
		},
		func(r *agentstore.SandboxJobReliabilityRun) { r.Network = "private" },
		func(r *agentstore.SandboxJobReliabilityRun) { r.RAMMB *= 2 },
		func(r *agentstore.SandboxJobReliabilityRun) { r.ExtraInputs = true },
		func(r *agentstore.SandboxJobReliabilityRun) { r.State = api.SandboxJobFailed; r.Progress.Outcome = nil },
	} {
		old := s.history[2][0]
		change(&s.history[2][0])
		check("not_evaluated")
		s.history[2][0] = old
	}
	s.defs[1].Spec.Docker = true
	check("not_evaluated")
	s.defs[1].Spec.Docker = false
	s.defs[0].Spec.Secrets = []api.SandboxJobSecretRef{{Env: "TOKEN", Reference: "demo/test/KEY"}}
	check("not_evaluated")
}

func TestSandboxJobMatchedPromotion(t *testing.T) {
	ctx := t.Context()
	f, s := newRevisionHistory(t)
	if _, err := f.client.PutSandboxJobDefinitionDraft(ctx, "ci", api.CreateSandboxJobRequest{Command: []string{"trial"}}); err != nil {
		t.Fatal(err)
	}
	one, zero := 1, 0
	req := api.SandboxJobDefinitionPromotion{Revision: 3, ExpectedActiveRevision: 2, RequirePassingGate: true, ComparisonMode: "matched", MinRuns: &one, MaxRuntimeGrowthPercent: &zero}
	s.history[2] = []agentstore.SandboxJobReliabilityRun{revisionRun("newest", 1000, 0), revisionRun("older", 5000, 0)}
	s.history[3] = []agentstore.SandboxJobReliabilityRun{revisionRun("trial", 1100, 0)}
	_, err := f.client.PromoteSandboxJobDefinition(ctx, "ci", req)
	var remote *api.APIError
	if !errors.As(err, &remote) || remote.Problem.Code != api.CodeSandboxJobPromotionBlocked || !s.defs[2].Draft {
		t.Fatalf("blocked promotion %v", err)
	}
	gate := remote.Problem.SandboxJobDefinitionGate
	if gate == nil || gate.ComparisonMode != "matched" || gate.Outcome != "failed" || gate.Matching == nil || !slices.Equal(gate.Matching.ExcludedBaseline, []string{"older"}) {
		t.Fatalf("blocked gate %+v", gate)
	}
	// A promotion retry must read fresh evidence against the active revision.
	s.history[2] = append([]agentstore.SandboxJobReliabilityRun{revisionRun("fresh", 1200, 0)}, s.history[2]...)
	got, err := f.client.PromoteSandboxJobDefinition(ctx, "ci", req)
	if err != nil || got.Draft || got.Revision != 3 || !slices.Equal(s.reads, []int{3, 2, 3, 2}) || len(f.store.sessions) != 0 {
		t.Fatalf("promotion %+v %v reads %v", got, err, s.reads)
	}
}
