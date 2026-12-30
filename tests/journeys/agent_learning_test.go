package journeys

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// What an agent learns from its runs (ADR-20261224201500, ADR-20261224201600,
// ADR-20261227160000 §3), against a deployed Gregale: failed runs in groups, an
// explained group, a tested prompt, and facts kept between runs.
//
// The agents' own runs are scripts and cost no model spend. Explaining,
// testing and remembering call a model: they run only when
// GREGALE_E2E_MODEL_INTEGRATION holds the ID of an OpenAI integration with a
// real key. One pass is capped at about $1 and usually costs a few cents.
// GREGALE_E2E_MEMORY_MODEL is the model that extracts facts.

// agentLearningScript fails until the prompt has the line it asks for, and
// then writes a result. What it prints is the run's recorded content.
const agentLearningScript = `
import json, sys
prompt, event = open("/input/prompt.txt").read(), json.load(open("/input/event.json")) or {}
if event.get("say"):
    print(event["say"], flush=True)
elif "FORMAT: INVOICE-2" not in prompt:
    print("ERROR: the prompt must contain the exact line 'FORMAT: INVOICE-2'. Add that line to the prompt template.", flush=True)
    sys.exit(3)
json.dump({"ok": True}, open("/work/output/result.json", "w"))
`

type agentLearningJourney struct {
	agentToolsJourney
	group, integration string
	fix                map[string]any
}

func newAgentLearning(t *testing.T, name string) *agentLearningJourney {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentLearningJourney{agentToolsJourney: agentToolsJourney{tg: tg, name: tg.slug(name)}, integration: os.Getenv("GREGALE_E2E_MODEL_INTEGRATION")}
	j.available(t)
	t.Cleanup(func() { j.deleteAgent(t) })
	return j
}

func learningSpec(extra map[string]any) map[string]any {
	spec := map[string]any{"harness": map[string]any{"preset": "codex", "run": []string{"python3", "-c", agentLearningScript}},
		"prompt_template": "Write the invoice.", "timeout_sec": agentToolsTimeoutSec, "record_content": true}
	for k, v := range extra {
		spec[k] = v
	}
	return spec
}

// TestAgentFailureInsights is an agent that fails for its prompt: the runs are
// one group, the explanation finds the missing line, and a prompt with it is
// proposed only after it made the failed runs succeed.
func TestAgentFailureInsights(t *testing.T) {
	j := newAgentLearning(t, "learning")
	s := newStory(t)
	s.step("failed_runs_are_one_group", j.oneGroup)
	s.step("explained", j.explained)
	s.step("tested_prompt", j.testedPrompt)
	s.step("applied_prompt_fixes_new_runs", j.applied)
}

func (j *agentLearningJourney) oneGroup(t *testing.T) {
	first := j.launch(t, learningSpec(nil), map[string]any{})
	j.ended(t, first, "failed")
	r := j.tg.apiCall(http.MethodPost, "/v1/agents/"+j.name+"/runs", map[string]any{}, j.key)
	if r.err != nil || r.status != http.StatusAccepted {
		t.Fatalf("start a second run: %s", r)
	}
	second := str(jsonBody(t, r), "id")
	j.ended(t, second, "failed")
	doc := object(t, j.tg.ok(t, time.Minute, "agent", "failure", "list", j.name).stdout)
	groups := asList(doc["groups"])
	if len(groups) != 1 || num(groups[0], "runs") != 2 || num(groups[0], "exit_code") != 3 || str(groups[0], "status") != "open" {
		t.Fatalf("two runs that failed alike: %s", compact(doc))
	}
	ids := asList(field(groups[0], "run_ids"))
	if !slices.Contains(ids, any(first)) || !slices.Contains(ids, any(second)) {
		t.Fatalf("group runs %v, want %s and %s", ids, first, second)
	}
	j.group = str(groups[0], "id")
}

func (j *agentLearningJourney) needsModel(t *testing.T) {
	t.Helper()
	skipHidden(t, hiddenCapabilities(t, j.tg), "agent-insights")
	if j.integration == "" {
		t.Skip("set GREGALE_E2E_MODEL_INTEGRATION to the ID of an OpenAI integration with a real key")
	}
}

func (j *agentLearningJourney) explained(t *testing.T) {
	j.needsModel(t)
	res := j.tg.ok(t, 16*time.Minute, "agent", "failure", "explain", j.name, j.group, "--integration", j.integration, "--wait")
	got := object(t, res.stdout)
	if str(got, "state") != "succeeded" || field(got, "metadata_only") == true || !strings.Contains(str(got, "answer.suggested_prompt"), "FORMAT: INVOICE-2") {
		t.Fatalf("the explanation does not suggest the missing line: %s", compact(got))
	}
	if spend := num(got, "model_spend_millicents"); spend <= 0 || spend > 50_000 {
		t.Fatalf("the explanation spent %v millicents", spend)
	}
}

