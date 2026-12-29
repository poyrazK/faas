package agents_test

// ADR-20261229103500, against migrated Postgres: a team of an app's
// gregale.yaml starts a mission, its planner adds tasks, its check sends work
// back, and the mission finishes on its own.
import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const teamYAML = `agents:
  - {name: lead, prompt: agents/lead.md, harness: {preset: codex}, timeout: 5m, deliver: [{type: email}]}
  - {name: writer, description: Writes one section, prompt: agents/writer.md, harness: {preset: codex}, timeout: 5m}
teams:
  - name: notes
    budget_usd: 5
    members:
      - {agent: lead}
      - {agent: writer, max: 2}
      - {agent: reviewer, shared: true}
    tasks:
      - {key: plan, agent: lead, brief: teams/plan.md, plan: {agents: [writer], max_tasks: 2}}
      - {key: write, agent: writer, brief: teams/write.md, needs: [plan.tasks]}
      - {key: check, agent: reviewer, brief: teams/check.md, reviews: write, rounds: 1, approve: {pointer: /approved, equals: true}}
`

type teamFixture struct {
	*taskFixture
	app state.App
}

func newTeamFixture(t *testing.T) *teamFixture {
	t.Helper()
	f := &teamFixture{taskFixture: newWorkerFixture(t), app: state.App{ID: eventApp, AccountID: callbackAccount, OrgID: missionOrg, Slug: "my-api"}}
	f.mux.HandleFunc("GET /teams", func(w http.ResponseWriter, r *http.Request) {
		f.h.ListTeams(w, r, state.Account{ID: callbackAccount, Plan: api.PlanPro}, f.app)
	})
	f.mux.HandleFunc("POST /teams/{name}", func(w http.ResponseWriter, r *http.Request) {
		caller, _, _ := middleware.AccountFromContext(r)
		f.h.StartTeam(w, r, state.Account{ID: callbackAccount, Plan: api.PlanPro}, caller, f.app)
	})
	return f
}

// deploy releases the manifest for the fixture's app.
func (f *teamFixture) deploy(t *testing.T, yaml string) (teams string) {
	t.Helper()
	m := manifestWithPrompt(t, yaml)
	acct := state.Account{ID: callbackAccount, Plan: api.PlanPro}
	agents, prob := f.h.ResolveDeployment(t.Context(), acct, agentstore.DeployTarget{AppID: eventApp, Scope: "default"}, m)
	if prob != nil {
		t.Fatal(prob)
	}
	pins, prob := f.h.ResolveTeams(t.Context(), acct, eventApp, m)
	if prob != nil {
		t.Fatal(prob)
	}
	f.sql(t, `UPDATE deployments SET status='superseded', traffic_percent=0 WHERE app_id=$1 AND status='live'`, eventApp)
	f.sql(t, `INSERT INTO deployments(app_id, status, rootfs_key, image_digest, traffic_percent, rollout_state, agents, agent_teams, created_at)
	 VALUES ($1,'live','k','sha256:test',100,'complete',$2::jsonb,$3::jsonb,clock_timestamp())`, eventApp, string(agents), string(pins))
	return string(pins)
}

