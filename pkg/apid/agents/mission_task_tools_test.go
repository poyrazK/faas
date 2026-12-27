package agents_test

// ADR-20261225073835 slices 2 and 3, against migrated Postgres: a hosted
// thread works on tasks with the in-app tools and is woken by them, and a
// hosted agent's runs take tasks as a worker.
import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func newHostedTaskFixture(t *testing.T) *taskFixture {
	t.Helper()
	f := newTaskFixture(t)
	f.h.MissionTaskToolsReleased = func(context.Context, state.Account, string) bool { return true }
	return f
}

// tool calls one task tool and decodes its JSON answer.
func (f *taskFixture) tool(t *testing.T, thread, op, call string, args map[string]any) map[string]any {
	t.Helper()
	text := f.call(t, thread, "mission_task_"+op, call, args)
	var out map[string]any
	if json.Unmarshal([]byte(text), &out) != nil {
		t.Fatalf("%s: %s", call, text)
	}
	return out
}

func (f *taskFixture) deliver(t *testing.T) {
	t.Helper()
	if _, err := f.h.DeliverHandoffs(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestMissionTaskTools(t *testing.T) {
	f := newHostedTaskFixture(t)
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest("GET", "/", nil))
	for _, name := range []string{"create", "list", "get", "claim", "update", "subscribe"} {
		if !strings.Contains(w.Body.String(), `"name":"gregale_mission_task_`+name+`"`) {
			t.Fatal(name)
		}
	}
	brief := strings.Repeat("Write \"it\" down. ", 500)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "Long", Brief: brief, Labels: []string{"role=fix"}})

	// An app sees a mission only once a person invited it.
	id := map[string]any{"mission_id": f.mission}
	if text := f.call(t, "worker", "mission_task_list", "early", id); !strings.Contains(text, "does not take part") {
		t.Fatal(text)
	}
	if text := f.call(t, "worker", "mission_task_list", "none", map[string]any{}); !strings.Contains(text, "not in a mission") {
		t.Fatal(text)
	}
	f.do(t, owner, "POST", "./participants", api.AddAgentMissionParticipantRequest{App: "my-api"}, 200, nil)
	if got := f.tool(t, "worker", "list", "list", id); len(got["tasks"].([]any)) != 1 || got["untrusted"] != true {
		t.Fatalf("list: %v", got)
	}

	// The claim answers without the brief, which is read in parts.
	hold := f.tool(t, "worker", "claim", "claim", map[string]any{"mission_id": f.mission, "labels": []string{"role=fix"}})
	token, _ := hold["token"].(string)
	if hold["claimed"] != true || token == "" || hold["task"].(map[string]any)["brief"] != nil {
		t.Fatalf("claim: %v", hold)
	}
	var read strings.Builder
	for offset, n := 0.0, 0; ; n++ {
		part := f.tool(t, "worker", "get", "brief-"+string(rune('a'+n)), map[string]any{"task": 1, "part": "brief", "offset": offset})
		read.WriteString(part["text"].(string))
		next, more := part["next_offset"].(float64)
		if !more {
			break
		}
		offset = next
	}
	if read.String() != brief {
		t.Fatalf("brief: %d of %d", read.Len(), len(brief))
	}

	// Another thread follows tasks and is woken once, without text.
	f.tool(t, "watcher", "subscribe", "sub", map[string]any{"mission_id": f.mission, "states": []string{"blocked", "done"}})
	if text := f.call(t, "watcher", "mission_task_update", "steal", map[string]any{"mission_id": f.mission, "task": 1, "action": "complete", "token": "mtask_x"}); !strings.Contains(text, "Claim lost") {
		t.Fatal(text)
	}
	if got := f.tool(t, "worker", "update", "block", map[string]any{"task": 1, "action": "block", "token": token, "text": "Which secret branch?"}); got["state"] != "blocked" {
		t.Fatalf("block: %v", got)
	}
	f.deliver(t)
	f.deliver(t)
	if got := f.wakeups(t, "watcher", "sub"); len(got) != 1 || !strings.Contains(got[0], `"state":"blocked"`) || !strings.Contains(got[0], `"task":1`) || strings.Contains(got[0], "secret") {
		t.Fatalf("wake-ups: %v", got)
	}
	f.change(t, owner, 1, "answer", api.ChangeAgentMissionTaskRequest{Text: "main"}, 200)
	thread := f.tool(t, "worker", "get", "thread", map[string]any{"task": 1, "part": "messages"})
	if raw, _ := json.Marshal(thread); !strings.Contains(string(raw), "Which secret branch?") || !strings.Contains(string(raw), `"main"`) {
		t.Fatalf("thread: %s", raw)
	}

	// Its own changes do not wake it, and an empty list stops it.
	hold = f.tool(t, "watcher", "claim", "claim-2", map[string]any{"mission_id": f.mission, "task": 1})
	f.tool(t, "watcher", "update", "done", map[string]any{"task": 1, "action": "complete", "token": hold["token"], "result": map[string]any{"ok": true}})
	f.deliver(t)
	if got := f.wakeups(t, "watcher", "sub"); len(got) != 1 {
		t.Fatalf("woken by itself: %v", got)
	}
	if got := f.tool(t, "worker", "get", "result", map[string]any{"task": 1, "part": "result"}); !strings.Contains(got["text"].(string), "true") {
		t.Fatalf("result: %v", got)
	}
	f.tool(t, "watcher", "subscribe", "stop", map[string]any{"mission_id": f.mission, "states": []string{}})
	made := f.tool(t, "worker", "create", "plan", map[string]any{"tasks": []map[string]any{{"key": "a", "title": "A"}, {"title": "B", "needs": []string{"a"}}}})
	if raw, _ := json.Marshal(made["tasks"]); string(raw) != `[{"number":2,"state":"ready"},{"number":3,"state":"waiting"}]` {
		t.Fatalf("create: %s", raw)
	}
	f.deliver(t)
	if got := f.wakeups(t, "watcher", "sub"); len(got) != 1 {
		t.Fatalf("woken after stop: %v", got)
	}
}

