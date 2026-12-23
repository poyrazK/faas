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

// Each attempt uses half a second. The worker picks up retries one second
// after the two-second delay, so elapsed wait and policy backoff differ.
func retryRun(id string, codes ...int) agentstore.SandboxJobReliabilityRun {
	first := time.Unix(1800000000, 0).UTC()
	start := first
	step := api.SandboxJobStepResult{Name: "test", StartedAt: &first, Attempts: len(codes)}
	for i, code := range codes {
		finished := start.Add(500 * time.Millisecond)
		a := api.SandboxJobStepAttempt{Attempt: i + 1, StartedAt: start, FinishedAt: &finished, DurationMS: 500, ExitCode: &code, State: api.SandboxJobFailed}
		if code == 0 {
			a.State = api.SandboxJobSucceeded
		}
		if i+1 < len(codes) {
			at := finished.Add(2 * time.Second)
			a.RetryAt = &at
			start = at.Add(time.Second)
		}
		step.AttemptHistory = append(step.AttemptHistory, a)
		step.State, step.ExitCode, step.FinishedAt = a.State, a.ExitCode, a.FinishedAt
	}
	return agentstore.SandboxJobReliabilityRun{ID: id, State: step.State, RAMMB: 1024, Progress: agentstore.SandboxJobProgress{
		TimeoutSeconds: 30, Steps: []api.SandboxJobStepResult{step},
	}}
}

func newRetryFixture(t *testing.T) (*stepFixture, *reliabilityFixture, api.CreateSandboxJobRequest) {
	t.Helper()
	f, s, spec := newReliabilityFixture(t)
	spec.JUnitFile = ""
	spec.Steps[0].Retries = 2
	spec.Steps[0].RetryBackoffSeconds = 2
	if _, err := f.client.PutSandboxJobDefinition(t.Context(), "ci", spec); err != nil {
		t.Fatal(err)
	}
	return f, s, spec
}

func TestSandboxJobRetryEffectiveness(t *testing.T) {
	f, s, _ := newRetryFixture(t)
	report := func() api.SandboxJobStepReliability {
		t.Helper()
		result, err := f.client.GetSandboxJobReliability(t.Context(), "ci", 0)
		if err != nil || len(result.Steps) != 1 {
			t.Fatalf("reliability %+v %v", result, err)
		}
		return result.Steps[0]
	}
	for i := range 4 {
		s.runs = append(s.runs, retryRun(fmt.Sprint(i), 7, 7, 7))
	}
	if row := report(); row.RecommendedRetries != nil || len(row.RetryExitCodes) != 1 || row.RetryExitCodes[0].Recommendation != "" {
		t.Fatalf("counted multiple retries as distinct jobs %+v", row)
	}
	s.runs = append(s.runs, retryRun("fifth", 7, 7, 7))
	if row := report(); row.RecommendedRetries == nil || *row.RecommendedRetries != 0 {
		t.Fatalf("expected explicit zero retry cap %+v", row)
	}
	cancelled := retryRun("cancelled", 7, 0)
	cancelled.State = api.SandboxJobCancelled
	s.runs = append(s.runs, retryRun("recover", 75, 0), retryRun("first-pass", 0), cancelled)
	row := report()
	if row.Executions != 7 || row.RetriedJobs != 6 || row.Retries != 11 || row.IneffectiveRetries != 10 ||
		row.Recoveries != 1 || row.RecoveryRate == nil || *row.RecoveryRate != 1.0/6 || row.UnmeasuredRetries != 0 ||
		row.RetryComputeMBSeconds != 11*512 || row.RetryBackoffMS != 22000 || row.RetryWaitMS != 33000 ||
		row.RecommendedRetries == nil || *row.RecommendedRetries != 1 || len(row.RetryExitCodes) != 2 {
		t.Fatalf("wrong retry metrics %+v", row)
	}
	bad, good := row.RetryExitCodes[0], row.RetryExitCodes[1]
	if bad.ExitCode != 7 || bad.RetriedJobs != 5 || bad.Retries != 10 || bad.Recoveries != 0 || bad.Recommendation != "review_exclusion" ||
		good.ExitCode != 75 || good.RetriedJobs != 1 || good.RecoveryRate != 1 || good.Recommendation != "" {
		t.Fatalf("exit codes %+v", row.RetryExitCodes)
	}
	legacy := retryRun("legacy", 7, 7, 0)
	legacy.Progress.Steps[0].AttemptHistory = nil
	s.runs = append(s.runs, legacy)
	if row = report(); row.UnmeasuredRetries != 2 || row.Recoveries != 2 || row.RetryComputeMBSeconds != 11*512 ||
		row.RecommendedRetries != nil || row.RetryExitCodes[0].Recommendation != "" {
		t.Fatalf("legacy history gave false precision %+v", row)
	}
	s.runs[len(s.runs)-1] = retryRun("late-recovery", 7, 7, 0)
	if row = report(); row.RecommendedRetries != nil || row.RetryExitCodes[0].Recommendation != "" ||
		row.RetryExitCodes[0].Recoveries != 1 || row.RetryExitCodes[0].RetriedJobs != 6 {
		t.Fatalf("failed to preserve late recovery %+v", row)
	}
	s.runs = []agentstore.SandboxJobReliabilityRun{retryRun("unknown-ram", 7, 0)}
	s.runs[0].RAMMB = 0
	if row = report(); row.UnmeasuredRetries != 1 || row.RetryComputeMBSeconds != 0 || row.RetryBackoffMS != 2000 ||
		row.RetryWaitMS != 3000 || row.RecommendedRetries != nil {
		t.Fatalf("missing RAM discarded timing or inflated compute %+v", row)
	}
}

