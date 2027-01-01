package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Going back to a step of an agent run (ADR-20261224211500) against a deployed
// Gregale. Only a preset's own command has a conversation to go back to, so
// all but the refusals need a real model: Claude Code, on the integration
// that agentResultsIntegrationEnv names.

// agentRewindCodeword is in the first prompt only, so a new run that knows it
// has the earlier conversation.
const agentRewindCodeword = "marmalade-41"

type agentRewindJourney struct {
	agentToolsJourney
	integration string
	first       string // a finished run that wrote a.txt, b.txt and c.txt
}

// TestAgentRunRewind has an agent write three files, one step each, then goes
// back to the step after the first and changes the instruction.
func TestAgentRunRewind(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentRewindJourney{agentToolsJourney: agentToolsJourney{tg: tg, name: tg.slug("run-rewind")}, integration: os.Getenv(agentResultsIntegrationEnv)}
	j.available(t)
	t.Cleanup(func() { j.deleteAgent(t) })
	j.checkpointsReleased(t)
	s := newStory(t)
	s.check("refused_without_a_step", j.refusedWithoutAStep)
	if j.integration == "" {
		t.Logf("set %s to an Anthropic integration with a real key to go back to a step", agentResultsIntegrationEnv)
		return
	}
	s.step("steps_are_listed", j.stepsAreListed)
	s.check("goes_back_and_changes_course", j.goesBack)
	s.check("subagents_are_no_steps", j.subagentsAreNoSteps)
}

func (j *agentRewindJourney) version(checkpoints bool) map[string]any {
	spec := map[string]any{"harness": map[string]any{"preset": "claude-code"}, "timeout_sec": agentToolsTimeoutSec, "prompt_template": "{{prompt}}"}
	if checkpoints {
		spec["keep_workspace"], spec["checkpoints"] = true, true
	}
	if j.integration != "" {
		spec["integrations"], spec["ai_budget_millicents"] = map[string]any{"anthropic": j.integration}, agentResultsBudgetMillicents
	}
	return spec
}

// checkpointsReleased creates the agent, or skips while its account may not
// keep checkpoints.
func (j *agentRewindJourney) checkpointsReleased(t *testing.T) {
	t.Helper()
	spec := j.version(true)
	spec["name"] = j.name
	r := j.tg.apiCall(http.MethodPost, "/v1/agents", spec, j.key)
	if r.status == http.StatusUnprocessableEntity {
		if code := str(jsonBody(t, r), "code"); code == "agent_run_checkpoints_unavailable" || code == "agent_run_workspaces_unavailable" {
			t.Skipf("runs keep no checkpoints for this account: %s", code)
		}
	}
	if r.err != nil || r.status != http.StatusCreated {
		t.Fatalf("create an agent with checkpoints: %s", r)
	}
	j.created = true
}

// refusedWithoutAStep: checkpoints need a kept workspace, and a run that took
// none has no step to go back to. No model is used.
func (j *agentRewindJourney) refusedWithoutAStep(t *testing.T) {
	spec := j.version(true)
	delete(spec, "keep_workspace")
	if r := j.tg.apiCall(http.MethodPost, "/v1/agents/"+j.name+"/versions", spec, j.key); r.status != http.StatusBadRequest || !strings.Contains(string(r.body), "keep_workspace") {
		t.Errorf("checkpoints without keep_workspace: %s", r)
	}
	run := j.launch(t, map[string]any{"harness": map[string]any{"preset": "codex", "run": []string{"true"}}, "prompt_template": "x", "timeout_sec": 60}, map[string]any{})
	j.ended(t, run, "succeeded")
	r := j.tg.apiCall(http.MethodPost, "/v1/agents/"+j.name+"/runs", map[string]any{"continue_from": run, "from_step": 1, "prompt": "again"}, j.key)
	if r.status != http.StatusConflict || !strings.HasSuffix(str(jsonBody(t, r), "code"), "_unavailable") {
		t.Errorf("went back to a step the run does not have: %s", r)
	}
	if steps, _ := j.steps(t, run); len(steps) != 0 {
		t.Errorf("a run without checkpoints lists steps %v", steps)
	}
}

// stepsAreListed: the run's start and its model calls are steps. A call may
// have none when the harness was slow to write its session.
func (j *agentRewindJourney) stepsAreListed(t *testing.T) {
	j.first = j.launch(t, j.version(true), map[string]any{"prompt": `This tests going back to a step of your work. The codeword is ` + agentRewindCodeword + `.
Use the Write tool, exactly one tool call per message, and wait for its result before the next one:
1. Write /work/output/a.txt containing "a".
2. Write /work/output/b.txt containing "b".
3. Write /work/output/c.txt containing "c".
4. Write /work/output/result.json containing {"done": true}, then stop.`})
	j.ended(t, j.first, "succeeded")
	j.wantFiles(t, j.first, "a.txt", "b.txt", "c.txt")
	steps, calls := j.steps(t, j.first)
	if len(steps) > calls+1 || calls < 5 || !slices.IsSorted(steps) || !slices.Contains(steps, 0) || !slices.Contains(steps, 2) {
		t.Fatalf("steps %v of %d model calls; want the start and the calls, 2 among them, one call per file", steps, calls)
	}
}

