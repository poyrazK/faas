package journeys

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Inventory row 167: mission tasks (ADR-20261225073835). A person starts a
// mission from the CLI, without a hosted agent, and plans two tasks. An
// invited agent key works on the first with `task run`, and a hosted agent's
// run reviews it. Then the cost the key reports uses up the budget: new tasks
// and, where the account has the model stop, tagged AI gateway calls are
// refused until the budget is raised. No model runs: the hosted agent is a
// short script and the shared probe is the AI provider.

const (
	// missionStopEnv makes a missing model stop a failure instead of a skip:
	// the agent_mission_model_stop flag is not visible to an account.
	missionStopEnv = "GREGALE_JOURNEY_REQUIRE_MISSION_MODEL_STOP"
	// The gateway keeps a mission's state for 5 seconds and the spend is
	// recorded every 30.
	missionStopWait = time.Minute
	// A worker looks for tasks every few seconds; its run may cold boot.
	missionWorkerWait = 8 * time.Minute
)

// missionReviewScript is the hosted agent: `python3 -c SCRIPT PROMPT`. The
// prompt holds the result of the task this one needed. {prompt} must not
// appear here: agentd substitutes it in every argument.
const missionReviewScript = `
import json, os, sys
os.makedirs("/work/output", exist_ok=True)
with open("/work/output/result.json", "w") as f:
    patch = open("/input/repo/files/1/e2e.patch").read()
    json.dump({"approved": "e2e-pull-42" in sys.argv[1] and "e2e-patch-9" in patch}, f)
with open("/work/output/review.md", "w") as f:
    f.write("e2e-review-3")
`

// missionFixScript is the command of the outside agent's 'task run': $1 is
// the CLI and $2 a folder. It keeps the prompt, tries a result that breaks
// the task's schema and one without the file the task asks for, then attaches
// the file and settles the task with a good result and its cost.
const missionFixScript = `
set -eu
cat > "$2/prompt.md"
echo '{"wrong": true}' > "$2/bad.json"
echo '{"pull_request": "e2e-pull-42"}' > "$2/good.json"
if "$1" agent mission task complete --result "$2/bad.json" >/dev/null 2> "$2/refusal.txt"; then exit 7; fi
if "$1" agent mission task complete --result "$2/good.json" >/dev/null 2> "$2/no-file.txt"; then exit 8; fi
echo 'e2e-patch-9' > "$2/e2e.patch"
"$1" agent mission task attach "$2/e2e.patch" >/dev/null
"$1" agent mission task renew --message "Found the cause" >/dev/null
"$1" agent mission task complete --result "$2/good.json" --cost-usd 0.25 >/dev/null
`

const missionPlanFile = `tasks:
  - key: fix
    title: Fix the login test
    brief: "Marker e2e-brief-7."
    labels: [role=fix]
    output_files: [e2e.patch]
    result_schema:
      type: object
      required: [pull_request]
  - title: Review the fix
    labels: [role=review]
    needs: [fix]
    result_schema:
      type: object
      required: [approved]
`

type missionTasksJourney struct {
	tg           *target
	id           string // the mission
	agentKey     string // an outside agent's API key
	agentKeyID   string
	reviewer     *agentToolsJourney // the hosted agent
	ai           *aiGatewayJourney
	modelsPriced bool // tagged calls reach the provider
	modelsStop   bool // the account has the model stop
	held         int  // the task the outside agent still holds at the end
}

