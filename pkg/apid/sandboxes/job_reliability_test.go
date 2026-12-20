package sandboxes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type reliabilityFixture struct {
	*definitionFixture
	runs []agentstore.SandboxJobReliabilityRun
	read api.SandboxJobDefinitionRef
}

func (s *reliabilityFixture) SandboxJobReliabilityHistory(_ context.Context, owner string, ref api.SandboxJobDefinitionRef) ([]agentstore.SandboxJobReliabilityRun, error) {
	if owner != account {
		return nil, agentstore.ErrNotFound
	}
	s.read = ref
	return s.runs, nil
}

func (s *reliabilityFixture) SandboxJobSimulationHistory(ctx context.Context, owner string, ref api.SandboxJobDefinitionRef, window int) ([]agentstore.SandboxJobReliabilityRun, error) {
	runs, err := s.SandboxJobReliabilityHistory(ctx, owner, ref)
	if err != nil {
		return nil, err
	}
	var completed []agentstore.SandboxJobReliabilityRun
	for _, run := range runs {
		if run.State == api.SandboxJobSucceeded || run.State == api.SandboxJobFailed {
			completed = append(completed, run)
			if len(completed) == window {
				break
			}
		}
	}
	return completed, nil
}

func newReliabilityFixture(t *testing.T) (*stepFixture, *reliabilityFixture, api.CreateSandboxJobRequest) {
	t.Helper()
	f := newStepFixture(t)
	s := &reliabilityFixture{definitionFixture: &definitionFixture{sandboxJobFixtureStore: f.jobs}}
	f.h.Jobs = s
	spec := f.request
	spec.SnapshotID = ""
	spec.Steps = []api.SandboxJobStep{{Name: "test", Command: []string{"test"}, Retries: 1}}
	spec.JUnitFile = "reports/junit.xml"
	return f, s, spec
}

func TestSandboxJobJUnitCapture(t *testing.T) {
	const suite = `<testsuite name="unit"><testcase name="pass"/><testcase classname="http" name="broken"><failure message="PRIVATE">raw detail</failure></testcase><testcase name="skip"><skipped/></testcase><testcase name="repeat"/><testcase name="repeat"><error/></testcase></testsuite>`
	for _, tt := range []struct{ name, raw, status string }{
		{"recovered", suite, "parsed"}, {"failed", suite, "parsed"}, {"missing", "", "unavailable"}, {"invalid", "not xml", "invalid"},
		{"large", strings.Repeat("x", api.CIJUnitMaxBytes+1), "too_large"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			f, _, spec := newReliabilityFixture(t)
			f.junit = tt.raw
			if _, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec); err != nil {
				t.Fatal(err)
			}
			src := api.SandboxJobDefinitionRun{SnapshotID: f.request.SnapshotID}
			preview, err := f.client.CheckSandboxJobDefinition(ctx, "ci", src)
			if err != nil || preview.JUnitFile != spec.JUnitFile {
				t.Fatalf("preview %+v %v", preview, err)
			}
			if _, err = f.client.RunSandboxJobDefinition(ctx, "ci", "saved-test", src); err != nil {
				t.Fatal(err)
			}
			f.store.sessions[0].State = agentstore.SandboxReady
			if tt.name == "recovered" || tt.name == "failed" {
				f.failed = "test"
				for range 3 {
					f.tick(t)
				}
				if tt.name == "recovered" {
					f.failed = ""
				}
			}
			done := f.finish(t)
			if (tt.name == "failed") != (done.State == api.SandboxJobFailed) {
				t.Fatalf("report changed outcome %+v", done)
			}
			p := f.jobs.job.Progress
			if p.JUnit == nil || p.JUnit.Status != tt.status {
				t.Fatalf("wrong summary %+v", p.JUnit)
			}
			if tt.status == "parsed" {
				if len(p.JUnit.Cases) != 2 || p.JUnit.Omitted != 3 || p.JUnit.Cases[0].Failed || !p.JUnit.Cases[1].Failed || p.JUnit.Cases[1].Name != "broken" {
					t.Fatalf("inventory %+v", p.JUnit)
				}
				data, _ := json.Marshal(p.JUnit)
				if strings.Contains(string(data), "PRIVATE") || strings.Contains(string(data), "raw detail") {
					t.Fatal("failure output retained")
				}
				want := 1
				if tt.name == "failed" {
					want = 2
				}
				if len(p.FailedAttemptMS) != want || p.FailedAttemptMS[0] != 1000 || p.AttemptStartedAt != nil {
					t.Fatalf("retry timing %+v", p.FailedAttemptMS)
				}
			}
		})
	}
}

