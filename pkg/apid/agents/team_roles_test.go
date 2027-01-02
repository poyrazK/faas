package agents_test

// ADR-20261229103500 §2, against migrated Postgres: a person invites agents
// that run elsewhere for a team's outside roles, and they work on every later
// mission of the team.
import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const outsideTeamYAML = `agents:
  - {name: writer, prompt: agents/writer.md, harness: {preset: codex}, timeout: 5m}
teams:
  - name: notes
    budget_usd: 5
    members: [{agent: writer}, {outside: tester}]
    tasks:
      - {key: write, agent: writer, brief: teams/write.md}
      - {key: test, agent: tester, brief: teams/check.md, reviews: write, rounds: 2, approve: {pointer: /ok, equals: true}}
`

func newRolesFixture(t *testing.T) *teamFixture {
	t.Helper()
	f := newTeamFixture(t)
	acct := state.Account{ID: callbackAccount, Plan: api.PlanPro}
	as := func(fn func(http.ResponseWriter, *http.Request, state.Account, state.Account, state.App)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			caller, _, _ := middleware.AccountFromContext(r)
			fn(w, r, acct, caller, f.app)
		}
	}
	f.mux.HandleFunc("GET /teams/{name}/roles", func(w http.ResponseWriter, r *http.Request) { f.h.ListTeamRoles(w, r, acct, f.app) })
	f.mux.HandleFunc("PUT /teams/{name}/roles/{role}", as(f.h.FillTeamRole))
	f.mux.HandleFunc("DELETE /teams/{name}/roles/{role}", as(f.h.OpenTeamRole))
	f.deploy(t, outsideTeamYAML)
	return f
}

func (f *teamFixture) fill(t *testing.T, as missionCaller, role string, in api.FillAgentTeamRoleRequest, want int) (out api.AgentTeamRole) {
	t.Helper()
	f.do(t, as, "PUT", "/teams/notes/roles/"+role, in, want, &out)
	return out
}

func (f *teamFixture) roles(t *testing.T) []api.AgentTeamRole {
	t.Helper()
	var out api.AgentTeamRoleList
	f.do(t, owner, "GET", "/teams/notes/roles", nil, 200, &out)
	return out.Items
}

func TestTeamOutsideRole(t *testing.T) {
	f := newRolesFixture(t)
	// An open role refuses the start and says what to run.
	if _, code := f.start(t, owner, "", api.StartAgentTeamRequest{}, 409); code != api.CodeAgentTeamRoleOpen {
		t.Fatal(code)
	}
	if r := f.roles(t); len(r) != 1 || r[0].Role != "tester" || r[0].Kind != "" || r[0].Usable {
		t.Fatalf("roles %+v", r)
	}
	if got := f.fill(t, owner, "tester", api.FillAgentTeamRoleRequest{KeyID: fixKeyID}, 200); got.Kind != "key" || got.Name != "Fix Bot" || !got.Usable {
		t.Fatalf("role %+v", got)
	}

	f.begin(t, owner)
	run := f.next(t, "writer")[0]
	f.end(t, run, `{"text":"draft"}`)
	f.next(t) // the check is not a hosted agent's
	f.wantStates(t, "done ready")

	// The invited key finds the mission by its team; another key doesn't.
	var list api.AgentMissionList
	f.do(t, fixer, "GET", "/m", nil, 200, &list)
	if len(list.Items) != 1 || list.Items[0].ID != f.mission || list.Items[0].Team == nil || list.Items[0].Team.Name != "notes" || list.Items[0].Team.App != "my-api" {
		t.Fatalf("missions %+v", list.Items)
	}
	f.do(t, idler, "GET", "./tasks", nil, 404, nil)
	hold := f.mustClaim(t, fixer, 2)
	if hold.Task.Assignee != "tester" {
		t.Fatalf("assignee %q", hold.Task.Assignee)
	}
	// Its rejection sends the work back to the hosted agent, which starts
	// untrusted because the text came from outside.
	f.change(t, fixer, 2, "complete", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Result: []byte(`{"ok":false,"why":"typo"}`)}, 200)
	f.wantStates(t, "ready waiting")
	run = f.next(t, "writer")[0]
	if !run.untrusted || !strings.Contains(run.prompt, "typo") {
		t.Fatalf("run %+v", run)
	}
	f.end(t, run, `{"text":"better"}`)
	f.work(t)
	hold = f.mustClaim(t, fixer, 2)
	f.change(t, fixer, 2, "complete", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Result: []byte(`{"ok":true}`)}, 200)
	if m := f.current(t); m.State != "finished" || !strings.Contains(string(m.Team.Result), "better") {
		t.Fatalf("mission %+v, team %+v", m, m.Team)
	}
}

