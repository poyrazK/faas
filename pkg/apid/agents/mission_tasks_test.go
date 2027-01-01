package agents_test

// ADR-20261225073835 slice 1, against migrated Postgres: missions started
// from the API, who may read and work on them, task claims, leases,
// dependencies, contracts, questions, reported cost and the feed.
import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	missionOrg    = "a0000000-0000-4000-8000-000000000001"
	missionDev    = "a0000000-0000-4000-8000-000000000002"
	missionViewer = "a0000000-0000-4000-8000-000000000003"
	missionOut    = "a0000000-0000-4000-8000-000000000004"
	fixKeyID      = "a0000000-0000-4000-8000-000000000005"
	fixPrincipal  = "a0000000-0000-4000-8000-000000000006"
	idleKeyID     = "a0000000-0000-4000-8000-000000000007"
	idlePrincipal = "a0000000-0000-4000-8000-000000000008"
)

// taskFixture calls the mission task routes as different people and keys.
type taskFixture struct {
	*eventFixture
	mux     *http.ServeMux
	mission string
}

type missionCaller struct {
	account string
	key     *state.APIKey
}

var (
	owner   = missionCaller{account: callbackAccount}
	dev     = missionCaller{account: missionDev}
	viewer  = missionCaller{account: missionViewer}
	outside = missionCaller{account: missionOut}
	fixer   = missionCaller{callbackAccount, &state.APIKey{ID: fixKeyID, Label: "Fix Bot", RunsPrincipalID: fixPrincipal, Scopes: []string{"agent", "deploy:write"}}}
	idler   = missionCaller{callbackAccount, &state.APIKey{ID: idleKeyID, Label: "idle", RunsPrincipalID: idlePrincipal, Scopes: []string{"agent", "deploy:write"}}}
	script  = missionCaller{callbackAccount, &state.APIKey{Label: "ci", RunsPrincipalID: "a0000000-0000-4000-8000-000000000009", Scopes: []string{"admin"}}}
)

func newTaskFixture(t *testing.T) *taskFixture {
	t.Helper()
	f := &taskFixture{eventFixture: newMissionFixture(t), mux: http.NewServeMux()}
	f.h.MissionTasksReleased = func(*http.Request, state.Account) bool { return true }
	f.sql(t, `INSERT INTO accounts(id, email, plan) VALUES ($1,'Dana.Dev@example.test','pro'),($2,'vera@example.test','pro'),($3,'olga@example.test','pro')`,
		missionDev, missionViewer, missionOut)
	f.sql(t, `INSERT INTO orgs(id, slug, name, personal_org) VALUES ($1,'acme-missions','Acme',false)`, missionOrg)
	f.sql(t, `INSERT INTO org_memberships(org_id, account_id, role, access_revision) VALUES ($1,$2,'owner',nextval('org_memberships_access_revision_seq')),
	 ($1,$3,'developer',nextval('org_memberships_access_revision_seq')),($1,$4,'viewer',nextval('org_memberships_access_revision_seq'))`,
		missionOrg, callbackAccount, missionDev, missionViewer)
	f.sql(t, `INSERT INTO api_keys(id, account_id, org_id, key_sha256, scopes, label, runs_principal_id) VALUES
	 ($1,$3,$4,sha256('fix'),'{agent,deploy:write}','Fix Bot',$5),($2,$3,$4,sha256('idle'),'{agent,deploy:write}','idle',$6)`,
		fixKeyID, idleKeyID, callbackAccount, missionOrg, fixPrincipal, idlePrincipal)
	h := f.h
	routes := map[string]func(http.ResponseWriter, *http.Request, state.Account){
		"POST /m":                                      func(w http.ResponseWriter, r *http.Request, a state.Account) { h.StartMission(w, r, a, "") },
		"GET /m":                                       h.ListMissions,
		"GET /m/{id}":                                  h.GetMission,
		"POST /m/{id}/cancel":                          h.CancelMission,
		"POST /m/{id}/budget":                          h.RaiseMissionBudget,
		"POST /m/{id}/finish":                          h.FinishMission,
		"GET /m/{id}/participants":                     h.ListMissionParticipants,
		"POST /m/{id}/participants":                    h.AddMissionParticipant,
		"DELETE /m/{id}/participants/{name}":           h.RemoveMissionParticipant,
		"GET /m/{id}/tasks":                            h.ListMissionTasks,
		"POST /m/{id}/tasks":                           h.CreateMissionTasks,
		"GET /m/{id}/tasks/{number}":                   h.GetMissionTask,
		"GET /m/{id}/tasks/{number}/messages":          h.MissionTaskMessages,
		"DELETE /m/{id}/tasks/{number}/messages/{seq}": h.RedactMissionTaskMessage,
		"PUT /m/{id}/tasks/{number}/files/{name}":      h.PutMissionFile,
		"GET /m/{id}/tasks/{number}/files/{name}":      h.GetMissionFile,
		"DELETE /m/{id}/tasks/{number}/files/{name}":   h.DeleteMissionFile,
		"POST /m/{id}/claims":                          h.ClaimMissionTask,
		"POST /m/{id}/tasks/{number}/{action}":         h.ChangeMissionTask,
		"GET /m/{id}/feed":                             h.MissionFeed,
	}
	for pattern, fn := range routes {
		f.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			acct, _, _ := middleware.AccountFromContext(r)
			fn(w, r, acct)
		})
	}
	var m api.AgentMission
	f.do(t, owner, "POST", "/m", api.StartAgentMissionRequest{Title: "Fix the tests", BudgetCents: 500, Org: "acme-missions"}, 200, &m)
	if m.ID == "" || m.State != "open" || m.StartedBy != "platform-test" || m.RootThread != "" || m.RootApp != "" {
		t.Fatalf("mission: %+v", m)
	}
	f.mission = m.ID
	return f
}

