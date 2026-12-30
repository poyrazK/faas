package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Inventory row 167: agents declared in gregale.yaml (ADR-20261223120000).
// The journey keeps an agent in an agents-only repository and changes it the
// way a customer does: release, test cases, replay, gradual rollout, rollback.

// agentsAsCodeScript is the agent's harness. The first line of the prompt file
// says how it behaves, so a new prompt is a new behavior and no model is used:
// say is the answer, mute leaves out the echo a test case expects, and fragile
// fails on an input with "break".
const agentsAsCodeScript = `
import json, sys
do = json.loads(open("/input/prompt.txt").readline())
event = json.load(open("/input/event.json")) or {}
if do.get("fragile") and event.get("break"):
    sys.exit("this version cannot take the input")
result = {"say": do["say"]}
if not do.get("mute"):
    result["echo"] = event.get("echo")
with open("/work/output/result.json", "w") as f:
    json.dump(result, f)
`

// agentsAsCodeRolloutRuns is the finished runs a new version needs, the fewest
// the manifest allows.
const agentsAsCodeRolloutRuns = 5

type agentsAsCodeJourney struct {
	agentToolsJourney
	app, dir string
	first    map[string]any // the first release's receipt
	current  map[string]any // the live release's
	v1, v2   int            // the versions those releases gave the agent
	run1     string         // a finished run of v1
	broken1  string         // a run of v1 with the input a later version cannot take
}

// TestAgentsAsCode is the life of a declared agent.
func TestAgentsAsCode(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentsAsCodeJourney{agentToolsJourney: agentToolsJourney{tg: tg, name: tg.slug("aac"), created: true}, dir: t.TempDir()}
	j.available(t)
	j.released(t, "agents-as-code")
	t.Cleanup(func() { j.deleteAgent(t) }) // after the app, which owns it
	j.app = tg.app(t, "agents-only")
	s := newStory(t)
	s.step("validate", j.validate)
	s.step("release_v1", j.releaseV1)
	s.step("runs_use_v1", j.runsUseV1)
	s.check("api_cannot_change_it", func(t *testing.T) {
		if res := tg.apiCall(http.MethodDelete, "/v1/agents/"+j.name, nil, j.key); res.status != http.StatusConflict {
			t.Fatalf("delete an agent an app manages: %s", res)
		}
	})
	s.check("replay_compares_versions", j.replayComparesVersions)
	s.step("run_becomes_a_test_case", j.runBecomesTestCase)
	s.step("failing_case_blocks_release", j.failingCaseBlocksRelease)
	s.step("gradual_rollout_completes", j.gradualRolloutCompletes)
	s.step("failing_version_goes_back", j.failingVersionGoesBack)
	s.step("rollback_restores_v1", func(t *testing.T) {
		tg.ok(t, 27*time.Minute, "rollback", j.app, "--to", str(j.first, "id"), "--expected-current", str(j.current, "id"),
			"--reason", "e2e-journeys run "+tg.runID, "--wait", "--timeout", "25m")
		if _, version := j.succeeds(t, nil, "one"); version != j.v1 {
			t.Fatalf("after the rollback a run got version %d, want %d", version, j.v1)
		}
	})
}

func (j *agentsAsCodeJourney) validate(t *testing.T) {
	run, err := json.Marshal([]string{"python3", "-c", agentsAsCodeScript})
	if err != nil {
		t.Fatal(err)
	}
	// JSON strings are YAML strings.
	j.file(t, "gregale.yaml", fmt.Sprintf(`agents_only: true
agents:
  - name: %s
    harness: { preset: codex, run: %s }
    prompt: prompt.md
    timeout: 1m
    rollout: { share: 90, runs: %d }
    tests:
      - name: echoes
        inputs: { echo: ping }
        expect:
          - { pointer: /echo, equals: ping }
`, j.name, run, agentsAsCodeRolloutRuns))
	j.prompt(t, `{"say": "one"}`)
	j.tg.ok(t, time.Minute, "agent", "validate", "--path", j.dir)
}

// releaseV1 releases the agent once its test case has passed.
func (j *agentsAsCodeJourney) releaseV1(t *testing.T) {
	j.first = j.release(t)
	tests := asList(field(object(t, j.tg.ok(t, time.Minute, "agent", "tests", str(j.first, "id")).stdout), "tests"))
	if len(tests) != 1 || str(tests[0], "name") != "echoes" || str(tests[0], "state") != "passed" || str(tests[0], "run_id") == "" {
		t.Fatalf("the release's test cases = %s, want echoes passed by a run", compact(tests))
	}
}

func (j *agentsAsCodeJourney) runsUseV1(t *testing.T) {
	j.run1, j.v1 = j.succeeds(t, map[string]any{"echo": "hello"}, "one")
	j.broken1, _ = j.succeeds(t, map[string]any{"break": true}, "one")
}

