package journeys

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// aiTaskStudiesJourney is the state TestAITaskStudies' steps share.
type aiTaskStudiesJourney struct {
	tg        *target
	stack     *aiStack
	control   string // route IDs
	candidate string
	study     string
	token     string // an AI access token acting as the app
	// One started task per arm: its ID, the trace its calls carry and the
	// route the study assigned.
	tasks map[string]aiStudyTask
}

type aiStudyTask struct{ id, trace, route, event string }

// TestAITaskStudies is a customer's task-outcome study journey (ADR
// 20261217151500, dark behind ai_gateway_task_outcomes): an app gets two
// routes over AI integrations on the run's shared probe, the account opens a
// study that compares them, starts tasks until one lands in each arm, makes
// each task's AI call on its assigned route with the trace the study issued
// (from the test process, through the gateway's public host, as the app),
// reports each task's outcome and reads the report: every arm shows its
// task, its outcome and the settled spend of its call. Like
// TestAIModelComparisons it does not skip while the feature is off:
// `task_studies_enabled` fails and the steps after it report blocked.
func TestAITaskStudies(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &aiTaskStudiesJourney{tg: tg, tasks: map[string]aiStudyTask{}}
	// Apps are made here, not in a step: a step's cleanups run when it ends.
	j.stack = &aiStack{tg: tg, key: tg.scopedKey(t, "tasks"), app: tg.app(t, "ai-tasks")}
	t.Cleanup(func() { j.stack.cleanup(t) })
	s := newStory(t)
	s.step("deploy_app", j.stack.deployApp)
	s.step("task_studies_enabled", j.enabled)
	s.step("create_routes", j.createRoutes)
	s.step("create_study", j.createStudy)
	s.check("unbound_route_refused", j.unboundRouteRefused)
	s.step("start_tasks", j.startTasks)
	s.check("replayed_start_keeps_assignment", j.replayStart)
	s.step("call_with_task_trace", j.callWithTrace)
	s.step("report_outcomes", j.reportOutcomes)
	s.check("second_outcome_refused", j.secondOutcomeRefused)
	s.step("report_shows_outcomes_and_spend", j.report)
}

func (j *aiTaskStudiesJourney) studies() string {
	return "/v1/apps/" + j.stack.app + "/ai-task-studies"
}

// enabled lists the app's studies: apid hides the whole surface (404) until
// the flag allows the account.
func (j *aiTaskStudiesJourney) enabled(t *testing.T) {
	featureEnabled(t, j.tg, "ai-gateway", "ai-access-tokens")
	if r := j.tg.apiCall(http.MethodGet, j.studies(), nil, j.stack.key); r.status != http.StatusOK {
		t.Fatalf("task studies are off for this account (ai_gateway_task_outcomes): %s", r)
	}
}

// createRoutes makes the two arms: one route per integration, both bound to
// the app, and the token the task calls are made with.
func (j *aiTaskStudiesJourney) createRoutes(t *testing.T) {
	j.stack.publicHost(t)
	j.control = j.stack.route(t, "tsk-a", j.stack.integration(t, "tsk-a"))
	j.candidate = j.stack.route(t, "tsk-b", j.stack.integration(t, "tsk-b"))
	j.token = j.stack.accessToken(t)
}

func (j *aiTaskStudiesJourney) studyConfig(control, candidate string) map[string]any {
	return map[string]any{
		"task_type": "support-reply", "control_route": control, "candidate_route": candidate,
		"min_completion_percent": 80, "min_quality_percent": 80, "max_p95_ms": 60_000, "deadline_minutes": 10,
	}
}

func (j *aiTaskStudiesJourney) createStudy(t *testing.T) {
	r := j.tg.apiCall(http.MethodPost, j.studies(), j.studyConfig(j.control, j.candidate), j.stack.key)
	if r.status != http.StatusCreated {
		t.Fatalf("create study: %s", r)
	}
	doc := jsonBody(t, r)
	j.study = str(doc, "id")
	if j.study == "" || str(doc, "routes_current") != "true" {
		t.Fatalf("a new study should pin both routes' current revisions: %s", compact(doc))
	}
	list := j.tg.apiCall(http.MethodGet, j.studies(), nil, j.stack.key)
	if list.status != http.StatusOK || !strings.Contains(string(list.body), j.study) {
		t.Fatalf("the study list should name the new study: %s", list)
	}
}

// unboundRouteRefused opens a study on a route whose integration the app is
// not bound to: a study only compares routes the app may call.
func (j *aiTaskStudiesJourney) unboundRouteRefused(t *testing.T) {
	other := &aiStack{tg: j.tg, key: j.stack.key}
	t.Cleanup(func() { other.cleanup(t) })
	stray := other.route(t, "tsk-x", other.integration(t, "tsk-x"))
	if r := j.tg.apiCall(http.MethodPost, j.studies(), j.studyConfig(j.control, stray), j.stack.key); r.status != http.StatusBadRequest {
		t.Fatalf("a study on a route the app is not bound to should be refused with 400: %s", r)
	}
}

func (j *aiTaskStudiesJourney) start(task string) httpResult {
	return j.tg.apiCall(http.MethodPut, j.studies()+"/"+j.study+"/tasks/"+task, nil, j.stack.key)
}

