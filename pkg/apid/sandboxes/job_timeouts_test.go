package sandboxes_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func newTimeoutFixture(t *testing.T) (*stepFixture, *reliabilityFixture, api.CreateSandboxJobRequest) {
	t.Helper()
	f, s, spec := newReliabilityFixture(t)
	spec.JUnitFile = ""
	spec.Steps[0].TimeoutSeconds = 20
	spec.Steps[0].RetryBackoffSeconds = 2
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err != nil {
		t.Fatal(err)
	}
	return f, s, spec
}

// Earlier failed attempts take 500 ms. The last attempt uses the requested
// duration, excluding the delay before dispatch.
func timeoutRun(id string, ms int64, codes ...int) agentstore.SandboxJobReliabilityRun {
	run := retryRun(id, codes...)
	step := &run.Progress.Steps[0]
	for i := range step.AttemptHistory {
		step.AttemptHistory[i].TimeoutMS = 20000
	}
	last := &step.AttemptHistory[len(step.AttemptHistory)-1]
	last.DurationMS = ms
	end := last.StartedAt.Add(time.Duration(ms) * time.Millisecond)
	last.FinishedAt = &end
	step.FinishedAt = &end
	step.DurationMS = end.Sub(*step.StartedAt).Milliseconds()
	return run
}

func TestSandboxJobTimeoutStats(t *testing.T) {
	f, s, _ := newTimeoutFixture(t)
	read := func(margin *int) api.SandboxJobStepTimeoutStats {
		t.Helper()
		report, err := f.client.GetSandboxJobReliabilityWithOptions(t.Context(), "ci", 0, api.SandboxJobReliabilityOptions{HeadroomPercent: margin})
		if err != nil || len(report.Steps) != 1 {
			t.Fatalf("reliability %+v %v", report, err)
		}
		return report.Steps[0].Timeout
	}
	if empty := read(nil); empty.Confidence != "insufficient" || empty.MaxMS != nil || empty.NearLimitRate != nil ||
		empty.PeakUtilization != nil || empty.RecommendedTimeoutSeconds != nil {
		t.Fatalf("empty evidence %+v", empty)
	}
	for i := range 19 {
		s.runs = append(s.runs, timeoutRun(fmt.Sprint(i), int64(i+1)*500, 0))
	}
	late := timeoutRun("late", 12000, 0)
	// Earlier work left only 13 seconds, even with a configured 20-second cap.
	earlier := late.Progress.Steps[0].StartedAt.Add(-17 * time.Second)
	late.Progress.Steps[0].AttemptHistory[0].TimeoutMS = 13000
	late.Progress.Steps = append([]api.SandboxJobStepResult{{Name: "setup", StartedAt: &earlier, State: api.SandboxJobSucceeded}}, late.Progress.Steps...)
	s.runs = append(s.runs, late)
	got := read(nil)
	if got.ConfiguredSeconds != 20 || got.MeasuredJobs != 20 || got.SuccessfulJobs != 20 || got.Attempts != 20 || got.UnmeasuredJobs != 0 ||
		got.MedianMS == nil || *got.MedianMS != 5250 || got.P95MS == nil || *got.P95MS != 9500 || got.MaxMS == nil || *got.MaxMS != 12000 ||
		got.NearLimitAttempts != 1 || got.NearLimitRate == nil || *got.NearLimitRate != 0.05 || got.PeakUtilization == nil || *got.PeakUtilization != 12.0/13 ||
		got.Confidence != "sufficient" || got.HeadroomPercent != 25 || got.RecommendedTimeoutSeconds == nil || *got.RecommendedTimeoutSeconds != 15 {
		t.Fatalf("timeout stats %+v", got)
	}
	zero, high := 0, 100
	if got = read(&zero); got.HeadroomPercent != 0 || got.RecommendedTimeoutSeconds == nil || *got.RecommendedTimeoutSeconds != 13 {
		t.Fatalf("recommendation touches an observed duration %+v", got)
	}
	if got = read(&high); got.RecommendedTimeoutSeconds != nil || got.Reason != "no_reduction" {
		t.Fatalf("unexpected increase %+v", got)
	}
}

