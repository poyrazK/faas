package agentcontexts_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

func TestHandlerContextRuns(t *testing.T) {
	st := openStore(t)
	srv := server(t, &agentcontexts.Handler{Store: st})
	base := srv.URL + "/v1/agent-context-packages"
	runs := srv.URL + "/v1/agent-context-runs"
	if resp, body := do(t, "POST", base+"/docs/versions", tgz(t, map[string]string{
		"instructions/style.md": "# Style\nShort sentences.\n", "knowledge/go.md": "Use errors.Is.\n"}), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("push: %d %s", resp.StatusCode, body)
	}

	// Reads under a run key record pin, read, index and search events.
	if resp, body := doRun(t, "GET", base+"/docs/versions/live/files/instructions/style.md", "task-1", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("read: %d %s", resp.StatusCode, body)
	}
	if resp, body := doRun(t, "GET", base+"/docs/versions/live/index", "task-1", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("index: %d %s", resp.StatusCode, body)
	}
	if resp, body := doRun(t, "POST", base+"/docs/versions/live/search", "task-1", strings.NewReader(`{"query":"errors"}`), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("search: %d %s", resp.StatusCode, body)
	}
	if resp, body := doRun(t, "GET", base+"/docs/versions/live/index", "bad key", nil, nil); resp.StatusCode != http.StatusBadRequest ||
		!strings.Contains(body, "agent_context_run_invalid") {
		t.Fatalf("malformed run key: %d %s", resp.StatusCode, body)
	}
	ctx := context.Background()
	for _, key := range []string{"task-1", "task-2"} {
		segs := agentcontext.SegmentRequest(agentcontext.FormatOpenAI,
			[]byte(`{"messages":[{"role":"system","content":"You are terse."},{"role":"user","content":"`+key+`"}]}`))
		if err := st.RecordTurn(ctx, agentcontext.Turn{AccountID: acctID, RunKey: key, Source: api.AgentContextRunSourceHeader,
			Model: "gpt-4o", UsageKnown: true, InputTokens: 40, OutputTokens: 10, CostMillicents: 7, Segments: segs}); err != nil {
			t.Fatal(err)
		}
	}

	var detail api.AgentContextRunDetail
	if resp, body := do(t, "GET", runs+"/task-1", nil, &detail); resp.StatusCode != http.StatusOK {
		t.Fatalf("run: %d %s", resp.StatusCode, body)
	}
	kinds := map[string]bool{}
	for _, e := range detail.Events {
		kinds[e.Kind] = true
	}
	for _, want := range []string{api.AgentContextEventPin, api.AgentContextEventRead, api.AgentContextEventIndex, api.AgentContextEventSearch} {
		if !kinds[want] {
			t.Fatalf("events %+v lack %q", detail.Events, want)
		}
	}
	if detail.Turns != 1 || detail.InputTokens != 40 || detail.Context != "docs@1" || len(detail.TurnList) != 1 {
		t.Fatalf("detail = %+v", detail)
	}

	var turn api.AgentContextTurn
	if resp, body := do(t, "GET", runs+"/task-1/turns/1", nil, &turn); resp.StatusCode != http.StatusOK || len(turn.Segments) != 2 {
		t.Fatalf("turn: %d %s", resp.StatusCode, body)
	}
	var diff api.AgentContextRunDiff
	if resp, body := do(t, "GET", runs+"/task-1/diff?against=task-2", nil, &diff); resp.StatusCode != http.StatusOK ||
		diff.Shared != 1 || len(diff.OnlyRun) != 1 || len(diff.OnlyAgainst) != 1 {
		t.Fatalf("diff: %d %s", resp.StatusCode, body)
	}

	var run api.AgentContextRun
	if resp, body := do(t, "POST", runs+"/task-1/outcome", strings.NewReader(`{"result":"success","score":0.9}`), &run); resp.StatusCode != http.StatusOK ||
		run.Outcome == nil || run.Outcome.Result != "success" {
		t.Fatalf("outcome: %d %s", resp.StatusCode, body)
	}
	for _, tc := range []struct {
		method, url, body string
		code              int
	}{
		{"POST", runs + "/task-1/outcome", `{"result":"great"}`, http.StatusBadRequest},
		{"POST", runs + "/task-1/outcome", `{"result":"success","score":2}`, http.StatusBadRequest},
		{"POST", runs + "/agent-run:nobody/outcome", `{"result":"success"}`, http.StatusNotFound},
		{"GET", runs + "/nobody", "", http.StatusNotFound},
		{"GET", runs + "/task-1/turns/0", "", http.StatusBadRequest},
		{"GET", runs + "/task-1/turns/9", "", http.StatusNotFound},
		{"GET", runs + "/task-1/diff", "", http.StatusBadRequest},
		{"GET", runs + "?limit=1000", "", http.StatusBadRequest},
	} {
		var body *strings.Reader
		if tc.body != "" {
			body = strings.NewReader(tc.body)
		}
		var resp *reply
		var got string
		if body != nil {
			resp, got = do(t, tc.method, tc.url, body, nil)
		} else {
			resp, got = do(t, tc.method, tc.url, nil, nil)
		}
		if resp.StatusCode != tc.code {
			t.Fatalf("%s %s = %d %s; want %d", tc.method, tc.url, resp.StatusCode, got, tc.code)
		}
	}

	var list api.AgentContextRunList
	if resp, body := do(t, "GET", runs+"?limit=1", nil, &list); resp.StatusCode != http.StatusOK || len(list.Runs) != 1 || list.Next == "" {
		t.Fatalf("list page 1: %d %s", resp.StatusCode, body)
	}
	first := list.Runs[0].Key
	if resp, body := do(t, "GET", runs+"?limit=1&before="+list.Next, nil, &list); resp.StatusCode != http.StatusOK ||
		len(list.Runs) != 1 || list.Runs[0].Key == first {
		t.Fatalf("list page 2: %d %s", resp.StatusCode, body)
	}
}
