// adr: 20261224190100
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

var headCheckout = &agents.Checkout{Repository: "acme/app", Commit: strings.Repeat("a", 40), InstallationID: installation}

// endRun admits a run of agent name, claims it and ends it with f.
func endRun(t *testing.T, s *agents.Store, a agents.Admission, before func(agents.Claim), f agents.Finish) agents.Run {
	t.Helper()
	ctx := context.Background()
	run := admit(t, s, a)
	token := "tok-" + run.ID
	claim, found, err := s.ClaimRun(ctx, "agentd-1", token, ttl, maxLive(10))
	if err != nil || !found || claim.RunID != run.ID {
		t.Fatalf("claim %+v %v %v", claim, found, err)
	}
	if err := s.MarkRunning(ctx, run.ID, token, "agents-1", "agent-x", 1000); err != nil {
		t.Fatal(err)
	}
	if before != nil {
		before(claim)
	}
	if err := s.FinishRun(ctx, account, run.ID, token, f); err != nil {
		t.Fatal(err)
	}
	return runState(t, s, run.ID)
}

func agentWith(t *testing.T, s *agents.Store, name string, d ...agents.Delivery) {
	t.Helper()
	v := spec()
	v.Deliveries = d
	if _, _, err := s.CreateAgent(context.Background(), account, name, "", v, 10); err != nil {
		t.Fatal(err)
	}
}

// The schema and the deliveries reach the claim, and a run's own budget
// replaces its version's.
func TestClaimCarriesSchemaAndBudget(t *testing.T) {
	_, s := deliveryFixture(t)
	v := spec()
	v.ResultSchema, v.AIBudgetMillicents = json.RawMessage(`{"type": "object"}`), 5_000
	v.Deliveries = []agents.Delivery{{Type: api.AgentDeliveryGitHubReview, Field: "r"}}
	_, made, err := s.CreateAgent(context.Background(), account, "checked", "", v, 10)
	if err != nil || string(made.ResultSchema) != `{"type": "object"}` {
		t.Fatalf("version %+v %v", made, err)
	}
	for budget, want := range map[int64]int64{0: 5_000, 9_000: 9_000} {
		endRun(t, s, agents.Admission{Agent: "checked", GitHub: pr7, AIBudgetMillicents: budget}, func(c agents.Claim) {
			if c.AIBudgetMillicents != want || string(c.ResultSchema) != `{"type":"object"}` || len(c.Deliveries) != 1 || c.Deliveries[0].Field != "r" {
				t.Errorf("budget %d: claim %+v", budget, c)
			}
		}, agents.Finish{State: agents.StateFailed})
	}
}