// A retried call answers from the reservation, so it claims nothing more.
func TestMissionTaskToolRetry(t *testing.T) {
	f := newHostedTaskFixture(t)
	f.h.Inbox = bindAgentTestQueue(t, f.eventFixture)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"}, api.AgentMissionTaskInput{Title: "Two"})
	f.do(t, owner, "POST", "./participants", api.AddAgentMissionParticipantRequest{App: "my-api"}, 200, nil)
	token, code := f.issueAs(t, f.caller, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: "worker"})
	if code != 201 {
		t.Fatal(code)
	}
	for range 2 {
		inv := invocation(token, "worker", "claim", map[string]any{"mission_id": f.mission})
		inv["operation"] = "gregale_mission_task_claim"
		if code := f.invokeAs(t, inv, &f.caller); code != 200 {
			t.Fatal(code)
		}
	}
	if s := f.states(t); s != "claimed ready" {
		t.Fatal(s)
	}
}

const reviewer = "reviewer"

func newWorkerFixture(t *testing.T) *taskFixture {
	t.Helper()
	f := newTaskFixture(t)
	f.h.MissionWorkerAccount = func(_ context.Context, id string) (state.Account, bool, error) {
		return state.Account{ID: id, Plan: api.PlanPro}, true, nil
	}
	if _, _, err := f.store.CreateAgent(t.Context(), callbackAccount, reviewer, "", agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "codex"},
		PromptTemplate: "Review.", TimeoutSec: 300, Fanout: &api.AgentFanout{Count: 2, Pick: api.AgentFanoutPickCheapest}}, 10); err != nil {
		t.Fatal(err)
	}
	// One run holds a task's claim, so a worker's runs do not fan out
	// (ADR-20261224162000 §5).
	f.store.WithRunFanout(func(string, api.Plan) bool { return true })
	return f
}