// agentRewindListFiles has the new run report the files on its own disk. Its
// outputs do not show them: a run returns only files it wrote or changed
// (ADR-20261224213000 amendment 3).
const agentRewindListFiles = "Run `ls /work/output` with the Bash tool first. "

// goesBack: step 2 is the call after a.txt was written. The new run has that
// file and no later one, knows what was said before, and follows the new
// instruction. The first run keeps what it had.
func (j *agentRewindJourney) goesBack(t *testing.T) {
	run := j.rewind(t, j.first, 2, `Forget the rest of the list. Write no other .txt file. `+agentRewindListFiles+`Then write /work/output/result.json containing
{"codeword": "<the codeword I gave you>", "written": [<the names of the .txt files you have written so far in this conversation>], "on_disk": [<the .txt files ls printed>]}, then stop.`)
	j.wantFiles(t, run)
	var got struct {
		Codeword string
		Written  []string
		OnDisk   []string `json:"on_disk"`
	}
	result := j.output(t, run).Result
	if err := json.Unmarshal(result, &got); err != nil || got.Codeword != agentRewindCodeword || len(got.Written) != 1 || !strings.HasSuffix(got.Written[0], "a.txt") || !slices.Equal(got.OnDisk, []string{"a.txt"}) {
		t.Errorf("result %s; want the codeword, and a.txt only, written and on disk", tail(string(result), 600))
	}
	doc := j.run(t, run)
	if str(doc, "continued_from") != j.first || str(doc, "continued_from_step") != "2" || str(doc, "tool_calls_after_step") != "0" {
		t.Errorf("the run says it continues %s; want step 2 of %s and no tool calls after it", compact(doc), j.first)
	}
	j.wantFiles(t, j.first, "a.txt", "b.txt", "c.txt")
}

// subagentsAreNoSteps: calls of two subagents working at once are not steps,
// and going back to a step resumes the main conversation, not theirs.
func (j *agentRewindJourney) subagentsAreNoSteps(t *testing.T) {
	first := j.launch(t, j.version(true), map[string]any{"prompt": `This tests subagents. The codeword is ` + agentRewindCodeword + `; do not tell it to a subagent.
1. In one message, start two general-purpose subagents with the Agent tool. Ask the first to write /work/output/s1.txt containing "1" with the Write tool, and the second to write /work/output/s2.txt containing "2".
2. Once both files exist, write /work/output/result.json containing {"done": true}, then stop.`})
	j.ended(t, first, "succeeded")
	j.wantFiles(t, first, "s1.txt", "s2.txt")
	steps, calls := j.steps(t, first)
	if len(steps) < 3 || len(steps)-1 >= calls {
		t.Fatalf("steps %v of %d model calls; want fewer steps than calls", steps, calls)
	}
	run := j.rewind(t, first, steps[len(steps)-1], `Change of plan. `+agentRewindListFiles+`Then write /work/output/result.json containing {"codeword": "<the codeword I gave you>", "on_disk": [<the .txt files ls printed>]}, then stop.`)
	j.wantFiles(t, run)
	result := string(j.output(t, run).Result)
	for _, want := range []string{agentRewindCodeword, "s1.txt", "s2.txt"} {
		if !strings.Contains(result, want) {
			t.Errorf("result %s has no %s; the main conversation knows the codeword, and both files are on disk", tail(result, 600), want)
		}
	}
}

// steps lists the steps the CLI offers and counts the run's model calls.
func (j *agentRewindJourney) steps(t *testing.T, run string) (steps []int, calls int) {
	t.Helper()
	for _, s := range asList(field(object(t, j.tg.ok(t, time.Minute, "agent", "run", "steps", run, "--json").stdout), "steps")) {
		steps = append(steps, int(num(s, "step")))
	}
	return steps, int(num(j.run(t, run), "usage.model_calls"))
}

// rewind goes back with the CLI and waits for the new run to succeed.
func (j *agentRewindJourney) rewind(t *testing.T, from string, step int, prompt string) string {
	t.Helper()
	res := j.tg.ok(t, time.Minute, "agent", "run", "rewind", from, "--step", strconv.Itoa(step), "--prompt", prompt, "--yes", "--json")
	run := str(object(t, res.stdout), "id")
	if run == "" || run == from {
		t.Fatalf("the rewind started no new run: %s", tail(string(res.stdout), 600))
	}
	begun := time.Now()
	j.ended(t, run, "succeeded")
	t.Logf("metric agent_run_rewind_seconds=%.0f", time.Since(begun).Seconds())
	return run
}

type agentRewindOutput struct {
	Result json.RawMessage `json:"result"`
	Files  []struct {
		Name string `json:"name"`
	} `json:"files"`
}

func (j *agentRewindJourney) output(t *testing.T, run string) (out agentRewindOutput) {
	t.Helper()
	r := j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+run+"/outputs", nil, j.key)
	if r.status != http.StatusOK || json.Unmarshal(r.body, &out) != nil {
		t.Fatalf("outputs of run %s: %s", run, r)
	}
	return out
}

// wantFiles fails unless the run returned exactly these .txt files.
func (j *agentRewindJourney) wantFiles(t *testing.T, run string, want ...string) {
	t.Helper()
	var got []string
	for _, f := range j.output(t, run).Files {
		if strings.HasSuffix(f.Name, ".txt") {
			got = append(got, f.Name)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("run %s returned %s, want %s", run, fmt.Sprint(got), fmt.Sprint(want))
	}
}