// TestMissionTasks is a person, an outside agent and a hosted agent working
// on one mission's tasks.
func TestMissionTasks(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &missionTasksJourney{tg: tg, reviewer: &agentToolsJourney{tg: tg, name: tg.slug("mission-review")}}
	j.available(t)
	t.Cleanup(func() { tg.run(t, time.Minute, "agent", "mission", "cancel", j.id) })
	j.ai = &aiGatewayJourney{tg: tg, caller: tg.app(t, "mission-ai")}
	t.Cleanup(func() { j.ai.cleanup(t) })
	s := newStory(t)
	s.step("plan_tasks", j.planTasks)
	s.step("agent_key_needs_invitation", j.keyNeedsInvitation(t))
	s.step("command_works_on_a_task", j.commandWorks)
	s.check("files_are_shared", j.filesAreShared)
	s.check("question_and_answer", j.questionAndAnswer)
	s.check("hosted_agent_reviews", j.hostedAgentReviews)
	s.check("feed_tells_the_story", j.feed)
	s.check("tagged_model_call_allowed", j.taggedCallAllowed)
	s.step("reported_cost_reaches_budget", j.reachBudget)
	s.check("budget_stops_model_calls", j.budgetStopsCalls)
	s.step("raise_continues", j.raiseContinues)
	s.step("cancel_ends_the_work", j.cancelEnds)
	s.check("watch_ends_with_the_mission", j.watchEnds)
}

func (j *missionTasksJourney) owner(t *testing.T, args ...string) map[string]any {
	t.Helper()
	return object(t, j.tg.ok(t, time.Minute, append([]string{"agent", "mission"}, args...)...).stdout)
}

// agent runs the CLI as the outside agent.
func (j *missionTasksJourney) agent(t *testing.T, args ...string) cliResult {
	t.Helper()
	return j.tg.runAs(t, j.agentKey, time.Minute, append([]string{"agent", "mission"}, args...)...)
}

func (j *missionTasksJourney) agentOK(t *testing.T, args ...string) map[string]any {
	t.Helper()
	res := j.agent(t, args...)
	if res.exit != 0 {
		t.Fatalf("as the agent key, %s: %s", strings.Join(args, " "), j.tg.redact(res.problem()))
	}
	return object(t, res.stdout)
}

func (j *missionTasksJourney) task(t *testing.T, number int) map[string]any {
	t.Helper()
	return j.owner(t, "task", "get", j.id, strconv.Itoa(number))
}

// available skips unless mission tasks are on and the login is a person's:
// only people invite others and add workers.
func (j *missionTasksJourney) available(t *testing.T) {
	res := j.tg.run(t, time.Minute, "agent", "mission", "start", "--title", "e2e mission tasks", "--budget", "2", "--deadline", "1h")
	if res.exit != 0 {
		if res.problemCode() == "not_found" {
			t.Skip("mission tasks are not on for this account")
		}
		t.Fatalf("start a mission: %s", j.tg.redact(res.problem()))
	}
	m := object(t, res.stdout)
	if j.id = str(m, "mission_id"); j.id == "" || str(m, "state") != "open" || num(m, "budget_cents") != 200 {
		t.Fatalf("mission = %s, want one open with 200 cents", compact(m))
	}
	res = j.tg.run(t, time.Minute, "agent", "mission", "join", j.id, "--as", "lead")
	if res.exit != 0 {
		j.tg.run(t, time.Minute, "agent", "mission", "cancel", j.id)
		if res.problemCode() == "forbidden" {
			t.Skip("GREGALE_E2E_TOKEN is a plain API key; only a person's `gregale login` invites others")
		}
		t.Fatalf("join: %s", j.tg.redact(res.problem()))
	}
}

func (j *missionTasksJourney) planTasks(t *testing.T) {
	plan := filepath.Join(t.TempDir(), "plan.yaml")
	if err := os.WriteFile(plan, []byte(missionPlanFile), 0o600); err != nil {
		t.Fatal(err)
	}
	j.owner(t, "task", "create", j.id, "--file", plan)
	if fix, review := j.task(t, 1), j.task(t, 2); str(fix, "state") != "ready" || str(review, "state") != "waiting" {
		t.Fatalf("tasks = %s and %s, want ready and waiting", compact(fix), compact(review))
	}
}

