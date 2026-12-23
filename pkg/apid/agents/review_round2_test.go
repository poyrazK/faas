package agents_test

// Regression tests for ADR-20261218143724 amendment 18, against migrated
// Postgres: outside tasks that survive temporary failures, budget room that
// comes back, and job workers that outlive a mission.
import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *eventFixture) scan(t *testing.T, dst any, query string, args ...any) {
	t.Helper()
	if err := f.pool.QueryRow(t.Context(), query, args...).Scan(dst); err != nil {
		t.Fatal(err)
	}
}

func (f *eventFixture) handoffState(t *testing.T, id string) (s string) {
	t.Helper()
	f.scan(t, &s, `SELECT state FROM agent_handoffs WHERE id = $1`, id)
	return s
}

// nextPoll moves past any poll interval or retry delay and runs the worker.
func (f *eventFixture) nextPoll(t *testing.T) error {
	t.Helper()
	f.now = f.now.Add((api.AgentA2AOutsideRetrySeconds + 60) * time.Second)
	_, err := deliverAll(t.Context(), f.h)
	return err
}

func TestA2AOutboundPollFailures(t *testing.T) {
	f, agent := newOutboundFixture(t, "", map[string]any{"estimate_cents": 0, "credential": "k-1"})
	id := handoffID(t, f.call(t, "worker", "handoff", "send", findPapers), "pending")
	if err := f.nextPoll(t); err != nil || f.handoffState(t, id) != "accepted" {
		t.Fatalf("send: %v, %s", err, f.handoffState(t, id))
	}
	for _, tc := range []struct{ status, code int }{
		{status: http.StatusRequestTimeout}, {status: http.StatusUnauthorized}, {status: http.StatusForbidden},
		{status: http.StatusBadGateway}, {code: -32603}, {code: -32602},
	} {
		agent.set(func() { agent.pollStatus, agent.pollCode = tc.status, tc.code })
		if err := f.nextPoll(t); err == nil || f.handoffState(t, id) != "accepted" {
			t.Fatalf("%+v: %v, %s", tc, err, f.handoffState(t, id))
		}
	}
	agent.set(func() { agent.pollStatus, agent.pollCode = 0, -32001 })
	if err := f.nextPoll(t); err != nil || f.handoffState(t, id) != "declined" {
		t.Fatalf("a task the agent lost: %v, %s", err, f.handoffState(t, id))
	}
}

func TestA2AOutboundRevokedToken(t *testing.T) {
	f, agent := newOutboundFixture(t, "/oauth-card.json", map[string]any{"estimate_cents": 0, "client_id": "app", "credential": "s3cret"})
	agent.set(func() { agent.tokenStatus = http.StatusOK })
	first := handoffID(t, f.call(t, "worker", "handoff", "one", findPapers), "pending")
	if err := f.h.DeliverA2AOutside(t.Context()); err != nil || f.handoffState(t, first) != "accepted" {
		t.Fatalf("first: %v", err)
	}
	agent.set(func() { agent.token = "tok-2" }) // the cached tok-1 no longer works
	second := handoffID(t, f.call(t, "worker", "handoff", "two", findPapers), "pending")
	if err := f.h.DeliverA2AOutside(t.Context()); err != nil || f.handoffState(t, second) != "accepted" {
		t.Fatalf("after the token was revoked: %v, %s", err, f.handoffState(t, second))
	}
}

