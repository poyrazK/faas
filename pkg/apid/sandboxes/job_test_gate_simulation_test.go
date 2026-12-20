package sandboxes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobTestGateSimulation(t *testing.T) {
	ctx := t.Context()
	f, s, spec := newReliabilityFixture(t)
	f.junit = `<testsuite name="s"><testcase name="a"><failure>PRIVATE</failure></testcase><testcase name="b"><failure/></testcase><testcase name="c"><error/></testcase><testcase name="skip"><skipped/></testcase></testsuite>`
	if _, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec); err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.RunSandboxJobDefinition(ctx, "ci", "original", api.SandboxJobDefinitionRun{SnapshotID: f.request.SnapshotID}); err != nil {
		t.Fatal(err)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	job := f.finish(t)
	if job.Quality != nil {
		t.Fatal("simulation requires no original gate")
	}
	progress := f.jobs.job.Progress
	if progress.JUnit.Totals == nil || progress.JUnit.Totals.Executed != 3 || progress.JUnit.Totals.Errors != 1 || !progress.JUnit.Cases[2].Errored {
		t.Fatalf("incomplete inventory %+v", progress.JUnit)
	}
	s.runs = []agentstore.SandboxJobReliabilityRun{
		{State: api.SandboxJobCancelled},
		{ID: job.ID, State: job.State, Progress: progress},
		{ID: "older", State: api.SandboxJobSucceeded},
	}
	original, _ := json.Marshal(s.runs)
	spec.JUnitFile = ""
	if _, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec); err != nil {
		t.Fatal(err)
	}
	zero, one, three := 0, 1, 3
	rule := func(name string, d time.Duration) api.SandboxJobQuarantine {
		return api.SandboxJobQuarantine{Suite: "s", Name: name, Reason: "investigate", ExpiresAt: f.now.Add(d).UTC()}
	}
	req := api.SandboxJobTestGateSimulationRequest{Revision: 1, Window: &one, SandboxJobTestGate: api.SandboxJobTestGate{
		Mode: "fail", MaxFailures: &one, MaxErrors: &zero, MinTests: &three, RequireReport: true,
		Quarantine: []api.SandboxJobQuarantine{rule("b", 2*time.Hour), rule("a", time.Hour), rule("c", 2*time.Hour)},
	}}
	simulate := func() api.SandboxJobTestGateSimulationJob {
		t.Helper()
		got, err := f.client.SimulateSandboxJobTestGate(ctx, "ci", req)
		if err != nil || got.Definition.Revision != 1 || s.read.Revision != 1 || got.Window != 1 || got.Evaluated != 1 || len(got.Jobs) != 1 ||
			got.Jobs[0].JobPath != "/v1/sandbox-jobs/"+job.ID || (got.QuarantineDependent == 1) != got.Jobs[0].QuarantineDependent {
			t.Fatalf("simulation %+v %v", got, err)
		}
		return got.Jobs[0]
	}
	got := simulate()
	if got.Outcome != "passed" || !got.QuarantineDependent || got.ImpactAt == nil || !got.ImpactAt.Equal(f.now.Add(2*time.Hour)) ||
		!reflect.DeepEqual(got.ExpiryViolations, []string{"max_failures", "max_errors"}) {
		t.Fatalf("first expiry within allowance changed the prediction %+v", got)
	}
	f.now = f.now.Add(2 * time.Hour)
	got = simulate()
	if got.Outcome != "would_block" || got.ImpactAt != nil || !reflect.DeepEqual(got.Violations, []string{"max_failures", "max_errors"}) {
		t.Fatalf("expired exceptions %+v", got)
	}
	req.Mode = "warn"
	if got = simulate(); got.Outcome != "would_warn" {
		t.Fatalf("warning %+v", got)
	}
	req.Revision = 0
	if _, err := f.client.SimulateSandboxJobTestGate(ctx, "ci", req); err == nil {
		t.Fatal("accepted revision without junit_file")
	}
	after, _ := json.Marshal(s.runs)
	if string(after) != string(original) || len(f.store.sessions) != 1 || len(f.commands) != 1 {
		t.Fatal("simulation mutated receipts or executed a job")
	}
}