// do sends one request and returns the problem code when it fails. A path
// starting with "." is under the fixture's mission.
func (f *taskFixture) do(t *testing.T, as missionCaller, method, path string, body any, want int, out any) string {
	t.Helper()
	if strings.HasPrefix(path, ".") {
		path = "/m/" + f.mission + path[1:]
	}
	raw := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	r := httptest.NewRequest(method, path, strings.NewReader(raw))
	r = r.WithContext(middleware.WithPrincipal(r.Context(), state.Account{ID: as.account, Plan: api.PlanPro}, as.key, nil))
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: %d, want %d: %s", method, path, w.Code, want, w.Body)
	}
	if want >= 400 {
		return problemCode(t, w)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, w.Body)
		}
	}
	return ""
}

func (f *taskFixture) create(t *testing.T, as missionCaller, tasks ...api.AgentMissionTaskInput) []api.AgentMissionTask {
	t.Helper()
	var out api.AgentMissionTaskList
	f.do(t, as, "POST", "./tasks", api.CreateAgentMissionTasksRequest{Tasks: tasks}, 200, &out)
	return out.Items
}

func (f *taskFixture) claim(t *testing.T, as missionCaller, in api.ClaimAgentMissionTaskRequest) *api.AgentMissionTaskHold {
	t.Helper()
	var out api.AgentMissionTaskClaimResponse
	f.do(t, as, "POST", "./claims", in, 200, &out)
	return out.Claim
}

func (f *taskFixture) mustClaim(t *testing.T, as missionCaller, number int) api.AgentMissionTaskHold {
	t.Helper()
	hold := f.claim(t, as, api.ClaimAgentMissionTaskRequest{})
	if hold == nil || hold.Task.Number != number || hold.Token == "" || hold.Task.State != "claimed" {
		t.Fatalf("want #%d, got %+v", number, hold)
	}
	return *hold
}

func (f *taskFixture) change(t *testing.T, as missionCaller, number int, action string, in api.ChangeAgentMissionTaskRequest, want int) string {
	t.Helper()
	return f.do(t, as, "POST", fmt.Sprintf("./tasks/%d/%s", number, action), in, want, nil)
}

func (f *taskFixture) states(t *testing.T) string {
	t.Helper()
	var out api.AgentMissionTaskList
	f.do(t, owner, "GET", "./tasks", nil, 200, &out)
	var s []string
	for _, i := range out.Items {
		s = append(s, i.State)
	}
	return strings.Join(s, " ")
}

func (f *taskFixture) invite(t *testing.T, key string) {
	t.Helper()
	f.do(t, owner, "POST", "./participants", api.AddAgentMissionParticipantRequest{KeyID: key}, 200, nil)
}

func ptr[T any](v T) *T { return &v }

