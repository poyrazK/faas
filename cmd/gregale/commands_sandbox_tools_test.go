package main_test

// adr: 20261218142233 §3 — `gregale sandbox tool publish` sends the schema
// and example files with the entrypoint, waits until the version is ready
// and prints it, and refuses a bad example before any request.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type fakeSandboxToolsAPI struct {
	mu    sync.Mutex
	reqs  []api.PublishSandboxToolRequest
	polls int
	// calls are the call requests with their Idempotency-Key and wait;
	// callFails makes the call end as a tool error.
	calls     []api.CallSandboxToolRequest
	callKeys  []string
	callWaits []string
	callReads int
	callFails bool
	grants    []api.GrantSandboxToolRequest
	history   string
	prices    []api.SetSandboxToolPriceRequest
	billing   []string
}

func (f *fakeSandboxToolsAPI) serve(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		v := api.SandboxToolVersion{N: 1, State: api.SandboxToolPublishing, Step: api.SandboxToolStepExamples,
			Command: []string{"python3", "analyze.py"}, TimeoutSec: 60, SourceID: "sbx-1"}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-tools":
			var req api.PublishSandboxToolRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.reqs = append(f.reqs, req)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.PublishSandboxToolResponse{Tool: api.SandboxTool{Name: req.Name}, Version: v})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-tools/analyze-report/versions/1":
			if f.polls++; f.polls > 1 {
				v.State, v.Step = api.SandboxToolReady, ""
				v.Results = []api.SandboxToolExampleResult{{Name: "acme", Passed: true, Output: json.RawMessage(`{"score":1}`)}}
			}
			_ = json.NewEncoder(w).Encode(v)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-tools/analyze-report/calls":
			var req api.CallSandboxToolRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.calls, f.callKeys = append(f.calls, req), append(f.callKeys, r.Header.Get("Idempotency-Key"))
			f.callWaits = append(f.callWaits, r.URL.Query().Get("wait"))
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.SandboxToolCall{ID: "call-1", Tool: "analyze-report", Version: 2, State: api.SandboxToolCallRunning})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-tools/analyze-report/calls/call-1":
			f.callReads++
			c := api.SandboxToolCall{ID: "call-1", Tool: "analyze-report", Version: 2, State: api.SandboxToolCallSucceeded,
				Output: json.RawMessage(`{"score":0.9}`)}
			if f.callFails {
				code := 3
				c.State, c.Output, c.ExitCode, c.StderrTail = api.SandboxToolCallFailed, nil, &code, "Traceback: boom\n"
				c.Error = &api.SandboxToolError{Code: api.SandboxToolCallErrTool, Message: "the command exited 3"}
			}
			_ = json.NewEncoder(w).Encode(c)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-tools/analyze-report/grants":
			var req api.GrantSandboxToolRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.grants = append(f.grants, req)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.SandboxToolGrant{ID: "grant-1", Tool: "analyze-report",
				Grantee: api.SandboxToolGrantee{Kind: api.SandboxToolGranteeAccount, Label: req.Grantee}, MinVersion: 1,
				CallsPerDay: req.CallsPerDay})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-tools/analyze-report/calls":
			f.history = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(api.ListSandboxToolCallsResponse{NextCursor: "call-9", Calls: []api.SandboxToolCallSummary{{ID: "call-9",
				Version: 2, State: api.SandboxToolCallFailed, Caller: api.SandboxToolGrantee{Kind: api.SandboxToolGranteeAccount, Label: "b@example.com"},
				Error: &api.SandboxToolError{Code: api.SandboxToolCallErrTool}}},
				Totals: &api.SandboxToolCallTotals{Calls: 3, Failed: 1, RetentionDays: 7}})
		case r.Method == http.MethodPut && r.URL.Path == "/v1/sandbox-tools/analyze-report/price":
			var req api.SetSandboxToolPriceRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.prices = append(f.prices, req)
			_ = json.NewEncoder(w).Encode(api.SandboxToolVersion{N: max(req.Version, 1), State: api.SandboxToolReady,
				PriceMillicents: req.PriceMillicents})
		case r.URL.Path == "/v1/sandbox-tools/analyze-report/spend-cap" || r.URL.Path == "/v1/sandbox-tool-statements/billing-policy":
			body, _ := io.ReadAll(r.Body)
			f.billing = append(f.billing, r.Method+" "+r.URL.RawQuery+" "+strings.TrimSpace(string(body)))
			switch {
			case r.Method == http.MethodDelete:
				w.WriteHeader(http.StatusNoContent)
			case strings.HasSuffix(r.URL.Path, "/spend-cap"):
				_ = json.NewEncoder(w).Encode(api.SandboxTool{Name: "analyze-report", SpendCapMillicents: 2_000_000,
					GranteeSpend: &api.SandboxToolSpend{Period: "2026-12", SpentMillicents: 150_000, HeldMillicents: 5_000}})
			default:
				_ = json.NewEncoder(w).Encode(api.SandboxToolBillingPolicy{BlockOverdueAfterDays: 14, Blocked: []api.SandboxToolBlockedGrantee{{
					Grantee: api.SandboxToolGrantee{Kind: api.SandboxToolGranteeOrg, Label: "acme"}, Period: "2026-11", TotalMillicents: 1_000_000}}})
			}
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	old := *main.SandboxToolPoll
	*main.SandboxToolPoll = time.Millisecond
	t.Cleanup(func() { *main.SandboxToolPoll = old })
}

func writeToolFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSandboxToolPublishWaitsAndPrintsJSON(t *testing.T) {
	f := &fakeSandboxToolsAPI{}
	f.serve(t)
	dir := t.TempDir()
	schema := writeToolFile(t, dir, "input.json", `{"type":"object","properties":{"ticker":{"type":"string"}}}`)
	example := writeToolFile(t, dir, "acme.json", `{"ticker":"ACME"}`)
	*main.JsonOutput = true
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-tools", "publish", "sbx-1", "--name", "analyze-report", "--entrypoint", "analyze.py",
		"--schema", schema, "--example", "acme=" + example, "--timeout", "90s"})
	restore()
	if code != 0 {
		t.Fatalf("publish = %d:\n%s", code, stdout)
	}
	if len(f.reqs) != 1 {
		t.Fatalf("sent %d publishes", len(f.reqs))
	}
	req := f.reqs[0]
	if req.SandboxID != "sbx-1" || req.Entrypoint != "analyze.py" || req.TimeoutSec != 90 || len(req.Examples) != 1 ||
		req.Examples[0].Name != "acme" || string(req.Examples[0].Input) != `{"ticker":"ACME"}` {
		t.Fatalf("publish request %+v", req)
	}
	var v api.SandboxToolVersion
	if err := json.Unmarshal([]byte(stdout.String()), &v); err != nil || v.State != api.SandboxToolReady || len(v.Results) != 1 {
		t.Fatalf("printed %q (%v)", stdout, err)
	}
}

func TestSandboxToolPublishRefusesBadExampleBeforeRequest(t *testing.T) {
	f := &fakeSandboxToolsAPI{}
	f.serve(t)
	dir := t.TempDir()
	schema := writeToolFile(t, dir, "input.json", `{"type":"object"}`)
	bad := writeToolFile(t, dir, "bad.json", `{not json`)
	for name, args := range map[string][]string{
		"not json":        {"--example", "acme=" + bad},
		"no name":         {"--example", "=" + bad},
		"partial timeout": {"--example", "acme=" + schema, "--timeout", "1500ms"},
	} {
		_, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"sandbox-tools", "publish", "sbx-1", "--name", "analyze-report", "--entrypoint", "a.py",
			"--schema", schema}, args...))
		restore()
		if code == 0 {
			t.Errorf("%s: publish succeeded", name)
		}
	}
	if len(f.reqs) != 0 {
		t.Fatalf("sent %d publishes for refused input", len(f.reqs))
	}
}

func TestSandboxToolCallPrintsTheResult(t *testing.T) {
	f := &fakeSandboxToolsAPI{}
	f.serve(t)
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-tools", "call", "analyze-report@2", "--input-json", `{"ticker":"ACME"}`, "--key", "k-1"})
	restore()
	if code != 0 {
		t.Fatalf("call = %d:\n%s", code, stdout)
	}
	if len(f.calls) != 1 || f.calls[0].Version != 2 || string(f.calls[0].Input) != `{"ticker":"ACME"}` || f.callKeys[0] != "k-1" ||
		f.callWaits[0] == "" || f.callReads != 1 {
		t.Fatalf("calls %+v keys %q waits %q reads %d", f.calls, f.callKeys, f.callWaits, f.callReads)
	}
	var out map[string]float64
	if err := json.Unmarshal([]byte(stdout.String()), &out); err != nil || out["score"] != 0.9 {
		t.Fatalf("printed %q (%v)", stdout, err)
	}
}

func TestSandboxToolCallToolErrorExitsOneWithJSON(t *testing.T) {
	f := &fakeSandboxToolsAPI{callFails: true}
	f.serve(t)
	*main.JsonOutput = true
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-tools", "call", "analyze-report", "--input-json", `{"ticker":"ACME"}`})
	restore()
	var c api.SandboxToolCall
	if code != 1 || json.Unmarshal([]byte(stdout.String()), &c) != nil || c.Error == nil || c.Error.Code != api.SandboxToolCallErrTool ||
		c.ExitCode == nil || *c.ExitCode != 3 {
		t.Fatalf("call = %d %q", code, stdout)
	}
	if f.calls[0].Version != 0 {
		t.Fatalf("unpinned call sent version %d", f.calls[0].Version)
	}
}

func TestSandboxToolCallRefusesBadArgumentsBeforeRequest(t *testing.T) {
	f := &fakeSandboxToolsAPI{}
	f.serve(t)
	for name, args := range map[string][]string{
		"no input":    {"analyze-report"},
		"both inputs": {"analyze-report", "--input-json", "{}", "--input", "x.json"},
		"bad version": {"analyze-report@0", "--input-json", "{}"},
		"not json":    {"analyze-report", "--input-json", "{nope"},
	} {
		_, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"sandbox-tools", "call"}, args...))
		restore()
		if code == 0 {
			t.Errorf("%s: call succeeded", name)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("sent %d calls for refused arguments", len(f.calls))
	}
}