func TestSandboxJobTestGateSimulationEvidence(t *testing.T) {
	f, s, spec := newReliabilityFixture(t)
	zero := 0
	rule := api.SandboxJobQuarantine{Name: "flaky", Reason: "timing", ExpiresAt: f.now.Add(time.Hour).UTC()}
	spec.TestGate = &api.SandboxJobTestGate{Mode: "fail", MaxFailures: &zero, Quarantine: []api.SandboxJobQuarantine{rule}}
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err != nil {
		t.Fatal(err)
	}
	run := func(id, status string) agentstore.SandboxJobReliabilityRun {
		return agentstore.SandboxJobReliabilityRun{ID: id, State: api.SandboxJobSucceeded, Progress: agentstore.SandboxJobProgress{JUnit: &agentstore.SandboxJobJUnit{Status: status}}}
	}
	prior := run("prior", "parsed")
	prior.Progress.JUnit.Omitted = 2
	prior.Progress.Quality = &api.SandboxJobQuality{Passed: true, TestGate: &api.SandboxJobTestGateResult{
		ReportStatus: "parsed", Executed: 2, Failures: 1, Outcome: "passed",
		Quarantined: []api.SandboxJobQuarantinedTest{{SandboxJobQuarantine: rule, Outcome: "failed"}},
	}}
	truncated := run("truncated", "parsed")
	truncated.Progress.JUnit.Omitted = 5
	truncated.Progress.JUnit.Totals = &agentstore.SandboxJobJUnitTotals{Executed: 5, Failures: 1}
	legacy := run("legacy", "parsed")
	legacy.Progress.JUnit.Cases = []agentstore.SandboxJobTestCase{{Name: "x", Failed: true}}
	partial := run("partial", "parsed")
	partial.Progress.JUnit.Omitted = 1
	s.runs = []agentstore.SandboxJobReliabilityRun{prior, truncated, legacy, partial, run("old-pass", "parsed"),
		run("missing", "unavailable"), run("bad", "invalid"), run("large", "too_large"), {ID: "absent", State: api.SandboxJobFailed}}
	req := api.SandboxJobTestGateSimulationRequest{SandboxJobTestGate: api.SandboxJobTestGate{Mode: "fail", MaxFailures: &zero, RequireReport: true}}
	read := func() api.SandboxJobTestGateSimulation {
		t.Helper()
		got, err := f.client.SimulateSandboxJobTestGate(t.Context(), "ci", req)
		if err != nil || len(got.Jobs) != len(s.runs) {
			t.Fatalf("simulation %+v %v", got, err)
		}
		return got
	}
	got := read()
	if got.WouldBlock != 5 || got.Passed != 1 || got.Inconclusive != 3 || got.Evaluated != 6 || got.Jobs[0].Outcome != "would_block" ||
		got.Jobs[2].Reason != "unknown_failure_type" || got.Jobs[3].Reason != "incomplete_counts" ||
		!reflect.DeepEqual(got.Jobs[5].Violations, []string{"require_report"}) || got.Jobs[8].Reason != "missing_evidence" {
		t.Fatalf("original policy leaked or insufficient evidence treated as certain %+v", got)
	}
	req.Quarantine = []api.SandboxJobQuarantine{rule}
	req.Mode = "warn"
	got = read()
	if got.WouldWarn != 3 || got.WouldBlock != 0 || got.Passed != 2 || got.Inconclusive != 4 || got.QuarantineDependent != 1 ||
		!got.Jobs[0].QuarantineDependent || got.Jobs[1].Reason != "incomplete_identities" {
		t.Fatalf("exceptions %+v", got)
	}
	req.RequireReport = false
	got = read()
	if got.Inconclusive != 7 || got.Jobs[6].Reason != "report_not_required" || got.WouldWarn != 0 {
		t.Fatalf("optional report %+v", got)
	}
}