func TestMissionTaskAccess(t *testing.T) {
	f := newTaskFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})

	// People in the organization read; only some roles write; nobody else sees it.
	f.do(t, viewer, "GET", "./tasks/1", nil, 200, nil)
	f.do(t, viewer, "GET", "/m/"+f.mission, nil, 200, nil)
	if c := f.change(t, viewer, 1, "comment", api.ChangeAgentMissionTaskRequest{Text: "hi"}, 403); c != api.CodeForbidden {
		t.Fatal(c)
	}
	f.change(t, dev, 1, "comment", api.ChangeAgentMissionTaskRequest{Text: "hi"}, 200)
	f.do(t, dev, "POST", "./cancel", nil, 403, nil)
	for _, who := range []missionCaller{outside, fixer} {
		f.do(t, who, "GET", "./tasks/1", nil, 404, nil)
		f.do(t, who, "GET", "/m/"+f.mission, nil, 404, nil)
		f.do(t, who, "GET", "./feed", nil, 404, nil)
		f.do(t, who, "POST", "./claims", api.ClaimAgentMissionTaskRequest{}, 404, nil)
		f.do(t, who, "POST", "./cancel", nil, 404, nil)
	}
	var list api.AgentMissionList
	f.do(t, fixer, "GET", "/m", nil, 200, &list)
	if len(list.Items) != 0 {
		t.Fatalf("an agent key lists missions it was not added to: %+v", list)
	}
	f.do(t, viewer, "GET", "/m", nil, 200, &list)
	if len(list.Items) != 1 {
		t.Fatalf("a member lists %d missions", len(list.Items))
	}

	// The account's ordinary key still reads and cancels, but does not work
	// on tasks it was not invited to.
	f.do(t, script, "GET", "./tasks", nil, 200, nil)
	f.do(t, script, "POST", "./claims", api.ClaimAgentMissionTaskRequest{}, 403, nil)

	// An invited key works. It cannot invite others, raise the budget,
	// cancel, or decide about other people's tasks.
	f.invite(t, fixKeyID)
	f.do(t, owner, "POST", "./participants", api.AddAgentMissionParticipantRequest{KeyID: fixKeyID}, 409, nil)
	f.do(t, fixer, "GET", "/m", nil, 200, &list)
	if len(list.Items) != 1 {
		t.Fatal("an invited key does not list its mission")
	}
	f.do(t, fixer, "POST", "./participants", api.AddAgentMissionParticipantRequest{KeyID: idleKeyID}, 403, nil)
	f.do(t, fixer, "POST", "./budget", api.RaiseAgentMissionBudgetRequest{BudgetCents: 900}, 403, nil)
	f.do(t, fixer, "POST", "./cancel", nil, 403, nil)
	f.change(t, fixer, 1, "cancel", api.ChangeAgentMissionTaskRequest{}, 403)
	hold := f.mustClaim(t, fixer, 1)

	// A profile acts under its own name on the person's login.
	f.do(t, dev, "POST", "./claims", api.ClaimAgentMissionTaskRequest{As: "helper"}, 400, nil)
	f.do(t, dev, "POST", "./participants", api.AddAgentMissionParticipantRequest{As: "helper"}, 200, nil)
	f.do(t, dev, "POST", "./participants", api.AddAgentMissionParticipantRequest{As: "helper"}, 200, nil) // again
	f.do(t, owner, "POST", "./claims", api.ClaimAgentMissionTaskRequest{As: "helper"}, 400, nil)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "Two", Assignee: "helper"})
	if h := f.claim(t, owner, api.ClaimAgentMissionTaskRequest{}); h != nil {
		t.Fatalf("claimed a task assigned to someone else: %+v", h)
	}
	if h := f.claim(t, dev, api.ClaimAgentMissionTaskRequest{As: "helper"}); h == nil || h.Task.ClaimedBy != "helper" {
		t.Fatalf("profile claim: %+v", h)
	}
	var people api.AgentMissionParticipantList
	f.do(t, owner, "GET", "./participants", nil, 200, &people)
	var names []string
	for _, p := range people.Items {
		names = append(names, p.Kind+":"+p.Name+":"+p.Via)
	}
	slices.Sort(names) // the fixture's clock stands still
	if want := []string{"key:fix-bot:", "person:dana.dev:", "person:platform-test:", "profile:helper:dana.dev"}; !slices.Equal(names, want) {
		t.Fatalf("participants %v", names)
	}

	// Removing a participant ends its claims at once.
	f.do(t, owner, "DELETE", "./participants/fix-bot", nil, 200, nil)
	if c := f.change(t, fixer, 1, "renew", api.ChangeAgentMissionTaskRequest{Token: hold.Token}, 404); c != api.CodeNotFound {
		t.Fatal(c)
	}
	if s := f.states(t); s != "ready claimed" {
		t.Fatalf("after removal: %s", s)
	}
}

