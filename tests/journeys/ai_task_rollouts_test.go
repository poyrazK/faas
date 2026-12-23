package journeys

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// aiTaskRolloutsJourney is the state TestAITaskCanaries' steps share.
type aiTaskRolloutsJourney struct {
	tg        *target
	stack     *aiStack
	appURL    string
	control   string // route IDs
	candidate string
	failing   string // the second canary's candidate: its model fails every call
	prompt    string // the managed prompt's name
	promptID  string
	rollout   string
	stopped   bool
	// Enrollment window and outcome deadline in minutes.
	window, deadline string
	// One enrolled task per measured arm.
	tasks map[string]string
}

// TestAITaskCanaries is a customer's task-canary journey (ADR
// 20261217151500, dark behind ai_gateway_task_canaries): an app gets two
// routes over AI integrations on its own OpenAI stand-in and a managed prompt
// on the first; the account launches a canary of the second route for that
// prompt, pinned to the app's live deployment. The app itself, through the
// helper at GREGALE_OUTBOUND_URL, enrolls tasks until one lands in each
// measured arm, makes each task's call and reports its outcome. The review
// then shows both arms' tasks, calls and spend; a promotion without enough
// evidence is refused; the account stops the canary, after which new tasks
// are served as normal traffic. A second canary's candidate route fails
// every call: the gateway stops that canary by itself and the app's next
// tasks are served on the control route. The operator side uses `gregale ai
// task-canaries`. It launches without an agent rehearsal, so
// ai_gateway_agent_rehearsals must stay off for the account. Like
// TestAIModelComparisons it does not skip while the feature is off:
// `task_canaries_enabled` fails and the steps after it report blocked.
func TestAITaskCanaries(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := newAITaskRollouts(t, tg, "canary", "ai-canary")
	s := newStory(t)
	s.step("deploy_app", j.deployApp)
	s.step("task_canaries_enabled", j.enabled)
	s.step("create_routes_and_prompt", j.createRoutesAndPrompt)
	s.step("launch_canary", j.launch)
	s.check("second_canary_on_prompt_refused", j.secondLaunchRefused)
	s.step("app_enrolls_tasks", j.enroll)
	s.step("app_calls_through_canary", j.call)
	s.step("app_reports_outcomes", j.outcomes)
	s.check("review_shows_both_arms", j.review)
	s.check("promotion_without_evidence_refused", j.promoteRefused)
	s.step("stop_canary", j.stop)
	s.check("stopped_canary_serves_normal_traffic", j.normalAfterStop)
	s.step("launch_failing_canary", j.launchFailing)
	s.step("failing_candidate_stops_canary", j.automaticStop)
	s.check("rolled_back_canary_serves_normal_traffic", j.normalAfterStop)
}

// newAITaskRollouts makes a journey with an app of its own. Call it in the
// test, not in a step: a step's cleanups run when it ends.
func newAITaskRollouts(t *testing.T, tg *target, key, app string) *aiTaskRolloutsJourney {
	t.Helper()
	j := &aiTaskRolloutsJourney{tg: tg, tasks: map[string]string{}, window: "30", deadline: "10"}
	j.stack = newAIStackWithApp(t, tg, key, app)
	j.prompt = tg.slug(app)
	t.Cleanup(func() { j.cleanup(t) })
	return j
}

// canaries runs `gregale ai task-canaries <verb> ... --app <app>`.
func (j *aiTaskRolloutsJourney) canaries(t *testing.T, args ...string) cliResult {
	t.Helper()
	return j.tg.run(t, time.Minute, append(append([]string{"ai", "task-canaries"}, args...), "--app", j.stack.app)...)
}

func (j *aiTaskRolloutsJourney) cleanup(t *testing.T) {
	if j.rollout != "" && !j.stopped {
		j.canaries(t, "stop", j.rollout)
	}
	if j.promptID != "" {
		j.tg.apiCall(http.MethodDelete, "/v1/outbound/ai-prompts/"+j.prompt, nil, j.stack.key)
	}
	j.stack.cleanup(t)
}