// keyNeedsInvitation: a brief is an instruction, so an agent's key sees the
// mission only once a person added it. The key lives as long as owner.
func (j *missionTasksJourney) keyNeedsInvitation(owner *testing.T) func(*testing.T) {
	return func(t *testing.T) {
		j.agentKey, j.agentKeyID = j.tg.scopedKeyWithID(t, owner, "mission-fixer", "agent", "apps:read", "deploy:write")
		if res := j.agent(t, "task", "list", j.id); res.exit == 0 || res.problemCode() != "not_found" {
			t.Fatalf("an agent key that was not invited listed the tasks: exit %d %s", res.exit, res.problem())
		}
		j.owner(t, "invite", j.id, "--key", j.agentKeyID, "--name", "fixer")
		j.agentOK(t, "task", "get", j.id, "1")
	}
}

func (j *missionTasksJourney) commandWorks(t *testing.T) {
	dir := t.TempDir()
	res := j.tg.runAs(t, j.agentKey, 3*time.Minute, "agent", "mission", "task", "run", j.id, "--label", "role=fix", "--", "sh", "-c", missionFixScript, "fix", j.tg.cli, dir)
	if res.exit != 0 {
		t.Fatalf("task run: exit %d: %s", res.exit, j.tg.redact(tail(string(res.stderr), 2000)))
	}
	for file, want := range map[string]string{"prompt.md": "e2e-brief-7", "refusal.txt": "mission_task_result_invalid", "no-file.txt": "e2e.patch"} {
		if raw, err := os.ReadFile(filepath.Join(dir, file)); err != nil || !strings.Contains(string(raw), want) {
			t.Errorf("%s lacks %q: %v: %s", file, want, err, tail(string(raw), 800))
		}
	}
	fix := j.task(t, 1)
	if str(fix, "state") != "done" || str(fix, "result.pull_request") != "e2e-pull-42" || str(j.task(t, 2), "state") != "ready" {
		t.Fatalf("task 1 = %s, want done with its result, and task 2 ready", compact(fix))
	}
	if m := j.owner(t, "get", j.id); num(m, "reported_millicents") != 25_000 {
		t.Fatalf("mission = %s, want 25000 reported millicents", compact(m))
	}
}

// create adds one task as the person and returns its number.
func (j *missionTasksJourney) create(t *testing.T, title, label string) int {
	t.Helper()
	doc := j.owner(t, "task", "create", j.id, "--title", title, "--label", label)
	if items := asList(field(doc, "items")); len(items) == 1 {
		doc, _ = items[0].(map[string]any)
	}
	n := int(num(doc, "number"))
	if n < 1 {
		t.Fatalf("task create answered %s", compact(doc))
	}
	return n
}