func TestSandboxJobRetrySimulation(t *testing.T) {
	ctx := t.Context()
	f, s, spec := newRetryFixture(t)
	spec.Steps = []api.SandboxJobStep{{Name: "other", Command: []string{"other"}}}
	if _, err := f.client.PutSandboxJobDefinition(ctx, "ci", spec); err != nil {
		t.Fatal(err)
	}
	one, window := 1, 8
	req := api.SandboxJobRetrySimulationRequest{Step: "test", Retries: &one, RetryOnExitCodes: []int{7}, RetryBackoffSeconds: 2, Window: &window}
	if _, err := f.client.SimulateSandboxJobRetries(ctx, "ci", req); err == nil {
		t.Fatal("step absent from latest revision accepted")
	}
	req.Revision = 1
	cancelled := retryRun("cancelled", 7, 0)
	cancelled.State = api.SandboxJobCancelled
	skipped := retryRun("skipped", 0)
	skipped.Progress.Steps = []api.SandboxJobStepResult{{Name: "test", State: api.SandboxJobStepSkipped}}
	legacy := retryRun("legacy", 7, 0)
	legacy.Progress.Steps[0].AttemptHistory = nil
	signal := retryRun("signal", 7)
	signal.Progress.Steps[0].AttemptHistory[0].Signal = 9
	s.runs = []agentstore.SandboxJobReliabilityRun{cancelled, retryRun("exhausted", 7, 7, 7), retryRun("recovered", 75, 0),
		retryRun("mixed", 7, 75, 0), retryRun("extra", 7), retryRun("pass", 0), skipped, legacy, signal, retryRun("outside", 7, 7, 7)}
	before, _ := json.Marshal(s.runs)
	got, err := f.client.SimulateSandboxJobRetries(ctx, "ci", req)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(s.runs)
	if string(before) != string(after) || len(f.store.sessions) != 0 || s.read.Revision != 1 || got.Definition != s.read || got.Step != "test" {
		t.Fatalf("unexpected side effect or incorrect revision %+v", got)
	}
	if got.Window != window || len(got.Jobs) != window || got.Evaluated != 5 || got.Unchanged != 2 || got.Inconclusive != 2 ||
		got.NotRun != 1 || got.AvoidedRetries != 3 || got.LostRecoveries != 2 || got.SavedComputeMBSeconds != 1536 || got.SavedBackoffMS != 6000 {
		t.Fatalf("wrong simulation summary %+v", got)
	}
	for i, want := range []struct {
		outcome, reason string
		decision        int
	}{
		{"retries_avoided", "retries_exhausted", 2}, {"lost_recovery", "exit_code_not_selected", 1},
		{"lost_recovery", "exit_code_not_selected", 2}, {"inconclusive", "additional_retry", 1},
		{"unchanged", "", 0}, {"not_run", "", 0}, {"inconclusive", "incomplete_history", 0}, {"unchanged", "", 0},
	} {
		job := got.Jobs[i]
		if job.Outcome != want.outcome || job.Reason != want.reason || job.DecisionAttempt != want.decision {
			t.Fatalf("job %d %+v want %+v", i, job, want)
		}
	}
	if j := got.Jobs[2]; j.JobPath != "/v1/sandbox-jobs/mixed" || j.ExitCode == nil || *j.ExitCode != 75 ||
		j.AvoidedRetries != 1 || j.SavedComputeMBSeconds != 512 || j.SavedBackoffMS != 2000 {
		t.Fatalf("mixed result %+v", j)
	}
}

