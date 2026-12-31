package journeys

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Trying an agent run's task several times and keeping one result
// (ADR-20261224162000) against a deployed Gregale. The tries are a short
// script in place of the preset's command, so no model runs; only the judge
// needs one, on the integration that agentResultsIntegrationEnv names.
//
// Each fan-out has two tries, which is what Hobby allows, and one goes at a
// time.

// agentFanoutScript is a try: `python3 -c SCRIPT EVENT RESULT`. With "after",
// a Unix time, it waits until then and reports whether it had begun later
// than that, so the first try of an escalation fails and the next one passes.
const agentFanoutScript = `
import json, sys, time
begun, event = time.time(), json.load(open(sys.argv[1]))
after = event.get("after", 0)
time.sleep(max(0, after - time.time()))
open("/work/answer.txt", "w").write("answer")
json.dump({"ok": begun > after and not event.get("fail"), "begun": begun, "ended": time.time()}, open(sys.argv[2], "w"))
`

// agentFanoutHeadStart is how long the first try has to start before "after".
const agentFanoutHeadStart = 90 * time.Second

type agentFanoutJourney struct {
	agentToolsJourney
	integration string
}

// agentFanoutRun is what the journey reads of a run that fans out.
type agentFanoutRun struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Outcome struct {
		Code string `json:"code"`
	} `json:"outcome"`
	Fanout struct {
		Count      int    `json:"count"`
		Winner     string `json:"winner_run_id"`
		PickedBy   string `json:"picked_by"`
		Reason     string `json:"reason"`
		JudgeRun   string `json:"judge_run_id"`
		Candidates []struct {
			RunID     string `json:"run_id"`
			State     string `json:"state"`
			Verdict   string `json:"verdict"`
			Reason    string `json:"reason"`
			TestRunID string `json:"test_run_id"`
		} `json:"candidates"`
	} `json:"fanout"`
}

// TestAgentRunFanout has an agent try a task twice: side by side with a test
// command, one after the other, without a result, and with a judge.
func TestAgentRunFanout(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentFanoutJourney{agentToolsJourney: agentToolsJourney{tg: tg, name: tg.slug("run-fanout")}, integration: os.Getenv(agentResultsIntegrationEnv)}
	j.available(t)
	t.Cleanup(func() { j.deleteAgent(t) })
	j.fanoutReleased(t)
	s := newStory(t)
	s.check("bad_fanouts_are_refused", j.refusals)
	s.check("a_test_command_scores_both_tries", j.testCommand)
	s.check("an_easy_task_runs_once", j.easyTaskRunsOnce)
	s.check("the_next_try_starts_after_a_failure", j.escalates)
	s.check("no_try_passes", j.nonePasses)
	if j.integration == "" {
		t.Logf("set %s to an Anthropic integration with a real key to have a judge pick", agentResultsIntegrationEnv)
		return
	}
	s.check("a_judge_picks", j.judged)
}

func (j *agentFanoutJourney) version() map[string]any {
	spec := map[string]any{"harness": map[string]any{"preset": "claude-code",
		"run": []string{"python3", "-c", agentFanoutScript, "/input/event.json", "/work/output/result.json"}},
		"prompt_template": "Write an answer.", "timeout_sec": agentToolsTimeoutSec}
	if j.integration != "" {
		spec["integrations"], spec["ai_budget_millicents"] = map[string]any{"anthropic": j.integration}, agentResultsBudgetMillicents
	}
	return spec
}

// fanoutReleased creates the agent, or skips while its account's runs may
// not fan out.
func (j *agentFanoutJourney) fanoutReleased(t *testing.T) {
	t.Helper()
	spec := j.version()
	spec["name"], spec["fanout"] = j.name, map[string]any{"count": 2}
	r := j.tg.apiCall(http.MethodPost, "/v1/agents", spec, j.key)
	if r.status == http.StatusUnprocessableEntity && str(jsonBody(t, r), "code") == "agent_run_fanout_unavailable" {
		t.Skip("agent runs do not fan out for this account")
	}
	if r.err != nil || r.status != http.StatusCreated {
		t.Fatalf("create an agent that fans out: %s", r)
	}
	j.created = true
}