func TestSandboxJobQuarantineHealth(t *testing.T) {
	f, s, spec := newReliabilityFixture(t)
	soon := api.SandboxJobQuarantine{Suite: "unit", Class: "db", Name: "timing", Reason: "investigate", ExpiresAt: f.now.Add(7 * 24 * time.Hour).UTC()}
	expired, active := soon, soon
	expired.Class, expired.ExpiresAt = "net", f.now.UTC()
	active.Suite, active.ExpiresAt = "other", f.now.Add(8*24*time.Hour).UTC()
	zero := 0
	spec.TestGate = &api.SandboxJobTestGate{Mode: "fail", MaxFailures: &zero, Quarantine: []api.SandboxJobQuarantine{soon, expired, active}}
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err != nil {
		t.Fatal(err)
	}
	pass := agentstore.SandboxJobReliabilityRun{ID: "good", State: api.SandboxJobSucceeded, RAMMB: 1024, SnapshotSHA: strings.Repeat("a", 64),
		Progress: agentstore.SandboxJobProgress{JUnit: &agentstore.SandboxJobJUnit{Status: "parsed", Cases: []agentstore.SandboxJobTestCase{{Suite: "unit", Class: "db", Name: "timing"}}}}}
	bad := pass
	bad.ID = "bad"
	bad.Progress.JUnit = &agentstore.SandboxJobJUnit{Status: "parsed", Omitted: 1, Cases: []agentstore.SandboxJobTestCase{{Suite: "unit", Class: "db", Name: "timing", Failed: true}}}
	bad.Progress.Quality = &api.SandboxJobQuality{Passed: true, TestGate: &api.SandboxJobTestGateResult{Outcome: "passed", ReportStatus: "parsed", Failures: 1, Errors: 1,
		Quarantined: []api.SandboxJobQuarantinedTest{{SandboxJobQuarantine: soon, Outcome: "failed"}, {SandboxJobQuarantine: expired, Outcome: "errored"}}}}
	s.runs = []agentstore.SandboxJobReliabilityRun{pass, pass, {State: api.SandboxJobCancelled, Progress: bad.Progress}, pass, bad}
	read := func() []api.SandboxJobQuarantineHealth {
		t.Helper()
		r, err := f.client.GetSandboxJobReliability(t.Context(), "ci", 0)
		if err != nil || r.JUnit == nil || len(r.JUnit.Quarantine) != 3 {
			t.Fatalf("health %+v %v", r.JUnit, err)
		}
		return r.JUnit.Quarantine
	}
	stats := read()
	if a := stats[0]; a.Status != "expiring_soon" || a.Passes != 3 || a.RecentPasses != 3 || !a.RecommendRemoval || a.Failures != 1 ||
		a.SuppressedFailures != 1 || a.LastFailedJobID != "bad" || a.SuppressedErrors != 0 {
		t.Fatalf("active %+v", a)
	}
	if b := stats[1]; b.Status != "expired" || b.SuppressedErrors != 1 || b.Failures != 1 || b.Passes != 0 || b.RecommendRemoval {
		t.Fatalf("expired %+v", b)
	}
	if c := stats[2]; c.Status != "active" || c.Failures != 0 || c.RecommendRemoval {
		t.Fatalf("different suite %+v", c)
	}
	s.runs[1].Progress.JUnit = nil
	if a := read()[0]; a.RecentPasses != 1 || a.RecommendRemoval {
		t.Fatalf("missing case bridged streak %+v", a)
	}
	s.runs[1] = pass
	s.runs[0].ExtraInputs = true
	if a := read()[0]; a.RecentPasses != 0 || a.RecommendRemoval {
		t.Fatalf("workspace edit bridged streak %+v", a)
	}
}

func TestSandboxJobTestGateSimulationValidation(t *testing.T) {
	f, s, spec := newReliabilityFixture(t)
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{}`, `{"mode":"warn","max_errors":0,"window":0}`, `{"mode":"fail","max_errors":0,"window":21}`,
		`{"mode":"fail","require_report":true,"revision":-1}`, `{"mode":"fail","max_errors":0,"quarantine":[{"name":"x"}]}`,
		`{"mode":"warn","max_errors":0,"extra":true}`} {
		req := httptest.NewRequest(http.MethodPost, "/simulate-test-gate", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("name", "ci")
		w := httptest.NewRecorder()
		f.h.SimulateJobTestGate(w, req, pro())
		if w.Code != http.StatusBadRequest || s.read.Revision != 0 {
			t.Fatalf("invalid request %s returned %d", body, w.Code)
		}
	}
	req := api.SandboxJobTestGateSimulationRequest{SandboxJobTestGate: api.SandboxJobTestGate{Mode: "fail", RequireReport: true}}
	got, err := f.client.SimulateSandboxJobTestGate(t.Context(), "ci", req)
	if err != nil || got.Window != 20 || got.Jobs == nil || len(got.Jobs) != 0 || got.Evaluated != 0 || len(f.store.sessions) != 0 {
		t.Fatalf("empty history %+v %v", got, err)
	}
}
