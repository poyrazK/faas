package journeys

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// Inventory row 167: hosted agent missions (ADR-20261218143724). The journey
// deploys agent-team-node twice, as a lead and as its reviewer, and sends the
// lead one task. The lead starts a mission, its worker pool runs one job per
// item, the reviewer app takes a handoff, and the mission finishes.
//
// A second mission checks the budget. The journey is that mission's root
// thread: it calls Gregale's tools with an API key on the lead's endpoint and
// reads the answers from the lead's thread view, because the starter records
// results of calls it did not make. Two sandboxes spend the mission's budget
// of one cent, the next job waits, a raise lets it run, and a cancel stops
// what is left.

const (
	agentTeamTemplate = "agent-team-node"
	agentTeamQueue    = "jobs"
	// agentTeamWait bounds the whole team's task: several slices in two apps,
	// each at worst a cold wake.
	agentTeamWait = 12 * time.Minute
	// Two 2,048 MB sandboxes spend one cent in about three minutes, and the
	// spend is recorded about every 30 seconds.
	agentTeamBudgetWait = 8 * time.Minute
	agentTeamSandboxMB  = 2048
	agentTeamSandboxes  = 2
)

type agentTeamJourney struct {
	tg             *target
	region, db     string
	lead, reviewer string
	base           string
	key, readToken string
	endpoint       string
	task           string // the lead's thread
	root           string // the budget mission's thread, which the journey plays
	callbackURL    string
	taskMission    string
	budgetMission  string
	sandboxes      int // open sandboxes of the budget mission
}

// TestAgentTeam is the multi-agent mission journey (row 167).
func TestAgentTeam(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentTeamJourney{tg: tg, db: tg.slug("team-db"), task: tg.slug("team-task"), root: tg.slug("team-budget"), readToken: randomHex(t, 24)}
	j.available(t)
	j.lead, j.reviewer = tg.app(t, "team-lead"), tg.app(t, "team-review")
	// Registered after the apps, so it runs first: an attached database
	// cannot be deleted. It removes both apps' bindings.
	t.Cleanup(func() { j.postgres(j.lead).purge(t, j.db) })
	s := newStory(t)
	s.step("create_database", func(t *testing.T) {
		tg.ok(t, time.Minute, "postgres", "create", j.db, "--region", j.region)
		j.postgres(j.lead).waitReady(t, j.db)
	})
	s.step("deploy_team", j.deploy)
	s.step("inboxes_declared", j.inboxesDeclared)
	s.step("attach_store", j.attachStore)
	s.step("reviewer_in_directory", j.reviewerInDirectory)
	s.step("team_answers", j.teamAnswers)
	s.step("mission_finished", j.missionFinished)
	s.check("mission_timeline", j.missionTimeline)
	s.step("start_budget_mission", j.startBudgetMission)
	// Cancelled again if a step fails, so no sandbox runs on.
	t.Cleanup(j.stopBudgetMission)
	s.step("budget_reached", j.budgetReached)
	s.step("job_waits_for_budget", j.jobWaits)
	s.step("raise_runs_the_job", j.raiseRunsTheJob)
	s.step("cancel_stops_the_mission", j.cancelStops)
	s.check("cancelled_mission_admits_no_work", j.admitsNoWork)
}

func (j *agentTeamJourney) postgres(app string) *postgresJourney {
	return &postgresJourney{tg: j.tg, app: app, region: j.region, bindings: map[string]string{}}
}

// available skips unless the account may use agents and realtime, managed
// Postgres is open, and the missions and directory flags are on: their owner
// routes answer 404 while they are off.
func (j *agentTeamJourney) available(t *testing.T) {
	agents := &agentJourney{tg: j.tg, pg: &postgresJourney{tg: j.tg}}
	agents.available(t)
	j.region, j.key = agents.pg.region, agents.key
	read := j.tg.scopedKey(t, "team-read", "apps:read")
	for _, path := range []string{"/v1/agent-missions", "/v1/agent-directory"} {
		r := j.tg.apiCall(http.MethodGet, path, nil, read)
		switch r.status {
		case http.StatusOK:
		case http.StatusNotFound:
			t.Skipf("%s is not on for this account", path)
		default:
			t.Fatalf("GET %s: %s", path, r)
		}
	}
}