func TestGitHubResultAdmission(t *testing.T) {
	_, s := deliveryFixture(t)
	agentWith(t, s, "gate", agents.Delivery{Type: api.AgentDeliveryGitHubCheck})
	agentWith(t, s, "fixer", agents.Delivery{Type: api.AgentDeliveryGitHubPullRequest})
	for name, want := range map[string]error{"gate": agents.ErrDeliveryTargetMissing, "fixer": agents.ErrDeliveryCheckoutMissing} {
		if _, _, err := s.AdmitRun(context.Background(), agents.Admission{AccountID: account, Agent: name, Trigger: "api", Limits: roomy}); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
}

func TestReviewAndCheckDeliveries(t *testing.T) {
	_, s := deliveryFixture(t)
	ctx := context.Background()
	agentWith(t, s, "review", agents.Delivery{Type: api.AgentDeliveryGitHubReview})
	agentWith(t, s, "gate", agents.Delivery{Type: api.AgentDeliveryGitHubCheck})
	end := func(name, result string) (agents.Run, agents.Outputs) {
		t.Helper()
		run := endRun(t, s, agents.Admission{Agent: name, GitHub: pr7, Checkout: headCheckout}, nil, //nolint:contextcheck // the shared admit helper uses its own background context
			agents.Finish{State: agents.StateSucceeded, Result: json.RawMessage(result)})
		out, err := s.RunOutputs(ctx, account, run.ID)
		if err != nil || len(out.Deliveries) != 1 {
			t.Fatalf("%s: %+v %v", name, out, err)
		}
		return run, out
	}
	for name, tc := range map[string]struct{ agent, result string }{
		"no review":       {"review", `{"verdict":"ok"}`},
		"empty review":    {"review", `{"review":{}}`},
		"review a string": {"review", `{"review":"hi"}`},
		"no line":         {"review", `{"review":{"comments":[{"path":"a","body":"b"}]}}`},
		"absolute path":   {"review", `{"review":{"comments":[{"path":"/a","line":1,"body":"b"}]}}`},
		"backwards":       {"review", `{"review":{"comments":[{"path":"a","line":1,"start_line":2,"body":"b"}]}}`},
		"side":            {"review", `{"review":{"comments":[{"path":"a","line":1,"side":"UP","body":"b"}]}}`},
		"no check":        {"gate", `{}`},
		"conclusion":      {"gate", `{"check":{"conclusion":"approved","title":"t"}}`},
		"no title":        {"gate", `{"check":{"conclusion":"success"}}`},
	} {
		if run, out := end(tc.agent, tc.result); run.State != agents.StateFailed || out.Deliveries[0].State != api.AgentDeliveryFailed || out.Deliveries[0].Outcome.Message == "" {
			t.Errorf("%s: run %+v deliveries %+v", name, run, out.Deliveries)
		}
	}

	run, _ := end("review", `{"review":{"body":"b","comments":[{"path":"a.go","line":3,"start_line":3,"body":"c"}]}}`)
	c := claimOne(t, s)
	var review api.AgentReview
	if err := json.Unmarshal([]byte(c.Body), &review); err != nil || run.State != agents.StateDelivering || c.Commit != headCheckout.Commit ||
		c.AgentName != "review" || c.InstallationID != installation || review.Body != "b" || len(review.Comments) != 1 ||
		review.Comments[0] != (api.AgentReviewComment{Path: "a.go", Line: 3, Side: api.AgentReviewSideRight, Body: "c"}) {
		t.Fatalf("claim %+v review %+v %v", c, review, err)
	}
	reviewKey := c.Key
	end("review", `{"review":{"body":"b"}}`)
	if c := claimOne(t, s); c.Key == reviewKey {
		t.Fatal("two runs share a review")
	}

	// Every run of the agent on one commit writes one check.
	end("gate", `{"check":{"conclusion":"failure","title":"t"}}`)
	first := claimOne(t, s)
	if _, err := s.EndDeliveryAttempt(ctx, first, agents.DeliveryResult{Outcome: agents.DeliveryDelivered, Code: "delivered"}); err != nil {
		t.Fatal(err)
	}
	end("gate", `{"check":{"conclusion":"success","title":"t"}}`)
	if second := claimOne(t, s); second.Key != first.Key || second.RunID == first.RunID {
		t.Fatalf("checks %q and %q", first.Key, second.Key)
	}
}

func TestLongReviewIsShortened(t *testing.T) {
	_, s := deliveryFixture(t)
	agentWith(t, s, "review", agents.Delivery{Type: api.AgentDeliveryGitHubReview})
	review := api.AgentReview{Body: "b"}
	for range api.AgentGitHubReviewCommentsMax + 5 {
		review.Comments = append(review.Comments, api.AgentReviewComment{Path: "a", Line: 1, Body: strings.Repeat("x", api.AgentGitHubReviewCommentMaxBytes)})
	}
	body, _ := json.Marshal(map[string]any{"review": review})
	endRun(t, s, agents.Admission{Agent: "review", GitHub: pr7}, nil, agents.Finish{State: agents.StateSucceeded, Result: body})
	c := claimOne(t, s)
	var kept api.AgentReview
	if err := json.Unmarshal([]byte(c.Body), &kept); err != nil || len(c.Body) > api.AgentGitHubCommentMaxBytes || len(kept.Comments) == 0 || len(kept.Comments) > api.AgentGitHubReviewCommentsMax {
		t.Fatalf("%d bytes, %d comments, %v", len(c.Body), len(kept.Comments), err)
	}
}

func TestPullRequestDelivery(t *testing.T) {
	_, s := deliveryFixture(t)
	ctx := context.Background()
	agentWith(t, s, "fixer", agents.Delivery{Type: api.AgentDeliveryGitHubPullRequest})
	changes := agents.OutputFile{Name: api.AgentRepositoryChangesFile, Size: 1, SHA256: "sha256:x", Key: "agents/outputs/x"}
	unkept := changes
	unkept.Key = ""
	for name, tc := range map[string]struct {
		files  []agents.OutputFile
		result string
		code   string
	}{
		"not collected": {nil, `{}`, "changes_unavailable"},
		"not kept":      {[]agents.OutputFile{unkept}, `{}`, "output_files_unavailable"},
		"two lines":     {[]agents.OutputFile{changes}, `{"pull_request":{"title":"a\nb"}}`, ""},
	} {
		run := endRun(t, s, agents.Admission{Agent: "fixer", Checkout: headCheckout}, nil,
			agents.Finish{State: agents.StateSucceeded, Result: json.RawMessage(tc.result), Files: tc.files})
		out, err := s.RunOutputs(ctx, account, run.ID)
		if err != nil || run.State != agents.StateFailed || len(out.Deliveries) != 1 || tc.code != "" && out.Deliveries[0].Outcome.Code != tc.code {
			t.Errorf("%s: %+v %+v %v", name, run, out.Deliveries, err)
		}
	}
	// A run may change nothing and say nothing of a pull request.
	run := endRun(t, s, agents.Admission{Agent: "fixer", Checkout: headCheckout}, nil,
		agents.Finish{State: agents.StateSucceeded, Files: []agents.OutputFile{changes}})
	c := claimOne(t, s)
	if run.State != agents.StateDelivering || c.Repository != "acme/app" || c.Number != 0 || c.Commit != headCheckout.Commit ||
		c.InstallationID != installation || len(c.Files) != 1 || c.Files[0].Key != changes.Key {
		t.Fatalf("run %+v claim %+v", run, c)
	}
	if _, err := s.EndDeliveryAttempt(ctx, c, agents.DeliveryResult{Outcome: agents.DeliveryDelivered, Code: "no_changes", Message: "nothing"}); err != nil {
		t.Fatal(err)
	}
	out, _ := s.RunOutputs(ctx, account, run.ID)
	if runState(t, s, run.ID).State != agents.StateSucceeded || out.Deliveries[0].Outcome == nil || out.Deliveries[0].Outcome.Code != "no_changes" {
		t.Fatalf("deliveries %+v", out.Deliveries)
	}
}

func TestBudgetStopIsNamed(t *testing.T) {
	pool, s := deliveryFixture(t)
	v := spec()
	v.KeepWorkspace = true
	if _, _, err := s.CreateAgent(context.Background(), account, "keeper", "", v, 10); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		refused bool
		f       agents.Finish
		want    string
		says    string
	}{
		"failed":           {true, agents.Finish{State: agents.StateFailed}, api.AgentOutcomeBudgetExhausted, "$2.00 spend cap ($1.99 spent)"},
		"timed out":        {true, agents.Finish{State: agents.StateTimedOut}, api.AgentOutcomeBudgetExhausted, "larger ai_budget_millicents"},
		"no result":        {true, agents.Finish{State: agents.StateFailed, OutcomeCode: api.AgentOutcomeResultSchema, OutcomeMessage: "x"}, api.AgentOutcomeBudgetExhausted, ""},
		"platform failure": {true, agents.Finish{State: agents.StateFailed, OutcomeCode: "transport_failed"}, "transport_failed", ""},
		"succeeded":        {true, agents.Finish{State: agents.StateSucceeded}, "", ""},
		"not refused":      {false, agents.Finish{State: agents.StateFailed}, "", ""},
	} {
		run := endRun(t, s, agents.Admission{AIBudgetMillicents: 200_000}, func(c agents.Claim) { spend(t, pool, c.RunID, tc.refused) }, tc.f)
		if run.State != tc.f.State || run.OutcomeCode != tc.want || !strings.Contains(run.OutcomeMessage, tc.says) || strings.Contains(run.OutcomeMessage, "continue_from") {
			t.Errorf("%s: %s %q %q", name, run.State, run.OutcomeCode, run.OutcomeMessage)
		}
	}
	// adr: 20261225073835 — a mission's refusal is named by what was recorded,
	// not by the state the mission has now.
	for refusal, want := range map[string][2]string{
		"mission_budget_reached":        {api.AgentOutcomeBudgetExhausted, "the mission this run works for reached its budget"},
		"mission_closed":                {api.AgentOutcomeMissionClosed, "the mission this run works for has ended"},
		"tagged_mission_budget_reached": {api.AgentOutcomeBudgetExhausted, "the mission named in the call's tag reached its budget"},
		"tagged_mission_closed":         {api.AgentOutcomeMissionClosed, "the mission named in the call's tag has ended"},
	} {
		run := endRun(t, s, agents.Admission{AIBudgetMillicents: 200_000}, func(c agents.Claim) {
			spend(t, pool, c.RunID, true)
			if _, err := pool.Exec(context.Background(), `UPDATE agent_run_ai_spend SET mission_refusal=$2 WHERE run_id=$1`, c.RunID, refusal); err != nil {
				t.Fatal(err)
			}
		}, agents.Finish{State: agents.StateFailed})
		if run.OutcomeCode != want[0] || !strings.Contains(run.OutcomeMessage, want[1]) || strings.Contains(run.OutcomeMessage, "spend cap") {
			t.Errorf("%s: %q %q", refusal, run.OutcomeCode, run.OutcomeMessage)
		}
	}
	// A kept workspace can be continued with a larger budget.
	run := endRun(t, s, agents.Admission{Agent: "keeper", AIBudgetMillicents: 200_000}, func(c agents.Claim) {
		spend(t, pool, c.RunID, true)
		if err := s.ReserveWorkspace(context.Background(), account, c.RunID, "tok-"+c.RunID, "k/"+c.RunID); err != nil {
			t.Fatal(err)
		}
	}, agents.Finish{State: agents.StateFailed, Workspace: &agents.SavedWorkspace{SHA256: strings.Repeat("ab", 32), Bytes: 42}})
	if run.OutcomeCode != api.AgentOutcomeBudgetExhausted || !strings.Contains(run.OutcomeMessage, "continue_from") {
		t.Fatalf("kept %q %q", run.OutcomeCode, run.OutcomeMessage)
	}
	next := agents.Admission{Agent: "keeper", ContinueFrom: run.ID, AIBudgetMillicents: 400_000}
	endRun(t, s, next, func(c agents.Claim) {
		if c.Continue == nil || c.AIBudgetMillicents != 400_000 {
			t.Errorf("continued claim %+v", c)
		}
	}, agents.Finish{State: agents.StateFailed})
}

