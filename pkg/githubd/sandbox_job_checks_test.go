// adr: 20261223224611
package githubd

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const sandboxCheckRun, sandboxCheckJob = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"

// sandboxCheckStore holds one run. A claim returns it with the last saved
// delivery state, as the database does.
type sandboxCheckStore struct {
	check         agentstore.SandboxJobPullRequestCheck
	job           *agentstore.SandboxJob
	pipeline      *agentstore.SandboxPipelineProgress
	saves, delays int
}

func (s *sandboxCheckStore) ClaimSandboxJobPullRequestCheck(context.Context, bool) (agentstore.SandboxJobPullRequestCheck, error) {
	return s.check, nil
}

func (s *sandboxCheckStore) RenewSandboxJobPullRequestCheck(_ context.Context, c agentstore.SandboxJobPullRequestCheck) (agentstore.SandboxJobPullRequestCheck, error) {
	c.Number, c.ID, c.Completed, c.Restarted, c.Delivered = c.Number+1, 0, false, false, ""
	s.check = c
	return c, nil
}

func (s *sandboxCheckStore) SaveSandboxJobPullRequestCheck(_ context.Context, c agentstore.SandboxJobPullRequestCheck) error {
	s.saves++
	c.Attempts = 0
	s.check = c
	return nil
}

func (s *sandboxCheckStore) DelaySandboxJobPullRequestCheck(context.Context, agentstore.SandboxJobPullRequestCheck, time.Duration) error {
	s.delays++
	s.check.Attempts++
	return nil
}

func (s *sandboxCheckStore) SandboxJob(_ context.Context, account, id string) (agentstore.SandboxJob, error) {
	if s.job == nil || account != s.check.AccountID || id != sandboxCheckJob {
		return agentstore.SandboxJob{}, agentstore.ErrNotFound
	}
	return *s.job, nil
}

func (s *sandboxCheckStore) SandboxPipelineProgress(_ context.Context, account, _ string) (agentstore.SandboxPipelineProgress, error) {
	if s.pipeline == nil || account != s.check.AccountID {
		return agentstore.SandboxPipelineProgress{}, agentstore.ErrNotFound
	}
	return *s.pipeline, nil
}

// fakeGitHubChecks is GitHub's Checks API for one commit.
type fakeGitHubChecks struct {
	runs            []map[string]any
	creates, writes int
	status          int  // Refuse writes with this status.
	loseAnswer      bool // Accept the next write, then break its answer.
}

func (g *fakeGitHubChecks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(g.runs), "check_runs": g.runs})
		return
	}
	g.writes++
	if g.status != 0 {
		w.WriteHeader(g.status)
		return
	}
	var payload map[string]any
	_ = json.NewDecoder(r.Body).Decode(&payload)
	run := map[string]any{"id": len(g.runs) + 1, "app": map[string]any{"id": 9}}
	if r.Method == http.MethodPost {
		g.creates++
		g.runs = append(g.runs, run)
	} else {
		run = g.runs[r.URL.Path[len(r.URL.Path)-1]-'1']
	}
	for key, value := range payload {
		run[key] = value
	}
	if g.loseAnswer {
		g.loseAnswer = false
		_, _ = w.Write([]byte("{"))
		return
	}
	_ = json.NewEncoder(w).Encode(run)
}

func (g *fakeGitHubChecks) last() string {
	run := g.runs[len(g.runs)-1]
	conclusion, _ := run["conclusion"].(string)
	return run["status"].(string) + "/" + conclusion
}

