package agentsessions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workflowstart"
)

type deployedWorkflow struct{ workflowstart.Store }

func (deployedWorkflow) LiveDeploymentForScope(context.Context, string, string) (state.Deployment, error) {
	return state.Deployment{ID: uuid.NewString(), Workflows: json.RawMessage(`[{"name":"repair","code":{"path":"/run","agent_session":true}},{"name":"dag","steps":[]}]`)}, nil
}

func service(t *testing.T) (Handler, Scope) {
	t.Helper()
	pool := pgtest.Open(t)
	ctx := t.Context()
	scope := Scope{uuid.NewString(), uuid.NewString(), "repair"}
	_, err := pool.Exec(ctx, `CREATE TABLE accounts(id uuid PRIMARY KEY);
 CREATE TABLE apps(id uuid PRIMARY KEY);
 CREATE TABLE deployments(id uuid PRIMARY KEY,scope text);
 CREATE TABLE workflow_runs(
 id uuid PRIMARY KEY,app_id uuid,platform_tenant_id uuid,deployment_id uuid,
 workflow_name text,status text,input jsonb,output jsonb,definition_snapshot jsonb,scheduled_for timestamptz,cancelled_at timestamptz,
 created_at timestamptz DEFAULT now(),updated_at timestamptz DEFAULT now());
 CREATE TABLE workflow_steps(run_id uuid,step_name text,status text,attempt integer DEFAULT 1,input jsonb,output jsonb,started_at timestamptz DEFAULT now(),PRIMARY KEY(run_id,step_name));
 CREATE TABLE workflow_events(id uuid PRIMARY KEY,run_id uuid,event_name text,payload jsonb,received_at timestamptz);`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `WITH a AS (INSERT INTO accounts VALUES ($1)) INSERT INTO apps VALUES ($2)`, scope.Account, scope.App); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"20261218180321100_workflow_agent_sessions.sql", "20261218180321200_workflow_agent_drafts.sql"} {
		migration, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(ctx, strings.Split(string(migration), "-- +goose Down")[0]); err != nil {
			t.Fatal(err)
		}
	}
	return Handler{Sessions: Store{pool}, Workflows: deployedWorkflow{}}, scope
}

func call(h Handler, s Scope, method, id, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/", strings.NewReader(body))
	req.SetPathValue("name", s.Workflow)
	req.SetPathValue("session", id)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	h.Serve(w, req, state.Account{ID: s.Account, Plan: api.PlanPro}, state.App{ID: s.App})
	return w
}

