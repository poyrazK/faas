package agentsessions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func modelFixture(t *testing.T) (Handler, Scope, string, string) {
	t.Helper()
	h, s, id, run := fixture(t)
	h.Workflows = cancelFixture{Store: h.Sessions}
	step(t, h, run, 0, "session.verify", json.RawMessage("3"))
	step(t, h, run, 1, "agent.repair.budget.start", json.RawMessage("{}"))
	_, err := h.Sessions.Pool.Exec(t.Context(), `WITH current_run AS (UPDATE workflow_runs SET status='running' WHERE id=$1 RETURNING id)
 INSERT INTO workflow_steps(run_id,step_name,status,attempt) SELECT id,$2,'running',3 FROM current_run`, run, api.WorkflowCodeDriverStep)
	if err != nil {
		t.Fatal(err)
	}
	return h, s, id, run
}

func TestModelPreviewRetry(t *testing.T) {
	h, s, id, run := modelFixture(t)
	store, ctx := h.Sessions, t.Context()
	req := modelUpload{3, "agent.repair.turn.1"}
	if _, err := store.beginDraft(ctx, s, uuid.NewString(), run, req); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	for _, bad := range []modelUpload{{1, req.Step}, {3, "agent.other.turn.1"}, {3, "agent.repair.turn.2"}, {3, "agent.repair.tool.1.0"}} {
		if _, err := store.beginDraft(ctx, s, id, run, bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	seq, err := store.beginDraft(ctx, s, id, run, req)
	if err != nil || seq != 2 {
		t.Fatal(seq, err)
	}
	if _, err = store.beginDraft(ctx, s, id, run, req); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	if ok, err := store.flushDraft(ctx, run, seq, 3, "discarded"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	turn := Turn{RunID: run, Status: "running"}
	events, _, err := store.page(ctx, s, id, turn, 0)
	if err != nil || len(events) != 4 || events[3].Data["text"] != "discarded" {
		t.Fatal(events, err)
	}
	after := events[3].ID
	if _, err = store.Pool.Exec(ctx, `UPDATE workflow_steps SET attempt=4 WHERE run_id=$1 AND step_name=$2`, run, api.WorkflowCodeDriverStep); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.flushDraft(ctx, run, seq, 3, "stale"); err != nil || ok {
		t.Fatal(ok, err)
	}
	req.Invocation = 4
	if seq, err = store.beginDraft(ctx, s, id, run, req); seq != 2 || err != nil {
		t.Fatal(seq, err)
	}
	for _, text := range []string{"answer", " ✓"} {
		if ok, err := store.flushDraft(ctx, run, seq, 4, text); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	step(t, h, run, 2, req.Step, json.RawMessage(`{"usage":{"input_tokens":10,"output_tokens":3}}`))
	events, _, err = store.page(ctx, s, id, turn, after)
	if err != nil || len(events) != 4 || events[0].Type != "message.started" || events[1].Data["text"] != "answer" || events[2].Data["text"] != " ✓" || events[3].Type != "usage.updated" {
		t.Fatal(events, err)
	}
	for _, e := range events {
		if e.ID <= after {
			t.Fatal("cursor went backwards", events)
		}
		after = e.ID
	}
	if _, err = store.Pool.Exec(ctx, `UPDATE workflow_runs SET status='succeeded',output=$2 WHERE id=$1`, run, map[string]any{"sessionId": id, "text": "answer ✓", "stopReason": "stop", "used": Usage{Tokens: 13}}); err != nil {
		t.Fatal(err)
	}
	events, ended, err := store.page(ctx, s, id, turn, after)
	if err != nil || !ended || len(events) != 2 || events[0].Type != "message.completed" || events[0].Data["text"] != "answer ✓" || events[1].Type != "run.completed" {
		t.Fatal(events, ended, err)
	}
	if ok, err := store.flushDraft(ctx, run, seq, 4, "late"); err != nil || ok {
		t.Fatal(ok, err)
	}
}

// Exercise duplex HTTP with a real SDK process, without provider credentials.
func TestNodeLiveGeneration(t *testing.T) {
	sdk := os.Getenv("GREGALE_WORKFLOW_TEST_SDK")
	if sdk == "" {
		t.Skip("set GREGALE_WORKFLOW_TEST_SDK to dist/workflows.js")
	}
	for _, action := range []string{"resume", "limit", "cancel"} {
		t.Run(action, func(t *testing.T) {
			h, s, id, run := modelFixture(t)
			mux := http.NewServeMux()
			base := "/v1/apps/shop/workflows/{name}/agent-sessions/{session}"
			for _, pattern := range []string{"GET " + base, "GET " + base + "/runs/{run}/events", "POST " + base + "/runs/{run}/model-stream", "POST " + base + "/runs/{run}/cancel"} {
				mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Authorization") != "Bearer local-fixture" {
						w.WriteHeader(401)
						return
					}
					h.Serve(w, r, state.Account{ID: s.Account, Plan: api.PlanPro}, state.App{ID: s.App})
				})
			}
			server := httptest.NewServer(mux)
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "node", "testdata/live-generation.mjs", sdk, server.URL, id, run, action)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		})
	}
}

// A second agent in the same workflow streams its first turn even though an
// earlier agent's turns already succeeded.
func TestModelPreviewSecondAgent(t *testing.T) {
	h, s, id, run := modelFixture(t)
	step(t, h, run, 2, "agent.repair.turn.1", json.RawMessage(`{"usage":{"input_tokens":1,"output_tokens":1}}`))
	step(t, h, run, 3, "agent.repair.budget.end", json.RawMessage(`{}`))
	step(t, h, run, 4, "agent.coder.budget.start", json.RawMessage(`{}`))
	seq, err := h.Sessions.beginDraft(t.Context(), s, id, run, modelUpload{3, "agent.coder.turn.1"})
	if err != nil || seq != 5 {
		t.Fatal(seq, err)
	}
	// The earlier agent's count does not let a later turn number skip ahead.
	if _, err = h.Sessions.beginDraft(t.Context(), s, id, run, modelUpload{3, "agent.coder.turn.2"}); err == nil {
		t.Fatal("accepted a turn without its predecessor")
	}
}