// refusals: a fan-out that cannot mean anything starts nothing.
func (j *agentFanoutJourney) refusals(t *testing.T) {
	for name, fanout := range map[string]map[string]any{
		"one try with a test":        {"count": 1, "test": "true"},
		"an unknown pick":            {"count": 2, "pick": "best"},
		"an escalation with a judge": {"count": 2, "pick": "escalate", "judge": map[string]any{"instructions": "small"}},
	} {
		r := j.tg.apiCall(http.MethodPost, "/v1/agents/"+j.name+"/runs", map[string]any{"fanout": fanout}, j.key)
		if r.status/100 != 4 || !strings.Contains(string(r.body), "fanout") {
			t.Errorf("%s: %s", name, r)
		}
	}
}

// fanOut starts a run with fanout and waits for its end.
func (j *agentFanoutJourney) fanOut(t *testing.T, inputs, fanout map[string]any, want string) agentFanoutRun {
	t.Helper()
	begun := time.Now()
	id := j.launch(t, j.version(), map[string]any{"inputs": inputs, "fanout": fanout})
	j.ended(t, id, want)
	t.Logf("metric agent_run_fanout_seconds=%.0f", time.Since(begun).Seconds())
	var run agentFanoutRun
	r := j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+id, nil, j.key)
	if r.status != http.StatusOK || json.Unmarshal(r.body, &run) != nil || run.Fanout.Count != 2 {
		t.Fatalf("run %s: %s", id, r)
	}
	return run
}

// tryResult is the result.json of a try.
func (j *agentFanoutJourney) tryResult(t *testing.T, run string) (result struct {
	OK           bool
	Begun, Ended float64
}) {
	t.Helper()
	r := j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+run+"/outputs", nil, j.key)
	var out struct{ Result json.RawMessage }
	if r.status != http.StatusOK || json.Unmarshal(r.body, &out) != nil || json.Unmarshal(out.Result, &result) != nil {
		t.Fatalf("outputs of try %s: %s", run, r)
	}
	return result
}

// testCommand: each try is tested on its own files in a run of its own, and
// one of the two that pass wins.
func (j *agentFanoutJourney) testCommand(t *testing.T) {
	r := j.tg.apiCall(http.MethodPost, "/v1/agents/"+j.name+"/versions", func() map[string]any {
		spec := j.version()
		spec["fanout"] = map[string]any{"count": 2, "test": "true"}
		return spec
	}(), j.key)
	if r.status == http.StatusUnprocessableEntity && strings.HasSuffix(str(jsonBody(t, r), "code"), "_unavailable") {
		t.Skipf("runs keep no files to test for this account: %s", r)
	}
	run := j.fanOut(t, map[string]any{}, map[string]any{"count": 2, "test": "grep -qx answer answer.txt"}, "succeeded")
	if len(run.Fanout.Candidates) != 2 || run.Fanout.Winner == "" || run.Fanout.PickedBy != "cheapest" {
		t.Fatalf("%+v; want two tries and the cheapest", run.Fanout)
	}
	for _, c := range run.Fanout.Candidates {
		if c.Verdict != "passed" || c.TestRunID == "" {
			t.Errorf("try %+v; want it passed by a test", c)
		}
	}
	j.chooseTheOther(t, run)
}

