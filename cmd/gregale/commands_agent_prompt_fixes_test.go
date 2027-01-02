package main_test

// adr: 20261227160000

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentPromptFix(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	draft := api.AgentPromptFix{ID: "f1", Agent: "triage", GroupID: "g1", BaseVersion: 2, State: api.AgentPromptFixReady, Prompt: "Fetch {{url}} once.\x1b[2J",
		UntrustedSamples: true, BudgetMillicents: 300_000, ModelSpendMillicents: 50_000, FinishedAt: &now, Replays: []api.AgentPromptFixReplay{
			{RunID: "r1", Verdict: api.AgentPromptFixFixed}, {RunID: "r2", Verdict: api.AgentPromptFixSame}, {RunID: "r3"}}}
	pull := draft
	pull.PullRequest = &api.AgentPromptFixPullRequest{Number: 12, URL: "https://github.com/acme/shop/pull/12"}
	rejected := draft
	rejected.State, rejected.Detail = api.AgentPromptFixRejected, "none of the failed runs succeeded with the suggested prompt"
	second := draft
	second.Attempt, second.FirstPrompt = 2, "Fetch {{url}}."
	second.Replays = []api.AgentPromptFixReplay{{RunID: "r1", Attempt: 1, Verdict: api.AgentPromptFixStillFails}, {RunID: "r1", Attempt: 2, Verdict: api.AgentPromptFixFixed}}
	applied := draft
	applied.State, applied.AppliedVersion = api.AgentPromptFixApplied, 3
	for _, tc := range []struct {
		name   string
		args   []string
		answer any
		code   int
		asked  string
		body   string
		want   []string
	}{
		{"create", []string{"agent", "failure", "fix", "create", "triage", "g1", "--budget", "3", "--wait"}, draft, 0, "POST /v1/agents/triage/failures/g1/fixes",
			`"budget_millicents":300000`, []string{"1 fixed, 0 still fail", "1 same result", "Not tested:       1", "Fetch {{url}} once.", "not applied", "failure fix apply triage f1", "read outside content"}},
		{"a pull request", []string{"agent", "failure", "fix", "create", "triage", "g1"}, pull, 0, "POST /v1/agents/triage/failures/g1/fixes", "", []string{"pull/12"}},
		{"rejected", []string{"agent", "failure", "fix", "create", "triage", "g1"}, rejected, 1, "POST /v1/agents/triage/failures/g1/fixes", "", []string{"none of the failed runs"}},
		{"a second try", []string{"agent", "failure", "fix", "create", "triage", "g1"}, second, 0, "POST /v1/agents/triage/failures/g1/fixes", "", []string{"Try:              2", "1 fixed, 0 still fail"}},
		{"list", []string{"agent", "failure", "fix", "list", "triage"}, api.AgentPromptFixList{Items: []api.AgentPromptFix{pull, draft}}, 0, "GET /v1/agents/triage/fixes", "", []string{"pull/12", "failure fix apply triage f1"}},
		{"none", []string{"agent", "failure", "fix", "list", "triage"}, api.AgentPromptFixList{}, 0, "GET /v1/agents/triage/fixes", "", []string{"No prompt fixes yet"}},
		{"apply", []string{"agent", "failure", "fix", "apply", "triage", "f1"}, applied, 0, "POST /v1/agents/triage/fixes/f1/apply", "", []string{"Version 3 of triage has the new prompt"}},
		{"bad budget", []string{"agent", "failure", "fix", "create", "triage", "g1", "--budget", "x"}, nil, 1, "", "", nil},
		{"no budget at all", []string{"agent", "failure", "fix", "create", "triage", "g1", "--budget", "0"}, nil, 1, "", "", nil},
		{"no group", []string{"agent", "failure", "fix", "create", "triage"}, nil, 1, "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked, body := "", ""
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var raw json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&raw)
				asked, body = r.Method+" "+r.URL.Path, string(raw)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(tc.answer)
			}))
			defer srv.Close()
			main.ResetJSONOut(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_test_x")
			t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
			stderr, restoreErr := main.CaptureStderr(t)
			stdout, restoreOut := main.CaptureStdout(t)
			code := main.Run(tc.args)
			restoreOut()
			restoreErr()
			if code != tc.code || asked != tc.asked || !strings.Contains(body, tc.body) || strings.Contains(stdout.String(), "\x1b") {
				t.Fatalf("exit %d, asked %q %s\n%s%s", code, asked, body, stdout, stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout lacks %q:\n%s", want, stdout)
				}
			}
		})
	}
}