func TestMissionTaskLeaseAndAttempts(t *testing.T) {
	f := newTaskFixture(t)
	f.invite(t, fixKeyID)
	f.invite(t, idleKeyID)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One", Labels: []string{"role=fix"}})
	if h := f.claim(t, fixer, api.ClaimAgentMissionTaskRequest{Labels: []string{"role=review"}}); h != nil {
		t.Fatal("claimed without the label")
	}
	hold := f.mustClaim(t, fixer, 1)
	if h := f.claim(t, idler, api.ClaimAgentMissionTaskRequest{}); h != nil {
		t.Fatal("two holders")
	}
	f.do(t, idler, "POST", "./claims", api.ClaimAgentMissionTaskRequest{Number: 1}, 409, nil)
	lost := api.CodeAgentMissionTaskClaimLost
	if c := f.change(t, idler, 1, "complete", api.ChangeAgentMissionTaskRequest{Token: hold.Token}, 409); c != lost {
		t.Fatalf("another holder's token: %s", c)
	}
	if c := f.change(t, fixer, 1, "complete", api.ChangeAgentMissionTaskRequest{Token: "guess"}, 409); c != lost {
		t.Fatalf("wrong token: %s", c)
	}

	// Renewing keeps it past the first lease; then it lapses.
	f.now = f.now.Add(4 * time.Minute)
	f.change(t, fixer, 1, "renew", api.ChangeAgentMissionTaskRequest{Token: hold.Token}, 200)
	f.now = f.now.Add(4 * time.Minute)
	f.change(t, fixer, 1, "renew", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Text: "half done"}, 200)
	f.now = f.now.Add(6 * time.Minute)
	f.sweep(t)
	if c := f.change(t, fixer, 1, "complete", api.ChangeAgentMissionTaskRequest{Token: hold.Token}, 409); c != lost {
		t.Fatalf("late worker: %s", c)
	}

	// Releasing uses no attempt; lapsing five times fails the task.
	again := f.mustClaim(t, idler, 1)
	f.change(t, idler, 1, "release", api.ChangeAgentMissionTaskRequest{Token: again.Token}, 200)
	var d api.AgentMissionTaskDetail
	for i := 2; i <= api.AgentMissionTaskAttempts; i++ {
		f.do(t, owner, "GET", "./tasks/1", nil, 200, &d)
		if d.State != "ready" || d.Attempts != i-1 {
			t.Fatalf("before lapse %d: %s %d", i, d.State, d.Attempts)
		}
		f.mustClaim(t, fixer, 1)
		f.now = f.now.Add(6 * time.Minute)
		f.sweep(t)
	}
	f.do(t, owner, "GET", "./tasks/1", nil, 200, &d)
	if d.State != "failed" || d.Attempts != 5 || len(d.Claims) != 6 || d.Claims[1].Outcome != "released" || d.Claims[5].Outcome != "expired" {
		t.Fatalf("after the last attempt: %+v", d)
	}
	f.change(t, owner, 1, "reopen", api.ChangeAgentMissionTaskRequest{}, 200)
	f.do(t, owner, "GET", "./tasks/1", nil, 200, &d)
	if d.State != "ready" || d.Attempts != 0 {
		t.Fatalf("reopened: %s %d", d.State, d.Attempts)
	}

	// Revoking the key ends its claim without an attempt.
	f.mustClaim(t, fixer, 1)
	f.sql(t, `UPDATE api_keys SET status='revoked', revoked_at=now() WHERE id=$1`, fixKeyID)
	f.sweep(t)
	f.do(t, owner, "GET", "./tasks/1", nil, 200, &d)
	if d.State != "ready" || d.Attempts != 0 || d.Claims[len(d.Claims)-1].Outcome != "removed" {
		t.Fatalf("revoked key: %+v", d)
	}
}

func (f *taskFixture) sweep(t *testing.T) {
	t.Helper()
	if err := f.store.SweepMissions(t.Context(), f.now); err != nil {
		t.Fatal(err)
	}
}

func TestMissionTaskPlanAndContract(t *testing.T) {
	f := newTaskFixture(t)
	type in = api.AgentMissionTaskInput
	bad := func(tasks ...in) {
		t.Helper()
		f.do(t, owner, "POST", "./tasks", api.CreateAgentMissionTasksRequest{Tasks: tasks}, 400, nil)
	}
	bad(in{Title: ""})
	bad(in{Title: "a", Needs: []string{"99"}})
	bad(in{Title: "a", Needs: []string{"1"}}) // itself
	bad(in{Key: "a", Title: "a", Needs: []string{"b"}}, in{Key: "b", Title: "b", Needs: []string{"a"}})
	bad(in{Key: "a", Title: "a", Needs: []string{"a"}})
	bad(in{Key: "a", Title: "a"}, in{Key: "a", Title: "b"})
	bad(in{Title: "a", Labels: []string{"nolabel"}})
	bad(in{Title: "a", ResultSchema: json.RawMessage(`{"type":"nonsense"}`)})
	bad(in{Title: "a", Assignee: "nobody"})
	bad(in{Title: "ok"}, in{Title: "a", Brief: strings.Repeat("x", api.AgentMissionTaskBriefMaxBytes+1)})
	if s := f.states(t); s != "" {
		t.Fatalf("a refused plan left tasks: %s", s)
	}

	// A plan may name a task that comes later in it.
	tasks := f.create(t, owner, in{Key: "ship", Title: "Ship", Needs: []string{"fix", "docs"}},
		in{Key: "fix", Title: "Fix", ResultSchema: json.RawMessage(`{"type":"object","required":["pr"],"properties":{"pr":{"type":"integer"}}}`)},
		in{Key: "docs", Title: "Docs"})
	if len(tasks) != 3 || !slices.Equal(tasks[0].Needs, []int{2, 3}) || f.states(t) != "waiting ready ready" {
		t.Fatalf("plan: %+v", tasks)
	}
	hold := f.mustClaim(t, dev, 2)
	for _, r := range []string{``, `{"pr":"x"}`} {
		if c := f.change(t, dev, 2, "complete", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Result: json.RawMessage(r)}, 422); c != api.CodeAgentMissionTaskResultInvalid {
			t.Fatalf("result %q: %s", r, c)
		}
	}
	f.change(t, dev, 2, "complete", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Result: json.RawMessage(`{"pr":7}`)}, 200)
	if s := f.states(t); s != "waiting done ready" {
		t.Fatalf("one need left: %s", s)
	}
	// A failed need readies nothing until it is reopened and done.
	docs := f.mustClaim(t, dev, 3)
	f.change(t, dev, 3, "fail", api.ChangeAgentMissionTaskRequest{Token: docs.Token, Text: "no idea"}, 200)
	if s := f.states(t); s != "waiting done failed" {
		t.Fatalf("failed need: %s", s)
	}
	f.change(t, dev, 3, "reopen", api.ChangeAgentMissionTaskRequest{}, 200)
	docs = f.mustClaim(t, dev, 3)
	f.change(t, dev, 3, "complete", api.ChangeAgentMissionTaskRequest{Token: docs.Token, Text: "written"}, 200)
	ship := f.mustClaim(t, dev, 1)
	if len(ship.Task.NeedResults) != 2 || strings.ReplaceAll(string(ship.Task.NeedResults[0].Result), " ", "") != `{"pr":7}` {
		t.Fatalf("results of needed tasks: %+v", ship.Task.NeedResults)
	}
	// A task created against finished ones is ready at once.
	if more := f.create(t, owner, in{Title: "After", Needs: []string{"#2"}}); more[0].State != "ready" {
		t.Fatalf("needs a done task: %+v", more)
	}
}