// chooseTheOther makes the try that lost the winner, and takes that back.
func (j *agentFanoutJourney) chooseTheOther(t *testing.T, run agentFanoutRun) {
	t.Helper()
	first, other := run.Fanout.Winner, run.Fanout.Candidates[0].RunID
	if other == first {
		other = run.Fanout.Candidates[1].RunID
	}
	choose := func(try string) (got agentFanoutRun) {
		t.Helper()
		r := j.tg.apiCall(http.MethodPost, "/v1/agent-runs/"+run.ID+"/winner", map[string]any{"run_id": try}, j.key)
		if r.status != http.StatusOK || json.Unmarshal(r.body, &got) != nil {
			t.Fatalf("choose try %s: %s", try, r)
		}
		return got
	}
	if got := choose(other); got.Fanout.Winner != other || got.Fanout.PickedBy != "person" || got.State != run.State {
		t.Errorf("chosen %+v; want winner %s picked by a person", got, other)
	}
	if got, want := j.tryResult(t, run.ID), j.tryResult(t, other); got != want {
		t.Errorf("the run's result is %+v; want the chosen try's %+v", got, want)
	}
	if got := choose(first); got.Fanout.Winner != first || got.Fanout.PickedBy != "cheapest" {
		t.Errorf("taken back %+v; want winner %s", got, first)
	}
}

var agentFanoutChecks = []map[string]any{{"pointer": "/ok", "equals": true}}

func (j *agentFanoutJourney) easyTaskRunsOnce(t *testing.T) {
	run := j.fanOut(t, map[string]any{}, map[string]any{"count": 2, "pick": "escalate", "checks": agentFanoutChecks}, "succeeded")
	if len(run.Fanout.Candidates) != 1 || run.Fanout.Winner != run.Fanout.Candidates[0].RunID {
		t.Errorf("%+v; want one try, which won", run.Fanout)
	}
}

func (j *agentFanoutJourney) escalates(t *testing.T) {
	after := time.Now().Add(agentFanoutHeadStart).Unix()
	run := j.fanOut(t, map[string]any{"after": after}, map[string]any{"count": 2, "pick": "escalate", "checks": agentFanoutChecks}, "succeeded")
	tries := run.Fanout.Candidates
	if len(tries) != 2 || tries[0].Verdict != "failed" || !strings.Contains(tries[0].Reason, "/ok") || tries[1].Verdict != "passed" || run.Fanout.Winner != tries[1].RunID {
		t.Fatalf("%+v; want the first try to fail its check and the second to win", run.Fanout)
	}
	if first, second := j.tryResult(t, tries[0].RunID), j.tryResult(t, tries[1].RunID); second.Begun <= first.Ended {
		t.Errorf("the second try began at %.1f, before the first ended at %.1f", second.Begun, first.Ended)
	}
}

func (j *agentFanoutJourney) nonePasses(t *testing.T) {
	run := j.fanOut(t, map[string]any{"fail": true}, map[string]any{"count": 2, "checks": agentFanoutChecks}, "failed")
	if run.Outcome.Code != "no_candidate_passed" || run.Fanout.Winner != "" || len(run.Fanout.Candidates) != 2 {
		t.Errorf("%+v; want no winner of two tries", run)
	}
}

// judged: Claude Code compares the two results and says why one wins.
func (j *agentFanoutJourney) judged(t *testing.T) {
	run := j.fanOut(t, map[string]any{}, map[string]any{"count": 2, "pick": "judge", "ai_budget_millicents": agentResultsBudgetMillicents,
		"judge": map[string]any{"instructions": "Pick the candidate whose begun number in result.json is higher."}}, "succeeded")
	if run.Fanout.PickedBy != "judge" || run.Fanout.Reason == "" || run.Fanout.JudgeRun == "" || len(run.Fanout.Candidates) != 2 {
		t.Fatalf("%+v; want the judge's pick with a reason", run.Fanout)
	}
	later, begun := "", 0.0
	for _, c := range run.Fanout.Candidates {
		if r := j.tryResult(t, c.RunID); r.Begun > begun {
			later, begun = c.RunID, r.Begun
		}
	}
	if run.Fanout.Winner != later {
		t.Errorf("the judge picked %s (%s), want %s, which began later", run.Fanout.Winner, run.Fanout.Reason, later)
	}
}