func TestTeamRoleInvitations(t *testing.T) {
	f := newRolesFixture(t)
	key := api.FillAgentTeamRoleRequest{KeyID: fixKeyID}
	f.fill(t, fixer, "tester", key, 403)  // only a person invites
	f.fill(t, script, "tester", key, 403) // also not a key with every scope
	f.fill(t, owner, "writer", key, 400)  // a hosted member
	f.fill(t, owner, "tester", api.FillAgentTeamRoleRequest{}, 400)
	f.fill(t, owner, "tester", api.FillAgentTeamRoleRequest{KeyID: fixKeyID, Self: true}, 400)
	f.fill(t, owner, "tester", api.FillAgentTeamRoleRequest{KeyID: "a0000000-0000-4000-8000-0000000000ff"}, 400)
	f.fill(t, outside, "tester", api.FillAgentTeamRoleRequest{Self: true}, 400) // not in the organization
	f.fill(t, viewer, "tester", api.FillAgentTeamRoleRequest{Self: true}, 400)
	f.do(t, owner, "PUT", "/teams/absent/roles/tester", key, 404, nil)
	f.do(t, owner, "DELETE", "/teams/notes/roles/tester", nil, 404, nil)
	if r := f.roles(t); len(r) != 1 || r[0].Kind != "" {
		t.Fatalf("a refused invitation was kept: %+v", r)
	}

	// Joining with one's own login, in place of an earlier invitation.
	f.fill(t, owner, "tester", key, 200)
	if got := f.fill(t, dev, "tester", api.FillAgentTeamRoleRequest{Self: true}, 200); got.Kind != "profile" || got.Name != "Dana.Dev" {
		t.Fatalf("role %+v", got)
	}
	f.begin(t, owner)
	f.end(t, f.next(t, "writer")[0], `{"text":"draft"}`)
	f.work(t)
	f.do(t, fixer, "GET", "./tasks", nil, 404, nil)
	if hold := f.claim(t, dev, api.ClaimAgentMissionTaskRequest{As: "tester"}); hold == nil || hold.Task.Number != 2 {
		t.Fatalf("hold %+v", hold)
	}

	// An invitation stops working with the membership or the key.
	f.sql(t, `UPDATE org_memberships SET removed_at = now() WHERE org_id = $1 AND account_id = $2`, missionOrg, missionDev)
	if _, code := f.start(t, owner, "", api.StartAgentTeamRequest{}, 409); code != api.CodeAgentTeamRoleOpen {
		t.Fatal(code)
	}
	f.fill(t, owner, "tester", key, 200)
	f.sql(t, `UPDATE api_keys SET status = 'revoked' WHERE id = $1`, fixKeyID)
	if r := f.roles(t); len(r) != 1 || r[0].Usable || r[0].Kind != "key" {
		t.Fatalf("roles %+v", r)
	}
	if _, code := f.start(t, owner, "", api.StartAgentTeamRequest{}, 409); code != api.CodeAgentTeamRoleOpen {
		t.Fatal(code)
	}
	f.fill(t, owner, "tester", api.FillAgentTeamRoleRequest{KeyID: idleKeyID}, 200)
	f.do(t, idler, "DELETE", "/teams/notes/roles/tester", nil, 403, nil)
	f.do(t, owner, "DELETE", "/teams/notes/roles/tester", nil, 204, nil)
	f.start(t, owner, "", api.StartAgentTeamRequest{}, 409)
}

