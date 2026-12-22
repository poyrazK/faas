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
// task, its outcome and the settled spend of its call. The study is driven
// with `gregale ai studies`. Like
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

// studies runs `gregale ai studies <verb> ... --app <app>`.
func (j *aiTaskStudiesJourney) studies(t *testing.T, args ...string) cliResult {
	t.Helper()
	return j.tg.run(t, time.Minute, append(append([]string{"ai", "studies"}, args...), "--app", j.stack.app)...)
}

// refused fails the test unless the command failed with the problem code.
func refused(t *testing.T, tg *target, res cliResult, code, what string) {
	t.Helper()
	if res.exit == 0 || res.problemCode() != code {
		t.Fatalf("%s should be refused as %s (exit %d): %s\nstdout: %s", what, code, res.exit, tg.redact(res.problem()), tg.redact(tail(string(res.stdout), 2000)))
	}
}

// enabled lists the app's studies: apid hides the whole surface (404) until
// the flag allows the account.
func (j *aiTaskStudiesJourney) enabled(t *testing.T) {
	featureEnabled(t, j.tg, "ai-gateway", "ai-access-tokens")
	if res := j.studies(t, "list"); res.exit != 0 {
		t.Fatalf("task studies are off for this account (ai_gateway_task_outcomes): %s", j.tg.redact(res.problem()))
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

func (j *aiTaskStudiesJourney) create(t *testing.T, control, candidate string) cliResult {
	t.Helper()
	return j.studies(t, "create", "--task-type", "support-reply", "--control", control, "--candidate", candidate,
		"--min-completion", "80", "--min-quality", "80", "--max-p95-ms", "60000", "--deadline-minutes", "10")
}

func (j *aiTaskStudiesJourney) createStudy(t *testing.T) {
	res := j.create(t, j.control, j.candidate)
	if res.exit != 0 {
		t.Fatalf("ai studies create: %s", j.tg.redact(res.problem()))
	}
	doc := object(t, res.stdout)
	j.study = str(doc, "id")
	if j.study == "" || str(doc, "routes_current") != "true" {
		t.Fatalf("a new study should pin both routes' current revisions: %s", compact(doc))
	}
	if list := j.studies(t, "list"); list.exit != 0 || !strings.Contains(string(list.stdout), j.study) {
		t.Fatalf("ai studies list should name the new study: %s", tail(string(list.stdout), 2000))
	}
}

// unboundRouteRefused opens a study on a route whose integration the app is
// not bound to: a study only compares routes the app may call.
func (j *aiTaskStudiesJourney) unboundRouteRefused(t *testing.T) {
	other := &aiStack{tg: j.tg, key: j.stack.key}
	t.Cleanup(func() { other.cleanup(t) })
	stray := other.route(t, "tsk-x", other.integration(t, "tsk-x"))
	refused(t, j.tg, j.create(t, j.control, stray), "validation_failed", "a study on a route the app is not bound to")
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
		res := j.studies(t, "start", j.study, task)
		if res.exit != 0 {
			t.Fatalf("ai studies start: %s", j.tg.redact(res.problem()))
		}
		doc := object(t, res.stdout)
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
	res := j.studies(t, "start", j.study, task.id)
	if res.exit != 0 {
		t.Fatalf("replayed start: %s", j.tg.redact(res.problem()))
	}
	if doc := object(t, res.stdout); str(doc, "trace_id") != task.trace || str(doc, "arm") != "candidate" {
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

func (j *aiTaskStudiesJourney) outcome(t *testing.T, task aiStudyTask, event string, more ...string) cliResult {
	t.Helper()
	return j.studies(t, append([]string{"outcome", j.study, task.id, "--event", event}, more...)...)
}

// reportOutcomes reports the control task completed with its quality check
// passed and the candidate task failed. Reporting the same event again is
// accepted and changes nothing.
func (j *aiTaskStudiesJourney) reportOutcomes(t *testing.T) {
	control, candidate := j.tasks["control"], j.tasks["candidate"]
	for range 2 {
		if res := j.outcome(t, control, control.event, "--status", "completed", "--quality", "passed"); res.exit != 0 {
			t.Fatalf("report the control task's outcome: %s", j.tg.redact(res.problem()))
		}
	}
	if res := j.outcome(t, candidate, candidate.event, "--status", "failed"); res.exit != 0 {
		t.Fatalf("report the candidate task's outcome: %s", j.tg.redact(res.problem()))
	}
}

// secondOutcomeRefused reports a different outcome for a task that already
// has one: a task's outcome is final.
func (j *aiTaskStudiesJourney) secondOutcomeRefused(t *testing.T) {
	refused(t, j.tg, j.outcome(t, j.tasks["control"], newUUID(t), "--status", "failed"), "conflict", "a second, different outcome")
}

// report reads the study's report until both calls have settled: each arm
// shows its reported task, one gateway call and what that call cost.
func (j *aiTaskStudiesJourney) report(t *testing.T) {
	var doc map[string]any
	eventually(t, "both task calls settle into the report", 3*time.Minute, 5*time.Second, func() (bool, string) {
		res := j.studies(t, "show", j.study)
		docs, err := decodeObjects(res.stdout)
		if res.exit != 0 || err != nil || len(docs) != 1 {
			return false, j.tg.redact(res.problem())
		}
		doc = docs[0]
		return str(doc, "control.gateway_calls") != "0" && str(doc, "candidate.gateway_calls") != "0", compact(doc)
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