// replayComparesVersions: a past run starts again with the local prompt. A
// changed answer is reported and passes; a run that no longer succeeds fails.
func (j *agentsAsCodeJourney) replayComparesVersions(t *testing.T) {
	j.prompt(t, `{"say": "two", "fragile": true}`)
	defer j.prompt(t, `{"say": "one"}`)
	replay := func(run string) (cliResult, any) {
		res := j.tg.run(t, agentToolsRunWait, "agent", "replay", j.name, "--path", j.dir, "--run", run)
		replays := asList(field(object(t, res.stdout), "replays"))
		if len(replays) != 1 {
			t.Fatalf("replay of %s (exit %d): %s; %s", run, res.exit, tail(string(res.stdout), 1500), res.problem())
		}
		return res, replays[0]
	}
	res, got := replay(j.run1)
	changes := asList(field(got, "changes"))
	if res.exit != 0 || str(got, "after.state") != "succeeded" || len(changes) != 1 || str(changes[0], "pointer") != "/say" ||
		str(changes[0], "before") != "one" || str(changes[0], "after") != "two" {
		t.Fatalf("replay (exit %d) = %s, want only /say changed from one to two", res.exit, compact(got))
	}
	res, got = replay(j.broken1)
	if res.exit != 1 || str(got, "worse") != "true" || str(got, "after.state") != "failed" {
		t.Fatalf("replay with a broken prompt (exit %d) = %s, want it reported as worse", res.exit, compact(got))
	}
}

// runBecomesTestCase saves a run as a test case, which then passes.
func (j *agentsAsCodeJourney) runBecomesTestCase(t *testing.T) {
	j.tg.ok(t, time.Minute, "agent", "capture", j.name, "--path", j.dir, "--run", j.run1, "--case", "captured", "--expect", "/echo=hello")
	cases := asList(field(object(t, j.tg.ok(t, agentToolsRunWait, "agent", "test", j.name, "--path", j.dir, "--case", "captured").stdout), "cases"))
	if len(cases) != 1 || str(cases[0], "name") != "captured" || str(cases[0], "state") != "passed" {
		t.Fatalf("the captured case = %s, want it passed", compact(cases))
	}
}

// failingCaseBlocksRelease: a prompt that breaks a test case does not go live.
func (j *agentsAsCodeJourney) failingCaseBlocksRelease(t *testing.T) {
	j.prompt(t, `{"say": "wrong", "mute": true}`)
	j.tg.deploySlots <- struct{}{}
	res := j.tg.run(t, deployLimit+5*time.Minute, "deploy", "--name", j.app, "--path", j.dir, "--wait", "--timeout", deployLimit.String(),
		"--yes", "--no-require-authn", "--reason", "e2e-journeys run "+j.tg.runID)
	<-j.tg.deploySlots
	if out := string(res.stdout) + string(res.stderr); res.exit == 0 || !strings.Contains(out, "agent_tests_failed") {
		t.Fatalf("a deploy whose test case fails (exit %d) = %s, want agent_tests_failed", res.exit, tail(out, 1500))
	}
	if _, version := j.succeeds(t, nil, "one"); version != j.v1 {
		t.Fatalf("after a blocked release a run got version %d, want %d", version, j.v1)
	}
}

// gradualRolloutCompletes: the new version takes most runs, and all of them
// once enough have finished.
func (j *agentsAsCodeJourney) gradualRolloutCompletes(t *testing.T) {
	j.prompt(t, `{"say": "two"}`)
	j.current = j.release(t)
	rollout := j.rolloutEnds(t, map[string]any{"echo": "hello"}, "completed")
	j.v2 = int(num(rollout, "new.version"))
	if int(num(rollout, "old.version")) != j.v1 || j.v2 == j.v1 || num(rollout, "new.finished") < agentsAsCodeRolloutRuns || num(rollout, "new.failed") != 0 {
		t.Fatalf("rollout = %s, want version %d replaced after %d runs", compact(rollout), j.v1, agentsAsCodeRolloutRuns)
	}
	if _, version := j.succeeds(t, nil, "two"); version != j.v2 {
		t.Fatalf("after the rollout a run got version %d, want %d", version, j.v2)
	}
}

// failingVersionGoesBack: a version that passes its test cases but fails real
// runs loses its runs again, while the app's release stays.
func (j *agentsAsCodeJourney) failingVersionGoesBack(t *testing.T) {
	j.prompt(t, `{"say": "three", "fragile": true}`)
	j.current = j.release(t)
	rollout := j.rolloutEnds(t, map[string]any{"break": true}, "reverted")
	if str(rollout, "reason") != "failures" || int(num(rollout, "old.version")) != j.v2 || num(rollout, "new.failed") < 2 {
		t.Fatalf("rollout = %s, want version %d back because of failures", compact(rollout), j.v2)
	}
	if _, version := j.succeeds(t, map[string]any{"break": true}, "two"); version != j.v2 {
		t.Fatalf("after going back a run got version %d, want %d", version, j.v2)
	}
}

