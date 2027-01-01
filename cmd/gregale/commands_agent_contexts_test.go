package main_test

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// fakeAgentContextAPI answers the agent context routes, keeping the pushed
// archive's file names and the query.
type fakeAgentContextAPI struct {
	mu     sync.Mutex
	calls  []string
	pushed []string
	query  string
}

func (f *fakeAgentContextAPI) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		key := r.Method + " " + r.URL.EscapedPath()
		f.calls = append(f.calls, key)
		live := 1
		switch key {
		case "POST /v1/agent-context-packages/frontend/versions":
			f.query = r.URL.RawQuery
			zr, err := gzip.NewReader(r.Body)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			tr := tar.NewReader(zr)
			for {
				h, err := tr.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				f.pushed = append(f.pushed, h.Name)
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.AgentContextPushResult{Created: true, Version: api.AgentContextVersion{
				Package: "frontend", Version: 2, FileCount: 2, TotalTokens: 12, Warnings: []string{"a.md:1 may hold a secret"}}})
		case "PUT /v1/agent-context-packages/frontend/git":
			var req api.PutAgentContextGitSourceRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.query = req.Repository + "|" + req.Branch + "|" + req.Path
			_ = json.NewEncoder(w).Encode(api.AgentContextGitSource{Package: "frontend", Repository: req.Repository, State: "pending"})
		case "GET /v1/agent-context-packages/frontend/git":
			v := 3
			_ = json.NewEncoder(w).Encode(api.AgentContextGitSource{Package: "frontend", Repository: "acme/shop", Branch: "main", Path: "ctx",
				State: "done", SyncedCommit: "abcdef0123456789", SyncedVersion: &v})
		case "POST /v1/agent-context-packages/broken/git/sync":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.AgentContextGitSource{Package: "broken", State: "failed", ErrorCode: "agent_context_empty", Error: "no files"})
		case "PUT /v1/agent-context-packages/frontend/git/checks":
			var req api.PutAgentContextChecksRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(api.AgentContextChecks{Package: "frontend", Enabled: true, Suite: &req.Suite, MaxCostMillicents: req.MaxCostMillicents,
				Checks: []api.AgentContextCheck{{ID: "c-1", PullRequest: 12, Commit: "abcdef0123456789", State: "done", Conclusion: "failure", Title: "50% passed, 100% before"}}})
		case "GET /v1/agent-context-packages/frontend/git/checks/c-1":
			_ = json.NewEncoder(w).Encode(api.AgentContextCheck{ID: "c-1", Repository: "acme/shop", PullRequest: 12, Commit: "abcdef0123456789", State: "done", Conclusion: "failure",
				Title: "50% passed, 100% before", Result: &api.AgentContextSuite{Live: &api.AgentContextSuiteArm{SuccessRate: 100}, Candidate: &api.AgentContextSuiteArm{SuccessRate: 50},
					TrialList: []api.AgentContextSuiteTrial{{N: 2, Arm: "candidate", State: "failed", Task: "dialog"}}}})
		case "DELETE /v1/agent-context-packages/frontend/git/checks":
			w.WriteHeader(http.StatusNoContent)
		case "GET /v1/agent-context-packages/frontend/usage":
			f.query = r.URL.RawQuery
			rate := 0.75
			_ = json.NewEncoder(w).Encode(api.AgentContextUsage{Package: "frontend", Version: 2, Runs: 40, RunsWithOutcome: 20, SuccessRate: &rate,
				Files: []api.AgentContextFileUsage{
					{Package: "frontend", Version: 2, Path: "instructions/ui.md", Tokens: 2500, Pinned: true, Runs: 40, RunsInjected: 40, CallsInjected: 100, TokensSent: 250000, SuccessRateUsed: &rate, Finding: "large"},
					{Package: "base", Version: 1, Path: "knowledge/old.md", Tokens: 10, Runs: 40, Finding: "unused"}},
				Unanswered: []api.AgentContextUsageNeed{{Topic: "refund policy", Count: 4, Runs: 3}}})
		case "PUT /v1/agent-context-packages/frontend/semantic-search":
			var req api.AgentContextSemanticSearchRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.query = req.IntegrationID + "|" + req.Model
			_ = json.NewEncoder(w).Encode(api.AgentContextSemanticSearch{Package: "frontend", IntegrationID: req.IntegrationID, Model: req.Model, Files: 3})
		case "GET /v1/agent-context-packages/frontend/semantic-search":
			_ = json.NewEncoder(w).Encode(api.AgentContextSemanticSearch{Package: "frontend", Model: "m", Files: 3, Indexed: 2, Failed: 1, ErrorCode: "call_failed"})
		case "DELETE /v1/agent-context-packages/frontend/semantic-search":
			f.query = "deleted"
			w.WriteHeader(http.StatusNoContent)
		case "DELETE /v1/agent-context-packages/frontend/git":
			w.WriteHeader(http.StatusNoContent)
		case "PUT /v1/agent-context-agent-bindings/pr-triage":
			_ = json.NewEncoder(w).Encode(api.AgentContextBinding{Agent: "pr-triage", Context: "frontend@live", Inject: "pinned", PinnedTokens: 12})
		case "DELETE /v1/agent-context-agent-bindings/pr-triage":
			w.WriteHeader(http.StatusNoContent)
		case "GET /v1/agent-context-packages":
			_ = json.NewEncoder(w).Encode(api.AgentContextList{Packages: []api.AgentContextPackage{{Name: "frontend", LiveVersion: &live, LatestVersion: 2}}})
		case "GET /v1/agent-context-packages/frontend/versions/live/files/instructions/ui.md":
			_, _ = w.Write([]byte("Use the Dialog component.\n"))
		case "POST /v1/agent-context-packages/frontend/versions/3/search":
			var req api.AgentContextSearchRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(api.AgentContextSearchResult{Hits: []api.AgentContextSearchHit{{Path: "k.md", Line: 4, Text: req.Query}}})
		case "PUT /v1/agent-context-packages/frontend/live":
			v := 2
			_ = json.NewEncoder(w).Encode(api.AgentContextPackage{Name: "frontend", LiveVersion: &v, PreviousLiveVersion: &live})
		case "GET /v1/agent-context-runs":
			_ = json.NewEncoder(w).Encode(api.AgentContextRunList{Runs: []api.AgentContextRun{{Key: "task-1", Source: "header", Context: "frontend@2", Turns: 3}}})
		case "GET /v1/agent-context-runs/task-1":
			_ = json.NewEncoder(w).Encode(api.AgentContextRunDetail{AgentContextRun: api.AgentContextRun{Key: "task-1", Source: "header", Turns: 1},
				TurnList: []api.AgentContextTurnSummary{{N: 1, Model: "gpt-4o", InputTokens: 40}}, Warnings: []string{"2 turns over budget"},
				Unread: []string{"knowledge/drawers.md"}})
		case "GET /v1/agent-context-runs/task-1/turns/1":
			_ = json.NewEncoder(w).Encode(api.AgentContextTurn{AgentContextTurnSummary: api.AgentContextTurnSummary{N: 1}, Run: "task-1",
				Segments: []api.AgentContextSegment{{Kind: "tool", Name: "read_file", Bytes: 400, Tokens: 100, Estimate: true}}})
		case "GET /v1/agent-context-runs/task-1/diff":
			f.query = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(api.AgentContextRunDiff{Run: api.AgentContextRun{Key: "task-1"}, Against: api.AgentContextRun{Key: "task-2"}, Shared: 4})
		case "POST /v1/agent-context-runs/task-1/outcome":
			var req api.AgentContextOutcomeRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			_ = json.NewEncoder(w).Encode(api.AgentContextRun{Key: "task-1", Outcome: &api.AgentContextOutcome{Result: req.Result, Score: req.Score}})
		case "GET /v1/apps/web/outbound-bindings":
			_ = json.NewEncoder(w).Encode(api.OutboundAppBindingList{Items: []api.OutboundAppBinding{{Integration: api.OutboundIntegrationOffer{ID: "int-1", Name: "openai"}}}})
		case "PUT /v1/agent-context-bindings/web/int-1":
			var req api.PutAgentContextBindingRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.query = req.Context
			_ = json.NewEncoder(w).Encode(api.AgentContextBinding{App: "web", IntegrationID: "int-1", Context: req.Context, Inject: req.Inject, PinnedTokens: 9})
		case "DELETE /v1/agent-context-bindings/web/int-1":
			w.WriteHeader(http.StatusNoContent)
		case "GET /v1/agent-context-needs":
			f.query = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(api.AgentContextNeedGroupList{Groups: []api.AgentContextNeedGroup{{TopicKey: "shipping", Topic: "Shipping",
				Status: "open", Count: 3, Runs: 2, Questions: []string{"Where do you ship?"}}}})
		case "POST /v1/agent-context-needs/answer":
			var req api.AgentContextNeedAnswerRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.query = req.Topic + "|" + req.Context + "|" + req.Path + "|" + req.Answer
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.AgentContextNeedAnswerResult{Answered: 3, Version: api.AgentContextVersion{Package: req.Context, Version: 4}})
		case "POST /v1/agent-context-needs/dismiss":
			_ = json.NewEncoder(w).Encode(api.AgentContextNeedDismissResult{Dismissed: 1})
		case "POST /v1/agent-context-packages/frontend/proposals":
			var req api.AgentContextProposalRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.query = req.Run + "|" + req.Correction + "|" + req.DraftWith + "|" + req.Model
			v := 5
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.AgentContextProposal{ID: "p-1", Package: "frontend", BaseVersion: 4, Version: &v, Status: "ready"})
		case "GET /v1/agent-context-packages/frontend/proposals":
			_ = json.NewEncoder(w).Encode(api.AgentContextProposalList{Proposals: []api.AgentContextProposal{{ID: "p-1", Status: "ready", BaseVersion: 4, Correction: "Never use alert()."}}})
		case "POST /v1/agent-context-packages/frontend/proposals/p-1/pull-request":
			v := 5
			_ = json.NewEncoder(w).Encode(api.AgentContextProposal{ID: "p-1", Package: "frontend", BaseVersion: 4, Version: &v, Status: "ready",
				PullRequest: &api.AgentContextPullRequest{Number: 7, URL: "https://github.com/acme/shop/pull/7"}})
		case "POST /v1/agent-context-packages/frontend/proposals/p-1/redraft":
			_ = json.NewEncoder(w).Encode(api.AgentContextProposal{ID: "p-2", Package: "frontend", BaseVersion: 5, Status: "drafting"})
		case "POST /v1/agent-context-packages/frontend/suggestions":
			var req api.AgentContextSuggestionRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			out := api.AgentContextSuggestion{Package: "frontend", BaseVersion: 4, State: "estimate", Model: req.Model, Failures: 6, Questions: 2,
				MaxFixes: *req.MaxFixes, TestCalls: *req.TestCalls}
			if cost := int64(12000); req.DryRun {
				out.Estimate = &api.AgentContextSuggestionCost{UnexplainedFailures: 3, ModelCallsMax: 9, CostMillicentsMax: &cost}
			} else {
				out.ID, out.State = "s-1", "running"
				w.WriteHeader(http.StatusAccepted)
			}
			_ = json.NewEncoder(w).Encode(out)
		case "GET /v1/agent-context-packages/frontend/suggestions/s-1":
			v, pass := 5, true
			_ = json.NewEncoder(w).Encode(api.AgentContextSuggestion{ID: "s-1", Package: "frontend", BaseVersion: 4, State: "done", Fixes: []api.AgentContextSuggestedFix{
				{Reason: "four runs used alert()", Runs: []string{"a", "b"}, Proposal: api.AgentContextProposal{ID: "p-1", BaseVersion: 4, Version: &v, Status: "ready", Correction: "Never use alert()."},
					Test: &api.AgentContextEvaluation{State: "done", Pass: &pass, Wins: 2, Ties: 1}},
				{Topics: []string{"refund policy"}, Proposal: api.AgentContextProposal{ID: "p-3", Status: "failed", ErrorCode: "agent_context_draft_no_diff", Correction: "Refunds take 5 days."}}}})
		case "POST /v1/agent-context-packages/frontend/proposals/p-1/promote":
			v := 5
			_ = json.NewEncoder(w).Encode(api.AgentContextProposal{ID: "p-1", Package: "frontend", BaseVersion: 4, Version: &v, Status: "promoted"})
		case "POST /v1/agent-context-packages/frontend/evaluations":
			var req api.AgentContextEvaluationRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.query = req.JudgeIntegration + "|" + req.JudgeModel
			if req.SampleSize != nil {
				f.query += "|" + string(rune('0'+*req.SampleSize))
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.AgentContextEvaluation{ID: "e-1", Package: "frontend", BaseVersion: 4, CandidateVersion: req.Version, State: "pending"})
		case "GET /v1/agent-context-packages/frontend/evaluations/e-1":
			pass := true
			_ = json.NewEncoder(w).Encode(api.AgentContextEvaluation{ID: "e-1", Package: "frontend", BaseVersion: 4, CandidateVersion: 5, State: "done",
				Pass: &pass, Wins: 3, Ties: 1, MaxLossRate: 20, Items: []api.AgentContextEvaluationItem{{RunKey: "task-1", Turn: 2, Verdict: "win"}}})
		case "PUT /v1/agent-context-packages/frontend/canary":
			var req api.PutAgentContextCanaryRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			drop := -1
			if req.MaxSuccessRateDrop != nil {
				drop = *req.MaxSuccessRateDrop
			}
			f.query = string(rune('0'+req.Version)) + "|" + string(rune('0'+req.Percent/10)) + "|" + string(rune('0'+drop))
			_ = json.NewEncoder(w).Encode(api.AgentContextCanary{Package: "frontend", BaseVersion: 4, Version: req.Version, Percent: req.Percent, State: "active", OutcomesMissing: true, MinRunsWithOutcome: 20})
		case "GET /v1/agent-context-packages/frontend/canary":
			rate := 0.5
			tokens, cost := int64(1200), int64(40)
			_ = json.NewEncoder(w).Encode(api.AgentContextCanary{Package: "frontend", BaseVersion: 4, Version: 5, Percent: 10, State: "rolled_back", Reason: "tokens",
				Live:      &api.AgentContextCanaryArm{Version: 4, Runs: 60},
				Candidate: &api.AgentContextCanaryArm{Version: 5, Runs: 55, RunsWithOutcome: 20, SuccessRate: &rate, TokensPerRun: &tokens, CostPerRunMillicents: &cost}})
		case "POST /v1/agent-context-packages/frontend/suites":
			var req api.AgentContextSuiteRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.query = req.Checkpoint + "|" + strings.Join(req.Run, " ") + "|" + req.Tasks[0].Name + "|" + strings.Join(req.Tasks[0].Check, " ")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.AgentContextSuite{ID: "s-1", Package: "frontend", BaseVersion: 4, CandidateVersion: req.Version,
				Checkpoint: req.Checkpoint, State: "pending", Tasks: req.Tasks})
		case "GET /v1/agent-context-packages/frontend/suites/s-1":
			pass := true
			exit := 0
			_ = json.NewEncoder(w).Encode(api.AgentContextSuite{ID: "s-1", Package: "frontend", BaseVersion: 4, CandidateVersion: 5, Checkpoint: "base",
				State: "done", Pass: &pass, Live: &api.AgentContextSuiteArm{Version: 4, Passed: 2, Failed: 1, SuccessRate: 66},
				Candidate: &api.AgentContextSuiteArm{Version: 5, Passed: 3, SuccessRate: 100},
				TrialList: []api.AgentContextSuiteTrial{{N: 1, Task: "greet", Arm: "live", State: "passed", RunExitCode: &exit}}})
		case "GET /v1/agent-context-packages/frontend/suites":
			_ = json.NewEncoder(w).Encode(api.AgentContextSuiteList{Suites: []api.AgentContextSuite{{ID: "s-1", State: "running", BaseVersion: 4, CandidateVersion: 5, Trials: 3}}})
		case "DELETE /v1/agent-context-packages/frontend/suites/s-1":
			_ = json.NewEncoder(w).Encode(api.AgentContextSuite{ID: "s-1", Package: "frontend", State: "cancelled", CancelRequested: true})
		case "GET /v1/agent-context-bindings":
			_ = json.NewEncoder(w).Encode(api.AgentContextBindingList{Bindings: []api.AgentContextBinding{{App: "web", IntegrationName: "openai", Context: "frontend@live", Inject: "pinned"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func runAgentContextCLI(t *testing.T, srv *httptest.Server, args ...string) (int, string) {
	t.Helper()
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run(args)
	restore()
	return code, out.String()
}

func TestAgentContextPushPacksTheDirectory(t *testing.T) {
	dir := t.TempDir()
	for p, body := range map[string]string{
		"context.yaml":       "name: frontend\nrequires: [base@live]\n",
		"instructions/ui.md": "Use the Dialog component.\n",
		".git/HEAD":          "ref: refs/heads/main\n",
		".env":               "SECRET=1\n",
	} {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeAgentContextAPI{}
	code, out := runAgentContextCLI(t, f.serve(t), "agent", "context", "package", "push", dir, "--note", "dialog rule", "--live")
	if code != 0 {
		t.Fatalf("push: code %d, out %q, calls %v", code, out, f.calls)
	}
	sort.Strings(f.pushed)
	if got := strings.Join(f.pushed, ","); got != "context.yaml,instructions/ui.md" {
		t.Fatalf("pushed %s; hidden files must be skipped", got)
	}
	if !strings.Contains(f.query, "live=true") || !strings.Contains(f.query, "note=dialog+rule") {
		t.Fatalf("query = %q", f.query)
	}
	if !strings.Contains(out, "Pushed frontend@2") {
		t.Fatalf("out = %q", out)
	}
}

func TestAgentContextReadListSearchPromote(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "read", "frontend", "instructions/ui.md"); code != 0 || out != "Use the Dialog component.\n" {
		t.Fatalf("read: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "list"); code != 0 || !strings.Contains(out, "frontend") {
		t.Fatalf("list: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "search", "frontend", "mobile", "nav", "--version", "3"); code != 0 || !strings.Contains(out, "k.md:4: mobile nav") {
		t.Fatalf("search: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "promote", "frontend", "2"); code != 0 || !strings.Contains(out, "live at version 2 (previous: 1)") {
		t.Fatalf("promote: %d %q", code, out)
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "context", "package", "search", "frontend", "x", "--version", "zero"); code != 1 {
		t.Fatalf("bad --version accepted: %d", code)
	}
}

// adr: 20261218233807
func TestAgentContextUsage(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	code, out := runAgentContextCLI(t, srv, "agent", "package", "usage", "frontend", "--version", "2", "--days", "7")
	if code != 0 || f.query != "days=7&version=2" {
		t.Fatalf("usage: %d, query %q", code, f.query)
	}
	for _, want := range []string{"frontend@2: 40 runs", "75% succeeded (20 reported an outcome)", "250000", "large, and sent with every call",
		"base@1/knowledge/old.md", "no run used it", "/context drive", "refund policy: 4 times in 3 runs"} {
		if !strings.Contains(out, want) {
			t.Fatalf("usage lacks %q: %s", want, out)
		}
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "package", "usage", "frontend", "--version", "zero"); code != 1 {
		t.Fatalf("bad --version accepted: %d", code)
	}
}

// adr: 20261218233807
func TestAgentContextSuggest(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	ask := []string{"agent", "package", "suggest", "frontend", "--integration", "int-1", "--model", "m"}
	code, out := runAgentContextCLI(t, srv, append(ask, "--dry-run")...)
	if code != 0 || !strings.Contains(out, "6 failed runs and 2 unanswered questions") || !strings.Contains(out, "3 more failed runs have no note") ||
		!strings.Contains(out, "at most 3 fixes, tested on 5 past calls each") || !strings.Contains(out, "$0.12") {
		t.Fatalf("estimate: %d %q", code, out)
	}
	// Nobody can answer the question here, so nothing starts without --yes.
	f.calls = nil
	if code, _ := runAgentContextCLI(t, srv, ask...); code == 0 || len(f.calls) != 1 {
		t.Fatalf("without --yes: %d, calls %v", code, f.calls)
	}
	if code, out := runAgentContextCLI(t, srv, append(ask, "--yes", "--no-wait")...); code != 0 || !strings.Contains(out, "suggest frontend --show s-1") {
		t.Fatalf("no wait: %d %q", code, out)
	}
	code, out = runAgentContextCLI(t, srv, "agent", "package", "suggest", "frontend", "--show", "s-1")
	for _, want := range []string{"1. Never use alert().", "why: four runs used alert()", "not worse than live on past calls (better 2, same 1, worse 0)",
		"proposals promote frontend p-1", "questions about refund policy", "failed: agent_context_draft_no_diff", "proposals redraft frontend"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("show lacks %q: %d %s", want, code, out)
		}
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "package", "proposals", "redraft", "frontend", "p-1"); code != 0 || !strings.Contains(out, "p-2") {
		t.Fatalf("redraft: %d %q", code, out)
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "package", "suggest", "frontend", "--model", "m"); code != 1 {
		t.Fatalf("a request without an integration was accepted: %d", code)
	}
}

func TestAgentContextRuns(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "runs", "list"); code != 0 || !strings.Contains(out, "task-1") || !strings.Contains(out, "frontend@2") {
		t.Fatalf("runs list: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "runs", "show", "task-1"); code != 0 ||
		!strings.Contains(out, "2 turns over budget") || !strings.Contains(out, "knowledge/drawers.md") {
		t.Fatalf("runs show: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "runs", "show", "task-1", "--turn", "1"); code != 0 ||
		!strings.Contains(out, "tool read_file") || !strings.Contains(out, "~100") {
		t.Fatalf("runs show --turn: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "runs", "diff", "task-1", "task-2"); code != 0 ||
		!strings.Contains(out, "4 segments shared") || f.query != "against=task-2" {
		t.Fatalf("runs diff: %d %q query %q", code, out, f.query)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "runs", "outcome", "task-1", "success", "--score", "0.9"); code != 0 ||
		!strings.Contains(out, "Recorded success for task-1") {
		t.Fatalf("runs outcome: %d %q", code, out)
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "context", "runs", "outcome", "task-1", "success", "--score", "2"); code != 1 {
		t.Fatalf("a score over 1 was accepted: %d", code)
	}
}

func TestAgentContextBindings(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "bind", "frontend@live", "--app", "web", "--integration", "openai"); code != 0 ||
		f.query != "frontend@live" || !strings.Contains(out, "web through int-1 now gets frontend@live") {
		t.Fatalf("bind: %d %q (sent %q)", code, out, f.query)
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "context", "bind", "frontend@live", "--app", "web", "--integration", "stripe"); code != 1 {
		t.Fatalf("binding through an integration the app lacks = %d", code)
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "context", "bind", "Bad Name", "--app", "web", "--integration", "int-1"); code != 1 {
		t.Fatalf("a malformed context was accepted: %d", code)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "bindings"); code != 0 || !strings.Contains(out, "frontend@live") {
		t.Fatalf("bindings: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "unbind", "--app", "web", "--integration", "int-1"); code != 0 || !strings.Contains(out, "no longer gets a context") {
		t.Fatalf("unbind: %d %q", code, out)
	}
}

func TestAgentContextNeedsAndProposals(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "needs", "--status", "all"); code != 0 || f.query != "status=all" ||
		!strings.Contains(out, "Shipping") || !strings.Contains(out, "Where do you ship?") {
		t.Fatalf("needs list: %d %q (%q)", code, out, f.query)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "needs", "answer", "shipping", "--context", "support", "--path", "k/s.md", "--answer", "US only"); code != 0 ||
		f.query != "shipping|support|k/s.md|US only" || !strings.Contains(out, "version 4 (not live)") {
		t.Fatalf("needs answer: %d %q (%q)", code, out, f.query)
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "context", "needs", "answer", "shipping", "--context", "support", "--path", "k/s.md"); code != 1 {
		t.Fatalf("answer without text = %d", code)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "needs", "dismiss", "warranty"); code != 0 || !strings.Contains(out, "Dismissed 1") {
		t.Fatalf("needs dismiss: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "propose", "frontend", "--run", "task-1", "--correction", "Never use alert()."); code != 0 ||
		f.query != "task-1|Never use alert().||" || !strings.Contains(out, "draft frontend@5") {
		t.Fatalf("propose: %d %q (%q)", code, out, f.query)
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "context", "package", "propose", "frontend", "--correction", "x", "--draft-with", "int-1"); code != 1 {
		t.Fatalf("draft-with without model = %d", code)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "proposals", "list", "frontend"); code != 0 || !strings.Contains(out, "p-1") {
		t.Fatalf("proposals list: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "proposals", "open-pr", "frontend", "p-1"); code != 0 || !strings.Contains(out, "pull request: https://github.com/acme/shop/pull/7") {
		t.Fatalf("proposals open-pr: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "proposals", "promote", "frontend", "p-1"); code != 0 || !strings.Contains(out, "promoted") {
		t.Fatalf("proposals promote: %d %q", code, out)
	}
	if code, _ := runAgentContextCLI(t, srv, "agent", "context", "package", "proposals", "bogus", "frontend", "p-1"); code != 1 {
		t.Fatalf("unknown proposals action = %d", code)
	}
}

func TestAgentContextEvaluateAndCanary(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "evaluate", "frontend", "--version", "5", "--judge", "int-1", "--judge-model", "gpt-4o-mini", "--sample-size", "5"); code != 0 ||
		f.query != "int-1|gpt-4o-mini|5" || !strings.Contains(out, "PASS  wins 3") || !strings.Contains(out, "canary set frontend --version 5") {
		t.Fatalf("evaluate: %d %q (%q)", code, out, f.query)
	}
	for _, args := range [][]string{
		{"evaluate", "frontend", "--judge", "int-1", "--judge-model", "m"},
		{"evaluate", "frontend", "--version", "5", "--proposal", "p-1", "--judge", "int-1", "--judge-model", "m"},
		{"evaluate", "frontend", "--version", "5"},
		{"canary", "set", "frontend", "--percent", "10"},
		{"canary", "show", "frontend", "extra"},
		{"canary", "bogus", "frontend"},
	} {
		if code, _ := runAgentContextCLI(t, srv, append([]string{"agent", "context", "package"}, args...)...); code != 1 {
			t.Errorf("%v = %d; want 1", args, code)
		}
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "canary", "set", "frontend", "--version", "5", "--percent", "10", "--max-success-rate-drop", "5"); code != 0 ||
		f.query != "5|1|5" || !strings.Contains(out, "10% of new runs") || !strings.Contains(out, "needs 20 runs with an outcome") {
		t.Fatalf("canary set: %d %q (%q)", code, out, f.query)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "canary", "show", "frontend"); code != 0 ||
		!strings.Contains(out, "rolled back: tokens") || !strings.Contains(out, "success 50.0%") || !strings.Contains(out, "tokens/run 1200") {
		t.Fatalf("canary show: %d %q", code, out)
	}
}

func TestAgentContextSuite(t *testing.T) {
	f := &fakeAgentContextAPI{}
	srv := f.serve(t)
	file := filepath.Join(t.TempDir(), "suite.yaml")
	if err := os.WriteFile(file, []byte("checkpoint: base\nrun: [./agent.sh, --fast]\ntasks:\n  - name: greet\n    prompt: Greet the user.\n    check: [./check.sh]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "suite", "run", "frontend", "--file", file, "--version", "5"); code != 0 ||
		f.query != "base|./agent.sh --fast|greet|./check.sh" || !strings.Contains(out, "PASS") || !strings.Contains(out, "candidate v5") ||
		!strings.Contains(out, "canary set frontend --version 5") {
		t.Fatalf("suite run: %d %q (%q)", code, out, f.query)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "suite", "list", "frontend"); code != 0 || !strings.Contains(out, "s-1  running") {
		t.Fatalf("suite list: %d %q", code, out)
	}
	if code, out := runAgentContextCLI(t, srv, "agent", "context", "package", "suite", "cancel", "frontend", "s-1"); code != 0 || !strings.Contains(out, "cancelled") {
		t.Fatalf("suite cancel: %d %q", code, out)
	}
	typo := filepath.Join(t.TempDir(), "typo.yaml")
	if err := os.WriteFile(typo, []byte("checkpoint: base\nrun: [x]\ntrails: 3\ntasks: [{name: a, prompt: p}]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"suite", "run", "frontend", "--version", "5"},
		{"suite", "run", "frontend", "--file", file},
		{"suite", "run", "frontend", "--file", typo, "--version", "5"},
		{"suite", "show", "frontend"},
		{"suite", "bogus", "frontend"},
	} {
		if code, _ := runAgentContextCLI(t, srv, append([]string{"agent", "context", "package"}, args...)...); code != 1 {
			t.Errorf("%v = %d; want 1", args, code)
		}
	}
}

// With --json the list prints one JSON object per package and nothing else.
func TestAgentContextListPrintsJSON(t *testing.T) {
	srv := (&fakeAgentContextAPI{}).serve(t)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"agent", "context", "package", "list", "--json"})
	restore()
	var pkg api.AgentContextPackage
	if err := json.Unmarshal([]byte(out.String()), &pkg); err != nil || code != 0 || pkg.Name != "frontend" || pkg.LatestVersion != 2 {
		t.Fatalf("list --json: code %d, err %v, out %q", code, err, out.String())
	}
}