func check(t *testing.T, r *httptest.ResponseRecorder, status int, v any) {
	t.Helper()
	if r.Code != status {
		t.Fatalf("HTTP %d, expected %d: %s", r.Code, status, r.Body.String())
	}
	if v != nil {
		if err := json.Unmarshal(r.Body.Bytes(), v); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionAdmission(t *testing.T) {
	h, s := service(t)
	ctx, pool := t.Context(), h.Sessions.Pool
	opts := `{"budget":{"maxRuns":4,"maxCostUSD":1,"maxTokens":500,"maxToolCalls":9,"maxSandboxJobs":4}}`
	var session Session
	check(t, call(h, s, "POST", "", "create", opts), 201, &session)
	id := session.ID
	check(t, call(h, s, "POST", "", "create", opts), 201, &session)
	if session.ID != id || session.State != "ready" {
		t.Fatal(session)
	}
	check(t, call(h, s, "POST", "", "create", "{}"), 409, nil)
	for _, foreign := range []Scope{{uuid.NewString(), s.App, s.Workflow}, {s.Account, uuid.NewString(), s.Workflow}, {s.Account, s.App, "other"}} {
		check(t, call(h, foreign, "GET", id, "", ""), 404, nil)
	}
	msg := `{"message":"fix addition"}`
	const n = 6
	var wg sync.WaitGroup
	replies := make([]*httptest.ResponseRecorder, n)
	for i := range replies {
		wg.Add(1)
		go func() { defer wg.Done(); replies[i] = call(h, s, "POST", id, "same", msg) }()
	}
	wg.Wait()
	var first Turn
	for _, r := range replies {
		var v Turn
		check(t, r, 202, &v)
		if first.RunID != "" && first.RunID != v.RunID {
			t.Fatal("duplicate workflow run")
		}
		first = v
	}
	check(t, call(h, s, "POST", id, "same", `{"message":"different"}`), 409, nil)
	check(t, call(h, s, "POST", id, "other", msg), 409, nil)
	check(t, call(h, s, "DELETE", id, "", ""), 409, nil)
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM workflow_runs").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	snap := uuid.NewString()
	finish := func(run string) {
		t.Helper()
		data := map[string]any{"sessionId": id, "text": "fixed", "stopReason": "end_turn", "snapshotId": snap,
			"used": Usage{Tokens: 100, EstimatedCostUSD: 0.5, ToolCalls: 3, SandboxJobs: 1}}
		if _, err := pool.Exec(ctx, `UPDATE workflow_runs SET status='succeeded', output=$2 WHERE id=$1`, run, data); err != nil {
			t.Fatal(err)
		}
	}
	finish(first.RunID)
	for range 2 {
		check(t, call(h, s, "GET", id, "", ""), 200, &session)
		if session.State != "ready" || session.Used.Tokens != 100 || session.SnapshotID != snap {
			t.Fatalf("%+v", session)
		}
	}
	var second Turn
	check(t, call(h, s, "POST", id, "other", `{"message":"add regression test"}`), 202, &second)
	var input Context
	if err := pool.QueryRow(ctx, "SELECT input FROM workflow_runs WHERE id=$1", second.RunID).Scan(&input); err != nil {
		t.Fatal(err)
	}
	if input.Message != "add regression test" || input.SessionID != id || input.SnapshotID != snap || len(input.History) != 1 || input.History[0].Text != "fixed" ||
		input.Remaining != (Limits{MaxRuns: 3, MaxCostUSD: 0.5, MaxTokens: 400, MaxToolCalls: 6, MaxSandboxJobs: 3}) {
		t.Fatal(input)
	}
	finish(second.RunID)
	check(t, call(h, s, "GET", id, "", ""), 200, &session)
	if session.State != "exhausted" || session.Used.EstimatedCostUSD != 1 {
		t.Fatal(session)
	}
	check(t, call(h, s, "POST", id, "third", msg), 409, nil)
	check(t, call(h, s, "POST", id, "same", msg), 202, &second)
	if second.RunID != first.RunID {
		t.Fatal(second)
	}
}

func TestSessionExpiryAndRollback(t *testing.T) {
	h, s := service(t)
	ctx := t.Context()
	var sess Session
	check(t, call(h, s, "POST", "", "", "{}"), 400, nil)
	check(t, call(h, s, "POST", "", "invalid", `{"lifetimeSeconds":-1}`), 400, nil)
	for _, body := range []string{`{"budget":{"maxCostUSD":0}}`, `{"budget":{"maxTokens":null}}`, `{"budget":{"other":1}}`} {
		check(t, call(h, s, "POST", "", "invalid", body), 400, nil)
	}
	check(t, call(h, s, "POST", "", "ok", "{}"), 201, &sess)
	_, _, err := h.Sessions.Send(ctx, s, sess.ID, "key", "msg", func(tx pgx.Tx, _ []byte) (string, error) {
		if _, err := tx.Exec(ctx, "INSERT INTO workflow_runs(id) VALUES(gen_random_uuid())"); err != nil {
			t.Fatal(err)
		}
		return "", state.ErrWorkflowRunQuotaExceeded
	})
	if !errors.Is(err, state.ErrWorkflowRunQuotaExceeded) {
		t.Fatal(err)
	}
	var count int
	if err = h.Sessions.Pool.QueryRow(ctx, "SELECT count(*) FROM workflow_runs").Scan(&count); err != nil || count != 0 {
		t.Fatal(err, count)
	}
	check(t, call(h, s, "GET", sess.ID, "", ""), 200, &sess)
	if len(sess.Turns) != 0 {
		t.Fatal(sess)
	}
	check(t, call(h, s, "DELETE", sess.ID, "", ""), 200, &sess)
	if sess.State != "closed" {
		t.Fatal(sess)
	}
	check(t, call(h, s, "POST", sess.ID, "key", `{"message":"msg"}`), 409, nil)
	check(t, call(h, s, "POST", "", "expiry", "{}"), 201, &sess)
	if _, err = h.Sessions.Pool.Exec(ctx, `UPDATE workflow_agent_sessions SET expires_at=now()-interval '1 minute' WHERE id=$1`, sess.ID); err != nil {
		t.Fatal(err)
	}
	check(t, call(h, s, "GET", sess.ID, "", ""), 200, &sess)
	if sess.State != "expired" {
		t.Fatal(sess)
	}
	check(t, call(h, s, "POST", sess.ID, "key", `{"message":"msg"}`), 409, nil)
}

func TestUntrustedSessionReports(t *testing.T) {
	for _, raw := range []string{`{}`, `{"sessionId":"x","text":"ok","used":{}}`, `{"sessionId":"x","text":"bad","used":{"toolCalls":-1,"sandboxJobs":0}}`} {
		r := record{Session: Session{ID: "x", SnapshotID: "existing", Budget: Limits{MaxCostUSD: 1}}}
		turn := Turn{Status: "succeeded"}
		r.finish(&turn, []byte(raw), nil)
		if r.State != "incomplete" || r.SnapshotID != "existing" || r.Used != (Usage{}) {
			t.Fatal(r)
		}
	}
}

func TestMeteredSessionAccountsFailedTurnsFromJournal(t *testing.T) {
	h, s := service(t)
	ctx, pool := t.Context(), h.Sessions.Pool
	var session Session
	check(t, call(h, s, "POST", "", "create", `{"budget":{"maxRuns":5,"maxCostUSD":1,"maxTokens":1000,"maxToolCalls":5,"maxSandboxJobs":3}}`), 201, &session)
	id := session.ID
	steps := func(run string, rows ...[3]string) {
		t.Helper()
		for _, row := range rows {
			if _, err := pool.Exec(ctx, `INSERT INTO workflow_steps(run_id,step_name,status,output) VALUES($1,$2,$3,$4)`, run, row[0], row[1], row[2]); err != nil {
				t.Fatal(err)
			}
		}
	}
	end := func(run, status string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE workflow_runs SET status=$2, cancelled_at=CASE WHEN $2='cancelled' THEN now() END WHERE id=$1`, run, status); err != nil {
			t.Fatal(err)
		}
	}
	// Cancelled while waiting for approval: both model turns settled.
	var first Turn
	check(t, call(h, s, "POST", id, "one", `{"message":"fix"}`), 202, &first)
	steps(first.RunID,
		[3]string{"agent.review.budget.start", "succeeded", `{"limits":{"pricing":{"inputUSDPerMillionTokens":1000,"outputUSDPerMillionTokens":2000}}}`},
		[3]string{"agent.review.turn.1", "succeeded", `{"tool_calls":[{"id":"a"},{"id":"b"}],"usage":{"input_tokens":100,"output_tokens":50}}`},
		[3]string{"agent.review.tool.1.0", "succeeded", `{"content":"ok","isError":false,"sandbox":true}`},
		[3]string{"agent.review.tool.2.0", "succeeded", `{"content":"plain tools are not sandbox jobs"}`},
		[3]string{"agent.review.tool.1.1.submit", "succeeded", `{}`},
		[3]string{"agent.review.tool.1.1.status", "succeeded", `{}`},
		[3]string{"agent.review.turn.2", "succeeded", `{"tool_calls":[{"id":"c"}],"usage":{"input_tokens":10,"output_tokens":5}}`})
	end(first.RunID, "cancelled")
	check(t, call(h, s, "GET", id, "", ""), 200, &session)
	want := Usage{Tokens: 165, EstimatedCostUSD: (110*1000.0 + 55*2000.0) / 1e6, ToolCalls: 3, SandboxJobs: 2}
	if session.State != "ready" || session.Used != want {
		t.Fatalf("%+v", session)
	}
	var page historyPage
	check(t, call(h, s, "GET", "", "", ""), 200, &page)
	if len(page.Items) != 1 || page.Items[0].State != "ready" {
		t.Fatalf("%+v", page)
	}
	// The cancelled turn can be retried, with the journaled spend deducted.
	retry, _, err := h.Sessions.send(ctx, s, id, "retry", "", first.RunID, func(tx pgx.Tx, input []byte) (string, error) {
		var c Context
		if err := json.Unmarshal(input, &c); err != nil {
			t.Fatal(err)
		}
		if c.Message != "fix" || c.Remaining.MaxTokens != 835 || c.Remaining.MaxToolCalls != 2 || c.Remaining.MaxSandboxJobs != 1 {
			t.Fatalf("%+v", c)
		}
		run := uuid.NewString()
		_, err := tx.Exec(ctx, `INSERT INTO workflow_runs(id,app_id,workflow_name,status) VALUES($1,$2,$3,'running')`, run, s.App, s.Workflow)
		return run, err
	})
	if err != nil || retry.RetryOf != first.RunID {
		t.Fatal(retry, err)
	}
	// A second agent in the run is priced by its own budget.start.
	steps(retry.RunID,
		[3]string{"agent.review.budget.start", "succeeded", `{"limits":{"pricing":{"inputUSDPerMillionTokens":1000,"outputUSDPerMillionTokens":1000}}}`},
		[3]string{"agent.review.turn.1", "succeeded", `{"usage":{"input_tokens":10,"output_tokens":10}}`},
		[3]string{"agent.coder.budget.start", "succeeded", `{"limits":{"pricing":{"inputUSDPerMillionTokens":0,"outputUSDPerMillionTokens":0}}}`},
		[3]string{"agent.coder.turn.1", "succeeded", `{"usage":{"input_tokens":5,"output_tokens":5}}`})
	end(retry.RunID, "failed")
	check(t, call(h, s, "GET", id, "", ""), 200, &session)
	want.Tokens += 30
	want.EstimatedCostUSD += 20 * 1000.0 / 1e6
	if session.State != "ready" || session.Used != want {
		t.Fatalf("%+v %+v", session.Used, want)
	}
	third, _, err := h.Sessions.send(ctx, s, id, "third", "again", "", func(tx pgx.Tx, _ []byte) (string, error) {
		run := uuid.NewString()
		_, err := tx.Exec(ctx, `INSERT INTO workflow_runs(id,app_id,workflow_name,status) VALUES($1,$2,$3,'running')`, run, s.App, s.Workflow)
		return run, err
	})
	if err != nil {
		t.Fatal(err)
	}
	// A cancelled run that is somehow still active keeps the session running.
	if _, err = pool.Exec(ctx, `UPDATE workflow_runs SET cancelled_at=now() WHERE id=$1`, third.RunID); err != nil {
		t.Fatal(err)
	}
	check(t, call(h, s, "GET", id, "", ""), 200, &session)
	if session.State != "running" {
		t.Fatalf("%+v", session)
	}
	// A model step that never settled may have spent anything.
	steps(third.RunID, [3]string{"agent.review.turn.1", "running", `null`})
	end(third.RunID, "failed")
	check(t, call(h, s, "GET", id, "", ""), 200, &session)
	if session.State != "incomplete" || session.Used != want {
		t.Fatalf("%+v", session)
	}
}

func TestJournalSpendFailsClosed(t *testing.T) {
	priced := Limits{MaxCostUSD: 1}
	for name, c := range map[string]struct {
		j journalTally
		b Limits
	}{
		"unsettled turn":       {journalTally{unsettled: 1, usage: []byte(`[]`), prices: []byte(`[]`)}, Limits{MaxToolCalls: 1}},
		"missing usage":        {journalTally{usage: []byte(`[{"input_tokens":1}]`), prices: []byte(`[]`)}, Limits{MaxTokens: 10}},
		"no pricing":           {journalTally{usage: []byte(`[{"input_tokens":1,"output_tokens":1}]`), prices: []byte(`[]`)}, priced},
		"more jobs than calls": {journalTally{calls: 1, started: 2, usage: []byte(`[]`), prices: []byte(`[]`)}, Limits{MaxSandboxJobs: 5}},
		"negative usage":       {journalTally{usage: []byte(`[{"input_tokens":-1,"output_tokens":1}]`), prices: []byte(`[]`)}, Limits{MaxTokens: 10}},
	} {
		if got := c.j.spent(c.b); got != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// No model call ran: nothing was spent, so nothing needs pricing.
	if got := (journalTally{usage: []byte(`[]`), prices: []byte(`[]`)}).spent(priced); got == nil || *got != (Usage{}) {
		t.Fatal(got)
	}
}

// A retried message gets its recorded turn even after the workflow was
// redeployed away or the runtime switched off.
func TestMessageReplayBeforeStartGates(t *testing.T) {
	h, s := service(t)
	var session Session
	check(t, call(h, s, "POST", "", "create", "{}"), 201, &session)
	var first, again Turn
	check(t, call(h, s, "POST", session.ID, "same", `{"message":"fix"}`), 202, &first)
	h.RuntimeDisabled = true
	r := call(h, s, "POST", session.ID, "same", `{"message":"fix"}`)
	check(t, r, 202, &again)
	if again.RunID != first.RunID || r.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatal(again, r.Header())
	}
	check(t, call(h, s, "POST", session.ID, "same", `{"message":"other"}`), 409, nil)
	if r = call(h, s, "POST", session.ID, "fresh", `{"message":"fix"}`); r.Code == 202 {
		t.Fatal("a new key passed the disabled runtime")
	}
}

func TestCreateRequiresOptedInWorkflowAndCap(t *testing.T) {
	h, s := service(t)
	ctx := t.Context()
	for _, name := range []string{"dag", "missing"} {
		check(t, call(h, Scope{s.Account, s.App, name}, "POST", "", "create", "{}"), 404, nil)
	}
	h.RuntimeDisabled = true
	if r := call(h, s, "POST", "", "create", "{}"); r.Code == 201 {
		t.Fatal("created with the runtime disabled")
	}
	h.RuntimeDisabled = false
	var first, replayed Session
	check(t, call(h, s, "POST", "", "create", "{}"), 201, &first)
	// A lost-response retry still gets its session after the runtime is off.
	h.RuntimeDisabled = true
	check(t, call(h, s, "POST", "", "create", "{}"), 201, &replayed)
	if replayed.ID != first.ID {
		t.Fatal(replayed)
	}
	h.RuntimeDisabled = false
	if _, err := h.Sessions.Pool.Exec(ctx, `INSERT INTO workflow_agent_sessions(account_id,app_id,workflow_name,create_key,fingerprint,expires_at,data)
 SELECT $1,$2,$3,decode(lpad(to_hex(n),8,'0'),'hex'),'\x00',now()+interval '1 day','{}' FROM generate_series(1,$4::int-1) n`,
		s.Account, s.App, s.Workflow, api.AgentSessionsLivePerApp); err != nil {
		t.Fatal(err)
	}
	var problem api.Problem
	check(t, call(h, s, "POST", "", "other", "{}"), 403, &problem)
	if problem.Limit == nil || *problem.Limit != api.AgentSessionsLivePerApp || problem.Observed == nil || *problem.Observed != api.AgentSessionsLivePerApp+1 {
		t.Fatalf("%+v", problem)
	}
	// A replay of an admitted create is not a new session.
	var again Session
	check(t, call(h, s, "POST", "", "create", "{}"), 201, &again)
	if again.ID != first.ID {
		t.Fatal(again)
	}
	// Expired sessions free their slot.
	if _, err := h.Sessions.Pool.Exec(ctx, `UPDATE workflow_agent_sessions SET expires_at=now()-interval '1 minute' WHERE id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	check(t, call(h, s, "POST", "", "other", "{}"), 201, nil)
}

func TestMessageReplayAfterPlanDowngrade(t *testing.T) {
	h, s := service(t)
	var session Session
	check(t, call(h, s, "POST", "", "create", "{}"), 201, &session)
	var first, again Turn
	check(t, call(h, s, "POST", session.ID, "same", `{"message":"fix"}`), 202, &first)
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"message":"fix"}`))
	req.SetPathValue("name", s.Workflow)
	req.SetPathValue("session", session.ID)
	req.Header.Set("Idempotency-Key", "same")
	w := httptest.NewRecorder()
	h.Serve(w, req, state.Account{ID: s.Account, Plan: api.PlanFree}, state.App{ID: s.App})
	check(t, w, 202, &again)
	if again.RunID != first.RunID {
		t.Fatal(again)
	}
	req = httptest.NewRequest("POST", "/", strings.NewReader(`{"message":"fix"}`))
	req.SetPathValue("name", s.Workflow)
	req.SetPathValue("session", session.ID)
	req.Header.Set("Idempotency-Key", "fresh")
	w = httptest.NewRecorder()
	h.Serve(w, req, state.Account{ID: s.Account, Plan: api.PlanFree}, state.App{ID: s.App})
	if w.Code == 202 {
		t.Fatal("a new message passed the plan gate")
	}
}
