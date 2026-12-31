package main_test

import (
	"encoding/json"
	"io"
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
				{Version: 4, Runs: 13, Succeeded: 9, Failed: 3, ModelSpendMillicents: 1_800_000, P50MS: 61_000, P95MS: 125_500, Looped: 2},
				{Version: 3, Runs: 1}},
				Presets: []api.AgentPresetStats{
					{Preset: "codex", Runs: 8, Tries: 11, Passed: 6, Failed: 2, Won: 5, ModelSpendMillicents: 720_000, P50MS: 42_000},
					{Runs: 3, Tries: 3}},
				Scores: []api.AgentScoreStats{{Version: 4, Name: "feedback", Runs: 5, Average: 0.8}},
				Tools:  []api.AgentToolStats{{Name: "Bash\x1b[31m", Where: api.AgentToolHarness, Calls: 40, Failed: 6}}}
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
	for _, want := range []string{"75%", "USD 2.00", "1m1s", "2m5.5s", "harness", "40", "latest 14 run(s)", "LOOPED", "feedback", "0.80",
		"codex", "5 of 8 runs", "USD 1.20", "42s", "own image", "0 of 3 runs"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("a tool name reached the terminal unescaped: %q", out)
	}
	if code, out := runAgentRuns(t, "agent", "stats", "idle"); code != 0 || strings.Contains(out, "PRESET") || !strings.Contains(out, "No run of idle finished in the last 7 day(s)") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	path = ""
	if code, _ := runAgentRuns(t, "agent", "stats", "triage", "--days", "91"); code == 0 || path != "" {
		t.Errorf("91 days were accepted, request %q", path)
	}
}

func TestAgentScore(t *testing.T) {
	const run = "7f9c2ba4-0000-4000-8000-000000000001"
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, strings.TrimSpace(r.Method+" "+r.URL.RequestURI()+" "+string(body)))
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPut:
			_ = json.NewEncoder(w).Encode(api.AgentRunScore{Name: "accuracy", Value: 0.4})
		case strings.HasSuffix(r.URL.Path, "/scores"):
			_ = json.NewEncoder(w).Encode(api.AgentRunScoreList{Items: []api.AgentRunScore{{Name: "feedback", Value: 1, Source: "user", Comment: "nice\x1b[31m"}}})
		default:
			_ = json.NewEncoder(w).Encode(api.AgentRunList{})
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	base := "/v1/agent-runs/" + run + "/scores"
	for _, tc := range []struct{ args, request, want string }{
		{"score set " + run + " --name accuracy --value 0.4 --comment missed --rater bo", "PUT " + base + `/accuracy {"value":0.4,"comment":"missed","rater":"bo"}`, "accuracy of the run is 0.40"},
		{"score set " + run + " --value 0", "PUT " + base + `/feedback {"value":0}`, ""},
		{"score list " + run, "GET " + base, "nice"},
		{"score delete " + run + " --name accuracy", "DELETE " + base + "/accuracy", "Deleted"},
		{"score delete " + run + " --name accuracy --rater bo", "DELETE " + base + "/accuracy?rater=bo", "Deleted"},
		{"run list --score-below 0.5 --score feedback", "GET /v1/agent-runs?score=feedback&score_below=0.5", "No agent runs"},
	} {
		requests = nil
		code, out := runAgentRuns(t, append([]string{"agent"}, strings.Fields(tc.args)...)...)
		if code != 0 || len(requests) != 1 || requests[0] != tc.request || !strings.Contains(out, tc.want) || strings.Contains(out, "\x1b") {
			t.Errorf("%s: exit %d, requests %q\n%s", tc.args, code, requests, out)
		}
	}
	requests = nil
	for _, args := range []string{"score set " + run, "score set " + run + " --value 1.1", "score set " + run + " --value NaN", "score delete " + run,
		"run list --score feedback", "run list --score-below 2"} {
		if code, _ := runAgentRuns(t, append([]string{"agent"}, strings.Fields(args)...)...); code == 0 || len(requests) != 0 {
			t.Errorf("%s: exit %d, requests %q", args, code, requests)
		}
	}
}