func TestSandboxJobJUnitBounds(t *testing.T) {
	for _, long := range []bool{false, true} {
		f, _, spec := newReliabilityFixture(t)
		var xml strings.Builder
		xml.WriteString("<testsuite>")
		n := api.SandboxJobJUnitCasesMax + 10
		for i := range n {
			prefix := ""
			if long {
				prefix = strings.Repeat("&amp;", 180)
			}
			fmt.Fprintf(&xml, `<testcase name="%s%d"/>`, prefix, i)
		}
		// Duplicates past the count cap invalidate earlier cases, too.
		xml.WriteString(`<testcase name="0"/></testsuite>`)
		f.junit = xml.String()
		ctx := t.Context()
		if _, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec); err != nil {
			t.Fatal(err)
		}
		if _, err := f.client.RunSandboxJobDefinition(ctx, "ci", "bounded", api.SandboxJobDefinitionRun{SnapshotID: f.request.SnapshotID}); err != nil {
			t.Fatal(err)
		}
		f.store.sessions[0].State = agentstore.SandboxReady
		f.finish(t)
		j := f.jobs.job.Progress.JUnit
		data, err := json.Marshal(j)
		if err != nil || j == nil || j.Status != "parsed" || len(j.Cases) == 0 || len(data) > api.SandboxJobJUnitSummaryMaxBytes || j.Omitted+len(j.Cases) != n+1 {
			t.Fatalf("unbounded or missing summary (long=%v, bytes=%d)", long, len(data))
		}
		if long && len(j.Cases) >= api.SandboxJobJUnitCasesMax || !long && (len(j.Cases) != api.SandboxJobJUnitCasesMax || j.Cases[0].Name != "1") {
			t.Fatalf("incorrect bound (long=%v, cases=%d)", long, len(j.Cases))
		}
	}
}

func TestSandboxJobFailureGroupsThroughClient(t *testing.T) {
	f, s, _ := newRetryFixture(t)
	cancelled := retryRun("cancelled", 7)
	cancelled.State = api.SandboxJobCancelled
	s.runs = []agentstore.SandboxJobReliabilityRun{retryRun("latest", 7, 7, 7), cancelled, retryRun("prior", 7), retryRun("recovered", 7, 7, 0)}
	s.runs[0].Progress.Failure = &api.SandboxJobFailure{Phase: "command", Code: api.SandboxJobFailureCommandExit, Message: "PRIVATE"}
	before, _ := json.Marshal(s.runs)
	report, err := f.client.GetSandboxJobReliability(t.Context(), "ci", 1)
	if err != nil || len(report.FailureGroups) != 1 || report.Cancelled != 1 || s.read != report.Definition || s.read.Revision != 1 {
		t.Fatalf("reliability %+v %v", report, err)
	}
	g := report.FailureGroups[0]
	if g.Status != "recurring" || g.Step != "test" || g.ExitCode != 7 || g.Category != "command" ||
		g.AffectedJobs != 3 || g.ConsecutiveFailures != 2 || g.RetryRecoveries != 1 || g.FailedAttempts != 6 ||
		g.FailedComputeMBSeconds == nil || *g.FailedComputeMBSeconds != 3072 || len(g.Jobs) != 3 ||
		g.Jobs[0].JobPath != "/v1/sandbox-jobs/latest" || !g.Jobs[2].RetryRecovered || !strings.HasPrefix(g.Fingerprint, "v1:") {
		t.Fatalf("wrong failure group %+v", g)
	}
	after, _ := json.Marshal(s.runs)
	result, _ := json.Marshal(report)
	if len(f.store.sessions) != 0 || string(before) != string(after) || strings.Contains(string(result), "PRIVATE") {
		t.Fatal("grouping mutated or exposed private receipts")
	}
}