func TestSandboxJobRetrySimulationDecisions(t *testing.T) {
	f, s, _ := newRetryFixture(t)
	for _, tc := range []struct {
		name                  string
		retries, delay        int
		mode, outcome, reason string
		decision, avoided     int
	}{
		{"same", 2, 2, "fixed", "unchanged", "", 0, 0},
		{"disabled", 0, 0, "", "lost_recovery", "retries_disabled", 1, 2},
		{"shorter", 2, 1, "fixed", "inconclusive", "backoff_changed", 1, 0},
		{"exponential", 2, 2, "exponential", "inconclusive", "backoff_changed", 2, 0},
		{"budget", 2, 30, "fixed", "lost_recovery", "insufficient_time", 1, 2},
		{"no timeout", 2, 2, "fixed", "inconclusive", "missing_time_budget", 0, 0},
		{"no start", 2, 2, "fixed", "inconclusive", "missing_time_budget", 0, 0},
		{"invalid duration", 0, 0, "", "inconclusive", "incomplete_history", 0, 0},
		{"no ram", 0, 0, "", "inconclusive", "missing_compute_evidence", 1, 0},
		{"unknown exit", 0, 0, "", "inconclusive", "unconfirmed_exit", 0, 0},
		{"interrupted", 0, 0, "", "inconclusive", "interrupted_retry", 0, 0},
		{"broken order", 0, 0, "", "inconclusive", "incomplete_history", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := retryRun("job", 7, 7, 0)
			history := run.Progress.Steps[0].AttemptHistory
			switch tc.name {
			case "no timeout":
				run.Progress.TimeoutSeconds = 0
			case "no start":
				run.Progress.Steps[0].StartedAt = nil
			case "invalid duration":
				history[1].DurationMS = 0
			case "no ram":
				run.RAMMB = 0
			case "unknown exit":
				history[0].ExitCode = nil
			case "interrupted":
				history[2].RetryAt = history[2].FinishedAt
			case "broken order":
				history[1].StartedAt = history[0].StartedAt
			}
			s.runs = []agentstore.SandboxJobReliabilityRun{run}
			got, err := f.client.SimulateSandboxJobRetries(t.Context(), "ci", api.SandboxJobRetrySimulationRequest{
				Step: "test", Retries: &tc.retries, RetryBackoffSeconds: tc.delay, RetryBackoff: tc.mode,
			})
			if err != nil || len(got.Jobs) != 1 {
				t.Fatalf("simulation %+v %v", got, err)
			}
			j := got.Jobs[0]
			if j.Outcome != tc.outcome || j.Reason != tc.reason || j.DecisionAttempt != tc.decision || got.AvoidedRetries != tc.avoided ||
				got.SavedComputeMBSeconds != float64(512*tc.avoided) || got.SavedBackoffMS != int64(2000*tc.avoided) {
				t.Fatalf("replay %+v", got)
			}
		})
	}
}

func TestSandboxJobRetrySimulationValidation(t *testing.T) {
	f, s, _ := newRetryFixture(t)
	for _, body := range []string{
		`{}`, `{"step":"test"}`, `{"step":"test","retries":null}`, `{"step":"other","retries":1}`,
		`{"step":"test","retries":3}`, `{"step":"test","retries":1,"window":0}`,
		`{"step":"test","retries":1,"window":21}`, `{"step":"test","retries":1,"revision":-1}`,
		`{"step":"test","retries":0,"retry_backoff_seconds":2}`, `{"step":"test","retries":1,"retry_backoff":"random"}`,
		`{"step":"test","retries":1,"retry_on_exit_codes":[7,7]}`, `{"step":"test","retries":1,"retry_on_exit_codes":[]}`,
		`{"step":"test","retries":0,"extra":true}`, `{"step":"test","retries":0}`,
	} {
		path := "/simulate-retries"
		if body == `{"step":"test","retries":0}` {
			path += "?revision=1"
		}
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.SetPathValue("name", "ci")
		w := httptest.NewRecorder()
		f.h.SimulateJobRetries(w, r, pro())
		if w.Code != http.StatusBadRequest || s.read.Revision != 0 {
			t.Fatalf("body %s: %d %s", body, w.Code, w.Body.String())
		}
	}
	zero := 0
	got, err := f.client.SimulateSandboxJobRetries(t.Context(), "ci", api.SandboxJobRetrySimulationRequest{Step: "test", Retries: &zero})
	if err != nil || got.Window != 20 || got.Jobs == nil || len(got.Jobs) != 0 || got.Evaluated != 0 || len(f.store.sessions) != 0 {
		t.Fatalf("empty history %+v %v", got, err)
	}
}

func TestSandboxJobRetrySimulationFromWorker(t *testing.T) {
	ctx := t.Context()
	f, s, _ := newRetryFixture(t)
	src := api.SandboxJobDefinitionRun{SnapshotID: f.request.SnapshotID}
	if _, err := f.client.RunSandboxJobDefinition(ctx, "ci", "saved-test", src); err != nil {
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
	row, err := f.client.GetSandboxJobReliability(ctx, "ci", 1)
	if err != nil || len(row.Steps) != 1 || row.Steps[0].Recoveries != 1 || row.Steps[0].RetryBackoffMS != 2000 || row.Steps[0].RetryComputeMBSeconds != 1024 {
		t.Fatalf("worker report %+v %v", row, err)
	}
	zero := 0
	result, err := f.client.SimulateSandboxJobRetries(ctx, "ci", api.SandboxJobRetrySimulationRequest{Step: "test", Retries: &zero})
	if err != nil || result.LostRecoveries != 1 || result.SavedComputeMBSeconds != 1024 || result.SavedBackoffMS != 2000 || len(f.store.sessions) != 1 {
		t.Fatalf("worker simulation %+v %v", result, err)
	}
}