func newSandboxCheck(t *testing.T, state string) (*sandboxCheckStore, *fakeGitHubChecks, func()) {
	t.Helper()
	store := &sandboxCheckStore{check: agentstore.SandboxJobPullRequestCheck{RunID: sandboxCheckRun, AccountID: "acct", Definition: "ci",
		Repository: "acme/api", InstallationID: 7, HeadSHA: strings.Repeat("a", 40), State: state, Number: 1}}
	github := &fakeGitHubChecks{}
	server := httptest.NewServer(github)
	t.Cleanup(server.Close)
	tokens := NewTokenCache(fakeFetcher(func(_ context.Context, id int64) (string, time.Time, error) {
		if id != 7 {
			t.Errorf("token for installation %d", id)
		}
		return "token", time.Now().Add(time.Hour), nil
	}), time.Minute)
	checks := &ChecksAPI{Tokens: tokens, HTTP: &singleHostClient{base: server.Client(), api: server.URL}, AppID: 9}
	return store, github, func() {
		t.Helper()
		if err := DeliverSandboxJobCheck(t.Context(), store, checks, true, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSandboxJobCheckFollowsRun(t *testing.T) {
	store, github, deliver := newSandboxCheck(t, agentstore.SandboxJobPullRequestWaiting)
	expect := func(want string, creates, writes int) {
		t.Helper()
		if got := github.last(); got != want || github.creates != creates || github.writes != writes {
			t.Fatalf("Check is %s after %d creates and %d writes, want %s, %d, %d", got, github.creates, github.writes, want, creates, writes)
		}
	}
	github.loseAnswer = true
	deliver()
	if store.delays != 1 || store.check.ID != 0 {
		t.Fatal("recorded a Check without its ID")
	}
	deliver() // Finds the created Check instead of making another.
	expect("queued/", 1, 2)

	store.check.State, store.check.JobID = agentstore.SandboxJobPullRequestRunning, sandboxCheckJob
	store.job = &agentstore.SandboxJob{ID: sandboxCheckJob, State: api.SandboxJobRunning}
	deliver()
	expect("in_progress/", 1, 3)
	deliver() // The job was saved again, but nothing visible changed.
	expect("in_progress/", 1, 3)

	store.check.State, store.check.Result = agentstore.SandboxJobPullRequestDone, agentstore.SandboxJobPullRequestCancelled
	store.check.Reason, store.job.State = agentstore.SandboxJobPullRequestSuperseded, api.SandboxJobCancelled
	deliver()
	expect("completed/cancelled", 1, 4)

	// The commit is the head again. A completed Check stays as it is.
	store.check.State, store.check.Result, store.check.Reason, store.check.JobID = agentstore.SandboxJobPullRequestWaiting, "", "", ""
	deliver()
	expect("queued/", 2, 5)
	if first := github.runs[0]; first["status"] != "completed" || first["external_id"] == github.runs[1]["external_id"] {
		t.Fatalf("the first Check was reopened: %v", first)
	}
}

// A run can start over and end again between two deliveries, with the same
// text. GitHub waits for an answer to its re-run, so it still gets a new Check.
func TestSandboxJobCheckAnswersAQuickRerun(t *testing.T) {
	store, github, deliver := newSandboxCheck(t, agentstore.SandboxJobPullRequestDone)
	store.check.Result, store.check.Reason = agentstore.SandboxJobPullRequestActionRequired, agentstore.SandboxJobPullRequestFork
	deliver()
	deliver()
	if github.writes != 1 {
		t.Fatalf("%d writes for an unchanged Check", github.writes)
	}
	store.check.Restarted = true
	if deliver(); github.creates != 2 || github.last() != "completed/action_required" || github.runs[0]["external_id"] == github.runs[1]["external_id"] {
		t.Fatalf("%d creates, Checks %v", github.creates, github.runs)
	}
}

func TestSandboxJobCheckNamesItsEvent(t *testing.T) {
	for event, want := range map[string]string{
		agentstore.SandboxJobEventPullRequest: "Gregale / ci", agentstore.SandboxJobEventPush: "Gregale / ci (push)",
		agentstore.SandboxJobEventSchedule: "Gregale / ci (schedule)",
	} {
		store, github, deliver := newSandboxCheck(t, agentstore.SandboxJobPullRequestWaiting)
		store.check.Event = event
		if deliver(); github.runs[0]["name"] != want {
			t.Fatalf("%s Check %v", event, github.runs[0])
		}
	}
	store, github, deliver := newSandboxCheck(t, agentstore.SandboxJobPullRequestWaiting)
	store.check.Event, store.check.Matrix = agentstore.SandboxJobEventPush, "NODE=22,SHARD=1"
	if deliver(); github.runs[0]["name"] != "Gregale / ci (push, NODE=22, SHARD=1)" {
		t.Fatalf("matrix Check %v", github.runs[0])
	}
}

func TestSandboxJobCheckGivesUp(t *testing.T) {
	for _, tc := range []struct{ status, attempts int }{
		{http.StatusForbidden, api.SandboxJobCheckRefusalsMax},
		{http.StatusUnprocessableEntity, api.SandboxJobCheckRefusalsMax},
		{http.StatusBadGateway, api.SandboxJobCheckAttemptsMax},
	} {
		store, github, deliver := newSandboxCheck(t, agentstore.SandboxJobPullRequestWaiting)
		github.status = tc.status
		for range tc.attempts - 1 {
			deliver()
		}
		if store.saves != 0 {
			t.Fatalf("status %d: gave up early", tc.status)
		}
		if deliver(); store.saves != 1 || store.check.ID != 0 || store.check.Delivered != "" {
			t.Fatalf("status %d: %d saves, check %+v", tc.status, store.saves, store.check)
		}
	}
}

func TestSandboxJobCheckSkipsUncoveredRuns(t *testing.T) {
	for _, reason := range []string{agentstore.SandboxJobPullRequestDraft, agentstore.SandboxJobPullRequestBaseBranch, agentstore.SandboxJobPullRequestTriggerRemoved} {
		store, github, deliver := newSandboxCheck(t, agentstore.SandboxJobPullRequestDone)
		store.check.Result, store.check.Reason = agentstore.SandboxJobPullRequestCancelled, reason
		if deliver(); github.writes != 0 || store.saves != 1 {
			t.Fatalf("%s: %d writes, %d saves", reason, github.writes, store.saves)
		}
		// One that already shows in the pull request has to end.
		github.runs = append(github.runs, map[string]any{"id": 1})
		store.check.ID = 1
		if deliver(); github.last() != "completed/cancelled" {
			t.Fatalf("%s: open Check is %s", reason, github.last())
		}
	}
}

func TestSandboxJobCheckSummary(t *testing.T) {
	code, end := 1, time.Unix(100, 0)
	job := &agentstore.SandboxJob{ID: sandboxCheckJob, State: api.SandboxJobFailed, Progress: agentstore.SandboxJobProgress{
		Steps: []api.SandboxJobStepResult{
			{Name: "build", State: api.SandboxJobSucceeded, FinishedAt: &end, DurationMS: 61234, ExitCode: new(int)},
			{Name: "test", State: api.SandboxJobFailed, FinishedAt: &end, DurationMS: 2000, ExitCode: &code},
		},
		JUnit: &agentstore.SandboxJobJUnit{Status: "parsed", Totals: &agentstore.SandboxJobJUnitTotals{Executed: 12, Failures: 2, Skipped: 1},
			Cases: []agentstore.SandboxJobTestCase{{Name: "SECRET-case"}}},
		Quality: &api.SandboxJobQuality{Checked: 3, Failures: []api.SandboxJobAssertionFailure{{Field: "SECRET-field"}},
			TestGate: &api.SandboxJobTestGateResult{Outcome: "failed", Violations: []string{"SECRET-violation"}}},
		Outputs:  api.SandboxJobOutputs{"coverage": json.RawMessage(`"SECRET-output"`)},
		Logs:     api.SandboxJobLogs{Stdout: []byte("SECRET-log"), Stderr: []byte("SECRET-log")},
		ExitCode: &code,
		Failure:  &api.SandboxJobFailure{Phase: api.SandboxJobPhaseCommand, Code: api.SandboxJobFailureCommandExit, Message: "SECRET-message"},
	}}
	job.Request.Steps = []api.SandboxJobStep{{Name: "build"}, {Name: "test"}, {Name: "deploy"}}
	check := agentstore.SandboxJobPullRequestCheck{Definition: "ci", Revision: 4, JobID: sandboxCheckJob, State: agentstore.SandboxJobPullRequestDone,
		Result: agentstore.SandboxJobPullRequestFailure, Reason: api.SandboxJobFailureCommandExit}
	t.Setenv(hostidentity.EnvPlatformDomain, "gregale.example")
	page := "https://gregale.example/dashboard/sandbox-jobs/" + sandboxCheckJob
	payload, ok := sandboxJobCheckPayload(check, job, nil)
	if !ok || payload.DetailsURL != page || payload.Name != "Gregale / ci" || payload.Status != "completed" || payload.Conclusion != "failure" || payload.Output.Title != "Step test failed" {
		t.Fatalf("payload %+v %+v", payload, payload.Output)
	}
	for _, want := range []string{"revision 4", sandboxCheckJob, "| `build` | succeeded | 0 | 1m1.2s |", "| `test` | failed | 1 | 2s |", "| `deploy` | skipped | – | – |",
		"Tests: 12 run, 2 failed, 0 errors, 1 skipped.", "Test gate: failed.", "Output checks: 1 of 2 passed.", "[Read the logs on Gregale](" + page + ")", "gregale sandbox job logs " + sandboxCheckJob} {
		if !strings.Contains(payload.Output.Summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, payload.Output.Summary)
		}
	}
	if raw, _ := json.Marshal(payload); strings.Contains(string(raw), "SECRET") {
		t.Fatalf("the Check publishes private text: %s", raw)
	}

	lost := &agentstore.SandboxJob{ID: sandboxCheckJob, State: api.SandboxJobFailed, Progress: agentstore.SandboxJobProgress{
		Failure: &api.SandboxJobFailure{Phase: api.SandboxJobPhaseProvisioning, Code: api.SandboxJobFailureVMLost}}}
	check.Reason = api.SandboxJobFailureVMLost
	if payload, _ = sandboxJobCheckPayload(check, lost, nil); payload.Conclusion != "failure" || !strings.Contains(payload.Output.Summary, "a problem at Gregale") {
		t.Fatalf("infrastructure failure reads %+v", payload.Output)
	}
	check.JobID, check.Reason = "", "bad reason\n<img>"
	if payload, _ = sandboxJobCheckPayload(check, nil, nil); strings.Contains(payload.Output.Summary, "img") || payload.Output.Title != "Did not start" || payload.DetailsURL != "" {
		t.Fatalf("unknown reason reads %+v", payload.Output)
	}
}

func TestSandboxPipelineCheck(t *testing.T) {
	t.Setenv(hostidentity.EnvPlatformDomain, "gregale.example")
	store, github, deliver := newSandboxCheck(t, agentstore.SandboxJobPullRequestRunning)
	store.check.Workflow, store.check.WorkflowRunID = "release", "workflow-run"
	passed := agentstore.SandboxPipelineProgressStage{Name: "unit", Status: "succeeded", Duration: 2 * time.Second, Result: &api.WorkflowSandboxResult{
		JobID: "job-1", State: api.SandboxJobSucceeded, Definition: &api.SandboxJobDefinitionRef{Name: "unit-tests", Revision: 3}, Outputs: api.SandboxJobOutputs{"x": json.RawMessage(`"SECRET"`)}}}
	store.pipeline = &agentstore.SandboxPipelineProgress{Status: "awaiting_event", Stages: []agentstore.SandboxPipelineProgressStage{passed,
		{Name: "build", Status: "awaiting_event"}, {Name: "smoke", Status: "pending"}}}
	deliver()
	run := github.runs[0]
	summary := run["output"].(map[string]any)["summary"].(string)
	if github.last() != "in_progress/" || run["details_url"] != "https://gregale.example/dashboard/sandbox-jobs/job-1" || run["name"] != "Gregale / ci (pipeline release)" {
		t.Fatalf("running pipeline shows %v", run)
	}
	for _, want := range []string{"| `unit` | `unit-tests`, revision 3 | succeeded | 2s | [`job-1`](https://gregale.example/dashboard/sandbox-jobs/job-1) |", "| `build` | – | running | – | – |", "| `smoke` | – | pending |"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary lacks %q:\n%s", want, summary)
		}
	}

	store.check.State, store.check.Result, store.check.Reason = agentstore.SandboxJobPullRequestDone, agentstore.SandboxJobPullRequestFailure, api.SandboxJobFailureCommandExit
	store.pipeline.Status = "failed"
	store.pipeline.Stages[1] = agentstore.SandboxPipelineProgressStage{Name: "build", Status: "failed", Result: &api.WorkflowSandboxResult{JobID: "job-2", State: api.SandboxJobFailed, ErrorCode: api.SandboxJobFailureCommandExit}}
	deliver()
	output := github.runs[0]["output"].(map[string]any)
	if github.last() != "completed/failure" || github.creates != 1 || output["title"] != "Stage build failed" || github.runs[0]["details_url"] != "https://gregale.example/dashboard/sandbox-jobs/job-2" || !strings.Contains(output["summary"].(string), "gregale sandbox job logs job-2") {
		t.Fatalf("failed pipeline shows %v", github.runs)
	}
	if strings.Contains(output["summary"].(string), "SECRET") {
		t.Fatal("the Check publishes a stage's output")
	}
}

func TestSandboxJobCheckNamesTheMergeResult(t *testing.T) {
	head, merge := strings.Repeat("a", 40), strings.Repeat("e", 40)
	check := agentstore.SandboxJobPullRequestCheck{Definition: "ci", Event: agentstore.SandboxJobEventPullRequest, JobID: sandboxCheckJob, HeadSHA: head,
		State: agentstore.SandboxJobPullRequestDone, Result: agentstore.SandboxJobPullRequestSuccess}
	for _, tested := range []string{head, merge} {
		job := &agentstore.SandboxJob{ID: sandboxCheckJob, State: api.SandboxJobSucceeded, Progress: agentstore.SandboxJobProgress{Checkout: &api.SandboxCheckout{CommitSHA: tested}}}
		payload, _ := sandboxJobCheckPayload(check, job, nil)
		if got := strings.Contains(payload.Output.Summary, "Tested as merged into the base branch: "+merge); got != (tested == merge) {
			t.Errorf("a job that tested %s shows:\n%s", tested, payload.Output.Summary)
		}
	}
}

func TestSandboxJobCheckWithoutChanges(t *testing.T) {
	payload, ok := sandboxJobCheckPayload(agentstore.SandboxJobPullRequestCheck{Definition: "ci", State: agentstore.SandboxJobPullRequestDone,
		Result: agentstore.SandboxJobPullRequestSuccess, Reason: agentstore.SandboxJobPullRequestPathsUnchanged}, nil, nil)
	if !ok || payload.Status != checkCompleted || payload.Conclusion != "success" || payload.Output.Title != "Nothing to test" {
		t.Fatalf("a commit without changes shows %+v", payload)
	}
}

func TestSandboxPipelineCheckVerdict(t *testing.T) {
	check := agentstore.SandboxJobPullRequestCheck{Definition: "ci", Workflow: "release", State: agentstore.SandboxJobPullRequestDone}
	for _, tc := range []struct{ run, result, reason, title string }{
		{"run", agentstore.SandboxJobPullRequestSuccess, "", "Passed"},
		{"run", agentstore.SandboxJobPullRequestSuccess, agentstore.SandboxJobPullRequestStagesSkipped, "Nothing to run"},
		{"run", agentstore.SandboxJobPullRequestCancelled, agentstore.SandboxJobPullRequestSuperseded, "Replaced by a newer commit"},
		{"", agentstore.SandboxJobPullRequestFailure, "workflow_definition_not_found", "Did not start"},
		{"", agentstore.SandboxJobPullRequestActionRequired, agentstore.SandboxJobPullRequestFork, "Forks do not run"},
		{"run", agentstore.SandboxJobPullRequestActionRequired, agentstore.SandboxJobPullRequestDefinitionSecrets, "The definition uses secrets"},
	} {
		check.WorkflowRunID, check.Result, check.Reason = tc.run, tc.result, tc.reason
		payload, ok := sandboxJobCheckPayload(check, nil, &agentstore.SandboxPipelineProgress{})
		if !ok || payload.Output.Title != tc.title || payload.Conclusion != tc.result {
			t.Errorf("%s %q shows %+v, want %q", tc.result, tc.reason, payload.Output, tc.title)
		}
	}
}