func (j *aiTaskRolloutsJourney) deployApp(t *testing.T) {
	j.stack.deployApp(t)
	j.appURL = j.tg.appURL(j.stack.app)
}

// enabled lists the app's canaries: apid hides the whole surface (404)
// until the flag allows the account.
func (j *aiTaskRolloutsJourney) enabled(t *testing.T) {
	featureEnabled(t, j.tg, "ai-gateway")
	res := j.canaries(t, "list")
	if res.exit != 0 {
		t.Fatalf("task canaries are off for this account (ai_gateway_task_canaries): %s", j.tg.redact(res.problem()))
	}
	if doc := object(t, res.stdout); str(doc, "agent_checks_enabled") == "true" {
		t.Fatalf("this journey launches without an agent rehearsal, but ai_gateway_agent_rehearsals is on for the account: %s", compact(doc))
	}
}

// createRoutesAndPrompt makes the two arms (one route per integration, both
// bound to the app) and a prompt whose live version calls the control route.
func (j *aiTaskRolloutsJourney) createRoutesAndPrompt(t *testing.T) {
	j.control = j.stack.route(t, "can-a", j.stack.integration(t, "can-a"))
	j.candidate = j.stack.route(t, "can-b", j.stack.integration(t, "can-b"))
	file := filepath.Join(t.TempDir(), "prompt.yaml")
	body := "name: " + j.prompt + "\n" +
		"target: { route_id: " + j.control + " }\n" +
		"messages:\n" +
		"  - role: user\n    content: \"Reply to the customer.\"\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := object(t, j.tg.ok(t, time.Minute, "ai", "prompts", "push", file).stdout)
	j.promptID = str(doc, "prompt.id")
	if j.promptID == "" || str(doc, "prompt.live_version") != "1" {
		t.Fatalf("the prompt's first push should create live v1 with an ID: %s", compact(doc))
	}
}

func (j *aiTaskRolloutsJourney) launchCanary(t *testing.T, candidate string) cliResult {
	t.Helper()
	return j.canaries(t, "launch", "--task-type", "support-reply", "--control", j.control, "--candidate", candidate,
		"--min-completion", "80", "--min-quality", "80", "--max-p95-ms", "60000", "--deadline-minutes", j.deadline,
		"--deployment", j.stack.deployment, "--prompt", j.promptID, "--prompt-version", "1",
		"--enrollment-minutes", j.window, "--success-rule", "reply-sent")
}

func (j *aiTaskRolloutsJourney) launch(t *testing.T) { j.launchTo(t, j.candidate) }

// launchTo launches a canary of candidate, which becomes the journey's
// current one.
func (j *aiTaskRolloutsJourney) launchTo(t *testing.T, candidate string) {
	t.Helper()
	res := j.launchCanary(t, candidate)
	if res.exit != 0 {
		t.Fatalf("ai task-canaries launch: %s", j.tg.redact(res.problem()))
	}
	doc := object(t, res.stdout)
	j.rollout, j.stopped, j.tasks = str(doc, "id"), false, map[string]string{}
	if j.rollout == "" || str(doc, "state") != "running" || str(doc, "prompt") != j.prompt {
		t.Fatalf("a launched canary should be running on the prompt: %s", compact(doc))
	}
	if list := j.canaries(t, "list"); list.exit != 0 || !strings.Contains(string(list.stdout), j.rollout) {
		t.Fatalf("ai task-canaries list should name the new canary: %s", tail(string(list.stdout), 2000))
	}
}

// secondLaunchRefused launches again on the same prompt: one prompt has at
// most one canary that is not stopped.
func (j *aiTaskRolloutsJourney) secondLaunchRefused(t *testing.T) {
	refused(t, j.tg, j.launchCanary(t, j.candidate), "conflict", "a second canary on the same prompt")
}