func (j *agentTeamJourney) deploy(t *testing.T) {
	receipt := j.tg.deploy(t, j.lead, "--template", agentTeamTemplate, "--no-require-authn")
	if j.base = strings.TrimRight(str(receipt, "app_url"), "/"); j.base == "" {
		j.base = j.tg.appURL(j.lead)
	}
	j.tg.deploy(t, j.reviewer, "--template", agentTeamTemplate, "--no-require-authn")
}

// inboxesDeclared finds the endpoints the template's gregale.yaml declared.
func (j *agentTeamJourney) inboxesDeclared(t *testing.T) {
	for _, app := range []string{j.lead, j.reviewer} {
		var endpoints []map[string]any
		if err := json.Unmarshal(j.tg.ok(t, time.Minute, "realtime", "list", app).stdout, &endpoints); err != nil {
			t.Fatalf("realtime list: %v", err)
		}
		ids := map[string]string{}
		for _, e := range endpoints {
			ids[str(e, "slug")] = str(e, "id")
		}
		if ids["handoffs"] == "" || ids["worker-jobs"] == "" {
			t.Fatalf("%s declared no handoffs or worker-jobs endpoint: %v", app, endpoints)
		}
		if app == j.lead {
			j.endpoint = ids["handoffs"]
		}
	}
}

func (j *agentTeamJourney) attachStore(t *testing.T) {
	for _, app := range []string{j.lead, j.reviewer} {
		env := []string{"env", "set", "--app", app, "AGENT_READ_TOKEN=" + j.readToken, "GREGALE_API_URL=" + j.tg.api}
		if app == j.lead {
			// Other journeys may have a reviewer in this account.
			env = append(env, "REVIEW_AGENT="+j.reviewer)
		}
		j.tg.ok(t, 5*time.Minute, env...)
		j.postgres(app).attach(t, j.db, "DATABASE_URL")
	}
}

func (j *agentTeamJourney) reviewerInDirectory(t *testing.T) {
	eventually(t, "the reviewer's card", time.Minute, 5*time.Second, func() (bool, string) {
		res := j.tg.run(t, time.Minute, "agent", "directory", "get", j.reviewer)
		if res.exit != 0 {
			return false, res.problem()
		}
		doc := object(t, res.stdout)
		skills, _ := field(doc, "card.skills").([]any)
		return str(doc, "app") == j.reviewer && slices.ContainsFunc(skills, func(s any) bool { return str(s, "id") == "review" }), compact(doc)
	})
}

// messages reads one of the lead app's threads.
func (j *agentTeamJourney) messages(t *testing.T, thread string) []any {
	return threadMessages((&agentJourney{base: j.base, readToken: j.readToken}).threadView(t, thread))
}

// teamAnswers sends the task as the seller's backend does and waits for the
// lead's last message.
func (j *agentTeamJourney) teamAnswers(t *testing.T) {
	data, _ := json.Marshal(map[string]any{"text": "Count words", "items": []string{"one two", "three four five"}, "budget_cents": 100})
	res := j.tg.apiCall(http.MethodPost, "/v1/apps/"+j.lead+"/realtime/endpoints/"+j.endpoint+"/channels/agent-inbox/publish",
		map[string]any{"data": string(data),
			"metadata": map[string]string{"thread_id": j.task, "message_id": "task-1", "kind": "user"}}, j.key)
	if res.status/100 != 2 {
		t.Fatalf("publish: %s", res)
	}
	var final map[string]any
	eventually(t, "the team's answer", agentTeamWait, 5*time.Second, func() (bool, string) {
		messages := j.messages(t, j.task)
		for _, m := range messages {
			if str(m, "content.final") == "true" {
				final, _ = field(m, "content").(map[string]any)
				return true, ""
			}
		}
		return false, compact(messages)
	})
	if got, want := str(final, "text"), "Count words: 2 findings, approved"; got != want {
		t.Fatalf("the team answered %q, want %q: %s", got, want, compact(final))
	}
	if j.taskMission = str(final, "result.mission_id"); j.taskMission == "" {
		t.Fatalf("the answer names no mission: %s", compact(final))
	}
}

