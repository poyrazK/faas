package sandboxes_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func runWithTestGate(t *testing.T, f *stepFixture, spec api.CreateSandboxJobRequest) api.SandboxJob {
	t.Helper()
	ctx := t.Context()
	if _, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec); err != nil {
		t.Fatal(err)
	}
	src := api.SandboxJobDefinitionRun{SnapshotID: f.request.SnapshotID}
	preview, err := f.client.CheckSandboxJobDefinition(ctx, "ci", src)
	if err != nil || !reflect.DeepEqual(preview.TestGate, spec.TestGate) {
		t.Fatalf("gate preflight %+v %v", preview, err)
	}
	if _, err = f.client.RunSandboxJobDefinition(ctx, "ci", "saved-test", src); err != nil {
		t.Fatal(err)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	done := f.finish(t)
	if done.State != api.SandboxJobSucceeded || done.Quality == nil || done.Quality.TestGate == nil {
		t.Fatalf("missing quality verdict or unexpected command outcome %+v", done)
	}
	return done
}

func TestSandboxJobTestGateQuarantine(t *testing.T) {
	f, s, spec := newReliabilityFixture(t)
	f.junit = `<testsuite name="unit">
		<testcase classname="db" name="slow"><failure>PRIVATE</failure></testcase>
		<testcase classname="net" name="slow"><failure/></testcase>
		<testcase name="timeout"><error/></testcase>
		<testcase name="expired"><error/></testcase>
		<testcase name="passed"/>
		<testcase name="pending"><skipped/></testcase>
	</testsuite>`
	rules := []api.SandboxJobQuarantine{
		{Suite: "unit", Class: "db", Name: "slow", Reason: "timing", ExpiresAt: f.now.Add(time.Hour).UTC()},
		{Suite: "unit", Name: "timeout", Reason: "investigating", ExpiresAt: f.now.Add(time.Hour).UTC()},
		{Suite: "unit", Name: "expired", Reason: "old", ExpiresAt: f.now.UTC()},
		{Name: "slow", Reason: "no suite", ExpiresAt: f.now.Add(time.Hour).UTC()},
	}
	one, min := 1, 5
	spec.TestGate = &api.SandboxJobTestGate{Mode: "fail", MaxFailures: &one, MaxErrors: &one, MinTests: &min, Quarantine: rules}
	done := runWithTestGate(t, f, spec)
	g := done.Quality.TestGate
	if !done.Quality.Passed || done.Quality.Checked != 1 || g.Outcome != "passed" || g.Executed != 5 || g.Skipped != 1 ||
		g.Failures != 2 || g.Errors != 2 || g.EffectiveFailures != 1 || g.EffectiveErrors != 1 || len(g.Violations) != 0 ||
		g.EvaluatedAt.IsZero() || len(g.Quarantined) != 2 || g.Quarantined[0].SandboxJobQuarantine != rules[0] ||
		g.Quarantined[0].Outcome != "failed" || g.Quarantined[1].Outcome != "errored" {
		t.Fatalf("test gate %+v", g)
	}
	data, _ := json.Marshal(done.Quality)
	if strings.Contains(string(data), "PRIVATE") {
		t.Fatal("retained failure details")
	}
	prior := agentstore.SandboxJobProgress{JUnit: &agentstore.SandboxJobJUnit{Status: "parsed", Cases: []agentstore.SandboxJobTestCase{{Suite: "unit", Class: "db", Name: "slow"}}}}
	s.runs = []agentstore.SandboxJobReliabilityRun{
		{ID: done.ID, State: done.State, RAMMB: 1024, SnapshotSHA: strings.Repeat("a", 64), Progress: f.jobs.job.Progress},
		{ID: "prior", State: done.State, RAMMB: 1024, SnapshotSHA: strings.Repeat("a", 64), Progress: prior},
	}
	r, err := f.client.GetSandboxJobReliability(t.Context(), "ci", 0)
	if err != nil || r.JUnit == nil || r.JUnit.TestGate == nil || r.JUnit.TestGate.Passed != 1 ||
		r.JUnit.TestGate.QuarantinedFailures != 1 || r.JUnit.TestGate.QuarantinedErrors != 1 ||
		len(r.JUnit.FlakyTests) != 1 || r.JUnit.FlakyTests[0].LastFailedJobID != done.ID {
		t.Fatalf("lost original evidence %+v %v", r.JUnit, err)
	}
}

