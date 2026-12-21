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
	prompt    string // the managed prompt's name
	promptID  string
	rollout   string
	stopped   bool
	// One enrolled task per measured arm.
	tasks map[string]string
}

// TestAITaskCanaries is a customer's task-canary journey (ADR
// 20261217151500, dark behind ai_gateway_task_canaries): an app gets two
// routes over AI integrations on the run's shared probe and a managed prompt
// on the first; the account launches a canary of the second route for that
// prompt, pinned to the app's live deployment. The app itself, through the
// helper at GREGALE_OUTBOUND_URL, enrolls tasks until one lands in each
// measured arm, makes each task's call and reports its outcome. The review
// then shows both arms' tasks, calls and spend; a promotion without enough
// evidence is refused; the account stops the canary, after which new tasks
// are served as normal traffic. It launches without an agent rehearsal, so
// ai_gateway_agent_rehearsals must stay off for the account. Like
// TestAIModelComparisons it does not skip while the feature is off:
// `task_canaries_enabled` fails and the steps after it report blocked.
func TestAITaskCanaries(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &aiTaskRolloutsJourney{tg: tg, tasks: map[string]string{}}
	// Apps are made here, not in a step: a step's cleanups run when it ends.
	j.stack = &aiStack{tg: tg, key: tg.scopedKey(t, "canary"), app: tg.app(t, "ai-canary")}
	j.prompt = tg.slug("canary")
	t.Cleanup(func() { j.cleanup(t) })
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
}

func (j *aiTaskRolloutsJourney) base() string {
	return "/v1/apps/" + j.stack.app + "/ai-rollouts"
}

func (j *aiTaskRolloutsJourney) cleanup(t *testing.T) {
	if j.rollout != "" && !j.stopped {
		j.tg.apiCall(http.MethodPost, j.base()+"/"+j.rollout+"/decision", map[string]any{"action": "stop"}, j.stack.key)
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
	r := j.tg.apiCall(http.MethodGet, j.base(), nil, j.stack.key)
	if r.status != http.StatusOK {
		t.Fatalf("task canaries are off for this account (ai_gateway_task_canaries): %s", r)
	}
	if str(jsonBody(t, r), "agent_checks_enabled") == "true" {
		t.Fatalf("this journey launches without an agent rehearsal, but ai_gateway_agent_rehearsals is on for the account: %s", r)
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

func (j *aiTaskRolloutsJourney) config() map[string]any {
	return map[string]any{
		"task_type": "support-reply", "control_route": j.control, "candidate_route": j.candidate,
		"min_completion_percent": 80, "min_quality_percent": 80, "max_p95_ms": 60_000, "deadline_minutes": 10,
		"deployment_id": j.stack.deployment, "prompt_id": j.promptID, "prompt_version": 1,
		"enrollment_minutes": 30, "success_rule": "reply-sent",
	}
}

func (j *aiTaskRolloutsJourney) launch(t *testing.T) {
	r := j.tg.apiCall(http.MethodPost, j.base(), j.config(), j.stack.key)
	if r.status != http.StatusCreated {
		t.Fatalf("launch canary: %s", r)
	}
	doc := jsonBody(t, r)
	j.rollout = str(doc, "id")
	if j.rollout == "" || str(doc, "state") != "running" || str(doc, "prompt") != j.prompt {
		t.Fatalf("a launched canary should be running on the prompt: %s", compact(doc))
	}
	list := j.tg.apiCall(http.MethodGet, j.base(), nil, j.stack.key)
	if list.status != http.StatusOK || !strings.Contains(string(list.body), j.rollout) {
		t.Fatalf("the canary list should name the new canary: %s", list)
	}
}

// secondLaunchRefused launches again on the same prompt: one prompt has at
// most one canary that is not stopped.
func (j *aiTaskRolloutsJourney) secondLaunchRefused(t *testing.T) {
	if r := j.tg.apiCall(http.MethodPost, j.base(), j.config(), j.stack.key); r.status != http.StatusConflict {
		t.Fatalf("a second canary on the same prompt should be refused with 409: %s", r)
	}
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
func (j *aiTaskRolloutsJourney) enroll(t *testing.T) {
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
			want := map[string]string{"control": j.control, "candidate": j.candidate}[arm]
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
	r := j.tg.apiCall(http.MethodGet, j.base()+"/"+j.rollout, nil, j.stack.key)
	if r.status != http.StatusOK {
		t.Fatalf("read canary review: %s", r)
	}
	return jsonBody(t, r)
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
	revision := intField(t, j.read(t), "rollout.revision")
	r := j.tg.apiCall(http.MethodPost, j.base()+"/"+j.rollout+"/decision", map[string]any{"action": "promote", "revision": revision}, j.stack.key)
	if r.status != http.StatusConflict {
		t.Fatalf("a promotion the review does not suggest should be refused with 409: %s", r)
	}
}

func (j *aiTaskRolloutsJourney) stop(t *testing.T) {
	r := j.tg.apiCall(http.MethodPost, j.base()+"/"+j.rollout+"/decision", map[string]any{"action": "stop"}, j.stack.key)
	if r.status != http.StatusOK {
		t.Fatalf("stop canary: %s", r)
	}
	j.stopped = true
	if doc := jsonBody(t, r); str(doc, "state") != "stopped" || str(doc, "reason") != "operator_stop" {
		t.Fatalf("a stopped canary should say who stopped it: %s", compact(doc))
	}
}

// normalAfterStop enrolls more tasks after the stop: none is measured.
func (j *aiTaskRolloutsJourney) normalAfterStop(t *testing.T) {
	doc, why := j.helper(t, url.Values{"op": {"enroll"}, "count": {"20"}})
	if why != "" {
		t.Fatal(why)
	}
	if str(doc, "enrolled") != "20" || str(doc, "arms.normal") != "20" || len(items(doc, "measured")) != 0 {
		t.Fatalf("a stopped canary should serve every new task as normal traffic: %s", compact(doc))
	}
}