// adr: 20261224190100 amendment 1 — so is a model call that failed.
func TestFailedModelCallIsNamed(t *testing.T) {
	pool, s := deliveryFixture(t)
	for name, tc := range map[string]struct {
		f    agents.Finish
		want string
	}{
		"failed":           {agents.Finish{State: agents.StateFailed}, api.AgentOutcomeModelRefused},
		"no result":        {agents.Finish{State: agents.StateFailed, OutcomeCode: api.AgentOutcomeResultSchema, OutcomeMessage: "x"}, api.AgentOutcomeModelRefused},
		"platform failure": {agents.Finish{State: agents.StateFailed, OutcomeCode: "transport_failed"}, "transport_failed"},
		"succeeded":        {agents.Finish{State: agents.StateSucceeded}, ""},
	} {
		run := endRun(t, s, agents.Admission{AIBudgetMillicents: 200_000}, func(c agents.Claim) {
			spend(t, pool, c.RunID, false)
			if _, err := pool.Exec(context.Background(), `UPDATE agent_run_ai_spend SET model_error_outcome='model_refused', model_error_message='the key is wrong.' WHERE run_id=$1`, c.RunID); err != nil {
				t.Fatal(err)
			}
		}, tc.f)
		if run.State != tc.f.State || run.OutcomeCode != tc.want || (tc.want == api.AgentOutcomeModelRefused) != (run.OutcomeMessage == "the key is wrong.") {
			t.Errorf("%s: %s %q %q", name, run.State, run.OutcomeCode, run.OutcomeMessage)
		}
	}
}