// download is a file of a task as the person gets it.
func (j *missionTasksJourney) download(t *testing.T, number int, name string) string {
	t.Helper()
	dir := t.TempDir()
	j.owner(t, "task", "download", j.id, strconv.Itoa(number), name, "--dir", dir)
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (j *missionTasksJourney) filesAreShared(t *testing.T) {
	if got := strings.TrimSpace(j.download(t, 1, "e2e.patch")); got != "e2e-patch-9" {
		t.Fatalf("downloaded %q", got)
	}
	if res := j.agent(t, "task", "detach", j.id, "1", "e2e.patch"); res.exit == 0 {
		t.Fatal("an agent changed the files of a finished task")
	}
	if got := j.task(t, 2); !strings.Contains(compact(got), "e2e.patch") {
		t.Fatalf("the next task does not list the file: %s", compact(got))
	}
}

func (j *missionTasksJourney) questionAndAnswer(t *testing.T) {
	number := j.create(t, "Pick a branch", "role=ask")
	n := strconv.Itoa(number)
	j.agentOK(t, "task", "claim", j.id, n)
	j.agentOK(t, "task", "block", j.id, n, "--message", "Which branch?")
	if got := j.task(t, number); str(got, "state") != "blocked" {
		t.Fatalf("task = %s, want blocked", compact(got))
	}
	j.owner(t, "task", "answer", j.id, n, "--message", "e2e-branch")
	j.agentOK(t, "task", "claim", j.id, n)
	if thread := j.agent(t, "task", "get", j.id, n); !strings.Contains(string(thread.stdout), "e2e-branch") {
		t.Fatalf("the agent does not see the answer: %s", tail(string(thread.stdout), 1500))
	}
	j.agentOK(t, "task", "complete", j.id, n, "--message", "Done")
}

func (j *missionTasksJourney) hostedAgentReviews(t *testing.T) {
	j.reviewer.key = j.tg.scopedKey(t, "mission-review", "apps:read", "deploy:write")
	r := j.tg.apiCall(http.MethodPost, "/v1/agents", map[string]any{
		"name": j.reviewer.name, "prompt_template": "Review.", "timeout_sec": 120, "capability_policy": map[string]any{},
		"harness": map[string]any{"preset": "codex", "run": []string{"python3", "-c", missionReviewScript, "{prompt}"}},
	}, j.reviewer.key)
	if r.status == http.StatusNotFound {
		t.Skip("hosted agents are not on for this account")
	}
	if r.err != nil || r.status != http.StatusCreated {
		t.Fatalf("create the agent: %s", r)
	}
	// Deleted here, while the key still works.
	j.reviewer.created = true
	defer func() { j.reviewer.deleteAgent(t); j.reviewer.created = false }()
	res := j.tg.run(t, time.Minute, "agent", "mission", "worker", "create", j.id, "--agent", j.reviewer.name, "--name", "reviewer", "--label", "role=review")
	if res.exit != 0 {
		if res.problemCode() == "not_found" {
			t.Skip("mission workers are not on for this account")
		}
		t.Fatalf("add the worker: %s", j.tg.redact(res.problem()))
	}
	var review map[string]any
	eventually(t, "the hosted agent's review", missionWorkerWait, 5*time.Second, func() (bool, string) {
		review = j.task(t, 2)
		return slices.Contains([]string{"done", "failed"}, str(review, "state")), compact(review)
	})
	claims := asList(field(review, "claims"))
	if str(review, "state") != "done" || str(review, "result.approved") != "true" || len(claims) == 0 || str(claims[len(claims)-1], "run_id") == "" {
		t.Fatalf("review = %s, want done by a run that saw the fix's result", compact(review))
	}
	if got := j.download(t, 2, "review.md"); got != "e2e-review-3" {
		t.Errorf("the run's output file on the task = %q", got)
	}
	j.owner(t, "revoke", j.id, "reviewer")
}

func (j *missionTasksJourney) feed(t *testing.T) {
	doc := j.owner(t, "feed", j.id)
	if text := compact(doc); str(doc, "mission_state") != "open" || str(doc, "next") == "" || !strings.Contains(text, "Found the cause") || !strings.Contains(text, "fixer") {
		t.Fatalf("feed = %s, want the fixer's progress", tail(text, 2000))
	}
}

// modelCall is a call through the AI gateway tagged with the mission.
func (j *missionTasksJourney) modelCall() (map[string]any, string) {
	return j.ai.tryAICallPath("/ai?max_tokens=100&mission=" + j.id)
}

func (j *missionTasksJourney) taggedCallAllowed(t *testing.T) {
	featureEnabled(t, j.tg, "ai-gateway")
	j.ai.deployCaller(t)
	j.ai.addAI(t)
	j.ai.priceAndCap(t)
	j.ai.redeployCaller(t)
	j.waitCall(t, "a tagged call answered", "200", "")
	j.modelsPriced = true
}

func (j *missionTasksJourney) waitCall(t *testing.T, what, status, rejection string) {
	t.Helper()
	eventually(t, what, 2*time.Minute, 5*time.Second, func() (bool, string) {
		doc, problem := j.modelCall()
		if problem != "" {
			return false, problem
		}
		return str(doc, "status") == status && (rejection == "" || str(doc, "rejection") == rejection), compact(doc)
	})
}

// reachBudget: the outside agent reports a cost that uses up the budget. It
// may still finish what it holds, but nothing new starts.
func (j *missionTasksJourney) reachBudget(t *testing.T) {
	j.held = j.create(t, "Expensive work", "role=spend")
	n := strconv.Itoa(j.held)
	j.agentOK(t, "task", "claim", j.id, n, "--lease", "30m")
	j.agentOK(t, "task", "renew", j.id, n, "--lease", "30m", "--cost-usd", "2")
	eventually(t, "the budget reached", missionStopWait, 5*time.Second, func() (bool, string) {
		m := j.owner(t, "get", j.id)
		return str(m, "budget_reached") == "true", compact(m)
	})
	if res := j.tg.run(t, time.Minute, "agent", "mission", "task", "create", j.id, "--title", "Too late"); res.exit == 0 || res.problemCode() != "mission_budget_reached" {
		t.Fatalf("a new task after the budget: exit %d %s, want mission_budget_reached", res.exit, res.problem())
	}
}

func (j *missionTasksJourney) needsModels(t *testing.T) {
	t.Helper()
	if !j.modelsPriced {
		t.Skip("no AI gateway call was answered before the budget was reached")
	}
}

func (j *missionTasksJourney) budgetStopsCalls(t *testing.T) {
	j.needsModels(t)
	var last string
	for deadline := time.Now().Add(missionStopWait); time.Now().Before(deadline); time.Sleep(5 * time.Second) {
		doc, problem := j.modelCall()
		if problem != "" {
			last = problem
			continue
		}
		last = compact(doc)
		if str(doc, "rejection") == "mission_budget_reached" {
			if str(doc, "status") != "403" || str(doc, "body.code") != "mission_budget_reached" {
				t.Fatalf("the refusal is %s, want 403 mission_budget_reached", last)
			}
			j.modelsStop = true
			return
		}
	}
	if os.Getenv(missionStopEnv) != "1" {
		t.Skipf("tagged calls go on, so the model stop is probably off for this account; %s=1 makes this a failure. Last: %s", missionStopEnv, last)
	}
	t.Fatalf("a tagged call was not refused within %s of the budget: %s", missionStopWait, last)
}

func (j *missionTasksJourney) raiseContinues(t *testing.T) {
	m := j.owner(t, "budget", j.id, "--set", "10")
	if num(m, "budget_cents") != 1000 || str(m, "budget_reached") == "true" {
		t.Fatalf("mission after the raise = %s", compact(m))
	}
	j.create(t, "After the raise", "role=late")
	if j.modelsStop {
		j.waitCall(t, "a tagged call answered after the raise", "200", "")
	}
}

func (j *missionTasksJourney) cancelEnds(t *testing.T) {
	j.owner(t, "cancel", j.id)
	if got := j.task(t, j.held); str(got, "state") != "cancelled" {
		t.Fatalf("the held task = %s, want cancelled", compact(got))
	}
	res := j.agent(t, "task", "renew", j.id, strconv.Itoa(j.held))
	if code := res.problemCode(); res.exit == 0 || code != "mission_closed" && code != "mission_task_claim_lost" {
		t.Fatalf("the holder went on after the cancel: exit %d %s", res.exit, res.problem())
	}
	if j.modelsStop {
		j.waitCall(t, "tagged calls refused after the cancel", "403", "mission_closed")
	}
}

// watchEnds: watching a cancelled mission prints it and exits 1 at once.
func (j *missionTasksJourney) watchEnds(t *testing.T) {
	res := j.tg.run(t, time.Minute, "agent", "mission", "watch", j.id)
	if text := string(res.stdout); res.exit != 1 || !strings.Contains(text, `"cancelled"`) {
		t.Fatalf("watch: exit %d: %s", res.exit, tail(text, 1000))
	}
}