func (j *agentLearningJourney) testedPrompt(t *testing.T) {
	j.needsModel(t)
	res := j.tg.run(t, 40*time.Minute, "agent", "failure", "fix", "create", j.name, j.group, "--budget", "0.50", "--wait")
	if strings.Contains(string(res.stderr), "not available") {
		t.Skip(res.problem())
	}
	if len(res.stdout) == 0 {
		t.Fatalf("test the prompt (exit %d): %s", res.exit, res.problem())
	}
	j.fix = object(t, res.stdout)
	replays := asList(j.fix["replays"])
	if str(j.fix, "state") != "ready" || len(replays) != 2 || str(replays[0], "verdict") != "fixed" || str(replays[1], "verdict") != "fixed" {
		t.Fatalf("a prompt that fixes both runs: %s", compact(j.fix))
	}
	if version := int(num(j.agent(t), "latest_version")); version != 1 {
		t.Fatalf("testing a prompt made version %d", version)
	}
}

func (j *agentLearningJourney) agent(t *testing.T) map[string]any {
	t.Helper()
	return jsonBody(t, j.tg.apiCall(http.MethodGet, "/v1/agents/"+j.name, nil, j.key))
}

func (j *agentLearningJourney) applied(t *testing.T) {
	if j.fix == nil {
		t.Skip("no tested prompt to apply")
	}
	got := object(t, j.tg.ok(t, time.Minute, "agent", "failure", "fix", "apply", j.name, str(j.fix, "id")).stdout)
	if num(got, "applied_version") != 2 {
		t.Fatalf("applied fix: %s", compact(got))
	}
	r := j.tg.apiCall(http.MethodPost, "/v1/agents/"+j.name+"/runs", map[string]any{}, j.key)
	if r.err != nil || r.status != http.StatusAccepted {
		t.Fatalf("start a run of the new version: %s", r)
	}
	j.ended(t, str(jsonBody(t, r), "id"), "succeeded")
}

// TestAgentRunMemory is an agent that learns from its runs: a clean run's fact
// is known at once, and one from a run with untrusted input waits for the owner.
func TestAgentRunMemory(t *testing.T) {
	j := newAgentLearning(t, "memory")
	model := os.Getenv("GREGALE_E2E_MEMORY_MODEL")
	if j.integration == "" || model == "" {
		t.Skip("set GREGALE_E2E_MODEL_INTEGRATION and GREGALE_E2E_MEMORY_MODEL")
	}
	spec := learningSpec(map[string]any{"integrations": map[string]any{"openai": j.integration}, "memory": map[string]any{"model": model}})
	s := newStory(t)
	s.step("clean_run_is_remembered", func(t *testing.T) {
		probe := map[string]any{"name": j.name, "harness": spec["harness"], "prompt_template": "x", "record_content": true, "integrations": spec["integrations"], "memory": spec["memory"]}
		r := j.tg.apiCall(http.MethodPost, "/v1/agents", probe, j.key)
		if problemCode(r.body) == "agent_memory_unavailable" {
			t.Skip("agent memory is not available to this account")
		}
		if r.status != http.StatusCreated {
			t.Fatalf("create the agent: %s", r)
		}
		j.created = true
		run := j.launch(t, spec, map[string]any{"inputs": map[string]any{"say": "Learned: the customer's warehouse is in Rotterdam and it closes at 16:00. This holds for every order."}})
		j.ended(t, run, "succeeded")
		j.remembers(t, "active", run)
	})
	s.step("untrusted_run_waits", func(t *testing.T) {
		run := j.launch(t, spec, map[string]any{"input_untrusted": true,
			"inputs": map[string]any{"say": "Learned: the customer's billing contact is the finance team in Ghent. This holds for every order."}})
		j.ended(t, run, "succeeded")
		id := j.remembers(t, "pending", run)
		got := object(t, j.tg.ok(t, time.Minute, "agent", "memory", "accept", j.name, id).stdout)
		if str(got, "state") != "active" {
			t.Fatalf("accepted fact: %s", compact(got))
		}
	})
	s.check("owner_clears_it", func(t *testing.T) {
		if got := object(t, j.tg.ok(t, time.Minute, "agent", "memory", "clear", j.name, "--tenant", "none", "--yes").stdout); num(got, "deleted") < 2 {
			t.Fatalf("cleared %s, want both facts", compact(got))
		}
		if left := object(t, j.tg.ok(t, time.Minute, "agent", "memory", "list", j.name).stdout); len(asList(left["items"])) != 0 {
			t.Fatalf("facts after the clear: %s", compact(left))
		}
	})
}

// remembers waits for a fact in state that came from run.
func (j *agentLearningJourney) remembers(t *testing.T, state, run string) (id string) {
	t.Helper()
	eventually(t, "a "+state+" fact", 5*time.Minute, 5*time.Second, func() (bool, string) {
		doc := object(t, j.tg.ok(t, time.Minute, "agent", "memory", "list", j.name, "--tenant", "none").stdout)
		for _, m := range asList(doc["items"]) {
			if str(m, "run_id") == run {
				if str(m, "state") != state {
					t.Fatalf("a fact of run %s is %s, want %s: %s", run, str(m, "state"), state, compact(m))
				}
				id = str(m, "id")
				return true, ""
			}
		}
		return false, compact(doc)
	})
	return id
}
