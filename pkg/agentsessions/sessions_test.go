package agentsessions

import (
	"context"
	"encoding/json"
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
	return state.Deployment{ID: uuid.NewString(), Workflows: json.RawMessage(`[{"name":"repair","code":{"path":"/run"}},{"name":"dag","steps":[]}]`)}, nil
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
	for _, name := range []string{"20261217203930000_workflow_agent_sessions.sql", "20261217213259656_workflow_agent_drafts.sql"} {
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
	if err != state.ErrWorkflowRunQuotaExceeded {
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
		r.finish(&turn, []byte(raw))
		if r.State != "incomplete" || r.SnapshotID != "existing" || r.Used != (Usage{}) {
			t.Fatal(r)
		}
	}
}
