package main_test

// adr: 20261224201600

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

func TestAgentFailures(t *testing.T) {
	one := 1
	seen := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		args []string
		ok   bool
		url  string
		want []string
	}{
		{"tree", []string{"agent", "failure", "list", "triage"}, true, "/v1/agents/triage/failures?days=7",
			[]string{"5 of 9 finished runs", "exit_nonzero (exit 1)", "web_fetch error", "1-2", "run-9", "bad ]52;c;evil", "cover 4 of the 5"}},
		{"json", []string{"agents", "failures", "triage", "--days", "30", "--json"}, true, "/v1/agents/triage/failures?days=30", []string{`"grouped_runs": 4`}},
		{"too many days", []string{"agents", "failures", "triage", "--days", "31"}, false, "", nil},
		{"no agent", []string{"agents", "failures"}, false, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := ""
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked = r.URL.String()
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(api.AgentRunFailures{Agent: "triage", Days: 7, FinishedRuns: 9, FailedRuns: 5, GroupedRuns: 4,
					Groups: []api.AgentRunFailureGroup{{ID: "g", Status: api.AgentFailureOpen, State: "failed", OutcomeCode: "exit_nonzero", ExitCode: &one,
						Message: "bad\x1b]52;c;evil\x07", Tool: "web_fetch", ToolStatus: "error", Runs: 4, Tenants: 2,
						FirstSeenAt: seen, LastSeenAt: seen, FirstVersion: 1, LastVersion: 2, RunIDs: []string{"run-9"}}}})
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
			if (code == 0) != tc.ok || asked != tc.url {
				t.Fatalf("exit %d, asked %q\n%s%s", code, asked, stdout, stderr)
			}
			for _, want := range tc.want {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout lacks %q:\n%s", want, stdout)
				}
			}
			if strings.Contains(stdout.String(), "\x1b") {
				t.Error("a terminal escape was printed")
			}
		})
	}
}

func TestAgentFailureExplain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/agents/triage/failures/g1/explanations" {
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		done := api.AgentFailureExplanation{ID: "run-1", GroupID: "g1", State: api.IssueExplanationSucceeded, UntrustedSamples: true, MetadataOnly: true,
			Answer: &api.AgentFailureAnswer{Summary: "It times out\x1b[2J.", Cause: "The page is slow.", Confidence: "low", SuggestedPrompt: "Fetch {{url}} once.",
				Evidence: []api.AgentFailureEvidence{{Reference: "r1 event 4", Detail: "timeout"}}}}
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(done)
			return
		}
		_ = json.NewEncoder(w).Encode(api.AgentFailureExplanationList{Items: []api.AgentFailureExplanation{done}})
	}))
	defer srv.Close()
	for _, args := range [][]string{{"agent", "failure", "explain", "triage", "g1", "--wait"}, {"agent", "failure", "explanation", "list", "triage", "g1"}} {
		main.ResetJSONOut(t)
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("FAAS_API", srv.URL)
		t.Setenv("FAAS_TOKEN", "fp_test_x")
		t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
		stderr, restoreErr := main.CaptureStderr(t)
		stdout, restoreOut := main.CaptureStdout(t)
		code := main.Run(args)
		restoreOut()
		restoreErr()
		if code != 0 || strings.Contains(stdout.String(), "\x1b") {
			t.Fatalf("%v: exit %d\n%s%s", args, code, stdout, stderr)
		}
		for _, want := range []string{"The page is slow.", "r1 event 4: timeout", "Fetch {{url}} once.", "not applied", "recorded no content", "read outside content"} {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("%v: stdout lacks %q:\n%s", args, want, stdout)
			}
		}
	}
}