// rolloutEnds starts runs, two at a time because Hobby runs two at once, until
// the agent's rollout of the live release ends, and checks how.
func (j *agentsAsCodeJourney) rolloutEnds(t *testing.T, inputs map[string]any, want string) map[string]any {
	t.Helper()
	var rollout map[string]any
	for batch := 0; batch < 8; batch++ {
		for _, id := range []string{j.begin(t, inputs), j.begin(t, inputs)} {
			j.finished(t, id)
		}
		rollout = object(t, j.tg.ok(t, time.Minute, "agent", "rollout", "get", j.name).stdout)
		if num(rollout, "new.finished") >= agentsAsCodeRolloutRuns || num(rollout, "new.failed") >= 2 {
			break
		}
	}
	// A worker judges each rollout about every 30 seconds.
	eventually(t, "the rollout's end", 3*time.Minute, 5*time.Second, func() (bool, string) {
		rollout = object(t, j.tg.ok(t, time.Minute, "agent", "rollout", "get", j.name).stdout)
		return str(rollout, "state") != "running", compact(rollout)
	})
	if str(rollout, "state") != want {
		t.Fatalf("the rollout ended as %s, want %s", compact(rollout), want)
	}
	return rollout
}

func (j *agentsAsCodeJourney) release(t *testing.T) map[string]any {
	t.Helper()
	return j.tg.deployWith(t, j.app, false, "--path", j.dir)
}

func (j *agentsAsCodeJourney) prompt(t *testing.T, line string) {
	t.Helper()
	j.file(t, "prompt.md", line+"\n")
}

func (j *agentsAsCodeJourney) file(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(j.dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// begin starts a run that names no version, as a trigger does.
func (j *agentsAsCodeJourney) begin(t *testing.T, inputs map[string]any) string {
	t.Helper()
	res := j.tg.apiCall(http.MethodPost, "/v1/agents/"+j.name+"/runs", map[string]any{"inputs": inputs}, j.key)
	if res.err != nil || res.status != http.StatusAccepted {
		t.Fatalf("start a run: %s", res)
	}
	return str(jsonBody(t, res), "id")
}

func (j *agentsAsCodeJourney) finished(t *testing.T, id string) map[string]any {
	t.Helper()
	var run map[string]any
	eventually(t, "the run's end", agentToolsRunWait, 3*time.Second, func() (bool, string) {
		run = j.run(t, id)
		return str(run, "finished_at") != "", compact(run)
	})
	return run
}

// succeeds starts a run, checks that it answers say, and returns its ID and
// version.
func (j *agentsAsCodeJourney) succeeds(t *testing.T, inputs map[string]any, say string) (string, int) {
	t.Helper()
	id := j.begin(t, inputs)
	j.ended(t, id, "succeeded")
	out := jsonBody(t, j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+id+"/outputs", nil, j.key))
	if str(out, "result.say") != say || str(out, "result.echo") != fmt.Sprint(inputs["echo"]) && inputs["echo"] != nil {
		t.Fatalf("run %s answered %s, want say %q for %s", id, compact(field(out, "result")), say, compact(inputs))
	}
	return id, int(num(j.run(t, id), "agent_version"))
}

// TestAgentStarter deploys the pr-reviewer starter as its README says. Its two
// test cases gate the release, so a live release means that a real model found
// the planted bug and accepted the correct change. It runs only when
// GREGALE_E2E_AGENT_STARTER_INTEGRATION names an OpenAI integration of the
// account, whose key pays for about two short runs.
func TestAgentStarter(t *testing.T) {
	integration := os.Getenv("GREGALE_E2E_AGENT_STARTER_INTEGRATION")
	if integration == "" {
		t.Skip("set GREGALE_E2E_AGENT_STARTER_INTEGRATION to the name of an OpenAI integration")
	}
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentToolsJourney{tg: tg}
	j.available(t)
	j.released(t, "agents-as-code")
	names := map[string]string{"pr-reviewer": tg.slug("reviewer"), "weekly-news": tg.slug("news")}
	for _, name := range names {
		agent := &agentToolsJourney{tg: tg, key: j.key, name: name, created: true}
		t.Cleanup(func() { agent.deleteAgent(t) }) // after the app, which owns it
	}
	app := tg.app(t, "agent-starter")
	dir := filepath.Join(t.TempDir(), "starter")
	s := newStory(t)
	s.step("init", func(t *testing.T) {
		tg.ok(t, time.Minute, "init", "--template", "pr-reviewer", "--path", dir)
		file := filepath.Join(dir, "gregale.yaml")
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		body := strings.ReplaceAll(string(raw), "{ openai: openai }", "{ openai: "+integration+" }")
		for from, to := range names {
			body = strings.Replace(body, "- name: "+from, "- name: "+to, 1)
		}
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		tg.ok(t, time.Minute, "agent", "validate", "--path", dir)
	})
	s.step("a_model_passes_the_test_cases", func(t *testing.T) {
		receipt := tg.deployWith(t, app, false, "--path", dir)
		tests := asList(field(object(t, tg.ok(t, time.Minute, "agent", "tests", str(receipt, "id")).stdout), "tests"))
		if len(tests) != 2 {
			t.Fatalf("the release's test cases = %s, want two", compact(tests))
		}
		for _, c := range tests {
			if str(c, "state") != "passed" || num(c, "model_spend_millicents") <= 0 {
				t.Errorf("test case %s, want it passed by a model", compact(c))
			}
		}
	})
}
