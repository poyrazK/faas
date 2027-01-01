package agents_test

// ADR-20261218143724 slice 1b, against migrated Postgres: queued jobs count
// against the mission, a worker that claims one joins it, and ending the
// mission cancels the jobs it started. The account owner lists, reads and
// cancels missions. Slice 1c: budgets.
import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestMissionJobsJoinLimitAndCancel(t *testing.T) {
	f := newMissionFixture(t)
	bindAgentTestQueue(t, f)
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 500, "title": "Fan out", "max_depth": 1, "max_jobs": 2}), "open")
	if !strings.Contains(f.call(t, "root", "get_mission", "limits", map[string]any{}), `"max_jobs":2`) {
		t.Fatal("max_jobs not shown")
	}
	job := map[string]any{"queue": "jobs", "payload": map[string]any{"n": 1}}
	first := queueResult(t, f.call(t, "root", "enqueue", "one", job), "queued")
	// A replay is the same job, not a second one.
	queueResult(t, f.call(t, "root", "enqueue", "one", job), "queued")
	batch := map[string]any{"queue": "jobs", "items": []any{map[string]any{"n": 2}, map[string]any{"n": 3}}}
	if text := f.call(t, "root", "enqueue_batch", "two", batch); !strings.HasPrefix(text, "mission_job_limit: the mission's max_jobs is 2, observed 3") {
		t.Fatal(text)
	}
	second := queueResult(t, f.call(t, "root", "enqueue", "last", map[string]any{"queue": "jobs", "payload": map[string]any{"n": 4}}), "queued")
	// A job outside any mission is not limited by it.
	queueResult(t, f.call(t, "outsider", "enqueue", "free", job), "queued")

	claim := queueResult(t, f.call(t, "worker", "claim_work", "claim", map[string]string{"queue": "jobs"}), "claimed")
	if claim.MessageID != first.MessageID {
		t.Fatalf("claimed %s, want %s", claim.MessageID, first.MessageID)
	}
	worker := mission(t, f.call(t, "worker", "get_mission", "look", map[string]any{}), "open")
	if worker.ID != m.ID || worker.Depth != 1 || worker.Root {
		t.Fatalf("worker: %+v", worker)
	}
	// The worker's own jobs would be claimed below max_depth.
	if text := f.call(t, "worker", "enqueue", "deeper", job); !strings.HasPrefix(text, "mission_depth_exceeded") {
		t.Fatal(text)
	}

	mission(t, f.call(t, "root", "cancel_mission", "stop", map[string]any{}), "cancelled")
	f.deliverHandoff(t, 0)
	for _, id := range []string{first.MessageID, second.MessageID} {
		var cancelled bool
		if err := f.pool.QueryRow(t.Context(), `SELECT cancelled_at IS NOT NULL FROM agent_mission_work WHERE refs @> ARRAY[$1::text]`, id).Scan(&cancelled); err != nil || !cancelled {
			t.Fatalf("work for %s not cancelled: %v", id, err)
		}
	}
	// The worker is no member of the ended mission; its cancelled job is gone.
	if text := f.call(t, "worker", "complete_work", "done", map[string]string{"queue": "jobs", "claim_id": claim.ClaimID}); !strings.HasPrefix(text, "claim expired, already settled") {
		t.Fatal(text)
	}
	status := queueResult(t, f.call(t, "outsider", "queue_status", "status", map[string]string{"queue": "jobs"}), "active")
	if status.Counts == nil || status.Counts.Pending != 1 {
		t.Fatalf("only the outsider's job stays pending: %+v", status.Counts)
	}
	got := strings.Join(f.timeline(t, "root"), ",")
	want := "started,work_started:job,refused:mission_job_limit,work_started:job,job_claimed:job,refused:mission_depth_exceeded,cancelled,work_cancelled:job,work_cancelled:job"
	if got != want {
		t.Fatalf("timeline\n got %s\nwant %s", got, want)
	}
}