func (f *teamFixture) start(t *testing.T, as missionCaller, key string, in api.StartAgentTeamRequest, want int) (api.AgentMission, string) {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/teams/notes", strings.NewReader(string(raw)))
	r = r.WithContext(middleware.WithPrincipal(r.Context(), state.Account{ID: as.account, Plan: api.PlanPro}, as.key, nil))
	r.Header.Set("Idempotency-Key", key)
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	var m api.AgentMission
	if w.Code != want {
		t.Fatalf("start: %d, want %d: %s", w.Code, want, w.Body)
	}
	if want >= 400 {
		return m, problemCode(t, w)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m, ""
}

// begin starts the team and makes its mission the fixture's own.
func (f *teamFixture) begin(t *testing.T, as missionCaller) api.AgentMission {
	t.Helper()
	m, _ := f.start(t, as, "", api.StartAgentTeamRequest{Inputs: json.RawMessage(`{"tag":"v2"}`)}, 200)
	f.mission = m.ID
	return m
}

func (f *teamFixture) wantStates(t *testing.T, want string) {
	t.Helper()
	if got := f.states(t); got != want {
		t.Fatalf("tasks %q, want %q", got, want)
	}
}

type teamRun struct {
	id, agent, prompt string
	version           int
	untrusted         bool
	deliveries        string
}

// next runs the loop and returns the runs that wait to start.
func (f *teamFixture) next(t *testing.T, want ...string) []teamRun {
	t.Helper()
	f.work(t)
	rows, err := f.pool.Query(t.Context(), `SELECT r.id::text, a.name, r.agent_version, r.input_untrusted,
	  (SELECT count(*) FROM agent_deliveries d WHERE d.run_id = r.id)::text, coalesce(r.prompt, '')
	 FROM agent_runs r JOIN agents a ON a.id = r.agent_id WHERE r.state = 'queued' ORDER BY r.queued_at, r.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []teamRun
	var names []string
	for rows.Next() {
		var r teamRun
		if err := rows.Scan(&r.id, &r.agent, &r.version, &r.untrusted, &r.deliveries, &r.prompt); err != nil {
			t.Fatal(err)
		}
		out, names = append(out, r), append(names, r.agent)
	}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Fatalf("runs of %v, want %v; tasks %s", names, want, f.states(t))
	}
	return out
}

// end finishes a run and lets the loop read its result.
func (f *teamFixture) end(t *testing.T, r teamRun, result string) {
	t.Helper()
	f.finish(t, r.id, "succeeded", result)
}

func (f *teamFixture) task(t *testing.T, number string) (d api.AgentMissionTaskDetail) {
	t.Helper()
	f.do(t, owner, "GET", "./tasks/"+number, nil, 200, &d)
	return d
}

func (f *teamFixture) current(t *testing.T) (m api.AgentMission) {
	t.Helper()
	f.do(t, owner, "GET", "/m/"+f.mission, nil, 200, &m)
	return m
}

func TestTeamMission(t *testing.T) {
	f := newTeamFixture(t)
	f.start(t, owner, "", api.StartAgentTeamRequest{}, 404)
	if pins := f.deploy(t, teamYAML); pins != `{"notes":1}` {
		t.Fatal(pins)
	}
	var list api.AgentTeamList
	f.do(t, owner, "GET", "/teams", nil, 200, &list)
	if len(list.Items) != 1 || list.Items[0].Name != "notes" || list.Items[0].Version != 1 || list.Items[0].Definition.Result != "write" {
		t.Fatalf("teams: %+v", list)
	}

	m := f.begin(t, owner)
	if m.Title != "notes" || m.BudgetCents != 500 || m.Team == nil || m.Team.Name != "notes" || m.Team.App != "my-api" || m.Team.ResultTask != 2 || m.StartedBy == "" {
		t.Fatalf("mission: %+v %+v", m, m.Team)
	}
	f.wantStates(t, "ready waiting waiting")

	// A newer release and version leave this mission on the ones it started with.
	f.deploy(t, strings.Replace(strings.Replace(teamYAML, "timeout: 5m, deliver", "timeout: 6m, deliver", 1), "budget_usd: 5", "budget_usd: 6", 1))
	if _, _, err := f.store.AddVersion(t.Context(), callbackAccount, reviewer, agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "codex"}, PromptTemplate: "Newer.", TimeoutSec: 300}, 100); err != nil {
		t.Fatal(err)
	}

	lead := f.next(t, "lead")[0]
	for _, want := range []string{`"max_tasks":1`, `"max_tasks":2`, `"tag":"v2"`, "Writes one section"} {
		if want == `"max_tasks":1` == strings.Contains(lead.prompt, want) {
			t.Fatalf("prompt and %s: %s", want, lead.prompt)
		}
	}
	if lead.version != 1 || lead.untrusted || lead.deliveries != "0" {
		t.Fatalf("lead's run: %+v", lead)
	}
	// A plan that can't be used is tried again with the reason.
	f.end(t, lead, `{"tasks":[{"key":"a","title":"A","brief":"Write A","agent":"lead"}]}`)
	lead = f.next(t, "lead")[0]
	if !strings.Contains(lead.prompt, "agent must be one of writer") {
		t.Fatalf("second prompt: %s", lead.prompt)
	}
	f.end(t, lead, `{"tasks":[{"key":"a","title":"A","brief":"Write A","agent":"writer"},{"key":"b","title":"B","brief":"Write B","agent":"writer","needs":["a"]}]}`)
	first := f.next(t, "writer")[0]
	f.wantStates(t, "done waiting waiting claimed waiting")
	if d := f.task(t, "4"); d.AddedBy != 1 || d.Title != "A" || d.Assignee != "writer" {
		t.Fatalf("planned task: %+v", d)
	}
	f.end(t, first, `{"text":"section A"}`)
	f.end(t, f.next(t, "writer")[0], `{"text":"section B"}`)

	// The task that needed the plan's tasks starts once both are done.
	write := f.next(t, "writer")[0]
	if !strings.Contains(write.prompt, "section A") || !strings.Contains(write.prompt, "section B") {
		t.Fatalf("write's prompt: %s", write.prompt)
	}
	f.end(t, write, `{"text":"draft"}`)
	check := f.next(t, "reviewer")[0]
	if check.version != 1 || !strings.Contains(check.prompt, "/approved") || !strings.Contains(check.prompt, "draft") {
		t.Fatalf("check: %+v", check)
	}

	// The first check sends the work back; its rounds are then used up, and a
	// person decides.
	f.end(t, check, `{"approved":false,"why":"too short"}`)
	write = f.next(t, "writer")[0]
	f.wantStates(t, "done claimed waiting done done")
	if !strings.Contains(write.prompt, "too short") {
		t.Fatalf("sent back without the reason: %s", write.prompt)
	}
	f.end(t, write, `{"text":"longer"}`)
	f.end(t, f.next(t, "reviewer")[0], `{"approved":false,"why":"still short"}`)
	f.next(t)
	f.wantStates(t, "done done blocked done done")
	// The program that started a team must not buy itself more rounds.
	f.sql(t, `UPDATE agent_mission_participants SET kind='key', key_principal=$2 WHERE mission_id=$1 AND account_id=$3 AND kind='person'`, f.mission, script.key.RunsPrincipalID, callbackAccount)
	f.change(t, script, 3, "answer", api.ChangeAgentMissionTaskRequest{Text: "try again"}, 403)
	f.change(t, owner, 3, "answer", api.ChangeAgentMissionTaskRequest{Text: "add a summary"}, 200)
	write = f.next(t, "writer")[0]
	if !strings.Contains(write.prompt, "add a summary") {
		t.Fatalf("sent back without the answer: %s", write.prompt)
	}
	f.end(t, write, `{"text":"with summary"}`)
	f.end(t, f.next(t, "reviewer")[0], `{"approved":false,"why":"meh"}`)
	f.next(t)
	f.wantStates(t, "done done blocked done done")
	if s := f.current(t).State; s != "open" {
		t.Fatal(s)
	}
	f.change(t, owner, 2, "accept", api.ChangeAgentMissionTaskRequest{}, 409)
	f.change(t, owner, 3, "accept", api.ChangeAgentMissionTaskRequest{}, 200)
	f.wantStates(t, "done done done done done")
	if m := f.current(t); m.State != "finished" || !strings.Contains(string(m.Team.Result), "with summary") {
		t.Fatalf("mission: %+v %+v", m, m.Team)
	}
}

func TestTeamStart(t *testing.T) {
	f := newTeamFixture(t)
	f.deploy(t, teamYAML)
	in := api.StartAgentTeamRequest{Title: "v2", BudgetCents: 100, Inputs: json.RawMessage(`{"tag": "v2"}`)}
	m, _ := f.start(t, owner, "k1", in, 200)
	if m.Title != "v2" || m.BudgetCents != 100 {
		t.Fatalf("mission: %+v", m)
	}
	in.Inputs = json.RawMessage(`{"tag":"v2"}`)
	if again, _ := f.start(t, owner, "k1", in, 200); again.ID != m.ID {
		t.Fatal("the same key started another mission")
	}
	if other, _ := f.start(t, owner, "k2", in, 200); other.ID == m.ID {
		t.Fatal("another key started nothing")
	}
	for name, tc := range map[string]struct {
		as   missionCaller
		key  string
		in   api.StartAgentTeamRequest
		want int
	}{
		"key with other inputs": {owner, "k1", api.StartAgentTeamRequest{Title: "v2", Inputs: json.RawMessage(`{"tag":"v3"}`)}, 409},
		"more than the budget":  {owner, "", api.StartAgentTeamRequest{BudgetCents: 501}, 400},
		"inputs not an object":  {owner, "", api.StartAgentTeamRequest{Inputs: json.RawMessage(`[1]`)}, 400},
		"long key":              {owner, strings.Repeat("k", api.AgentTeamKeyMaxLen+1), api.StartAgentTeamRequest{}, 400},
	} {
		t.Run(name, func(t *testing.T) { f.start(t, tc.as, tc.key, tc.in, tc.want) })
	}
	// A program's start is text nobody vouched for.
	f.sql(t, `UPDATE agent_missions SET state='cancelled', finished_at=now()`)
	f.begin(t, script)
	for _, r := range f.next(t, "lead") {
		if !r.untrusted {
			t.Fatal("a key's start gave a trusted run")
		}
	}
	// Without its shared agent the team can't be deployed or started.
	f.sql(t, `UPDATE agents SET state = 'deleted', deleted_at = now() WHERE name = $1`, reviewer)
	if _, code := f.start(t, owner, "", api.StartAgentTeamRequest{}, 409); code != api.CodeAgentTeamNotReleased {
		t.Fatal(code)
	}
	parsed, err := gregalemanifest.ParseBytes([]byte(teamYAML))
	if err != nil {
		t.Fatal(err)
	}
	if err := parsed.ResolveAgents(func(string, int) ([]byte, error) { return []byte("x"), nil }); err != nil {
		t.Fatal(err)
	}
	if _, prob := f.h.ResolveTeams(t.Context(), state.Account{ID: callbackAccount, Plan: api.PlanPro}, eventApp, parsed); prob == nil || prob.Status != 422 || !strings.Contains(prob.Detail, "reviewer") {
		t.Fatalf("deployed without its agent: %+v", prob)
	}
}

// Work whose reader sees untrusted text runs with untrusted input.
func TestTeamTaint(t *testing.T) {
	f := newTeamFixture(t)
	f.deploy(t, teamYAML)
	f.begin(t, owner)
	lead := f.next(t, "lead")[0]
	f.sql(t, `UPDATE agent_runs SET input_untrusted=true WHERE id=$1`, lead.id)
	f.end(t, lead, `{"tasks":[{"key":"a","title":"A","brief":"b","agent":"writer"}]}`)
	if r := f.next(t, "writer")[0]; !r.untrusted {
		t.Fatal("a tainted planner's task gave a trusted run")
	}
}

func TestTeamNotices(t *testing.T) {
	f := newTeamFixture(t)
	f.deploy(t, teamYAML)
	f.h.MissionPageBase = "https://x/?agent_mission="
	f.begin(t, owner)
	due := func(want int) []agentstore.MissionTeamNotice {
		t.Helper()
		now := time.Now().Add(time.Minute)
		for range 2 {
			if err := f.store.QueueMissionTeamNotices(t.Context(), f.h.MissionPageBase, now); err != nil {
				t.Fatal(err)
			}
		}
		got, err := f.store.ClaimMissionTeamNotices(t.Context(), 10, time.Minute, now)
		if err != nil || len(got) != want {
			t.Fatalf("notices %+v, want %d: %v", got, want, err)
		}
		return got
	}
	due(0)
	f.end(t, f.next(t, "lead")[0], `{"needs_input":"Which tag?"}`)
	f.next(t)
	n := due(1)[0]
	if n.Reason != agentstore.TeamNoticeQuestion || n.Task != 1 || !n.Waiting || n.Team != "notes" || n.OrgID != missionOrg || n.ReviewURL != f.h.MissionPageBase+f.mission {
		t.Fatalf("notice: %+v", n)
	}
	if err := f.store.FinishMissionTeamNotice(t.Context(), n, agentstore.MissionNoticeSent, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	due(0)
	f.change(t, owner, 1, "cancel", api.ChangeAgentMissionTaskRequest{}, 200)
	n = due(1)[0]
	if n.Reason != agentstore.TeamNoticeStuck || !n.Waiting {
		t.Fatalf("notice: %+v", n)
	}
	if err := f.store.RetryMissionTeamNotice(t.Context(), n, "down", time.Now(), 5); err != nil {
		t.Fatal(err)
	}
	f.do(t, owner, "POST", "./cancel", nil, 200, nil)
	if n = due(1)[0]; n.Waiting || n.Attempts != 1 {
		t.Fatalf("notice of a cancelled mission: %+v", n)
	}
}
