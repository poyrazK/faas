package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261228150000
func TestAgentTrace(t *testing.T) {
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	at := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	trace := api.AgentTrace{ID: id, Agent: "triage\x1b[31m", Failed: true, StartedAt: at, EndedAt: at.Add(3 * time.Second), ModelCalls: 2, InputTokens: 10, OutputTokens: 5}
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		var out any
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		case r.URL.Path == "/v1/agent-traces":
			out = api.AgentTraceList{Items: []api.AgentTrace{trace}, NextBefore: id}
		case strings.HasSuffix(r.URL.Path, "/content"):
			out = api.AgentTraceSpanContent{Input: "find\x1b[2J it", Error: "timed out"}
		case r.URL.Path == "/v1/agent-traces/"+id:
			out = api.AgentTraceDetail{AgentTrace: trace, Spans: []api.AgentTraceSpan{
				{ID: "a", Name: "invoke triage", Kind: "agent", StartedAt: at, EndedAt: at.Add(3 * time.Second)},
				{ID: "b", ParentID: "a", Name: "chat", Kind: "model", StartedAt: at, EndedAt: at.Add(time.Second), InputTokens: 10, OutputTokens: 5},
				{ID: "c", ParentID: "b", Name: "search", Kind: "tool", Failed: true, ErrorType: "Timeout", StartedAt: at.Add(time.Second), EndedAt: at.Add(2 * time.Second), HasContent: true},
				{ID: "d", ParentID: "e", Name: "loop", Kind: "step", StartedAt: at, EndedAt: at}, {ID: "e", ParentID: "d", Name: "loop", Kind: "step", StartedAt: at, EndedAt: at}}}
		case r.URL.Path == "/v1/agent-trace-stats":
			out = api.AgentTraceStatsList{Items: []api.AgentTraceStats{{Agent: "triage", Traces: 7, P50MS: 1500}}}
		default:
			out = api.AgentTraceSettings{RecordContent: true, Spans: 12, SpansLimit: 300_000, RefusedSpans: 4, ResetsAt: at}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	for _, tc := range []struct {
		args, requests string
		want           []string
	}{
		{"list --agent triage --failed", "GET /v1/agent-traces?agent=triage&failed=true&limit=20", []string{id, "failed", "3s", "15", "--before"}},
		{"get " + id, "GET /v1/agent-traces/" + id, []string{"agent invoke triage", "  model chat", "10+5 tokens", "    tool  search", "FAILED Timeout"}},
		{"get " + id + " --content", "GET /v1/agent-traces/" + id + "|GET /v1/agent-traces/" + id + "/spans/c/content", []string{"in: find", "error: timed out"}},
		{"delete " + id, "DELETE /v1/agent-traces/" + id, []string{"Deleted"}},
		{"stats --days 30", "GET /v1/agent-trace-stats?days=30", []string{"triage", "7", "1.5s"}},
		{"settings", "GET /v1/agent-trace-settings", []string{"/v1/agent-traces", "12 of 300000", "4 step(s) were refused"}},
		{"settings --record-content off", `PATCH /v1/agent-trace-settings {"record_content":false}`, nil},
	} {
		requests = nil
		code, out := runAgentRuns(t, append([]string{"agent", "trace"}, strings.Fields(tc.args)...)...)
		if code != 0 || strings.Join(requests, "|") != tc.requests || strings.Contains(out, "\x1b") {
			t.Errorf("%s: exit %d, requests %q\n%q", tc.args, code, requests, out)
		}
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in\n%s", tc.args, want, out)
			}
		}
	}
	requests = nil
	for _, args := range []string{"unknown", "list x", "list --limit 101", "get", "delete", "stats --days 91", "settings --record-content maybe"} {
		if code, _ := runAgentRuns(t, append([]string{"agent", "trace"}, strings.Fields(args)...)...); code == 0 || len(requests) != 0 {
			t.Errorf("%s: exit %d, requests %q", args, code, requests)
		}
	}
}