// claimAfterEnqueue runs then once, after an enqueue committed and before
// the caller learns its result.
type claimAfterEnqueue struct {
	agents.WorkQueueStore
	then func()
}

func (q *claimAfterEnqueue) AgentQueue(ctx context.Context, in state.AgentQueueRequest) (state.AgentQueueResult, error) {
	out, err := q.WorkQueueStore.AgentQueue(ctx, in)
	if then := q.then; in.Operation == state.AgentEnqueue && err == nil && then != nil {
		q.then = nil
		then()
	}
	return out, err
}

// adr: 20261218143724 slice 1b — a worker that claims a job before its
// enqueue returned still joins the mission.
func TestMissionFastClaimJoins(t *testing.T) {
	f := newMissionFixture(t)
	bindAgentTestQueue(t, f)
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 500, "title": "Fast"}), "open")
	q := &claimAfterEnqueue{WorkQueueStore: f.h.WorkQueues}
	q.then = func() {
		queueResult(t, f.call(t, "worker", "claim_work", "claim", map[string]string{"queue": "jobs"}), "claimed")
	}
	f.h.WorkQueues = q
	queueResult(t, f.call(t, "root", "enqueue", "one", map[string]any{"queue": "jobs", "payload": map[string]any{"n": 1}}), "queued")
	if w := mission(t, f.call(t, "worker", "get_mission", "look", map[string]any{}), "open"); w.ID != m.ID || w.Depth != 1 {
		t.Fatalf("the worker did not join: %+v", w)
	}
	var state string
	if err := f.pool.QueryRow(t.Context(), `SELECT state FROM agent_mission_work WHERE mission_id = $1`, m.ID).Scan(&state); err != nil || state != "started" {
		t.Fatalf("work %q %v", state, err)
	}
}