func TestSandboxToolGrantSendsTheGrant(t *testing.T) {
	f := &fakeSandboxToolsAPI{}
	f.serve(t)
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-tools", "grant", "analyze-report", "--to", "b@example.com", "--calls-per-day", "100",
		"--max-version", "3"})
	restore()
	if code != 0 || len(f.grants) != 1 || f.grants[0] != (api.GrantSandboxToolRequest{Grantee: "b@example.com", MaxVersion: 3, CallsPerDay: 100}) ||
		!strings.Contains(stdout.String(), "grant-1") {
		t.Fatalf("grant = %d %+v %q", code, f.grants, stdout)
	}
	for _, args := range [][]string{{"analyze-report", "--calls-per-day", "1"}, {"analyze-report", "--to", "b@example.com"}} {
		if code := main.Run(append([]string{"sandbox-tools", "grant"}, args...)); code != 1 {
			t.Errorf("%q = %d, want 1", args, code)
		}
	}
	if len(f.grants) != 1 {
		t.Fatalf("refused grants were sent: %+v", f.grants)
	}
}

func TestSandboxToolPriceSendsDollarsAsMillicents(t *testing.T) {
	f := &fakeSandboxToolsAPI{}
	f.serve(t)
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-tools", "price", "analyze-report@2", "0.05"})
	restore()
	if code != 0 || len(f.prices) != 1 || f.prices[0] != (api.SetSandboxToolPriceRequest{Version: 2, PriceMillicents: 5000}) ||
		!strings.Contains(stdout.String(), "USD 0.05/call") {
		t.Fatalf("price = %d %+v %q", code, f.prices, stdout)
	}
	if code := main.Run([]string{"sandbox-tools", "price", "analyze-report", "-1"}); code != 1 {
		t.Errorf("negative price = %d, want 1", code)
	}
	code = main.Run([]string{"sandbox-tools", "grant", "analyze-report", "--to", "b@example.com", "--calls-per-day", "5", "--price", "0"})
	if code != 0 || len(f.grants) != 1 || f.grants[0].PriceMillicents == nil || *f.grants[0].PriceMillicents != 0 {
		t.Fatalf("grant with a free price = %d %+v", code, f.grants)
	}
	if len(f.prices) != 1 {
		t.Fatalf("refused prices were sent: %+v", f.prices)
	}
}

// adr: 20261218142233 amendment 3
func TestSandboxToolHistory(t *testing.T) {
	f := &fakeSandboxToolsAPI{}
	f.serve(t)
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox", "tool", "history", "analyze-report", "--caller", "b@example.com", "--state", "failed", "--limit", "1"})
	restore()
	if code != 0 || f.history != "caller=b%40example.com&limit=1&state=failed" {
		t.Fatalf("history = %d for %q", code, f.history)
	}
	for _, want := range []string{"3 calls", "1 failed", "call-9", "b@example.com", "tool_error", "--cursor call-9"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("history does not show %q:\n%s", want, stdout)
		}
	}
	if code := main.Run([]string{"sandbox", "tool", "history"}); code != 1 {
		t.Errorf("history without a tool = %d", code)
	}
}

func TestSandboxToolSpendCapAndBillingPolicy(t *testing.T) {
	f := &fakeSandboxToolsAPI{}
	f.serve(t)
	for _, tc := range []struct {
		args  []string
		sent  string
		shows []string
	}{
		{[]string{"spend-cap", "set", "analyze-report", "20"}, `PUT monthly_millicents=2000000 {"monthly_millicents":2000000}`, []string{"20", "1.5", "2026-12"}},
		{[]string{"spend-cap", "delete", "analyze-report"}, "DELETE  ", []string{"removed"}},
		{[]string{"billing-policy", "set", "--block-overdue-after-days", "14"}, `PUT block_overdue_after_days=14 {"block_overdue_after_days":14}`, []string{"14 days", "acme"}},
		{[]string{"billing-policy", "get"}, "GET  ", []string{"14 days", "acme", "2026-11"}},
		{[]string{"billing-policy", "delete"}, "DELETE  ", []string{"removed"}},
	} {
		stdout, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"sandbox", "tool"}, tc.args...))
		restore()
		if code != 0 || f.billing[len(f.billing)-1] != tc.sent {
			t.Fatalf("%v = %d, sent %q", tc.args, code, f.billing)
		}
		for _, want := range tc.shows {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("%v does not show %q:\n%s", tc.args, want, stdout)
			}
		}
	}
	sent := len(f.billing)
	for _, args := range [][]string{{"spend-cap", "set", "analyze-report", "0"}, {"spend-cap", "set", "analyze-report"}, {"billing-policy", "set"}} {
		if code := main.Run(append([]string{"sandbox", "tool"}, args...)); code != 1 || len(f.billing) != sent {
			t.Errorf("%v = %d, sent %q; want refused", args, code, f.billing[sent:])
		}
	}
}
