package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261222121500, 20261223120000 — runs are searched and shown by day, and
// bad ones are suggested as test cases.
func TestAgentInsight(t *testing.T) {
	const id = "7f9c2ba4-0000-4000-8000-000000000000"
	at := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	suggestions := api.AgentTestSuggestions{Agent: "triage", NotTestable: 2, Items: []api.AgentTestSuggestion{{RunID: id, Version: 3, State: "failed", Outcome: "invalid_result", FinishedAt: at,
		Reasons: []string{api.AgentTestSuggestionFailed, api.AgentTestSuggestionLooped, api.AgentTestSuggestionLowScore}, LoopTool: "Bash", Runs: 4,
		Score: &api.AgentTestSuggestionScore{Name: "solved", Value: 0.1}, Inputs: "{\"q\": \"\x1b[31mred\"}"}}}
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.RequestURI())
		var out any
		switch {
		case r.URL.Path == "/v1/agent-runs":
			out = api.AgentRunList{}
		case strings.HasSuffix(r.URL.Path, "/test-suggestions"):
			out = suggestions
		default:
			out = api.AgentStats{Agent: "triage", Runs: 4, Daily: []api.AgentDayStats{{Day: "2026-12-27", Runs: 4, Succeeded: 3, Failed: 1, Looped: 2, CostMillicents: 125_000, P50MS: 1500,
				Scores: []api.AgentDayScore{{Name: "solved", Runs: 2, Average: 0.75}}}}}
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
		args, request string
		want          []string
	}{
		{"run list --agent triage --agent-version 3 --model m --until 2026-12-27T08:00:00Z", "/v1/agent-runs?agent=triage&model=m&until=2026-12-27T08%3A00%3A00Z&version=3", nil},
		{"stats triage --daily", "/v1/agents/triage/stats?daily=true&days=7", []string{"By day", "2026-12-27", "75%", "1.25", "1.5s", "solved 0.75"}},
		{"stats triage", "/v1/agents/triage/stats?days=7", nil},
		{"test-suggestions triage --days 30 --score-below 0.7", "/v1/agents/triage/test-suggestions?days=30&score_below=0.7", []string{id, "version 3", "failed (invalid_result), kept repeating Bash, scored 0.10 on solved (4 runs",
			"gregale agent capture triage --run " + id, "2 more run(s)"}},
	} {
		requests = nil
		code, out := runAgentRuns(t, append([]string{"agent"}, strings.Fields(tc.args)...)...)
		if code != 0 || strings.Join(requests, "|") != tc.request || strings.Contains(out, "\x1b") {
			t.Errorf("%s: exit %d, requests %q\n%q", tc.args, code, requests, out)
		}
		for _, want := range tc.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in\n%s", tc.args, want, out)
			}
		}
	}
	suggestions = api.AgentTestSuggestions{Agent: "triage"}
	if code, out := runAgentRuns(t, "agent", "test-suggestions", "triage"); code != 0 || !strings.Contains(out, "needs a new test case") {
		t.Errorf("no suggestions: exit %d\n%s", code, out)
	}
	requests = nil
	for _, args := range []string{"test-suggestions", "test-suggestions triage --days 91", "test-suggestions triage --score-below 2", "run list --agent-version -1", "run list --min-duration soon"} {
		if code, _ := runAgentRuns(t, append([]string{"agent"}, strings.Fields(args)...)...); code == 0 || len(requests) != 0 {
			t.Errorf("%s: exit %d, requests %q", args, code, requests)
		}
	}
}