func (j *agentTeamJourney) mission(t *testing.T, id string) map[string]any {
	t.Helper()
	return object(t, j.tg.ok(t, time.Minute, "agent", "mission", "get", id).stdout)
}

func (j *agentTeamJourney) missionFinished(t *testing.T) {
	m := j.mission(t, j.taskMission)
	if str(m, "state") != "finished" || str(m, "root_app") != j.lead || num(m, "jobs") != 2 || num(m, "handoffs") != 1 {
		t.Fatalf("mission = %s, want finished, rooted at %s, with 2 jobs and 1 handoff", compact(m), j.lead)
	}
}

// eventKinds counts the mission's timeline by kind.
func (j *agentTeamJourney) eventKinds(t *testing.T, id string) map[string]int {
	t.Helper()
	doc := object(t, j.tg.ok(t, time.Minute, "agent", "mission", "events", id).stdout)
	events, _ := field(doc, "events").([]any)
	kinds := map[string]int{}
	for _, e := range events {
		kinds[str(e, "kind")]++
	}
	return kinds
}

func (j *agentTeamJourney) missionTimeline(t *testing.T) {
	kinds := j.eventKinds(t, j.taskMission)
	for kind, want := range map[string]int{"started": 1, "job_claimed": 2, "handoff_offered": 1, "handoff_accepted": 1, "handoff_completed": 1, "finished": 1} {
		if kinds[kind] != want {
			t.Errorf("%d %s events, want %d: %v", kinds[kind], kind, want, kinds)
		}
	}
}

// invoke calls one of Gregale's tools as the budget mission's root thread.
func (j *agentTeamJourney) invoke(t *testing.T, id, tool string, args map[string]any) {
	t.Helper()
	r := j.tg.apiCall(http.MethodPost, "/v1/agent-tools/invoke", map[string]any{"operation": tool, "group_id": j.root,
		"id": id, "call_id": id, "arguments": args, "callback_url": j.callbackURL}, j.key)
	if r.status/100 != 2 {
		t.Fatalf("invoke %s: %s", tool, r)
	}
}

// answer returns the text that answered call id, once it is there.
func (j *agentTeamJourney) answer(t *testing.T, id string) (text string, seen []any) {
	seen = j.messages(t, j.root)
	for _, m := range seen {
		if str(m, "content.type") == "tool_result" && str(m, "content.id") == id {
			return str(m, "content.text"), seen
		}
	}
	return "", seen
}

func (j *agentTeamJourney) waitAnswer(t *testing.T, id string) (text string) {
	t.Helper()
	eventually(t, "the answer to "+id, agentThreadWait, 5*time.Second, func() (bool, string) {
		var seen []any
		text, seen = j.answer(t, id)
		return text != "", compact(seen)
	})
	return text
}

func (j *agentTeamJourney) startBudgetMission(t *testing.T) {
	r := j.tg.apiCall(http.MethodPost, "/v1/agent-callbacks",
		map[string]any{"endpoint_id": j.endpoint, "thread_id": j.root, "kinds": []string{"tool_result"}}, j.key)
	if r.status/100 != 2 {
		t.Fatalf("issue a callback: %s", r)
	}
	if j.callbackURL = str(jsonBody(t, r), "url"); j.callbackURL == "" {
		t.Fatal("the callback has no URL")
	}
	j.invoke(t, "start", "gregale_start_mission", map[string]any{"title": "Budget check", "budget_cents": 1, "expires_in": "1h"})
	text := j.waitAnswer(t, "start")
	var started map[string]any
	if err := json.Unmarshal([]byte(text), &started); err != nil || str(started, "mission_id") == "" {
		t.Fatalf("gregale_start_mission answered %q", text)
	}
	j.budgetMission = str(started, "mission_id")
}