// adr: 20261218143724 slice 1a — a handoff transition holds its handoff row
// while it writes the mission timeline; closing the mission at that moment
// waits instead of deadlocking.
func TestMissionCloseDuringTransition(t *testing.T) {
	f := newMissionFixture(t)
	ctx := t.Context()
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 500, "title": "Race"}), "open")
	id := handoffID(t, f.call(t, "root", "handoff", "one", map[string]any{"agent": "other-app", "task": "a"}), "pending")
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `UPDATE agent_handoffs SET state = state WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.SetPathValue("id", m.ID)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.h.CancelMission(w, r, f.caller.Account) }()
	waitForLockWait(t, f)
	if _, err := tx.Exec(ctx, `INSERT INTO agent_mission_events (mission_id, at, kind) VALUES ($1, now(), 'handoff_accepted')`, m.ID); err != nil {
		t.Fatalf("timeline entry during the close: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	if w.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
}

// waitForLockWait returns once another session of this database waits for a
// row lock.
func waitForLockWait(t *testing.T, f *eventFixture) {
	t.Helper()
	for range 500 {
		var n int
		if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("nothing waits for a lock")
}

// adr: 20261218143724 — a failing sweep does not hold up deliveries, and an
// outside member's own handoff that expires stays hidden from the owner.
func TestMissionSweepFailureAndHiddenExpiry(t *testing.T) {
	f := newMissionFixture(t)
	mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 500, "title": "Sweep"}), "open")
	id := handoffID(t, f.call(t, "root", "handoff", "one", map[string]any{"agent": "other-app", "task": "a"}), "pending")
	f.sql(t, `ALTER TABLE agent_mission_work RENAME TO agent_mission_work_away`)
	f.deliverHandoff(t, 1)
	f.sql(t, `ALTER TABLE agent_mission_work_away RENAME TO agent_mission_work`)
	f.sql(t, `UPDATE agent_mission_threads SET outside = true WHERE handoff_id = $1`, id)
	f.now = f.now.Add(api.AgentHandoffDefaultSeconds*time.Second + time.Minute)
	if _, err := f.h.DeliverHandoffs(t.Context()); err != nil {
		t.Fatal(err)
	}
	var outside bool
	if err := f.pool.QueryRow(t.Context(), `SELECT outside FROM agent_mission_events WHERE handoff_id = $1 AND kind = 'handoff_expired'`, id).Scan(&outside); err != nil || !outside {
		t.Fatalf("expiry of an outside member's handoff: outside=%v %v", outside, err)
	}
}

func TestMissionOwnerRoutes(t *testing.T) {
	f := newMissionFixture(t)
	acct := f.caller.Account
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 500, "title": "Owner view"}), "open")
	f.now = f.now.Add(time.Second)
	mission(t, f.call(t, "other-root", "start_mission", "start", map[string]any{"budget_cents": 500, "title": "Second"}), "open")
	serve := func(fn func(http.ResponseWriter, *http.Request, state.Account), method, target, id string, as state.Account) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		fn(w, r, as)
		return w
	}
	var list api.AgentMissionList
	w := serve(f.h.ListMissions, "GET", "/v1/agent-missions?limit=1&state=open", "", acct)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].Title != "Second" || list.NextBefore == "" {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	w = serve(f.h.ListMissions, "GET", "/v1/agent-missions?before="+list.NextBefore, "", acct)
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 || list.Items[0].ID != m.ID || list.Items[0].RootThread != "root" ||
		list.Items[0].Limits.MaxJobs != api.AgentMissionDefaultJobs {
		t.Fatalf("second page: %s", w.Body)
	}
	if w = serve(f.h.ListMissions, "GET", "/v1/agent-missions?state=bogus", "", acct); w.Code != 400 {
		t.Fatalf("bad state: %d", w.Code)
	}
	stranger := acct
	stranger.ID = "00000000-0000-4000-8000-00000000dead"
	if w = serve(f.h.GetMission, "GET", "/", m.ID, stranger); w.Code != 404 {
		t.Fatalf("other account read: %d", w.Code)
	}
	if w = serve(f.h.CancelMission, "POST", "/", m.ID, stranger); w.Code != 404 {
		t.Fatalf("other account cancel: %d", w.Code)
	}
	var got api.AgentMission
	if w = serve(f.h.CancelMission, "POST", "/", m.ID, acct); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.State != "cancelled" {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
	if w = serve(f.h.CancelMission, "POST", "/", m.ID, acct); w.Code != 200 {
		t.Fatalf("repeat cancel: %d", w.Code)
	}
	if text := f.call(t, "root", "handoff", "late", map[string]any{"agent": "other-app", "task": "x"}); !strings.HasPrefix(text, "mission_closed") {
		t.Fatal(text)
	}
	var events api.AgentMissionEventList
	w = serve(f.h.MissionEvents, "GET", "/v1/agent-missions/x/events?after=0", m.ID, acct)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &events) != nil || len(events.Events) != 2 ||
		events.Events[0].Kind != "started" || events.Events[1].Kind != "cancelled" {
		t.Fatalf("events: %d %s", w.Code, w.Body)
	}
}

// Slice 1c: a mission's spend counts its sandbox sessions' VM time and AI
// gateway calls tagged with the mission. Once the recorded spend reaches the
// budget, new work waits until the owner raises it.
func TestMissionBudget(t *testing.T) {
	f := newMissionFixture(t)
	bindAgentTestQueue(t, f)
	if text := f.call(t, "root", "start_mission", "none", map[string]any{"title": "No budget"}); !strings.Contains(text, "budget_cents is required") {
		t.Fatal(text)
	}
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 100, "title": "Capped"}), "open")
	tag := "mission=" + m.ID
	if text := f.call(t, "root", "get_mission", "read", map[string]any{}); !strings.Contains(text, `"ai_tag":"`+tag+`"`) || !strings.Contains(text, `"budget_cents":100`) {
		t.Fatal(text)
	}
	ctx := t.Context()
	sb, err := f.store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: callbackAccount, Kind: "ephemeral", Preset: "codex", RAMMB: 1024,
		NetworkMode: "registries", IdleTimeoutSec: 600, ExpiresAt: f.now.Add(time.Hour), QueuedMax: 100})
	if err != nil {
		t.Fatal(err)
	}
	// One GB-hour of session VM time: 5,000 millicents at the overage rate.
	f.sql(t, `INSERT INTO sandbox_session_usage (sandbox_id, account_id, method, samples, expected_samples,
		measured_ms, paused_ms, frozen_ms, private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot)
		VALUES ($1, $2, 1, 1, 1, 1000, 0, 0, 3686400000, 3686400000, 3686400000, 1024, true)`, sb.ID, callbackAccount)
	f.sql(t, `INSERT INTO agent_mission_work (mission_id, kind, endpoint_id, thread_id, call_id, app_id, app, depth, units, refs, issued_at, state, created_at)
		VALUES ($1, 'sandbox', $2, 'root', 'sb-call', $3, 'my-api', 0, 1, ARRAY[$4::text], $5, 'started', $5)`, m.ID, eventEndpoint, eventApp, sb.ID, f.now)
	// $1.00 of model calls tagged with the mission, and some that were not.
	integration := "77777777-7777-4777-8777-777777777777"
	f.sql(t, `INSERT INTO outbound_integrations (id, account_id, name, origin, token_hash, rate_per_second, burst, max_in_flight,
		request_timeout_ms, enabled, provider_auth_mode, allowed_methods, allowed_path_prefixes, credential_source, owner_kind)
		VALUES ($1, $2, 'models', 'https://api.example.com', $3, 1, 1, 1, 1000, true, 'managed', ARRAY['POST']::text[], ARRAY['/v1']::text[], 'operator_env', 'operator')`,
		integration, callbackAccount, make([]byte, 32))
	f.sql(t, `INSERT INTO outbound_ai_tag_usage_daily (integration_id, usage_date, tag, requests, cost_millicents)
		VALUES ($1, $2::date, $3, 4, 100000), ($1, $2::date, 'mission=~other', 9, 900000)`, integration, f.now.UTC().Format(time.DateOnly), tag)

	// Under budget, work is admitted; the sweep then records the spend.
	handoffID(t, f.call(t, "root", "handoff", "before", map[string]any{"agent": "other-app", "task": "a"}), "pending")
	f.deliverHandoff(t, 1)
	got := mission(t, f.call(t, "root", "get_mission", "after", map[string]any{}), "open")
	if text := f.call(t, "root", "get_mission", "after-2", map[string]any{}); !strings.Contains(text, `"spent_cents":105`) || !strings.Contains(text, `"budget_reached":true`) {
		t.Fatalf("%+v %s", got, text)
	}
	// Slice 1d: over the budget, a call waits unanswered for a person.
	f.h.ResumeCaller = func(context.Context, string, string) (*agents.CallbackCaller, error) { return &f.caller, nil }
	f.h.MissionReviewBase = "https://cli.example.test/cli-auth?agent_mission="
	f.park(t, "root", "handoff", "over", map[string]any{"agent": "other-app", "task": "b"})
	f.park(t, "root", "enqueue", "job", map[string]any{"queue": "jobs", "payload": map[string]any{"n": 1}})
	if _, err := f.h.DeliverHandoffs(ctx); err != nil {
		t.Fatal(err)
	}
	if text := f.resultFor(t, "over"); text != "" {
		t.Fatalf("a waiting call was answered before a decision: %s", text)
	}
	// People are told once for this budget.
	var url string
	if err := f.pool.QueryRow(ctx, `SELECT review_url FROM agent_mission_budget_notices WHERE mission_id = $1 AND budget_cents = 100 AND state = 'pending'`, m.ID).Scan(&url); err != nil ||
		url != f.h.MissionReviewBase+m.ID {
		t.Fatalf("notice: %q %v", url, err)
	}
	// The review page finds the mission's owner by its ID alone.
	if owner, org, err := f.h.Store.(*agentstore.Store).MissionOwner(ctx, m.ID); err != nil || owner != f.caller.Account.ID || org == "" {
		t.Fatalf("mission owner = %q %q %v", owner, org, err)
	}
	if _, _, err := f.h.Store.(*agentstore.Store).MissionOwner(ctx, "not-a-uuid"); !errors.Is(err, agentstore.ErrNotFound) {
		t.Fatalf("bad id owner: %v", err)
	}

	acct := f.caller.Account
	serve := func(fn func(http.ResponseWriter, *http.Request, state.Account), method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/", strings.NewReader(body))
		r.SetPathValue("id", m.ID)
		w := httptest.NewRecorder()
		fn(w, r, acct)
		return w
	}
	var read api.AgentMission
	if w := serve(f.h.GetMission, "GET", ""); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &read) != nil || read.Cost == nil ||
		read.Cost.TotalMillicents != 105000 || !read.BudgetReached || read.AITag != tag || read.WaitingCalls != 2 {
		t.Fatalf("owner read: %d %s", w.Code, w.Body)
	}
	want := []api.AgentMissionCostItem{{Source: "model_tagged", Millicents: 100000}, {App: "my-api", Source: "sandbox", Millicents: 5000}}
	if !slices.Equal(read.Cost.Items, want) {
		t.Fatalf("cost items %+v", read.Cost.Items)
	}
	if w := serve(f.h.RaiseMissionBudget, "POST", `{"budget_cents":100}`); w.Code != 400 {
		t.Fatalf("same budget: %d %s", w.Code, w.Body)
	}
	if w := serve(f.h.RaiseMissionBudget, "POST", `{"budget_cents":200}`); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &read) != nil ||
		read.BudgetReached || read.BudgetCents != 200 {
		t.Fatalf("raise: %d %s", w.Code, w.Body)
	}
	// Raised, a call that cannot run just now keeps waiting.
	resume := f.h.ResumeCaller
	f.h.ResumeCaller = func(context.Context, string, string) (*agents.CallbackCaller, error) {
		return nil, errors.New("database away")
	}
	if _, err := f.h.DeliverHandoffs(ctx); err != nil {
		t.Fatal(err)
	}
	if text := f.resultFor(t, "over"); text != "" {
		t.Fatalf("answered although it never ran: %s", text)
	}
	f.h.ResumeCaller = resume
	f.now = f.now.Add((api.AgentMissionParkedLeaseSeconds + 1) * time.Second)
	// Then the waiting calls run and are answered as usual.
	if _, err := f.h.DeliverHandoffs(ctx); err != nil {
		t.Fatal(err)
	}
	handoffID(t, f.resultFor(t, "over"), "pending")
	if text := f.resultFor(t, "job"); text == "" || strings.Contains(text, "mission_budget_reached") {
		t.Fatalf("resumed job: %q", text)
	}
	handoffID(t, f.call(t, "root", "handoff", "resumed", map[string]any{"agent": "other-app", "task": "c"}), "pending")

	// Cancelled instead, a waiting call is answered mission_closed.
	f.sql(t, `UPDATE agent_missions SET budget_reached_at = now() WHERE id = $1`, m.ID)
	f.park(t, "root", "handoff", "late", map[string]any{"agent": "other-app", "task": "d"})
	if w := serve(f.h.CancelMission, "POST", ""); w.Code != 200 {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
	if _, err := f.h.DeliverHandoffs(ctx); err != nil {
		t.Fatal(err)
	}
	if text := f.resultFor(t, "late"); !strings.HasPrefix(text, "mission_closed") {
		t.Fatalf("waiting call of a cancelled mission: %q", text)
	}
	kinds := strings.Join(f.timeline(t, "root"), ",")
	for _, k := range []string{"budget_reached", "refused:mission_budget_reached", "budget_raised"} {
		if !strings.Contains(kinds, k) {
			t.Fatalf("timeline lacks %s: %s", k, kinds)
		}
	}
}

// park invokes a tool that must wait for a budget decision: acknowledged,
// with no result.
func (f *eventFixture) park(t *testing.T, thread, name, id string, args any) {
	t.Helper()
	token, code := f.issue(t, callbackAccount, api.CreateAgentCallbackRequest{EndpointID: eventEndpoint, ThreadID: thread})
	if code != 201 {
		t.Fatalf("issue %d", code)
	}
	inv := invocation(token, thread, id, args)
	inv["operation"] = "gregale_" + name
	if code := f.invokeAs(t, inv, &f.caller); code != 200 {
		t.Fatalf("invoke %s: %d", name, code)
	}
	if text := f.resultFor(t, id); text != "" {
		t.Fatalf("%s was answered at once: %s", id, text)
	}
}

// resultFor is the latest tool result of call id, or "".
func (f *eventFixture) resultFor(t *testing.T, id string) string {
	t.Helper()
	for i := len(f.inbox.messages) - 1; i >= 0; i-- {
		var r struct{ Type, ID string }
		if json.Unmarshal(f.inbox.messages[i].Data, &r) == nil && r.Type == "tool_result" && r.ID == id {
			return resultText(t, f.inbox.messages[i])
		}
	}
	return ""
}

// adr: 20261224162000 — a mission's run that fans out has no spend of its
// own, so its members' counts.
func TestMissionCountsFanoutSpend(t *testing.T) {
	f := newMissionFixture(t)
	bindAgentTestQueue(t, f)
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"budget_cents": 100, "title": "Fans out"}), "open")
	const parent, member, agent = "aaaaaaaa-0000-4000-8000-000000000001", "aaaaaaaa-0000-4000-8000-000000000002", "aaaaaaaa-0000-4000-8000-000000000003"
	f.sql(t, `INSERT INTO agents (id, account_id, name, latest_version) VALUES ($1, $2, 'fans', 1)`, agent, callbackAccount)
	f.sql(t, `INSERT INTO agent_versions (agent_id, version, account_id, harness_preset, prompt_template, timeout_sec) VALUES ($1, 1, $2, 'codex', 'go', 60)`, agent, callbackAccount)
	for _, id := range []string{parent, member} {
		f.sql(t, `INSERT INTO agent_runs (id, account_id, agent_id, agent_version, trigger, timeout_sec) VALUES ($1, $2, $3, 1, 'api', 60)`, id, callbackAccount, agent)
	}
	f.sql(t, `INSERT INTO agent_run_fanouts (run_id, account_id, spec) VALUES ($1, $2, '{"count":2}')`, parent, callbackAccount)
	f.sql(t, `INSERT INTO agent_run_fanout_members (run_id, fanout_run_id, account_id, role, ordinal) VALUES ($1, $2, $3, 'candidate', 1)`, member, parent, callbackAccount)
	f.sql(t, `INSERT INTO agent_run_ai_spend (run_id, account_id, spent_millicents, calls) VALUES ($1, $2, 700, 1)`, member, callbackAccount)
	f.sql(t, `INSERT INTO agent_mission_work (mission_id, kind, endpoint_id, thread_id, call_id, app_id, app, depth, units, refs, issued_at, state, created_at)
		VALUES ($1, 'run', $2, 'root', 'run-call', $3, 'my-api', 0, 1, ARRAY[$4::text], $5, 'started', $5)`, m.ID, eventEndpoint, eventApp, parent, f.now)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.SetPathValue("id", m.ID)
	w := httptest.NewRecorder()
	f.h.GetMission(w, r, f.caller.Account)
	var read api.AgentMission
	if err := json.Unmarshal(w.Body.Bytes(), &read); err != nil || read.Cost == nil ||
		!slices.Equal(read.Cost.Items, []api.AgentMissionCostItem{{App: "my-api", Source: "run_model", Millicents: 700}}) {
		t.Fatalf("cost: %d %s %v", w.Code, w.Body, err)
	}
}