func TestSandboxJobTimeoutConfidence(t *testing.T) {
	f, s, _ := newTimeoutFixture(t)
	read := func() api.SandboxJobStepTimeoutStats {
		t.Helper()
		report, err := f.client.GetSandboxJobReliability(t.Context(), "ci", 1)
		if err != nil || len(report.Steps) != 1 {
			t.Fatalf("reliability %+v %v", report, err)
		}
		return report.Steps[0].Timeout
	}
	cancelled := timeoutRun("cancelled", 19000, 0)
	cancelled.State = api.SandboxJobCancelled
	skipped := timeoutRun("skipped", 19000, 0)
	skipped.Progress.Steps[0].State = api.SandboxJobStepSkipped
	s.runs = []agentstore.SandboxJobReliabilityRun{cancelled, skipped}
	for i := range 4 {
		s.runs = append(s.runs, timeoutRun(fmt.Sprint(i), 1500, 7, 0))
	}
	if row := read(); row.MeasuredJobs != 4 || row.Attempts != 8 || row.MaxMS == nil || *row.MaxMS != 1500 ||
		row.Reason != "too_few_successes" || row.RecommendedTimeoutSeconds != nil {
		t.Fatalf("retry weighting %+v", row)
	}
	s.runs = append(s.runs, timeoutRun("fifth", 1000, 0))
	if row := read(); row.RecommendedTimeoutSeconds == nil || *row.RecommendedTimeoutSeconds != 10 {
		t.Fatalf("floor %+v", row)
	}
	s.runs = append(s.runs, timeoutRun("failed", 10001, 7))
	if row := read(); row.SuccessfulJobs != 5 || row.RecommendedTimeoutSeconds == nil || *row.RecommendedTimeoutSeconds != 13 {
		t.Fatalf("missed long failed command %+v", row)
	}
	last := &s.runs[len(s.runs)-1].Progress.Steps[0]
	last.AttemptHistory[0].Signal = 9
	if row := read(); row.Reason != "signalled_attempt" || row.RecommendedTimeoutSeconds != nil {
		t.Fatalf("signal %+v", row)
	}
	last.AttemptHistory = nil
	if row := read(); row.UnmeasuredJobs != 1 || row.Attempts != 9 || row.Reason != "incomplete_history" || row.RecommendedTimeoutSeconds != nil {
		t.Fatalf("legacy receipt %+v", row)
	}
}

