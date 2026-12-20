package agentsessions

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Run each message in a fresh Node process. Only the sandbox and model
// transports are simulated. HTTP, workflow admission and PostgreSQL are real.
func TestNodeSessionRoundTrip(t *testing.T) {
	sdk := os.Getenv("GREGALE_WORKFLOW_TEST_SDK")
	if sdk == "" {
		t.Skip("set GREGALE_WORKFLOW_TEST_SDK to dist/workflows.js")
	}
	h, scope := service(t)
	mux := http.NewServeMux()
	base := "/v1/apps/shop/workflows/{name}/agent-sessions"
	for _, pattern := range []string{"POST " + base, "GET " + base + "/{session}", "POST " + base + "/{session}/messages",
		"GET " + base + "/{session}/runs/{run}/events", "DELETE " + base + "/{session}"} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer local-fixture" {
				w.WriteHeader(401)
				return
			}
			h.Serve(w, r, state.Account{ID: scope.Account, Plan: api.PlanPro}, state.App{ID: scope.App})
		})
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	dir := t.TempDir()
	invoke := func(action string, in any, out any) {
		t.Helper()
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), "node", "testdata/session.mjs", sdk, server.URL, dir, action)
		cmd.Stdin = bytes.NewReader(raw)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		data, err := cmd.Output()
		if err != nil {
			t.Fatalf("node %s: %v %s", action, err, stderr.String())
		}
		if err = json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s: %v %s", action, err, data)
		}
	}
	var id string
	invoke("create", nil, &id)
	for i, msg := range []string{"change the sum", "check the previous change"} {
		var turn Turn
		invoke("submit", map[string]string{"id": id, "message": msg}, &turn)
		var input Context
		if err := h.Sessions.Pool.QueryRow(t.Context(), "SELECT input FROM workflow_runs WHERE id=$1", turn.RunID).Scan(&input); err != nil {
			t.Fatal(err)
		}
		if input.Remaining.MaxTokens != 100-20*int64(i) {
			t.Fatal(input)
		}
		var result struct {
			Output  json.RawMessage
			Journal []struct {
				Seq    int
				Name   string
				Output json.RawMessage
			}
		}
		invoke("run", map[string]any{"runId": turn.RunID, "input": input}, &result)
		for _, op := range result.Journal {
			step(t, h, turn.RunID, op.Seq, op.Name, op.Output)
		}
		if _, err := h.Sessions.Pool.Exec(t.Context(), "UPDATE workflow_runs SET status='succeeded', output=$2 WHERE id=$1", turn.RunID, result.Output); err != nil {
			t.Fatal(err)
		}
		var ok bool
		invoke("events", map[string]any{"id": id, "runId": turn.RunID, "edited": i == 0}, &ok)
		if !ok {
			t.Fatal("session stream did not finish")
		}
	}
	var final Session
	invoke("close", id, &final)
	if final.State != "closed" || len(final.Turns) != 2 || final.Turns[1].Text != "verified a+b" || final.Used.ToolCalls != 2 || final.Used.Tokens != 40 || final.SnapshotID == "" {
		t.Fatal(final)
	}
}