func TestA2AOutboundRevokedAgentCancels(t *testing.T) {
	f, agent := newOutboundFixture(t, "", map[string]any{"estimate_cents": 0, "credential": "k-1"})
	id := handoffID(t, f.call(t, "worker", "handoff", "send", findPapers), "pending")
	if err := f.nextPoll(t); err != nil {
		t.Fatal(err)
	}
	var org, remote string
	if err := f.pool.QueryRow(t.Context(), `SELECT org_id::text, id::text FROM agent_a2a_remotes`).Scan(&org, &remote); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.RevokeA2ARemote(t.Context(), org, remote, f.now); err != nil {
		t.Fatal(err)
	}
	// Nobody reads the handoff; the status check itself ends it.
	for range 2 {
		if err := f.nextPoll(t); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, cancels, _ := agent.seen(); len(cancels) != 1 || cancels[0] != "t-1" || f.handoffState(t, id) != "cancelled" {
		t.Fatalf("cancels %v, state %s", cancels, f.handoffState(t, id))
	}
}

func TestA2AOutboundSameQuestionTwice(t *testing.T) {
	f, agent := newOutboundFixture(t, "", map[string]any{"estimate_cents": 0, "credential": "k-1"})
	agent.set(func() {
		agent.state, agent.question, agent.afterAnswer = "TASK_STATE_INPUT_REQUIRED", "Continue?", "TASK_STATE_WORKING"
	})
	id := handoffID(t, f.call(t, "worker", "handoff", "send", findPapers), "pending")
	step := func() {
		t.Helper()
		if err := f.nextPoll(t); err != nil {
			t.Fatal(err)
		}
	}
	waiting := func(call string) bool {
		return strings.Contains(f.call(t, "worker", "get_handoff", call, map[string]string{"handoff_id": id}), `"waiting_for_answer":true`)
	}
	step()
	if !waiting("g1") {
		t.Fatal("no first question")
	}
	f.call(t, "worker", "answer_handoff", "a1", map[string]any{"handoff_id": id, "answer": "yes"})
	step() // answered; the agent works
	step()
	if waiting("g2") {
		t.Fatal("still waiting after the answer")
	}
	agent.set(func() { agent.state = "TASK_STATE_INPUT_REQUIRED" })
	step()
	if !waiting("g3") {
		t.Fatal("the same question, asked again, was dropped")
	}
}

// One row that cannot be read does not hold up the others of its batch.
func TestUnreadableRowsDoNotBlock(t *testing.T) {
	f, agent := newOutboundFixture(t, "", map[string]any{"estimate_cents": 0, "credential": "k-1"})
	f.sql(t, `UPDATE apps SET org_id = (SELECT id FROM orgs WHERE slug = 'caller-org') WHERE id = $1`, otherEventApp)
	corrupt := func(id string) {
		t.Helper()
		f.sql(t, `UPDATE agent_handoffs SET request_body = '\x00' WHERE id = $1`, id)
	}
	bad := handoffID(t, f.call(t, "worker", "handoff", "bad", findPapers), "pending")
	good := handoffID(t, f.call(t, "worker", "handoff", "good", findPapers), "pending")
	corrupt(bad)
	if err := f.h.DeliverA2AOutside(t.Context()); err == nil || !strings.Contains(err.Error(), bad) {
		t.Fatalf("the unreadable row is not reported: %v", err)
	}
	if s := f.handoffState(t, good); s != "accepted" {
		t.Fatalf("readable offer: %s", s)
	}
	// Polls: the readable task is still checked.
	poll := handoffID(t, f.call(t, "worker", "handoff", "poll", findPapers), "pending")
	_ = f.nextPoll(t)
	corrupt(poll)
	agent.set(func() { agent.state = "TASK_STATE_COMPLETED" })
	_ = f.nextPoll(t)
	if s := f.handoffState(t, good); s != "completed" {
		t.Fatalf("readable check: %s", s)
	}
	// Handoffs inside Gregale.
	badLocal := handoffID(t, f.call(t, "worker", "handoff", "bad-local", map[string]any{"agent": "other-app", "task": "a"}), "pending")
	handoffID(t, f.call(t, "worker", "handoff", "good-local", map[string]any{"agent": "other-app", "task": "b"}), "pending")
	corrupt(badLocal)
	f.now = f.now.Add(time.Minute)
	if n, err := f.h.DeliverHandoffs(t.Context()); n < 1 || err == nil || !strings.Contains(err.Error(), badLocal) {
		t.Fatalf("local delivery: %d %v", n, err)
	}
}

func TestMissionBudgetRoomResumesParkedCalls(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	f.h.MissionsReleased = func(context.Context, state.Account, string) bool { return true }
	f.h.ResumeCaller = func(context.Context, string, string) (*agents.CallbackCaller, error) { return &f.caller, nil }
	card, err := agentcard.Validate(api.AgentCard{Name: "Partner reviewer", Description: "Reviews contracts for another company.",
		Skills: []api.AgentCardSkill{{ID: "review", Description: "Review a contract.", PriceCents: 500}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveAgentCard(ctx, partnerAccount, partnerApp, partnerDeploy, card); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Accounts: []string{callbackAccount}, MaxConcurrent: 8}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateAllowance(ctx, callbackAccount, org, "partner", agentstore.ApprovalNever, "", 5000); err != nil {
		t.Fatal(err)
	}
	// The price a handoff will charge is shown before it is made, for the
	// other account's agent.
	if text := f.call(t, "root", "find_agent", "find", map[string]any{"agent": "partner"}); !strings.Contains(text, `"price_cents":500`) {
		t.Fatalf("summary hides the price: %s", text)
	}
	if text := f.call(t, "root", "find_agent", "detail", map[string]any{"agent": "partner", "skill": "review"}); !strings.Contains(text, `"price_cents":500`) {
		t.Fatalf("detail hides the price: %s", text)
	}

	deliver := func() {
		t.Helper()
		f.now = f.now.Add(time.Duration(api.AgentMissionParkedLeaseSeconds+60) * time.Second)
		if _, err := f.h.DeliverHandoffs(ctx); err != nil {
			t.Fatal(err)
		}
	}
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Audit", "budget_cents": 500}), "open")
	paid := handoffID(t, f.call(t, "root", "handoff", "paid", map[string]any{"agent": "partner", "task": "Review", "skill": "review"}), "pending")
	deliver() // records the reservation: the budget is reached
	f.sql(t, `UPDATE apps SET org_id = (SELECT id FROM orgs WHERE slug = 'caller-org') WHERE id = $1`, otherEventApp)
	free := map[string]any{"agent": "other-app", "task": "b"}
	f.park(t, "root", "handoff", "waits", free)
	deliver()
	if text := f.resultFor(t, "waits"); text != "" {
		t.Fatalf("ran over the budget: %s", text)
	}
	f.partnerCall(t, "handoff-"+paid, "decline_handoff", "no", map[string]any{"handoff_id": paid, "reason": "busy"})
	deliver()
	deliver()
	handoffID(t, f.resultFor(t, "waits"), "pending")
	var full bool
	f.scan(t, &full, `SELECT budget_reached_at IS NOT NULL FROM agent_missions WHERE id = $1`, m.ID)
	if full {
		t.Fatal("the budget still counts the declined offer")
	}

	// A raise between the refusal and the parking resumes the call.
	f.sql(t, `INSERT INTO agent_mission_parked_calls (mission_id, account_id, endpoint_id, thread_id, call_id, operation, invocation, park_budget_cents, budget_full, parked_at)
	 VALUES ($1, $2, $3, 'root', 'corrupt', 'gregale_handoff', '\x00', 1, false, $4)`, m.ID, callbackAccount, eventEndpoint, f.now)
	for i := range api.AgentMissionParkedAttempts {
		f.now = f.now.Add(time.Duration(api.AgentMissionParkedLeaseSeconds+60) * time.Second)
		if calls, err := f.store.ClaimParkedMissionCalls(ctx, f.now); err == nil || len(calls) != 0 {
			t.Fatalf("attempt %d: %v %v", i, calls, err)
		}
	}
	var left int
	f.scan(t, &left, `SELECT count(*) FROM agent_mission_parked_calls WHERE mission_id = $1`, m.ID)
	if left != 0 {
		t.Fatalf("an unreadable call was kept: %d", left)
	}
}

// A raise that lands after the refusal, before the call is parked, resumes it.
func TestMissionParkDuringRaise(t *testing.T) {
	f := newMissionFixture(t)
	ctx := t.Context()
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Audit", "budget_cents": 100}), "open")
	f.sql(t, `UPDATE agent_missions SET budget_reached_at = $2 WHERE id = $1`, m.ID, f.now)
	owner := agentstore.EventOwner{AccountID: callbackAccount, EndpointID: eventEndpoint, ThreadID: "root"}
	_, err := f.store.ReserveMissionWork(ctx, agentstore.MissionWork{Owner: owner, CallID: "late", Kind: agentstore.MissionWorkRun, Units: 1}, f.now)
	refusal, ok := err.(*agentstore.MissionRefusal) //nolint:errorlint // the store returns it unwrapped
	if !ok {
		t.Fatalf("refusal: %v", err)
	}
	f.sql(t, `UPDATE agent_missions SET budget_cents = 200 WHERE id = $1`, m.ID)
	if parked, err := f.store.ParkMissionCall(ctx, owner, refusal, "late", "gregale_run", []byte(`{}`), f.now); err != nil || !parked {
		t.Fatalf("park: %v %v", parked, err)
	}
	if calls, err := f.store.ClaimParkedMissionCalls(ctx, f.now); err != nil || len(calls) != 1 {
		t.Fatalf("a call parked over a raise is not due: %+v %v", calls, err)
	}
}

func TestMissionJobWorkerOutlivesMission(t *testing.T) {
	f := newMissionFixture(t)
	bindAgentTestQueue(t, f)
	job := map[string]any{"queue": "jobs", "payload": map[string]any{"n": 1}}
	claim := func(call string) string {
		t.Helper()
		return queueResult(t, f.call(t, "worker", "claim_work", call, map[string]string{"queue": "jobs"}), "claimed").ClaimID
	}
	mission(t, f.call(t, "first", "start_mission", "s1", map[string]any{"budget_cents": 500, "title": "One"}), "open")
	queueResult(t, f.call(t, "first", "enqueue", "j1", job), "queued")
	done := claim("c1")
	f.call(t, "worker", "complete_work", "d1", map[string]string{"queue": "jobs", "claim_id": done})
	mission(t, f.call(t, "first", "finish_mission", "f1", map[string]any{}), "finished")

	// The worker keeps serving the queue, and joins the next mission.
	queueResult(t, f.call(t, "outsider", "enqueue", "j2", job), "queued")
	done = claim("c2")
	if text := f.call(t, "worker", "complete_work", "d2", map[string]string{"queue": "jobs", "claim_id": done}); strings.HasPrefix(text, "mission_closed") {
		t.Fatalf("a worker of an ended mission: %s", text)
	}
	second := mission(t, f.call(t, "second", "start_mission", "s2", map[string]any{"budget_cents": 500, "title": "Two"}), "open")
	queueResult(t, f.call(t, "second", "enqueue", "j3", job), "queued")
	claim("c3")
	if w := mission(t, f.call(t, "worker", "get_mission", "look", map[string]any{}), "open"); w.ID != second.ID || w.Depth != 1 {
		t.Fatalf("the worker did not join the second mission: %+v", w)
	}
}

func TestA2AMissionIdleKeepsRunningWork(t *testing.T) {
	f, caller := newA2AMissionFixture(t, agentstore.ListingIn{MissionBudgetCents: 500})
	f.h.A2AMissions = func(context.Context, string) bool { return true }
	ctx := t.Context()
	msg := a2aInContext("m1", "ctx-1", "")
	msg["configuration"] = map[string]any{"returnImmediately": true}
	res, code := caller.rpc("SendMessage", msg)
	if code != 0 {
		t.Fatalf("send: %d", code)
	}
	id, _ := taskOf(t, res)
	if _, code := caller.rpc("CancelTask", map[string]any{"id": id}); code != 0 {
		t.Fatalf("cancel: %d", code)
	}
	var m string
	f.scan(t, &m, `SELECT id::text FROM agent_missions WHERE a2a_context_id = 'ctx-1'`)
	sb, err := f.store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: partnerAccount, Kind: "ephemeral", Preset: "codex", RAMMB: 1024,
		NetworkMode: "registries", IdleTimeoutSec: 600, ExpiresAt: f.now.Add(9 * time.Hour), QueuedMax: 100})
	if err != nil {
		t.Fatal(err)
	}
	f.sql(t, `INSERT INTO agent_mission_work (mission_id, kind, endpoint_id, thread_id, call_id, app_id, app, depth, units, refs, issued_at, state, created_at)
		VALUES ($1, 'sandbox', $2, 'root', 'sb', $3, 'partner', 0, 1, ARRAY['not-a-uuid', $4::text], $5, 'started', $5)`, m, partnerEndpoint, partnerApp, sb.ID, f.now)
	sweep := func() (s string) {
		t.Helper()
		f.now = f.now.Add((api.AgentA2AMissionIdleSeconds + 60) * time.Second)
		if err := f.store.SweepMissions(ctx, f.now); err != nil {
			t.Fatal(err)
		}
		if err := f.pool.QueryRow(ctx, `SELECT state FROM agent_missions WHERE id = $1`, m).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if s := sweep(); s != "open" {
		t.Fatalf("a mission with a running sandbox: %s", s)
	}
	f.sql(t, `UPDATE sandbox_sessions SET state = 'closed', closed_at = $2 WHERE id = $1`, sb.ID, f.now)
	if s := sweep(); s != "finished" {
		t.Fatalf("after the sandbox closed: %s", s)
	}
}

func TestDirectorySearchHidesUnlistedSkills(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	if _, err := f.store.CreateListing(ctx, agentstore.ListingIn{AccountID: partnerAccount, App: "partner", Skills: []string{"review"}, Accounts: []string{callbackAccount}, MaxConcurrent: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateAllowance(ctx, callbackAccount, org, "partner", agentstore.ApprovalNever, "", 0); err != nil {
		t.Fatal(err)
	}
	for query, found := range map[string]bool{"Review a contract": true, "another company": true, "deploy": false, "partner's service": false} {
		text := f.call(t, "worker", "find_agent", "q-"+query, map[string]any{"query": query})
		if got := strings.Contains(text, `"agent":"partner"`); got != found {
			t.Errorf("query %q found = %v, want %v: %s", query, got, found, text)
		}
	}
}

// A webhook replaced while its delivery is on the way gets its own delivery.
func TestA2APushReplacedDuringDelivery(t *testing.T) {
	f, caller := newA2AMissionFixture(t, agentstore.ListingIn{})
	var replace func()
	hits := map[string]int{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		hits[r.URL.Path]++
		if then := replace; then != nil {
			replace = nil
			then()
		}
	}))
	defer srv.Close()
	f.h.A2APushClient = srv.Client()
	res, code := caller.rpc("SendMessage", map[string]any{"message": a2aMessage("m1", "Review the NDA")["message"],
		"configuration": map[string]any{"returnImmediately": true, "taskPushNotificationConfig": map[string]any{"url": srv.URL + "/old"}}})
	if code != 0 {
		t.Fatalf("send: %d", code)
	}
	id, _ := taskOf(t, res)
	replace = func() {
		f.now = f.now.Add(time.Second)
		if w := caller.do("POST", "/tasks/"+id+"/pushNotificationConfigs", map[string]any{"id": "default", "url": srv.URL + "/new"}, true); w.Code != http.StatusOK {
			t.Errorf("replace: %d %s", w.Code, w.Body.String())
		}
	}
	for range 2 {
		if err := f.h.DeliverA2AOutside(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if hits["/old"] != 1 || hits["/new"] != 1 {
		b, _ := json.Marshal(hits)
		t.Fatalf("deliveries: %s", b)
	}
}