func TestSandboxJobTimeoutSimulation(t *testing.T) {
	f, s, spec := newTimeoutFixture(t)
	ctx := t.Context()
	spec.Steps = []api.SandboxJobStep{{Name: "other", Command: []string{"other"}}}
	if _, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec); err != nil {
		t.Fatal(err)
	}
	seconds, window := 2, 7
	req := api.SandboxJobTimeoutSimulationRequest{Step: "test", TimeoutSeconds: &seconds, Window: &window}
	if _, err := f.client.SimulateSandboxJobTimeouts(ctx, "ci", req); err == nil {
		t.Fatal("absent step accepted in latest revision")
	}
	req.Revision = 1
	cancelled := timeoutRun("cancelled", 4000, 0)
	cancelled.State = api.SandboxJobCancelled
	legacy := timeoutRun("legacy", 3000, 0)
	legacy.Progress.Steps[0].AttemptHistory = nil
	skipped := timeoutRun("skipped", 4000, 0)
	skipped.Progress.Steps = []api.SandboxJobStepResult{{Name: "test", State: api.SandboxJobStepSkipped}}
	s.runs = []agentstore.SandboxJobReliabilityRun{cancelled, timeoutRun("boundary", 2000, 0), timeoutRun("under", 1999, 0),
		timeoutRun("recovered", 2500, 7, 0), timeoutRun("failed", 5000, 7), timeoutRun("short-retries", 1500, 7, 0),
		legacy, skipped, timeoutRun("outside", 4000, 0)}
	before, _ := json.Marshal(s.runs)
	got, err := f.client.SimulateSandboxJobTimeouts(ctx, "ci", req)
	after, _ := json.Marshal(s.runs)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) || len(f.store.sessions) != 0 || len(s.defs) != 2 || s.read.Revision != 1 || got.Definition != s.read ||
		got.Step != "test" || got.TimeoutSeconds != 2 || got.CurrentTimeoutSeconds != 20 || got.Window != 7 || len(got.Jobs) != 7 ||
		got.Evaluated != 5 || got.Unchanged != 2 || got.AtRisk != 3 || got.SuccessesAtRisk != 2 || got.RecoveriesAtRisk != 1 ||
		got.Inconclusive != 1 || got.NotRun != 1 {
		t.Fatalf("timeout simulation %+v", got)
	}
	if j := got.Jobs[2]; j.JobPath != "/v1/sandbox-jobs/recovered" || !j.RecoveryAtRisk || j.Attempt != 2 || j.DurationMS != 2500 ||
		j.RecordedTimeoutMS != 20000 || j.ProposedTimeoutMS != 2000 || j.Outcome != "at_risk" || j.Reason != "reduced_timeout" {
		t.Fatalf("recovery risk %+v", j)
	}
	if got.Jobs[0].Outcome != "at_risk" || got.Jobs[4].Outcome != "unchanged" || got.Jobs[5].Reason != "incomplete_history" || got.Jobs[6].Outcome != "not_run" {
		t.Fatalf("attempt boundaries %+v", got.Jobs)
	}
}

func TestSandboxJobTimeoutSimulationBudget(t *testing.T) {
	f, s, _ := newTimeoutFixture(t)
	for _, tc := range []struct {
		name             string
		proposed, actual int
		outcome, reason  string
	}{
		{"same", 20, 0, "unchanged", ""},
		{"remove", 0, 30000, "inconclusive", "extended_timeout"},
		{"earlier step", 29, 23000, "inconclusive", "extended_timeout"},
		{"shared cap", 25, 0, "unchanged", ""},
		{"missing budget", 0, 0, "inconclusive", "missing_time_budget"},
		{"no dispatch", 10, 0, "inconclusive", "invalid_dispatch_budget"},
		{"signal", 10, 10000, "inconclusive", "signalled_attempt"},
		{"unconfirmed", 10, 0, "inconclusive", "unconfirmed_exit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := timeoutRun("job", 20000, 7)
			a := &run.Progress.Steps[0].AttemptHistory[0]
			switch tc.name {
			case "earlier step", "shared cap":
				before := a.StartedAt.Add(-7 * time.Second)
				if tc.name == "shared cap" {
					before = a.StartedAt.Add(-15 * time.Second)
					a.TimeoutMS = 15000
				}
				run.Progress.Steps = append([]api.SandboxJobStepResult{{Name: "setup", State: api.SandboxJobSucceeded, StartedAt: &before}}, run.Progress.Steps...)
			case "missing budget":
				run.Progress.TimeoutSeconds = 0
			case "no dispatch":
				a.TimeoutMS = 0
			case "signal":
				a.Signal = 9
			case "unconfirmed":
				a.ExitCode = nil
			}
			s.runs = []agentstore.SandboxJobReliabilityRun{run}
			got, err := f.client.SimulateSandboxJobTimeouts(t.Context(), "ci", api.SandboxJobTimeoutSimulationRequest{Step: "test", TimeoutSeconds: &tc.proposed})
			if err != nil || len(got.Jobs) != 1 || got.Jobs[0].Outcome != tc.outcome || got.Jobs[0].Reason != tc.reason ||
				got.Jobs[0].ProposedTimeoutMS != tc.actual || got.AtRisk != 0 {
				t.Fatalf("replay %+v %v", got, err)
			}
		})
	}
}