// adr: 20261222121500 amendment 5 — a run its loop_limit stopped says so,
// whatever its budget says.
func TestLoopStopIsNamed(t *testing.T) {
	pool, s := deliveryFixture(t)
	for name, tc := range map[string]struct {
		stopped bool
		f       agents.Finish
		want    string
	}{
		"failed":           {true, agents.Finish{State: agents.StateFailed}, api.AgentOutcomeLoopStopped},
		"only marked":      {false, agents.Finish{State: agents.StateFailed}, api.AgentOutcomeBudgetExhausted},
		"succeeded":        {true, agents.Finish{State: agents.StateSucceeded}, ""},
		"platform failure": {true, agents.Finish{State: agents.StateFailed, OutcomeCode: "transport_failed"}, "transport_failed"},
	} {
		run := endRun(t, s, agents.Admission{AIBudgetMillicents: 200_000}, func(c agents.Claim) {
			spend(t, pool, c.RunID, true)
			if _, err := pool.Exec(context.Background(), `INSERT INTO agent_run_loops (run_id, account_id, tool, repeats, calls, stopped_at)
				VALUES ($1, $2, 'Bash', 9, 1, CASE WHEN $3 THEN now() END)`, c.RunID, account, tc.stopped); err != nil {
				t.Fatal(err)
			}
		}, tc.f)
		if run.OutcomeCode != tc.want || (tc.want == api.AgentOutcomeLoopStopped && !strings.Contains(run.OutcomeMessage, "9 times in a row with the same results, the last one to Bash")) {
			t.Errorf("%s: %q %q", name, run.OutcomeCode, run.OutcomeMessage)
		}
	}
}

