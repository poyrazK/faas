package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentStats(t *testing.T) {
	path := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.RequestURI()
		out := api.AgentStats{Agent: "triage"}
		if strings.Contains(path, "triage") {
			out = api.AgentStats{Agent: "triage", Runs: 14, ToolRuns: 14, Versions: []api.AgentVersionStats{
				// 9 of 12 judged runs succeeded; 1 was cancelled.
				{Version: 4, Runs: 13, Succeeded: 9, Failed: 3, ModelSpendMillicents: 1_800_000, P50MS: 61_000, P95MS: 125_500},
				{Version: 3, Runs: 1}},
				Tools: []api.AgentToolStats{{Name: "Bash\x1b[31m", Where: api.AgentToolHarness, Calls: 40, Failed: 6}}}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")

	code, out := runAgentRuns(t, "agent", "stats", "triage", "--days", "30")
	if code != 0 || path != "/v1/agents/triage/stats?days=30" {
		t.Fatalf("exit %d, request %s:\n%s", code, path, out)
	}
	for _, want := range []string{"75%", "USD 2.00", "1m1s", "2m5.5s", "harness", "40", "latest 14 run(s)"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("a tool name reached the terminal unescaped: %q", out)
	}
	if code, out := runAgentRuns(t, "agent", "stats", "idle"); code != 0 || !strings.Contains(out, "No run of idle finished in the last 7 day(s)") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	path = ""
	if code, _ := runAgentRuns(t, "agent", "stats", "triage", "--days", "91"); code == 0 || path != "" {
		t.Errorf("91 days were accepted, request %q", path)
	}
}