func TestMissionTaskQuestionThreadAndFeed(t *testing.T) {
	f := newTaskFixture(t)
	f.invite(t, fixKeyID)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	hold := f.mustClaim(t, fixer, 1)
	f.change(t, fixer, 1, "progress", api.ChangeAgentMissionTaskRequest{Text: "looking"}, 200)
	f.change(t, fixer, 1, "block", api.ChangeAgentMissionTaskRequest{Token: hold.Token}, 400)
	f.change(t, fixer, 1, "block", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Text: "Which branch?"}, 200)
	if c := f.change(t, fixer, 1, "renew", api.ChangeAgentMissionTaskRequest{Token: hold.Token}, 409); c != api.CodeAgentMissionTaskClaimLost {
		t.Fatal(c)
	}
	f.change(t, fixer, 1, "answer", api.ChangeAgentMissionTaskRequest{Text: "any"}, 403)
	f.change(t, viewer, 1, "answer", api.ChangeAgentMissionTaskRequest{Text: "main"}, 403)
	f.change(t, dev, 1, "answer", api.ChangeAgentMissionTaskRequest{Text: "main"}, 200)
	f.change(t, dev, 1, "answer", api.ChangeAgentMissionTaskRequest{Text: "main"}, 409)
	hold = f.mustClaim(t, fixer, 1)
	f.change(t, fixer, 1, "complete", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Result: json.RawMessage(`{"secret":"abc"}`)}, 200)

	var thread api.AgentMissionTaskMessageList
	f.do(t, viewer, "GET", "./tasks/1/messages", nil, 200, &thread)
	var got []string
	for i, m := range thread.Messages {
		if m.Seq != int64(i+1) {
			t.Fatalf("message numbers: %+v", thread)
		}
		got = append(got, m.Author+":"+m.Kind+":"+m.State)
	}
	want := []string{"platform-test:state:ready", "fix-bot:state:claimed", "fix-bot:progress:", "fix-bot:question:blocked", "dana.dev:answer:ready",
		"fix-bot:state:claimed", "fix-bot:result:done"}
	if !slices.Equal(got, want) {
		t.Fatalf("thread\n got %v\nwant %v", got, want)
	}

	// Redacting removes the text everywhere and keeps the record.
	f.do(t, fixer, "DELETE", "./tasks/1/messages/7", nil, 403, nil)
	f.do(t, dev, "DELETE", "./tasks/1/messages/7", nil, 403, nil)
	f.do(t, owner, "DELETE", "./tasks/1/messages/2", nil, 404, nil) // a state change
	var m api.AgentMissionTaskMessage
	f.do(t, owner, "DELETE", "./tasks/1/messages/7", nil, 200, &m)
	var d api.AgentMissionTaskDetail
	f.do(t, owner, "GET", "./tasks/1", nil, 200, &d)
	if !m.Redacted || m.Body != "" || len(d.Result) != 0 || d.State != "done" {
		t.Fatalf("redacted: %+v %+v", m, d)
	}

	// The feed carries events and messages; reading on from next repeats
	// nothing, and finishing the mission shows up once it settled.
	var page api.AgentMissionFeed
	f.now = f.now.Add(5 * time.Second)
	f.do(t, viewer, "GET", "./feed", nil, 200, &page)
	if len(page.Items) != 8 || page.Items[0].Event == nil || page.Items[0].Event.Kind != "started" || page.MissionState != "open" {
		t.Fatalf("feed: %+v", page)
	}
	f.create(t, owner, api.AgentMissionTaskInput{Title: "Two"})
	f.do(t, viewer, "GET", "./feed?after="+page.Next, nil, 200, &page)
	if len(page.Items) != 1 || page.Items[0].Message == nil || page.Items[0].Message.Task != 2 {
		t.Fatalf("feed continued: %+v", page)
	}
	f.do(t, viewer, "GET", "./feed?after=x", nil, 400, nil)
	f.do(t, viewer, "GET", "./feed?wait=26", nil, 400, nil)
	f.do(t, dev, "POST", "./finish", nil, 403, nil)
	f.do(t, owner, "POST", "./finish", nil, 200, nil)
	f.now = f.now.Add(5 * time.Second)
	f.do(t, viewer, "GET", "./feed?wait=20&after="+page.Next, nil, 200, &page)
	if len(page.Items) != 2 || page.MissionState != "finished" {
		t.Fatalf("feed after finish: %+v", page)
	}
	if s := f.states(t); s != "done cancelled" {
		t.Fatalf("after finish: %s", s)
	}
	if c := f.change(t, owner, 1, "comment", api.ChangeAgentMissionTaskRequest{Text: "late"}, 409); c != api.CodeAgentMissionClosed {
		t.Fatal(c)
	}
}