func spend(t *testing.T, pool *pgxpool.Pool, runID string, refused bool) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET ai_budget_millicents = 200000 WHERE id = $1`, runID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls, refused_at)
		VALUES ($1, $2, 199000, 3, CASE WHEN $3 THEN now() END)`, runID, account, refused); err != nil {
		t.Fatal(err)
	}
}

// A reason longer than its column, or one it cannot hold, must not keep a run
// from finishing.
func TestFinishRunFitsItsMessage(t *testing.T) {
	_, s := deliveryFixture(t)
	agentWith(t, s, "wordy")
	for name, message := range map[string]string{"long": strings.Repeat("é", 5_000), "NUL": "at /a\x00b", "not UTF-8": "at \xff"} {
		run := endRun(t, s, agents.Admission{Agent: "wordy"}, nil,
			agents.Finish{State: agents.StateFailed, OutcomeCode: api.AgentOutcomeResultSchema, OutcomeMessage: message})
		if run.State != agents.StateFailed || run.OutcomeCode != api.AgentOutcomeResultSchema || run.OutcomeMessage == "" || len(run.OutcomeMessage) > 2048 {
			t.Errorf("%s: %s %s, message of %d bytes", name, run.State, run.OutcomeCode, len(run.OutcomeMessage))
		}
	}
}

// jsonb stores a schema with spaces; the claim has it at the size apid checked.
func TestClaimedSchemaIsCompact(t *testing.T) {
	_, s := deliveryFixture(t)
	v := spec()
	v.ResultSchema = json.RawMessage(`{"type":"object","required":["a","b"]}`)
	if _, _, err := s.CreateAgent(context.Background(), account, "compact", "", v, 10); err != nil {
		t.Fatal(err)
	}
	endRun(t, s, agents.Admission{Agent: "compact"}, func(c agents.Claim) {
		if len(c.ResultSchema) != len(v.ResultSchema) {
			t.Errorf("claimed schema %s", c.ResultSchema)
		}
	}, agents.Finish{State: agents.StateFailed})
}

// A run that succeeded and left nothing says so, in its state and in its
// webhook. One that left a result or a file, or did not succeed, does not.
func TestRunWithoutAResultSaysSo(t *testing.T) {
	pool, s := deliveryFixture(t)
	agentWith(t, s, "quiet")
	for name, tc := range map[string]struct {
		finish agents.Finish
		want   bool
	}{
		"nothing":        {agents.Finish{State: agents.StateSucceeded, LogTail: "All done."}, true},
		"empty result":   {agents.Finish{State: agents.StateSucceeded, Result: json.RawMessage(`{}`)}, false},
		"a file":         {agents.Finish{State: agents.StateSucceeded, Files: []agents.OutputFile{{Name: "a.txt", Size: 1, SHA256: "x"}}}, false},
		"did not finish": {agents.Finish{State: agents.StateFailed}, false},
	} {
		t.Run(name, func(t *testing.T) {
			run := endRun(t, s, agents.Admission{Agent: "quiet"}, nil, tc.finish)
			if run.NoResult != tc.want {
				t.Errorf("no result %v, want %v", run.NoResult, tc.want)
			}
			var body []byte
			if err := pool.QueryRow(context.Background(), `SELECT payload FROM app_webhook_deliveries WHERE source_event_id=$1`, run.ID).Scan(&body); err != nil {
				t.Fatal(err)
			}
			var payload api.AgentRunFinishedWebhookPayload
			if err := json.Unmarshal(body, &payload); err != nil || payload.NoResult != tc.want {
				t.Errorf("webhook %s %v, want no_result %v", body, err, tc.want)
			}
		})
	}
	page, err := s.Runs(context.Background(), account, agents.RunFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	marked := 0
	for _, run := range page {
		if run.NoResult {
			marked++
		}
	}
	if marked != 1 {
		t.Errorf("%d listed runs without a result, want 1", marked)
	}
}
