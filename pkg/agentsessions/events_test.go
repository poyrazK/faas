package agentsessions

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workflowcode"
)

func step(t *testing.T, h Handler, run string, seq int, name string, output json.RawMessage) {
	t.Helper()
	d := workflowcode.Descriptor{Kind: workflowcode.KindStep, Seq: seq}
	status := "succeeded"
	if strings.Contains(name, ".approval.") {
		d.Kind, d.Event, d.TimeoutMS = workflowcode.KindEvent, name, 120000
		status = "awaiting_event"
	}
	_, err := h.Sessions.Pool.Exec(t.Context(), `INSERT INTO workflow_steps(run_id,step_name,status,input,output)
 VALUES($1,$2,$3,$4,$5)`, run, name, status, workflowcode.EncodeDescriptor(d), output)
	if err != nil {
		t.Fatal(err)
	}
}

func runCall(h Handler, s Scope, method, id, run, route, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/runs/"+run+"/"+route, strings.NewReader(body))
	req.SetPathValue("name", s.Workflow)
	req.SetPathValue("session", id)
	req.SetPathValue("run", run)
	if strings.HasPrefix(route, "approvals/") {
		req.SetPathValue("approval", strings.TrimPrefix(route, "approvals/"))
	}
	if method == "GET" {
		req.Header.Set("Last-Event-ID", key)
	} else {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	h.Serve(w, req, state.Account{ID: s.Account, Plan: api.PlanPro}, state.App{ID: s.App})
	return w
}

func fixture(t *testing.T) (Handler, Scope, string, string) {
	t.Helper()
	h, s := service(t)
	var sess Session
	check(t, call(h, s, "POST", "", "create", "{}"), 201, &sess)
	var turn Turn
	check(t, call(h, s, "POST", sess.ID, "send", `{"message":"fix"}`), 202, &turn)
	return h, s, sess.ID, turn.RunID
}

func TestApprovalControls(t *testing.T) {
	h, s, id, run := fixture(t)
	ctx := t.Context()
	name := "agent.repair.approval.1.0"
	path := "approvals/" + name
	step(t, h, run, 0, "session.verify", json.RawMessage("2"))
	step(t, h, run, 1, "agent.repair.turn.1", json.RawMessage(`{"message":"private","tool_calls":[{"name":"write_file","input":{"path":"sum.js","content":"private-input"}}],"usage":{"input_tokens":12,"output_tokens":3}}`))
	step(t, h, run, 2, name, nil)
	if _, err := h.Sessions.Pool.Exec(ctx, "UPDATE workflow_runs SET status='awaiting_event' WHERE id=$1", run); err != nil {
		t.Fatal(err)
	}
	events, ended, err := h.Sessions.page(ctx, s, id, Turn{RunID: run, Status: "running"}, 0)
	if err != nil || ended || len(events) != 4 || events[3].Type != "approval.requested" || events[3].Data["approvalId"] != run+":"+name {
		t.Fatal(events, ended, err)
	}
	data, _ := json.Marshal(events)
	if strings.Contains(string(data), "private") {
		t.Fatal("leaked arguments")
	}
	var item approval
	check(t, runCall(h, s, "GET", id, run, path, "", ""), 200, &item)
	if item.Tool != "write_file" || !strings.Contains(string(item.Input), "private-input") {
		t.Fatal(item)
	}
	check(t, runCall(h, s, "POST", id, run, path, "a", "{}"), 400, nil)
	check(t, runCall(h, s, "POST", id, run, "approvals/agent.repair.approval.1.1", "a", `{"approved":true}`), 409, nil)
	check(t, runCall(h, s, "GET", id, uuid.NewString(), "events", "", ""), 404, nil)
	check(t, runCall(h, s, "POST", uuid.NewString(), run, path, "a", `{"approved":true}`), 404, nil)
	var wg sync.WaitGroup
	answers := []string{`{"approved":true}`, `{"approved":false,"reason":"try again"}`}
	codes := [2]int{}
	for i := range answers {
		wg.Add(1)
		go func() { defer wg.Done(); codes[i] = runCall(h, s, "POST", id, run, path, "a", answers[i]).Code }()
	}
	wg.Wait()
	if codes[0]+codes[1] != 609 || codes[0] != 200 && codes[1] != 200 {
		t.Fatal(codes)
	}
	for i, answer := range answers {
		check(t, runCall(h, s, "POST", id, run, path, "again", answer), codes[i], nil)
	}
	check(t, runCall(h, s, "GET", id, run, path, "", ""), 409, nil)
	var count int
	var status string
	if err := h.Sessions.Pool.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM workflow_events WHERE run_id=$1) FROM workflow_runs WHERE id=$1`, run).Scan(&status, &count); err != nil || count != 1 || status != "pending" {
		t.Fatal(err, count, status)
	}
}

type cancelFixture struct {
	deployedWorkflow
	Store
}

func (c cancelFixture) CancelWorkflowRun(ctx context.Context, id, _ string) (*state.WorkflowRun, error) {
	_, err := c.Pool.Exec(ctx, "UPDATE workflow_runs SET status='failed',cancelled_at=now() WHERE id=$1", id)
	return &state.WorkflowRun{ID: id}, err
}

func TestCancelRetryAndReplay(t *testing.T) {
	h, s, id, run := fixture(t)
	h.Workflows = cancelFixture{Store: h.Sessions}
	check(t, runCall(h, s, "POST", id, run, "retry", "retry", "{}"), 409, nil)
	check(t, runCall(h, s, "POST", id, uuid.NewString(), "cancel", "c", "{}"), 404, nil)
	var turn Turn
	for range 2 {
		check(t, runCall(h, s, "POST", id, run, "cancel", "c", "{}"), 200, &turn)
		if turn.Status != "cancelled" {
			t.Fatal(turn)
		}
	}
	check(t, runCall(h, s, "GET", id, run, "events", "-2", ""), 400, nil)
	events := runCall(h, s, "GET", id, run, "events", "1", "")
	check(t, events, 200, nil)
	if !strings.Contains(events.Body.String(), "event: run.cancelled") || strings.Contains(events.Body.String(), "event: run.queued") {
		t.Fatal(events.Body.String())
	}
	check(t, runCall(h, s, "POST", id, run, "retry", "retry", "{}"), 202, &turn)
	if turn.RetryOf != run || turn.RunID == run || turn.Message != "fix" {
		t.Fatal(turn)
	}
	next := turn.RunID
	check(t, runCall(h, s, "POST", id, run, "retry", "retry", "{}"), 202, &turn)
	if turn.RunID != next {
		t.Fatal("retry was duplicated")
	}
	check(t, runCall(h, s, "POST", id, run, "retry", "different", "{}"), 409, nil)
	check(t, call(h, s, "POST", id, "retry", `{"message":"fix"}`), 409, nil)
}

func TestLiveStreamAndPatch(t *testing.T) {
	h, s, id, run := fixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.stream(w, r, s, id, run)
	}))
	defer server.Close()
	req, err := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	scanner := bufio.NewScanner(res.Body)
	next := func() Event {
		t.Helper()
		for scanner.Scan() {
			if line, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
				var event Event
				if err := json.Unmarshal([]byte(line), &event); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(line, "private") {
					t.Fatal("patch or tool contents leaked to stream")
				}
				return event
			}
		}
		t.Fatalf("stream ended early: %v", scanner.Err())
		return Event{}
	}
	if e := next(); e.Type != "run.queued" {
		t.Fatal(e)
	}
	step(t, h, run, 0, "session.verify", json.RawMessage("2"))
	step(t, h, run, 1, "agent.repair.result.1.0", json.RawMessage(`[{"tool":"edit","index":0,"ok":true,"path":"a.ts","input":"private"}]`))
	if e := next(); e.Type != "run.started" {
		t.Fatal(e)
	}
	cursor := next()
	if cursor.Type != "tool.completed" {
		t.Fatal(cursor)
	}
	if e := next(); e.Type != "workspace.changed" {
		t.Fatal(e)
	}
	// Lose the connection halfway through a batch and resume on another request.
	res.Body.Close()
	check(t, runCall(h, s, "GET", id, run, "patch", "", ""), 404, nil)
	step(t, h, run, 2, "session.patch", json.RawMessage(`{"patch":"private change","truncated":true}`))
	var patch struct {
		Patch     string
		Truncated bool
	}
	check(t, runCall(h, s, "GET", id, run, "patch", "", ""), 200, &patch)
	if patch.Patch != "private change" || !patch.Truncated {
		t.Fatal(patch)
	}
	check(t, runCall(h, s, "GET", uuid.NewString(), run, "patch", "", ""), 404, nil)
	if _, err = h.Sessions.Pool.Exec(ctx, `UPDATE workflow_runs SET status='failed' WHERE id=$1`, run); err != nil {
		t.Fatal(err)
	}
	replay := runCall(h, s, "GET", id, run, "events", strconv.Itoa(cursor.ID), "")
	check(t, replay, 200, nil)
	body := replay.Body.String()
	if strings.Contains(body, "private") || strings.Contains(body, "tool.completed") || strings.Count(body, "event: workspace.changed") != 1 ||
		!strings.Contains(body, "event: patch.ready") || !strings.Contains(body, "event: run.failed") {
		t.Fatal(body)
	}
}

func TestExpiredApproval(t *testing.T) {
	h, s, id, run := fixture(t)
	name := "agent.repair.approval.1.0"
	step(t, h, run, 0, "agent.repair.turn.1", json.RawMessage(`{"tool_calls":[{"name":"edit","input":{}}]}`))
	step(t, h, run, 1, name, nil)
	if _, err := h.Sessions.Pool.Exec(t.Context(), `UPDATE workflow_steps SET started_at=now()-interval '1 hour' WHERE run_id=$1`, run); err != nil {
		t.Fatal(err)
	}
	check(t, runCall(h, s, "POST", id, run, "approvals/"+name, "late", `{"approved":true}`), 409, nil)
}