func TestSandboxJobTimeoutValidation(t *testing.T) {
	f, s, _ := newTimeoutFixture(t)
	for _, body := range []string{`{}`, `{"step":"test"}`, `{"step":"test","timeout_seconds":null}`, `{"step":"bad step","timeout_seconds":5}`,
		`{"step":"test","timeout_seconds":-1}`, `{"step":"test","timeout_seconds":31}`, `{"step":"test","timeout_seconds":2.5}`,
		`{"step":"test","timeout_seconds":1,"revision":-1}`, `{"step":"test","timeout_seconds":1,"window":0}`,
		`{"step":"test","timeout_seconds":1,"window":21}`, `{"step":"test","timeout_seconds":1,"extra":true}`} {
		r := httptest.NewRequest(http.MethodPost, "/simulate-timeouts", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.SetPathValue("name", "ci")
		w := httptest.NewRecorder()
		f.h.SimulateJobTimeouts(w, r, pro())
		if w.Code != http.StatusBadRequest || s.read.Revision != 0 {
			t.Fatalf("body %s: %d %s", body, w.Code, w.Body.String())
		}
	}
	for _, bad := range []string{"-1", "101", "", "0.5", "20&headroom_percent=30"} {
		r := httptest.NewRequest(http.MethodGet, "/reliability?headroom_percent="+bad, nil)
		r.SetPathValue("name", "ci")
		w := httptest.NewRecorder()
		f.h.JobReliability(w, r, pro())
		if w.Code != http.StatusBadRequest || s.read.Revision != 0 {
			t.Fatalf("headroom %s returned %d", bad, w.Code)
		}
	}
	zero := 0
	got, err := f.client.SimulateSandboxJobTimeouts(t.Context(), "ci", api.SandboxJobTimeoutSimulationRequest{Step: "test", TimeoutSeconds: &zero})
	if err != nil || got.Window != 20 || got.Evaluated != 0 || got.Jobs == nil || len(got.Jobs) != 0 || len(f.store.sessions) != 0 {
		t.Fatalf("empty history %+v %v", got, err)
	}
}

func TestSandboxJobTimeoutFromWorker(t *testing.T) {
	f, s, _ := newRetryFixture(t)
	ctx := t.Context()
	if _, err := f.client.RunSandboxJobDefinition(ctx, "ci", "timed-test", api.SandboxJobDefinitionRun{SnapshotID: f.request.SnapshotID}); err != nil {
		t.Fatal(err)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	f.failed = "test"
	for range 3 {
		f.tick(t)
	}
	f.failed = ""
	done := f.finish(t)
	s.runs = []agentstore.SandboxJobReliabilityRun{{ID: done.ID, State: done.State, Progress: f.jobs.job.Progress, RAMMB: 1024}}
	report, err := f.client.GetSandboxJobReliability(ctx, "ci", 1)
	if err != nil || len(report.Steps) != 1 {
		t.Fatalf("report %+v %v", report, err)
	}
	stats := report.Steps[0].Timeout
	if stats.ConfiguredSeconds != 0 || stats.Attempts != 2 || stats.MaxMS == nil || *stats.MaxMS != 1000 || stats.PeakUtilization == nil ||
		*stats.PeakUtilization != 1000/float64(f.timeouts[1]) {
		t.Fatalf("worker stats %+v", stats)
	}
	one := 1
	got, err := f.client.SimulateSandboxJobTimeouts(ctx, "ci", api.SandboxJobTimeoutSimulationRequest{Step: "test", TimeoutSeconds: &one})
	if err != nil || got.AtRisk != 1 || got.RecoveriesAtRisk != 1 || len(got.Jobs) != 1 || got.Jobs[0].Attempt != 1 || len(f.store.sessions) != 1 {
		t.Fatalf("worker replay %+v %v", got, err)
	}
}