func TestTeamRoleOfTheStartingKey(t *testing.T) {
	f := newRolesFixture(t)
	two := strings.Replace(outsideTeamYAML, "{outside: tester}]", "{outside: tester}, {outside: second}]", 1) +
		"      - {key: more, agent: second, brief: teams/check.md, needs: [write, test]}\n    result: write\n"
	f.deploy(t, two)
	f.fill(t, owner, "tester", api.FillAgentTeamRoleRequest{KeyID: fixKeyID}, 200)
	f.fill(t, owner, "second", api.FillAgentTeamRoleRequest{KeyID: fixKeyID}, 400) // one agent, one role
	f.fill(t, owner, "second", api.FillAgentTeamRoleRequest{KeyID: idleKeyID}, 200)
	m := f.begin(t, fixer)
	if m.StartedBy != "tester" {
		t.Fatalf("started by %q", m.StartedBy)
	}
	var parts api.AgentMissionParticipantList
	f.do(t, owner, "GET", "./participants", nil, 200, &parts)
	if len(parts.Items) != 3 {
		t.Fatalf("participants %+v", parts.Items)
	}
	f.end(t, f.next(t, "writer")[0], `{"text":"draft"}`)
	f.work(t)
	f.mustClaim(t, fixer, 2)

	// A role the next release drops keeps its invitation, marked.
	f.deploy(t, outsideTeamYAML)
	if r := f.roles(t); len(r) != 2 || r[0].Undeclared || r[1].Role != "second" || !r[1].Undeclared {
		t.Fatalf("roles %+v", r)
	}
}

func TestTeamTriggerNeedsItsRoles(t *testing.T) {
	f := newRolesFixture(t)
	e := agentstore.TeamTrigger{Workflow: "gregale.team.notes.schedule", RunID: "b0000000-0000-4000-8000-000000000001", At: time.Now(), Overlap: api.AgentTeamOverlapSkip,
		AccountID: callbackAccount, OrgID: missionOrg, AppID: eventApp, App: "my-api", Team: "notes"}
	if _, err := f.store.TriggerTeam(t.Context(), e, time.Now()); err == nil || !strings.Contains(err.Error(), "gregale agent team invite notes --app my-api --role tester") {
		t.Fatal(err)
	}
	f.fill(t, owner, "tester", api.FillAgentTeamRoleRequest{KeyID: fixKeyID}, 200)
	if out, err := f.store.TriggerTeam(t.Context(), e, time.Now()); err != nil || out.MissionID == "" {
		t.Fatalf("%+v, %v", out, err)
	}
}

func TestTeamOutsideTaskNotice(t *testing.T) {
	f := newRolesFixture(t)
	f.fill(t, owner, "tester", api.FillAgentTeamRoleRequest{KeyID: fixKeyID}, 200)
	f.begin(t, owner)
	f.end(t, f.next(t, "writer")[0], `{"text":"draft"}`)
	f.work(t)
	f.wantStates(t, "done ready")
	now := time.Now()
	due := func(after time.Duration) []agentstore.MissionTeamNotice {
		t.Helper()
		if err := f.store.QueueMissionTeamNotices(t.Context(), "https://x/?m=", now.Add(after)); err != nil {
			t.Fatal(err)
		}
		out, err := f.store.ClaimMissionTeamNotices(t.Context(), 10, time.Second, now.Add(after))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if n := due(50 * time.Minute); len(n) != 0 {
		t.Fatalf("too early: %+v", n)
	}
	n := due(61 * time.Minute)
	if len(n) != 1 || n[0].Reason != agentstore.TeamNoticeWaiting || n[0].Task != 2 || !n[0].Waiting {
		t.Fatalf("notices %+v", n)
	}
	f.mustClaim(t, fixer, 2)
	if n := due(62 * time.Minute); len(n) != 1 || n[0].Waiting { // taken meanwhile
		t.Fatalf("notices %+v", n)
	}
}