func TestSandboxJobTestGateFullReport(t *testing.T) {
	f, _, spec := newReliabilityFixture(t)
	var report strings.Builder
	report.WriteString(`<testsuite><testcase name="duplicate"><failure/></testcase>`)
	for i := range api.SandboxJobJUnitCasesMax {
		fmt.Fprintf(&report, `<testcase name="pass%d"/>`, i)
	}
	long := strings.Repeat("x", api.CIJUnitNameMaxBytes)
	fmt.Fprintf(&report, `<testcase name="duplicate"><skipped/></testcase><testcase name="late"><failure/></testcase><testcase><error/></testcase><testcase name="%sz"><error/></testcase></testsuite>`, long)
	f.junit = report.String()
	zero, min := 0, api.SandboxJobJUnitCasesMax+5
	spec.TestGate = &api.SandboxJobTestGate{Mode: "fail", MaxFailures: &zero, MaxErrors: &zero, MinTests: &min,
		Quarantine: []api.SandboxJobQuarantine{
			{Name: "duplicate", Reason: "ambiguous", ExpiresAt: f.now.Add(time.Hour).UTC()},
			{Name: long, Reason: "clipped", ExpiresAt: f.now.Add(time.Hour).UTC()},
		}}
	done := runWithTestGate(t, f, spec)
	g := done.Quality.TestGate
	if done.Quality.Passed || g.Outcome != "failed" || g.EffectiveFailures != 2 || g.EffectiveErrors != 2 ||
		g.Executed != min-1 || g.Skipped != 1 || len(g.Quarantined) != 0 ||
		!reflect.DeepEqual(g.Violations, []string{"max_failures", "max_errors", "min_tests"}) ||
		len(f.jobs.job.Progress.JUnit.Cases) != api.SandboxJobJUnitCasesMax {
		t.Fatalf("incorrect verdict for bounded history %+v", g)
	}
}

func TestSandboxJobTestGateReportAndAssertion(t *testing.T) {
	for _, tt := range []struct {
		name, xml, status, mode, outcome string
		require, assertion, passed       bool
	}{
		{"optional", "", "unavailable", "fail", "not_evaluated", false, false, true},
		{"required", "", "unavailable", "fail", "failed", true, false, false},
		{"malformed", "<bad", "invalid", "warn", "warning", true, false, true},
		{"too large", strings.Repeat("x", api.CIJUnitMaxBytes+1), "too_large", "fail", "failed", true, false, false},
		{"failed assertion", "<bad", "invalid", "warn", "warning", true, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, _, spec := newReliabilityFixture(t)
			f.junit = tt.xml
			zero := 0
			spec.TestGate = &api.SandboxJobTestGate{Mode: tt.mode, MaxErrors: &zero, RequireReport: tt.require}
			if tt.assertion {
				spec.OutputFile, f.output = "result.json", `{"coverage":40}`
				spec.Assertions = []api.SandboxJobAssertion{{Field: "coverage", Operator: "gte", Value: json.RawMessage("80")}}
			}
			q := runWithTestGate(t, f, spec).Quality
			g := q.TestGate
			if q.Passed != tt.passed || g.Outcome != tt.outcome || g.ReportStatus != tt.status || (len(q.Failures) == 1) != tt.assertion ||
				tt.require && !reflect.DeepEqual(g.Violations, []string{"require_report"}) ||
				!tt.require && (len(g.Violations) != 0 || q.Checked != 0) {
				t.Fatalf("quality %+v gate %+v", q, g)
			}
		})
	}
}

func TestSandboxJobPipelineTestGate(t *testing.T) {
	for _, tc := range []struct {
		name, mode                                 string
		quarantine, commandFailed, legacy, success bool
	}{
		{"block", "fail", false, false, false, false},
		{"warn", "warn", false, false, false, true},
		{"exception", "fail", true, false, false, true},
		{"failed command", "fail", true, true, false, false},
		{"missing verdict", "fail", false, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, p := newPipelineFixture(t)
			zero := 0
			g := &api.SandboxJobTestGate{Mode: tc.mode, MaxFailures: &zero, RequireReport: true}
			if tc.quarantine {
				g.Quarantine = []api.SandboxJobQuarantine{{Name: "slow", Reason: "timing", ExpiresAt: f.now.Add(time.Hour)}}
			}
			p.def.Spec.JUnitFile, p.def.Spec.TestGate = "reports/junit.xml", g
			f.junit = `<testsuite><testcase name="slow"><failure/></testcase></testsuite>`
			if tc.commandFailed {
				f.failed = "test"
			}
			process := func() {
				t.Helper()
				if err := f.h.ProcessWorkflowStage(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			process()
			f.store.sessions[0].State = agentstore.SandboxReady
			done := f.finish(t)
			if (done.State == api.SandboxJobFailed) != tc.commandFailed || done.Quality == nil || done.Quality.TestGate == nil ||
				tc.quarantine && !done.Quality.Passed {
				t.Fatalf("command state %s quality %+v", done.State, done.Quality)
			}
			if tc.legacy {
				p.job.Progress.Quality = &api.SandboxJobQuality{Passed: true}
			}
			process()
			var result api.WorkflowSandboxResult
			if p.event == nil || json.Unmarshal(p.event.Payload, &result) != nil || result.Success() != tc.success ||
				(result.ErrorCode == "sandbox_quality_unavailable") != tc.legacy {
				t.Fatalf("workflow result %+v", result)
			}
		})
	}
}