// helper asks the app to use the canary helper and returns the app's
// report; why is non-empty when the app could not be asked.
func (j *aiTaskRolloutsJourney) helper(t *testing.T, query url.Values) (map[string]any, string) {
	t.Helper()
	query.Set("rollout", j.rollout)
	r := get(j.appURL + "/ai-rollout?" + query.Encode())
	if r.status != http.StatusOK {
		return nil, "GET /ai-rollout on " + j.stack.app + ": " + r.String()
	}
	doc := jsonBody(t, r)
	if str(doc, "configured") != "true" {
		return nil, "the app has no GREGALE_OUTBOUND_URL: " + compact(doc)
	}
	return doc, ""
}

// enroll has the app enroll tasks in batches until each measured arm has
// one. A canary measures one task in ten, half in each arm, so 400 tasks
// miss an arm about once in a hundred million runs.
func (j *aiTaskRolloutsJourney) enroll(t *testing.T) { j.enrollTo(t, j.candidate) }

func (j *aiTaskRolloutsJourney) enrollTo(t *testing.T, candidate string) {
	t.Helper()
	for range 8 {
		if len(j.tasks) == 2 {
			break
		}
		var doc map[string]any
		eventually(t, "the app enrolls a batch of tasks", 3*time.Minute, 5*time.Second, func() (bool, string) {
			var why string
			if doc, why = j.helper(t, url.Values{"op": {"enroll"}, "count": {"50"}}); why != "" {
				return false, why
			}
			return str(doc, "enrolled") == "50", compact(doc)
		})
		for _, a := range items(doc, "measured") {
			arm, task := str(a, "arm"), str(a, "task_id")
			want := map[string]string{"control": j.control, "candidate": candidate}[arm]
			if want == "" || str(a, "route_id") != want || !strings.HasPrefix(str(a, "trace_id"), "g4_") || task == "" {
				t.Fatalf("an assignment should name the task, its arm's route and a canary trace: %s", compact(a))
			}
			if j.tasks[arm] == "" {
				j.tasks[arm] = task
			}
		}
	}
	if len(j.tasks) != 2 {
		t.Fatalf("400 tasks left a measured arm empty: %v", j.tasks)
	}
}

// call has the app make each measured task's AI call: the helper sends it
// through the canary's prompt on the task's route.
func (j *aiTaskRolloutsJourney) call(t *testing.T) {
	for arm, task := range j.tasks {
		eventually(t, "the "+arm+" task's call reaches the provider", 2*time.Minute, 5*time.Second, func() (bool, string) {
			doc, why := j.helper(t, url.Values{"op": {"call"}, "task": {task}})
			if why != "" {
				return false, why
			}
			return str(doc, "status") == "200", compact(doc)
		})
	}
}

// outcomes has the app report the control task completed and the candidate
// task failed.
func (j *aiTaskRolloutsJourney) outcomes(t *testing.T) {
	for arm, status := range map[string]string{"control": "completed", "candidate": "failed"} {
		doc, why := j.helper(t, url.Values{"op": {"outcome"}, "task": {j.tasks[arm]}, "event": {newUUID(t)}, "status": {status}})
		if why != "" {
			t.Fatal(why)
		}
		if str(doc, "status") != "204" {
			t.Fatalf("report the %s task's outcome: %s", arm, compact(doc))
		}
	}
}

func (j *aiTaskRolloutsJourney) read(t *testing.T) map[string]any {
	t.Helper()
	res := j.canaries(t, "show", j.rollout)
	if res.exit != 0 {
		t.Fatalf("ai task-canaries show: %s", j.tg.redact(res.problem()))
	}
	return object(t, res.stdout)
}

// review reads the canary's review until both calls have settled: each arm
// shows its reported task, one gateway call and what that call cost.
func (j *aiTaskRolloutsJourney) review(t *testing.T) {
	var doc map[string]any
	eventually(t, "both task calls settle into the review", 3*time.Minute, 5*time.Second, func() (bool, string) {
		doc = j.read(t)
		return intField(t, doc, "report.control.ai_spend_millicents") > 0 && intField(t, doc, "report.candidate.ai_spend_millicents") > 0, compact(doc)
	})
	if intField(t, doc, "report.control.completed") != 1 || intField(t, doc, "report.control.quality_passed") != 1 || intField(t, doc, "report.control.gateway_calls") != 1 {
		t.Errorf("the control arm should show one completed, quality-passed task and its call: %s", compact(doc))
	}
	if intField(t, doc, "report.candidate.failed") != 1 || intField(t, doc, "report.candidate.gateway_calls") != 1 {
		t.Errorf("the candidate arm should show one failed task and its call: %s", compact(doc))
	}
	if str(doc, "rollout.state") != "running" || intField(t, doc, "open_calls") != 0 {
		t.Errorf("the canary should still run with no open calls: %s", compact(doc))
	}
}