// startTasks starts tasks until each arm has one. The study assigns the arm
// from the task ID, half to each, so 20 tries miss an arm about once in a
// million runs.
func (j *aiTaskStudiesJourney) startTasks(t *testing.T) {
	for range 20 {
		if len(j.tasks) == 2 {
			break
		}
		task := newUUID(t)
		r := j.start(task)
		if r.status != http.StatusOK {
			t.Fatalf("start task: %s", r)
		}
		doc := jsonBody(t, r)
		arm, trace, route := str(doc, "arm"), str(doc, "trace_id"), str(doc, "route_id")
		want := map[string]string{"control": j.control, "candidate": j.candidate}[arm]
		if want == "" || route != want || !strings.HasPrefix(trace, "g3_") || str(doc, "task_id") != task {
			t.Fatalf("an assignment should name the task, its arm's route and a study trace: %s", compact(doc))
		}
		if _, seen := j.tasks[arm]; !seen {
			j.tasks[arm] = aiStudyTask{id: task, trace: trace, route: route, event: newUUID(t)}
		}
	}
	if len(j.tasks) != 2 {
		t.Fatalf("20 tasks all landed in one arm: %v", j.tasks)
	}
}

// replayStart starts a task again: a retry of the same logical task gets
// its original trace and arm, not a second assignment.
func (j *aiTaskStudiesJourney) replayStart(t *testing.T) {
	task := j.tasks["candidate"]
	r := j.start(task.id)
	if r.status != http.StatusOK {
		t.Fatalf("replayed start: %s", r)
	}
	if doc := jsonBody(t, r); str(doc, "trace_id") != task.trace || str(doc, "arm") != "candidate" {
		t.Fatalf("a replayed start should return the original assignment: %s", compact(doc))
	}
}

// callWithTrace makes each task's AI call on its assigned route, naming the
// study's trace, the way the app would while it works on the task.
func (j *aiTaskStudiesJourney) callWithTrace(t *testing.T) {
	for arm, task := range j.tasks {
		eventually(t, "the "+arm+" task's call reaches the provider", 2*time.Minute, 5*time.Second, func() (bool, string) {
			r := j.stack.chat("/r/"+task.route+"/v1/chat/completions", j.token, map[string]string{"X-Gregale-AI-Trace": task.trace})
			return r.status == http.StatusOK, r.String()
		})
	}
}

func (j *aiTaskStudiesJourney) outcome(task aiStudyTask, body map[string]any) httpResult {
	return j.tg.apiCall(http.MethodPut, j.studies()+"/"+j.study+"/tasks/"+task.id+"/outcome", body, j.stack.key)
}

// reportOutcomes reports the control task completed with its quality check
// passed and the candidate task failed. Reporting the same event again is
// accepted and changes nothing.
func (j *aiTaskStudiesJourney) reportOutcomes(t *testing.T) {
	control, candidate := j.tasks["control"], j.tasks["candidate"]
	completed := map[string]any{"event_id": control.event, "status": "completed", "quality_passed": true}
	for range 2 {
		if r := j.outcome(control, completed); r.status != http.StatusNoContent {
			t.Fatalf("report the control task's outcome: %s", r)
		}
	}
	if r := j.outcome(candidate, map[string]any{"event_id": candidate.event, "status": "failed"}); r.status != http.StatusNoContent {
		t.Fatalf("report the candidate task's outcome: %s", r)
	}
}

// secondOutcomeRefused reports a different outcome for a task that already
// has one: a task's outcome is final.
func (j *aiTaskStudiesJourney) secondOutcomeRefused(t *testing.T) {
	r := j.outcome(j.tasks["control"], map[string]any{"event_id": newUUID(t), "status": "failed"})
	if r.status != http.StatusConflict {
		t.Fatalf("a second, different outcome should be refused with 409: %s", r)
	}
}

// report reads the study's report until both calls have settled: each arm
// shows its reported task, one gateway call and what that call cost.
func (j *aiTaskStudiesJourney) report(t *testing.T) {
	var doc map[string]any
	eventually(t, "both task calls settle into the report", 3*time.Minute, 5*time.Second, func() (bool, string) {
		r := j.tg.apiCall(http.MethodGet, j.studies()+"/"+j.study, nil, j.stack.key)
		if r.status != http.StatusOK {
			return false, r.String()
		}
		doc = jsonBody(t, r)
		return intField(t, doc, "control.gateway_calls") >= 1 && intField(t, doc, "candidate.gateway_calls") >= 1, compact(doc)
	})
	if intField(t, doc, "control.completed") != 1 || intField(t, doc, "control.quality_passed") != 1 || intField(t, doc, "control.ai_spend_millicents") <= 0 {
		t.Errorf("the control arm should show one completed, quality-passed task with its spend: %s", compact(doc))
	}
	if intField(t, doc, "candidate.failed") != 1 || intField(t, doc, "candidate.completed") != 0 || intField(t, doc, "candidate.ai_spend_millicents") <= 0 {
		t.Errorf("the candidate arm should show one failed task with its spend: %s", compact(doc))
	}
	if intField(t, doc, "control.off_route_tasks") != 0 || intField(t, doc, "candidate.off_route_tasks") != 0 {
		t.Errorf("calls made on the assigned routes should not count as off-route: %s", compact(doc))
	}
	if str(doc, "recommendation.action") == "" {
		t.Errorf("the report should carry a recommendation: %s", compact(doc))
	}
}