// work runs the loop as if the worker's hold and pauses were over.
func (f *taskFixture) work(t *testing.T) {
	t.Helper()
	f.sql(t, `UPDATE agent_mission_workers SET next_attempt_at='2000-01-01'`)
	if err := f.h.DeliverMissionWorkers(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// runs lists the agent's runs by state, oldest first.
func (f *taskFixture) runs(t *testing.T) (ids, states []string) {
	t.Helper()
	rows, err := f.pool.Query(t.Context(), `SELECT id::text, state || CASE WHEN cancel_requested_at IS NULL THEN '' ELSE '!' END FROM agent_runs ORDER BY queued_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, st string
		if err := rows.Scan(&id, &st); err != nil {
			t.Fatal(err)
		}
		ids, states = append(ids, id), append(states, st)
	}
	return ids, states
}

func (f *taskFixture) untrusted(t *testing.T) (n int) {
	t.Helper()
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_runs WHERE input_untrusted`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *taskFixture) finish(t *testing.T, run, st, result string) {
	t.Helper()
	f.sql(t, `UPDATE agent_runs SET state=$2, finished_at=now() WHERE id=$1`, run, st)
	if result != "" {
		f.sql(t, `INSERT INTO agent_run_outputs(run_id, account_id, result) VALUES ($1,$2,$3::jsonb)`, run, callbackAccount, result)
	}
}

func (f *taskFixture) addWorker(t *testing.T, in api.AddAgentMissionParticipantRequest) {
	t.Helper()
	in.Agent = reviewer
	f.do(t, owner, "POST", "./participants", in, 200, nil)
}

func TestMissionWorkerRunsTasks(t *testing.T) {
	f := newWorkerFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "Review", Brief: "Look at it", Labels: []string{"role=review"}, ResultSchema: json.RawMessage(`{"type":"object","required":["ok"]}`)},
		api.AgentMissionTaskInput{Title: "Other", Labels: []string{"role=fix"}})

	// Only a person of the mission's account adds a worker.
	add := api.AddAgentMissionParticipantRequest{Agent: reviewer, Labels: []string{"role=review"}}
	f.do(t, dev, "POST", "./participants", add, 403, nil)
	f.do(t, script, "POST", "./participants", add, 403, nil)
	f.do(t, owner, "POST", "./participants", api.AddAgentMissionParticipantRequest{Agent: "nobody"}, 400, nil)
	f.addWorker(t, add)

	f.work(t)
	f.work(t)
	ids, states := f.runs(t)
	if len(ids) != 1 || f.states(t) != "claimed ready" {
		t.Fatalf("runs %v, tasks %s", states, f.states(t))
	}
	if n := f.untrusted(t); n != 0 {
		t.Fatal("a person's task tainted the run")
	}

	// A question blocks the task; the answer starts another run.
	f.finish(t, ids[0], "succeeded", `{"needs_input":"Which file?"}`)
	f.work(t)
	if s := f.states(t); s != "blocked ready" {
		t.Fatal(s)
	}
	f.change(t, owner, 1, "answer", api.ChangeAgentMissionTaskRequest{Text: "main.go"}, 200)
	f.work(t)
	// A result that breaks the schema uses an attempt and is tried again.
	ids, _ = f.runs(t)
	f.finish(t, ids[1], "succeeded", `{"no":1}`)
	f.work(t)
	ids, states = f.runs(t)
	if len(ids) != 3 {
		t.Fatalf("runs: %v", states)
	}
	f.finish(t, ids[2], "succeeded", `{"ok":true}`)
	f.work(t)
	var d api.AgentMissionTaskDetail
	f.do(t, owner, "GET", "./tasks/1", nil, 200, &d)
	if d.State != "done" || len(d.Claims) != 3 || d.Claims[2].RunID != ids[2] || !strings.Contains(string(d.Result), "true") {
		t.Fatalf("task: %+v", d)
	}
	var list api.AgentMissionParticipantList
	f.do(t, viewer, "GET", "./participants", nil, 200, &list)
	i := len(list.Items) - 1
	for ; i >= 0 && list.Items[i].Kind != "agent"; i-- {
	}
	if i < 0 || list.Items[i].Agent != reviewer || list.Items[i].MaxRuns != 1 || len(list.Items[i].Labels) != 1 {
		t.Fatalf("participants: %+v", list.Items)
	}
}

func TestMissionWorkerTaintAndCancel(t *testing.T) {
	f := newWorkerFixture(t)
	f.invite(t, fixKeyID)
	f.create(t, fixer, api.AgentMissionTaskInput{Title: "From an agent"}, api.AgentMissionTaskInput{Title: "Second"})
	f.addWorker(t, api.AddAgentMissionParticipantRequest{MaxRuns: 2})
	f.work(t)
	ids, states := f.runs(t)
	if len(ids) != 2 {
		t.Fatalf("runs: %v", states)
	}
	if n := f.untrusted(t); n != 2 {
		t.Fatalf("an agent's text tainted %d of 2 runs", n)
	}
	// Taking the task back cancels its run; so does ending the mission.
	f.sql(t, `UPDATE agent_runs SET state='running', started_at=now(), running_at=now()`)
	f.change(t, owner, 1, "cancel", api.ChangeAgentMissionTaskRequest{}, 200)
	f.work(t)
	if _, states = f.runs(t); strings.Count(strings.Join(states, " "), "!") != 1 {
		t.Fatalf("after cancelling a task: %v", states)
	}
	f.do(t, owner, "POST", "./cancel", nil, 200, nil)
	f.work(t)
	if _, states = f.runs(t); strings.Join(states, " ") != "running! running!" {
		t.Fatalf("after cancelling the mission: %v", states)
	}
	f.sql(t, `UPDATE agent_runs SET state='cancelled', finished_at=now()`)
	f.work(t)
	var open int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_mission_task_claims WHERE run_open`).Scan(&open); err != nil || open != 0 {
		t.Fatalf("runs left open: %d %v", open, err)
	}
}

func TestMissionWorkerStopsWhenItCannotRun(t *testing.T) {
	f := newWorkerFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	f.addWorker(t, api.AddAgentMissionParticipantRequest{})
	f.sql(t, `UPDATE agent_mission_workers SET agent='gone'`)
	f.work(t)
	var list api.AgentMissionParticipantList
	f.do(t, owner, "GET", "./participants", nil, 200, &list)
	var stopped string
	for _, p := range list.Items {
		stopped += p.Stopped
	}
	if !strings.Contains(stopped, "Agent not found") || f.states(t) != "ready" {
		t.Fatalf("stopped %q, tasks %s", stopped, f.states(t))
	}
	// Adding it again starts it. Without the flag nothing new starts.
	f.addWorker(t, api.AddAgentMissionParticipantRequest{})
	allowed := f.h.MissionWorkerAccount
	f.h.MissionWorkerAccount = func(_ context.Context, id string) (state.Account, bool, error) {
		return state.Account{ID: id, Plan: api.PlanPro}, false, nil
	}
	f.work(t)
	if f.states(t) != "ready" {
		t.Fatal("claimed while the flag was off")
	}
	f.h.MissionWorkerAccount = allowed
	f.work(t)
	if ids, _ := f.runs(t); len(ids) != 1 || f.states(t) != "claimed" {
		t.Fatalf("runs %d, tasks %s", len(ids), f.states(t))
	}
}

// prompt is what the newest run was told.
func (f *taskFixture) prompt(t *testing.T) (text string) {
	t.Helper()
	if err := f.pool.QueryRow(t.Context(), `SELECT prompt FROM agent_runs ORDER BY queued_at DESC, id DESC LIMIT 1`).Scan(&text); err != nil {
		t.Fatal(err)
	}
	return text
}

// A task is cut down to fit the prompt, whatever its texts escape to.
func TestMissionWorkerPromptAlwaysFits(t *testing.T) {
	f := newWorkerFixture(t)
	noise := strings.Repeat("\x01", api.AgentMissionTaskMessageMaxChars)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One", Brief: strings.Repeat("\x02", api.AgentMissionTaskBriefMaxBytes)})
	f.change(t, owner, 1, "comment", api.ChangeAgentMissionTaskRequest{Text: noise}, 200)
	f.addWorker(t, api.AddAgentMissionParticipantRequest{})
	f.work(t)
	if ids, _ := f.runs(t); len(ids) != 1 || f.states(t) != "claimed" {
		t.Fatalf("runs %d, tasks %s", len(ids), f.states(t))
	}
	if p := f.prompt(t); len(p) > api.AgentMissionWorkerPromptBytes || !strings.Contains(p, "the end of the brief") || !strings.Contains(p, "the end of the newest message") {
		t.Fatalf("a prompt of %d bytes: %.300s", len(p), p)
	}
}

// A title an agent wrote never reaches a run that counts as trusted.
func TestMissionWorkerLeavesOutAnAgentsTitle(t *testing.T) {
	f := newWorkerFixture(t)
	f.addWorker(t, api.AddAgentMissionParticipantRequest{MaxRuns: 2})
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	f.work(t)
	if p := f.prompt(t); !strings.Contains(p, "Fix the tests") {
		t.Fatalf("a person's title is missing: %s", p)
	}
	f.sql(t, `UPDATE agent_missions SET started_key=$2 WHERE id=$1`, f.mission, fixPrincipal)
	f.sql(t, `UPDATE agent_runs SET queued_at=queued_at-interval '1 hour'`)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "Two"})
	f.work(t)
	if p := f.prompt(t); !strings.Contains(p, `"Two"`) || strings.Contains(p, "Fix the tests") || f.untrusted(t) != 0 {
		t.Fatalf("%d untrusted runs: %s", f.untrusted(t), p)
	}
}

// adr: 20261225073835 §6 — the gateway's own view of a mission: calls tagged
// with it and calls of the runs that work for it stop at its budget, a raise
// lets them go on, and a run stopped that way costs its task no attempt.
func TestMissionModelCallsStopAtTheBudget(t *testing.T) {
	f := newWorkerFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "Review"})
	f.addWorker(t, api.AddAgentMissionParticipantRequest{})
	f.work(t)
	ids, _ := f.runs(t)
	if len(ids) != 1 {
		t.Fatalf("runs: %v", ids)
	}
	run := ids[0]
	// A new reader each time, so no answer comes from its cache.
	want := func(when, code string) {
		t.Helper()
		stops, err := outbound.NewPostgresMissionStops(f.pool)
		if err != nil {
			t.Fatal(err)
		}
		tagged, err := stops.TaggedMissionStop(t.Context(), callbackAccount, f.mission)
		ofRun, runErr := stops.RunMissionStop(t.Context(), callbackAccount, run)
		if err != nil || runErr != nil || tagged != code || ofRun != code {
			t.Fatalf("%s: tagged %q %v, run %q %v, want %q", when, tagged, err, ofRun, runErr, code)
		}
		tagged, err = stops.TaggedMissionStop(t.Context(), missionOut, f.mission)
		ofRun, runErr = stops.RunMissionStop(t.Context(), missionOut, run)
		if err != nil || runErr != nil || tagged != "" || ofRun != "" {
			t.Fatalf("%s: another account's call got %q %v, %q %v", when, tagged, err, ofRun, runErr)
		}
	}
	want("open", "")
	f.sql(t, `UPDATE agent_missions SET spent_millicents=500000, budget_reached_at=now() WHERE id=$1`, f.mission)
	want("budget reached", api.CodeAgentMissionBudgetReached)

	// The refused run ends naming the mission's budget, not its own.
	token := "tok-" + run
	claim, found, err := f.store.ClaimRun(t.Context(), "agentd-1", token, time.Minute, func(string) int { return 10 })
	if err != nil || !found || claim.RunID != run {
		t.Fatalf("claim %+v %v %v", claim, found, err)
	}
	if err := f.store.MarkRunning(t.Context(), run, token, "agents-1", "agent-x", 1000); err != nil {
		t.Fatal(err)
	}
	stops, err := outbound.NewPostgresMissionStops(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // every refused call notes it
		if err := stops.NoteRunStopped(t.Context(), callbackAccount, run, api.CodeAgentMissionBudgetReached, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.store.FinishRun(t.Context(), callbackAccount, run, token, agentstore.Finish{State: agentstore.StateFailed}); err != nil {
		t.Fatal(err)
	}
	var code, message string
	if err := f.pool.QueryRow(t.Context(), `SELECT coalesce(outcome_code,''), coalesce(outcome_message,'') FROM agent_runs WHERE id=$1`, run).Scan(&code, &message); err != nil {
		t.Fatal(err)
	}
	if code != api.AgentOutcomeBudgetExhausted || !strings.Contains(message, "the mission this run works for reached its budget") {
		t.Fatalf("outcome %q %q", code, message)
	}
	// Raised before the run is settled: it still costs no attempt.
	f.do(t, owner, "POST", "./budget", api.RaiseAgentMissionBudgetRequest{BudgetCents: 1000}, 200, nil)
	want("raised", "")
	f.sql(t, `UPDATE agent_missions SET budget_reached_at=now() WHERE id=$1`, f.mission) // so nothing new starts yet
	f.work(t)
	f.work(t)
	var d api.AgentMissionTaskDetail
	f.do(t, owner, "GET", "./tasks/1", nil, 200, &d)
	if ids, _ = f.runs(t); d.State != "ready" || d.Attempts != 0 || len(d.Claims) != 1 || d.Claims[0].Outcome != "released" || len(ids) != 1 {
		t.Fatalf("task %+v, runs %v", d, ids)
	}

	// The task starts again.
	f.sql(t, `UPDATE agent_missions SET budget_reached_at=NULL WHERE id=$1`, f.mission)
	f.work(t)
	if ids, _ = f.runs(t); len(ids) != 2 {
		t.Fatalf("runs after the raise: %v", ids)
	}
	f.do(t, owner, "POST", "./cancel", nil, 200, nil)
	want("cancelled", api.CodeAgentMissionClosed)
}

// adr: 20261224162000 — a mission's thread starts the run that fans out, and
// the model calls are its members'.
func TestMissionStopReachesTheMembersOfAFanout(t *testing.T) {
	f := newWorkerFixture(t)
	if _, _, err := f.store.AdmitRun(t.Context(), agentstore.Admission{AccountID: callbackAccount, Agent: reviewer, Trigger: "api",
		Limits: agentstore.PlanLimits(api.PlanPro), Fanout: &api.AgentFanout{Count: 2}}); err != nil {
		t.Fatal(err)
	}
	var parent, member string
	if err := f.pool.QueryRow(t.Context(), `SELECT fanout_run_id::text, run_id::text FROM agent_run_fanout_members LIMIT 1`).Scan(&parent, &member); err != nil {
		t.Fatal(err)
	}
	f.sql(t, `INSERT INTO agent_mission_work(mission_id, kind, endpoint_id, thread_id, call_id, app_id, app, depth, units, refs, issued_at, state, created_at)
		VALUES ($1, 'run', gen_random_uuid(), 'thread', 'call', gen_random_uuid(), 'app', 0, 1, ARRAY[$2::text], now(), 'started', now())`, f.mission, parent)
	f.sql(t, `UPDATE agent_missions SET budget_reached_at=now() WHERE id=$1`, f.mission)
	stops, err := outbound.NewPostgresMissionStops(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range []string{parent, member} {
		if code, err := stops.RunMissionStop(t.Context(), callbackAccount, run); err != nil || code != api.CodeAgentMissionBudgetReached {
			t.Errorf("run %s: %q %v", run, code, err)
		}
	}
}

// What the gateway recorded decides whether a stopped run costs an attempt,
// not the mission's state now.
func TestMissionStopSettlesByWhatWasRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		refusal, state, code, result string
		want                         string
		attempts                     int
	}{
		"exits 0 without a result":     {api.CodeAgentMissionBudgetReached, "succeeded", "", "", "ready", 0},
		"exits 0 with a result":        {api.CodeAgentMissionBudgetReached, "succeeded", "", `{"ok":true}`, "done", 0},
		"exits 0 with a bad result":    {api.CodeAgentMissionBudgetReached, "succeeded", "", `{"no":1}`, "ready", 0},
		"its own cap":                  {"", "failed", api.AgentOutcomeBudgetExhausted, "", "ready", 1},
		"only the tag's mission":       {"tagged_" + api.CodeAgentMissionBudgetReached, "failed", api.AgentOutcomeBudgetExhausted, "", "ready", 1},
		"out of memory after the stop": {api.CodeAgentMissionBudgetReached, "out_of_memory", "", "", "ready", 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newWorkerFixture(t)
			f.create(t, owner, api.AgentMissionTaskInput{Title: "Review", ResultSchema: json.RawMessage(`{"type":"object","required":["ok"]}`)})
			f.addWorker(t, api.AddAgentMissionParticipantRequest{})
			f.work(t)
			ids, _ := f.runs(t)
			if len(ids) != 1 {
				t.Fatalf("runs: %v", ids)
			}
			f.sql(t, `UPDATE agent_missions SET budget_reached_at=now() WHERE id=$1`, f.mission)
			f.sql(t, `INSERT INTO agent_run_ai_spend(run_id, account_id, refused_at, mission_refusal) VALUES ($1,$2,now(),nullif($3,''))`, ids[0], callbackAccount, tc.refusal)
			f.finish(t, ids[0], tc.state, tc.result)
			f.sql(t, `UPDATE agent_runs SET outcome_code=nullif($2,'') WHERE id=$1`, ids[0], tc.code)
			f.work(t)
			var d api.AgentMissionTaskDetail
			f.do(t, owner, "GET", "./tasks/1", nil, 200, &d)
			if d.State != tc.want || d.Attempts != tc.attempts {
				t.Fatalf("task is %s after %d attempts, want %s after %d", d.State, d.Attempts, tc.want, tc.attempts)
			}
		})
	}
}