func TestMissionTaskBudgetAndLimits(t *testing.T) {
	f := newTaskFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"}, api.AgentMissionTaskInput{Title: "Two"})
	hold := f.mustClaim(t, dev, 1)
	cost := func(usd float64) api.ChangeAgentMissionTaskRequest {
		return api.ChangeAgentMissionTaskRequest{Token: hold.Token, CostUSD: &usd}
	}
	f.change(t, dev, 1, "renew", cost(1.25), 200)
	f.change(t, dev, 1, "renew", cost(0.5), 200) // a total never shrinks
	f.change(t, dev, 1, "renew", cost(-1), 400)
	f.change(t, dev, 1, "comment", api.ChangeAgentMissionTaskRequest{Text: "x", CostUSD: ptr(1.0)}, 400)
	var m api.AgentMission
	read := func() {
		t.Helper()
		m = api.AgentMission{}
		f.do(t, owner, "GET", "/m/"+f.mission, nil, 200, &m)
	}
	read()
	if m.ReportedMillicents != 125_000 || m.SpentMillicents != 125_000 || m.BudgetReached || m.Jobs != 2 || m.Cost.TotalMillicents != 125_000 ||
		m.Cost.Items[0] != (api.AgentMissionCostItem{App: "dana.dev", Source: "reported", Millicents: 125_000}) {
		t.Fatalf("reported: %+v %+v", m, m.Cost)
	}
	// Reaching the budget stops new tasks and claims, not the held task.
	f.change(t, dev, 1, "renew", cost(5), 200)
	if c := f.do(t, dev, "POST", "./claims", api.ClaimAgentMissionTaskRequest{}, 409, nil); c != api.CodeAgentMissionBudgetReached {
		t.Fatal(c)
	}
	if c := f.do(t, owner, "POST", "./tasks", api.CreateAgentMissionTasksRequest{Tasks: []api.AgentMissionTaskInput{{Title: "x"}}}, 409, nil); c != api.CodeAgentMissionBudgetReached {
		t.Fatal(c)
	}
	f.change(t, dev, 1, "complete", cost(5.5), 200)
	f.now = f.now.Add(time.Minute)
	f.sweep(t) // the spend refresh keeps reported cost
	read()
	if m.SpentMillicents != 550_000 || !m.BudgetReached || m.UnreportedClaims != 0 {
		t.Fatalf("after the refresh: %+v", m)
	}
	f.do(t, owner, "POST", "./budget", api.RaiseAgentMissionBudgetRequest{BudgetCents: 1000}, 200, nil)
	two := f.mustClaim(t, dev, 2)
	f.change(t, dev, 2, "release", api.ChangeAgentMissionTaskRequest{Token: two.Token}, 200)
	if read(); m.UnreportedClaims != 1 {
		t.Fatalf("a claim without a report: %+v", m)
	}

	// max_jobs bounds tasks.
	var small api.AgentMission
	f.do(t, owner, "POST", "/m", api.StartAgentMissionRequest{Title: "Small", BudgetCents: 1, MaxJobs: 1}, 200, &small)
	f.do(t, owner, "POST", "/m/"+small.ID+"/tasks", api.CreateAgentMissionTasksRequest{Tasks: []api.AgentMissionTaskInput{{Title: "a"}, {Title: "b"}}}, 409, nil)
	// Without an organization only the starter sees it.
	f.do(t, viewer, "GET", "/m/"+small.ID+"/tasks", nil, 404, nil)
	f.do(t, owner, "POST", "/m", api.StartAgentMissionRequest{Title: "No budget"}, 400, nil)
	f.do(t, viewer, "POST", "/m", api.StartAgentMissionRequest{Title: "x", BudgetCents: 1, Org: "acme-missions"}, 400, nil)
}