func TestSandboxJobReliability(t *testing.T) {
	ctx := t.Context()
	f, s, spec := newReliabilityFixture(t)
	for _, invalid := range []string{"/absolute", "../escape", "~home/xml", "a\\b", "."} {
		bad := spec
		bad.JUnitFile = invalid
		if bad.ValidateDefinition() == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
	bad := spec
	bad.OutputFile = spec.JUnitFile
	if bad.ValidateDefinition() == nil {
		t.Fatal("conflicting output paths")
	}
	bad = spec
	bad.Secrets = []api.SandboxJobSecretRef{{Env: "KEY", Reference: "production/key"}}
	if bad.ValidateDefinition() == nil {
		t.Fatal("allowed report on secret job")
	}
	if _, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec); err != nil {
		t.Fatal(err)
	}
	spec.Steps[0].Command = []string{"next"}
	if _, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec); err != nil {
		t.Fatal(err)
	}
	empty, err := f.client.GetSandboxJobReliability(ctx, "ci", 0)
	if err != nil || empty.Definition.Revision != 2 || s.read.Revision != 2 || empty.EventualSuccessRate != nil || empty.FirstAttemptSuccessRate != nil ||
		empty.FailureGroups == nil || len(empty.FailureGroups) != 0 {
		t.Fatalf("empty %+v %v", empty, err)
	}
	if _, err = f.client.GetSandboxJobReliability(ctx, "ci", 3); err == nil {
		t.Fatal("unknown revision")
	}
	if _, err = f.client.GetSandboxJobReliability(ctx, "ci", -1); err == nil {
		t.Fatal("negative revision")
	}
	makeRun := func(id string, fail bool) agentstore.SandboxJobReliabilityRun {
		state, category := api.SandboxJobSucceeded, api.SandboxJobOutcomeSuccess
		exit := 0
		if fail {
			state, category, exit = api.SandboxJobFailed, api.SandboxJobOutcomeCommand, 1
		}
		return agentstore.SandboxJobReliabilityRun{ID: id, State: state, Repository: "acme/repo", RAMMB: 1024, BuildID: "a",
			Progress: agentstore.SandboxJobProgress{Outcome: &api.SandboxJobOutcome{Category: category}, Checkout: &api.SandboxCheckout{CommitSHA: strings.Repeat("1", 40)},
				Steps: []api.SandboxJobStepResult{{Name: "test", State: state, Attempts: 1, ExitCode: &exit}},
				JUnit: &agentstore.SandboxJobJUnit{Status: "parsed", Cases: []agentstore.SandboxJobTestCase{{Suite: "unit", Class: "net", Name: "test", Failed: fail}}},
			}}
	}
	pass := makeRun("pass", false)
	recovered := makeRun("recovered", false)
	recovered.Progress.Steps[0].Attempts = 2
	recovered.Progress.FailedAttemptMS = []int64{300}
	failed := makeRun("failed", true)
	failed.Progress.FailedAttemptMS = []int64{1200}
	infra := makeRun("lost", true)
	infra.Progress.Outcome.Category = api.SandboxJobOutcomeInfrastructure
	infra.Progress.Steps = nil
	legacy := makeRun("legacy", false)
	legacy.Progress.Steps[0].Attempts = 2
	legacy.Progress.Steps[0].DurationMS = 99000
	legacy.Progress.JUnit = nil
	quality := makeRun("quality", false)
	quality.Progress.Quality = &api.SandboxJobQuality{Passed: false}
	quality.Progress.JUnit = &agentstore.SandboxJobJUnit{Status: "invalid"}
	s.runs = []agentstore.SandboxJobReliabilityRun{pass, recovered, failed, infra, legacy, quality, {State: api.SandboxJobCancelled}}
	read := func() api.SandboxJobReliability {
		t.Helper()
		r, err := f.client.GetSandboxJobReliability(ctx, "ci", 1)
		if err != nil || s.read.Revision != 1 || r.JUnit == nil {
			t.Fatalf("result %+v %v", r, err)
		}
		return r
	}
	r := read()
	if r.Jobs != 7 || r.Cancelled != 1 || r.FirstPasses != 1 || r.Successes != 3 || *r.FirstAttemptSuccessRate != 1.0/6 || *r.EventualSuccessRate != 0.5 ||
		r.Failures.Command != 1 || r.Failures.Infrastructure != 1 || r.Failures.Quality != 1 || r.FailedAttemptComputeMBMillis != 1500*1024 || r.UnmeasuredFailedAttempts != 1 {
		t.Fatalf("metrics %+v", r)
	}
	if len(r.Steps) != 1 || r.Steps[0].RetriedJobs != 2 || r.Steps[0].Retries != 2 || r.Steps[0].Recoveries != 2 || r.Steps[0].Failures != 1 {
		t.Fatalf("steps %+v", r.Steps)
	}
	if r.JUnit.Reports != 3 || r.JUnit.Invalid != 1 || r.JUnit.Missing != 1 || r.JUnit.Incomparable != 1 || len(r.JUnit.FlakyTests) != 1 {
		t.Fatalf("tests %+v", r.JUnit)
	}
	test := r.JUnit.FlakyTests[0]
	if test.Passes != 2 || test.Failures != 1 || test.LastPassedJobID != "pass" || test.LastFailedJobID != "failed" {
		t.Fatalf("test %+v", test)
	}
	for _, change := range []func(*agentstore.SandboxJobReliabilityRun){
		func(r *agentstore.SandboxJobReliabilityRun) { r.Repository = "other/repo" },
		func(r *agentstore.SandboxJobReliabilityRun) { r.Progress.Checkout.CommitSHA = strings.Repeat("b", 40) },
		func(r *agentstore.SandboxJobReliabilityRun) { r.Progress.Checkout = nil },
		func(r *agentstore.SandboxJobReliabilityRun) { r.BuildID = "new" },
		func(r *agentstore.SandboxJobReliabilityRun) { r.ExtraInputs = true },
		func(r *agentstore.SandboxJobReliabilityRun) { r.RAMMB = 512 },
		func(r *agentstore.SandboxJobReliabilityRun) { r.Network = "none" },
		func(r *agentstore.SandboxJobReliabilityRun) { r.Progress.JUnit.Cases[0].Class = "db" },
	} {
		other := makeRun("other", true)
		change(&other)
		s.runs = []agentstore.SandboxJobReliabilityRun{pass, other}
		if r = read(); len(r.JUnit.FlakyTests) != 0 {
			t.Fatalf("mixed environments %+v", r.JUnit)
		}
	}
	for _, job := range []*agentstore.SandboxJobReliabilityRun{&pass, &failed} {
		job.Repository = ""
		job.Progress.Checkout = nil
		job.SnapshotSHA = strings.Repeat("c", 64)
		for i := range api.SandboxJobFlakyTestsMax {
			job.Progress.JUnit.Cases = append(job.Progress.JUnit.Cases, agentstore.SandboxJobTestCase{Name: fmt.Sprintf("test%03d", i), Failed: job.ID == "failed"})
		}
	}
	s.runs = []agentstore.SandboxJobReliabilityRun{pass, failed}
	if r = read(); len(r.JUnit.FlakyTests) != api.SandboxJobFlakyTestsMax || !r.JUnit.Truncated || r.JUnit.FlakyTests[0].SnapshotSHA256 != pass.SnapshotSHA || r.JUnit.FlakyTests[0].Name != "test000" {
		t.Fatal("snapshot result ordering or bound")
	}
	if len(f.store.sessions) != 0 {
		t.Fatal("read created sandbox")
	}
}
