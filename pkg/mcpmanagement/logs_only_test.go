package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestHostedLogsOnlyCatalog(t *testing.T) {
	f := newRemoteFixtureWithOptions(t, true, HTTPOptions{AgentKeys: true, AgentKeyToolsetSelection: true, Toolsets: []string{ToolsetAll}})
	token := api.DeployTokenPrefix + strings.Repeat("a", 48)
	var reads atomic.Int32
	var parked atomic.Bool
	var partial atomic.Bool
	f.mu.Lock()
	f.accounts[token] = "alice"
	f.keyScopes = map[string][]string{token: {api.ScopeLogsRead}}
	f.apiHook = func(w http.ResponseWriter, req *http.Request, _ string) bool {
		switch req.URL.Path {
		case "/v1/account":
			_ = json.NewEncoder(w).Encode(api.AccountResponse{ID: "alice", KeyScopes: []string{api.ScopeLogsRead}, KeyApp: &api.AppAgentBinding{ID: "alice-app", Slug: "alpha"}})
		case "/v1/apps/alpha/logs":
			reads.Add(1)
			if req.URL.Query().Get("archive") == "latest" {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "event: log\ndata: {\"line\":\"synthetic archived marker\"}\n\n")
				if !partial.Load() {
					_, _ = fmt.Fprint(w, "event: end\ndata: {\"reason\":\"archive_complete\"}\n\n")
				}
				return true
			}
			if req.Method != http.MethodGet || req.URL.Query().Get("follow") != "0" {
				t.Error("snapshot did not use a bounded read")
			}
			if parked.Load() {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No running instance", "Synthetic parked fixture"))
				return true
			}
			w.Header().Set("Content-Type", "text/event-stream")
			if partial.Load() {
				_, _ = fmt.Fprint(w, "event: log\ndata: {\"line\":\"synthetic active marker\"}\n\n")
			} else {
				_, _ = fmt.Fprint(w, "event: end\ndata: {}\n\n")
			}
		default:
			t.Errorf("unexpected backend request: %s %s", req.Method, req.URL.Path)
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
		return true
	}
	f.mu.Unlock()
	cs, ctx := connectAgentCatalog(t, f, token, "all", "2026-07-28")
	tools := listedTools(t, ctx, cs)
	if len(tools) != 1 || !tools["gregale_get_logs"] {
		t.Fatalf("expected a single logs tool, got %v", tools)
	}
	callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"limit": 1}, false)
	if reads.Load() != 1 {
		t.Fatalf("wanted one app log read, got %d", reads.Load())
	}
	parked.Store(true)
	out := callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"limit": 1, "grep": "archived marker"}, false)
	if string(out["source"]) != `"archive"` || !strings.Contains(string(out["items"]), "synthetic archived marker") || reads.Load() != 3 {
		t.Fatalf("parked snapshot did not read the selected archive: %v; reads=%d", out, reads.Load())
	}
	partial.Store(true)
	out = callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"limit": 1}, false)
	if string(out["source"]) != `"archive"` || string(out["truncated"]) != "true" || !strings.Contains(string(out["note"]), "partial") || !strings.Contains(string(out["items"]), "synthetic archived marker") {
		t.Fatalf("incomplete archive was not reported as partial: %v", out)
	}
	parked.Store(false)
	out = callTool(t, ctx, cs, "gregale_get_logs", map[string]any{"limit": 1}, false)
	if string(out["truncated"]) != "true" || !strings.Contains(string(out["note"]), "partial") || !strings.Contains(string(out["items"]), "synthetic active marker") {
		t.Fatalf("incomplete live stream was not reported as partial: %v", out)
	}

}