// promoteRefused approves the candidate on two tasks: a promotion needs the
// review to suggest the candidate.
func (j *aiTaskRolloutsJourney) promoteRefused(t *testing.T) {
	revision := str(j.read(t), "rollout.revision")
	refused(t, j.tg, j.canaries(t, "promote", j.rollout, "--revision", revision), "conflict", "a promotion the review does not suggest")
}

func (j *aiTaskRolloutsJourney) stop(t *testing.T) {
	res := j.canaries(t, "stop", j.rollout)
	if res.exit != 0 {
		t.Fatalf("ai task-canaries stop: %s", j.tg.redact(res.problem()))
	}
	j.stopped = true
	if doc := object(t, res.stdout); str(doc, "state") != "stopped" || str(doc, "reason") != "operator_stop" {
		t.Fatalf("a stopped canary should say who stopped it: %s", compact(doc))
	}
}

// launchFailing launches a second canary on the prompt, now that the first
// is stopped, whose candidate route's model fails every call.
func (j *aiTaskRolloutsJourney) launchFailing(t *testing.T) {
	j.failing = j.stack.routeTo(t, "can-down", j.stack.integrations[1]+":"+aiDownModel)
	j.launchTo(t, j.failing)
	j.enrollTo(t, j.failing)
}

// automaticStop has the app call the candidate task until the gateway stops
// the canary: three failed calls among the last ten are enough. Nobody
// reports an outcome or stops it.
func (j *aiTaskRolloutsJourney) automaticStop(t *testing.T) {
	failures := 0
	eventually(t, "failed candidate calls stop the canary", 3*time.Minute, 2*time.Second, func() (bool, string) {
		if failures < 3 {
			doc, why := j.helper(t, url.Values{"op": {"call"}, "task": {j.tasks["candidate"]}})
			if why != "" {
				return false, why
			}
			if str(doc, "status") == "200" {
				t.Fatalf("the failing model's call succeeded: %s", compact(doc))
			}
			if status := str(doc, "status"); status == "404" || status == "409" || status == "" {
				return false, "the helper did not dispatch the call: " + compact(doc)
			}
			failures++
		}
		doc := j.read(t)
		if state := str(doc, "rollout.state"); state != "running" && failures < 3 {
			t.Fatalf("the canary stopped after only %d failed calls: %s", failures, compact(doc))
		}
		j.stopped = str(doc, "rollout.state") == "stopped"
		return j.stopped && str(doc, "rollout.reason") == "operational_regression", compact(doc)
	})
}

// normalAfterStop enrolls more tasks after the stop: none is measured, and
// one of them is served by the control route.
func (j *aiTaskRolloutsJourney) normalAfterStop(t *testing.T) {
	doc, why := j.helper(t, url.Values{"op": {"enroll"}, "count": {"20"}})
	if why != "" {
		t.Fatal(why)
	}
	if str(doc, "enrolled") != "20" || str(doc, "arms.normal") != "20" || len(items(doc, "measured")) != 0 {
		t.Fatalf("a stopped canary should serve every new task as normal traffic: %s", compact(doc))
	}
	if str(doc, "normal.route_id") != j.control {
		t.Fatalf("normal traffic should use the control route: %s", compact(doc))
	}
	call, why := j.helper(t, url.Values{"op": {"call"}, "task": {str(doc, "normal.task_id")}})
	if why != "" || str(call, "status") != "200" {
		t.Fatalf("a normal task's call should reach the provider: %s%s", why, compact(call))
	}
}