// Concurrent claimers never share a task, and each task is claimed once.
func TestMissionTaskConcurrentClaims(t *testing.T) {
	f := newTaskFixture(t)
	const n = 12
	var in []api.AgentMissionTaskInput
	for i := range n {
		in = append(in, api.AgentMissionTaskInput{Title: fmt.Sprint(i)})
	}
	f.create(t, owner, in...)
	f.change(t, dev, 1, "comment", api.ChangeAgentMissionTaskRequest{Text: "join first"}, 200)
	var mu sync.Mutex
	var wg sync.WaitGroup
	got := map[int]int{}
	for i := range n + 4 {
		who := owner
		if i%2 == 0 {
			who = dev
		}
		wg.Go(func() {
			if h := f.claim(t, who, api.ClaimAgentMissionTaskRequest{}); h != nil {
				mu.Lock()
				got[h.Task.Number]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(got) != n {
		t.Fatalf("claimed %d of %d: %v", len(got), n, got)
	}
	for k, v := range got {
		if v != 1 {
			t.Fatalf("#%d claimed %d times", k, v)
		}
	}
}

// A member's own key takes part only while the member may.
func TestMissionTaskKeyOfAFormerMember(t *testing.T) {
	f := newTaskFixture(t)
	const key, principal, home = "a0000000-0000-4000-8000-000000000011", "a0000000-0000-4000-8000-000000000012", "a0000000-0000-4000-8000-000000000013"
	f.sql(t, `INSERT INTO orgs(id, slug, name, personal_org) VALUES ($1,'dana-home','Dana',false)`, home)
	f.sql(t, `INSERT INTO org_memberships(org_id, account_id, role, access_revision) VALUES ($1,$2,'owner',nextval('org_memberships_access_revision_seq'))`, home, missionDev)
	f.sql(t, `INSERT INTO api_keys(id, account_id, org_id, key_sha256, scopes, label, runs_principal_id) VALUES ($1,$2,$3,sha256('dana'),'{agent,deploy:write}','Dana Bot',$4)`,
		key, missionDev, home, principal)
	bot := missionCaller{missionDev, &state.APIKey{ID: key, Label: "Dana Bot", RunsPrincipalID: principal, Scopes: []string{"agent", "deploy:write"}}}
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	f.do(t, dev, "POST", "./participants", api.AddAgentMissionParticipantRequest{KeyID: key}, 200, nil)
	f.mustClaim(t, bot, 1)
	var list api.AgentMissionList
	if f.do(t, bot, "GET", "/m", nil, 200, &list); len(list.Items) != 1 {
		t.Fatalf("an invited key lists %d missions", len(list.Items))
	}

	f.sql(t, `UPDATE org_memberships SET removed_at=now() WHERE org_id=$1 AND account_id=$2`, missionOrg, missionDev)
	f.do(t, bot, "GET", "./tasks/1", nil, 404, nil)
	f.do(t, bot, "POST", "./claims", api.ClaimAgentMissionTaskRequest{}, 404, nil)
	list = api.AgentMissionList{}
	if f.do(t, bot, "GET", "/m", nil, 200, &list); len(list.Items) != 0 {
		t.Fatal("the key still lists the mission")
	}
	if f.sweep(t); f.states(t) != "ready" {
		t.Fatalf("its claim: %s", f.states(t))
	}
}

// Only the mission's account pays for its work, so only its apps take part.
func TestMissionTaskAppOfAnotherAccount(t *testing.T) {
	f := newTaskFixture(t)
	f.sql(t, `INSERT INTO apps(id, account_id, org_id, slug, ram_mb, max_concurrency, idle_timeout_s) VALUES ('a0000000-0000-4000-8000-000000000021',$1,$2,'dana-app',512,1,60)`,
		missionDev, missionOrg)
	f.do(t, owner, "POST", "./participants", api.AddAgentMissionParticipantRequest{App: "dana-app"}, 400, nil)
	f.do(t, dev, "POST", "./participants", api.AddAgentMissionParticipantRequest{App: "dana-app"}, 400, nil)
}

// The post limit stops chatter, not the messages that move a task.
func TestMissionTaskPostLimit(t *testing.T) {
	f := newTaskFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	posts := func() (n int) {
		t.Helper()
		if err := f.pool.QueryRow(t.Context(), `SELECT task_posts FROM agent_missions WHERE id=$1`, f.mission).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	f.change(t, owner, 1, "comment", api.ChangeAgentMissionTaskRequest{Text: "one"}, 200)
	hold := f.mustClaim(t, dev, 1)
	f.sql(t, `UPDATE agent_missions SET task_posts=$2 WHERE id=$1`, f.mission, api.AgentMissionPostsMax)
	f.change(t, owner, 1, "comment", api.ChangeAgentMissionTaskRequest{Text: "two"}, 409)
	f.change(t, dev, 1, "block", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Text: "Which?"}, 200)
	f.change(t, owner, 1, "answer", api.ChangeAgentMissionTaskRequest{Text: "That"}, 200)
	hold = f.mustClaim(t, dev, 1)
	f.change(t, dev, 1, "complete", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Text: "done"}, 200)
	if n := posts(); n != api.AgentMissionPostsMax {
		t.Fatalf("state changes counted as posts: %d", n)
	}
}

// Redacting reaches texts given with a state change, and an older message
// leaves the task's current result alone.
func TestMissionTaskRedaction(t *testing.T) {
	f := newTaskFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	last := func() int64 {
		t.Helper()
		var page api.AgentMissionTaskMessageList
		f.do(t, owner, "GET", "./tasks/1/messages", nil, 200, &page)
		return page.Messages[len(page.Messages)-1].Seq
	}
	redact := func(seq int64) (m api.AgentMissionTaskMessage) {
		t.Helper()
		for range 2 { // the second time changes nothing
			f.do(t, owner, "DELETE", fmt.Sprintf("./tasks/1/messages/%d", seq), nil, 200, &m)
		}
		return m
	}
	hold := f.mustClaim(t, dev, 1)
	f.change(t, dev, 1, "release", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Text: "token sk-1 did not work"}, 200)
	if m := redact(last()); m.Body != "" || !m.Redacted || m.State != "ready" {
		t.Fatalf("a release: %+v", m)
	}
	hold = f.mustClaim(t, dev, 1)
	f.change(t, dev, 1, "fail", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Text: "sk-2 was refused"}, 200)
	failed := last()
	f.change(t, owner, 1, "reopen", api.ChangeAgentMissionTaskRequest{}, 200)
	hold = f.mustClaim(t, dev, 1)
	f.change(t, dev, 1, "complete", api.ChangeAgentMissionTaskRequest{Token: hold.Token, Result: json.RawMessage(`{"ok":true}`)}, 200)
	done := last()
	result := func() string {
		t.Helper()
		var d api.AgentMissionTaskDetail
		f.do(t, owner, "GET", "./tasks/1", nil, 200, &d)
		return string(d.Result)
	}
	if redact(failed); !strings.Contains(result(), "true") {
		t.Fatalf("redacting an older message left the result %q", result())
	}
	if redact(done); result() != "" {
		t.Fatalf("the redacted result is still on the task: %q", result())
	}
}

// The words a state change starts with count toward its message's length.
func TestMissionTaskLongTexts(t *testing.T) {
	f := newTaskFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	hold := f.mustClaim(t, dev, 1)
	for _, c := range []struct{ action, prefix string }{{"release", "released. "}, {"cancel", "cancelled. "}, {"reopen", "reopened. "}} {
		as, in := owner, api.ChangeAgentMissionTaskRequest{}
		if c.action == "release" {
			as, in.Token = dev, hold.Token
		}
		in.Text = strings.Repeat("é", api.AgentMissionTaskMessageMaxChars-len(c.prefix)+1)
		f.change(t, as, 1, c.action, in, 400)
		in.Text = in.Text[len("é"):]
		f.change(t, as, 1, c.action, in, 200)
	}
}

// A cost reported while the spend is worked out again is kept.
func TestMissionSpendKeepsAReportMadeMeanwhile(t *testing.T) {
	f := newTaskFixture(t)
	f.create(t, owner, api.AgentMissionTaskInput{Title: "One"})
	hold := f.mustClaim(t, dev, 1)
	f.change(t, dev, 1, "renew", api.ChangeAgentMissionTaskRequest{Token: hold.Token, CostUSD: ptr(1.0)}, 200)
	f.now = f.now.Add(time.Minute)

	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`SELECT 1 FROM agent_missions WHERE id=$1 FOR UPDATE`, f.mission)
	swept := make(chan error, 1)
	go func() { swept <- f.store.SweepMissions(t.Context(), f.now) }()
	for waiting := 0; waiting == 0; time.Sleep(20 * time.Millisecond) {
		if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING (pid)
		 WHERE NOT l.granted AND a.datname=current_database() AND a.query LIKE '%agent_missions%'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-swept:
			t.Fatalf("the sweep did not wait for the mission: %v", err)
		default:
		}
	}
	exec(`UPDATE agent_mission_task_claims SET reported_millicents=500000 WHERE mission_id=$1`, f.mission)
	exec(`UPDATE agent_missions SET spent_millicents=500000, budget_reached_at=now() WHERE id=$1`, f.mission)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-swept; err != nil {
		t.Fatal(err)
	}
	var m api.AgentMission
	f.do(t, owner, "GET", "/m/"+f.mission, nil, 200, &m)
	if m.SpentMillicents != 500_000 || !m.BudgetReached {
		t.Fatalf("the report was overwritten: spent %d, reached %t", m.SpentMillicents, m.BudgetReached)
	}
}