// budgetReached opens two sandboxes, whose memory time counts against the
// mission, and keeps them busy until one cent is spent.
func (j *agentTeamJourney) budgetReached(t *testing.T) {
	names := []string{"first", "second"}[:agentTeamSandboxes]
	for _, name := range names {
		j.invoke(t, "open-"+name, "gregale_sandbox", map[string]any{"action": "open", "ram_mb": agentTeamSandboxMB, "lifetime_s": 1200})
	}
	for _, name := range names {
		text := j.waitAnswer(t, "open-"+name)
		var opened map[string]any
		if json.Unmarshal([]byte(text), &opened) != nil || str(opened, "session_id") == "" {
			// Sandbox sessions have their own switch and limits.
			t.Skipf("gregale_sandbox is not available to this account: %s", text)
		}
		j.sandboxes++
		// Its result is not read: the mission's cancel ends the session.
		j.invoke(t, "busy-"+name, "gregale_sandbox", map[string]any{"action": "exec", "session_id": str(opened, "session_id"),
			"argv": []string{"sleep", "580"}, "timeout_s": 600})
	}
	eventually(t, "the budget reached", agentTeamBudgetWait, 10*time.Second, func() (bool, string) {
		m := j.mission(t, j.budgetMission)
		return str(m, "budget_reached") == "true", compact(m)
	})
}

// needsSpend skips a step that needs a reached budget when the account could
// not open the sandboxes that spend it.
func (j *agentTeamJourney) needsSpend(t *testing.T) {
	if j.sandboxes < agentTeamSandboxes {
		t.Skip("no sandboxes to spend the mission's budget")
	}
}

// jobWaits checks that new work gets no answer while the budget is spent.
func (j *agentTeamJourney) jobWaits(t *testing.T) {
	j.needsSpend(t)
	j.invoke(t, "job", "gregale_enqueue", map[string]any{"queue": agentTeamQueue, "payload": map[string]string{"item": "waits for a raise"}})
	eventually(t, "the job waiting", time.Minute, 5*time.Second, func() (bool, string) {
		m := j.mission(t, j.budgetMission)
		return num(m, "waiting_calls") == 1 && num(m, "jobs") == float64(j.sandboxes), compact(m)
	})
	if text, _ := j.answer(t, "job"); text != "" {
		t.Fatalf("the waiting job was answered %q", text)
	}
}

func (j *agentTeamJourney) raiseRunsTheJob(t *testing.T) {
	j.needsSpend(t)
	j.tg.ok(t, time.Minute, "agent", "mission", "budget", j.budgetMission, "--set", "5")
	text := j.waitAnswer(t, "job")
	var queued map[string]any
	if json.Unmarshal([]byte(text), &queued) != nil || str(queued, "message_id") == "" {
		t.Fatalf("after the raise gregale_enqueue answered %q", text)
	}
	m := j.mission(t, j.budgetMission)
	// A mission's jobs include its sandbox sessions.
	if num(m, "jobs") != float64(j.sandboxes+1) || num(m, "waiting_calls") != 0 || num(m, "budget_cents") != 500 {
		t.Fatalf("mission after the raise = %s, want one more job, no waiting call and 500 cents", compact(m))
	}
	kinds := j.eventKinds(t, j.budgetMission)
	if kinds["budget_reached"] != 1 || kinds["budget_raised"] != 1 {
		t.Fatalf("timeline = %v, want one budget_reached and one budget_raised", kinds)
	}
}

// cancelStops cancels the mission and waits until its open work stopped.
func (j *agentTeamJourney) cancelStops(t *testing.T) {
	j.tg.ok(t, time.Minute, "agent", "mission", "cancel", j.budgetMission)
	if m := j.mission(t, j.budgetMission); str(m, "state") != "cancelled" {
		t.Fatalf("mission = %s, want cancelled", compact(m))
	}
	eventually(t, "the mission's work cancelled", 2*time.Minute, 5*time.Second, func() (bool, string) {
		kinds := j.eventKinds(t, j.budgetMission)
		return kinds["cancelled"] == 1 && kinds["work_cancelled"] >= j.sandboxes, compact(kinds)
	})
}

func (j *agentTeamJourney) admitsNoWork(t *testing.T) {
	j.invoke(t, "late", "gregale_enqueue", map[string]any{"queue": agentTeamQueue, "payload": map[string]string{"item": "too late"}})
	if text := j.waitAnswer(t, "late"); !strings.Contains(text, "mission_closed") {
		t.Fatalf("a job after the cancel answered %q, want mission_closed", text)
	}
}

func (j *agentTeamJourney) stopBudgetMission() {
	if j.budgetMission != "" {
		j.tg.apiCall(http.MethodPost, "/v1/agent-missions/"+j.budgetMission+"/cancel", nil, j.key)
	}
}
