package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// sandboxToolsAPI answers the sandbox tool routes: one own tool, one
// granted tool, and calls of each.
type sandboxToolsAPI struct {
	mu    sync.Mutex
	calls map[string]api.CallSandboxToolRequest
	// history and grantTerms are the last queries; a grant asks a person
	// until approved.
	history, grantTerms string
	approved, revoked   bool
}

func (f *sandboxToolsAPI) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	schema := json.RawMessage(`{"type":"object","properties":{"ticker":{"type":"string"}},"required":["ticker"]}`)
	exit := 3
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/sandbox-tools":
		_ = json.NewEncoder(w).Encode(api.ListSandboxToolsResponse{Tools: []api.SandboxTool{{Name: "analyze-report", LatestN: 1},
			{Name: "unpublished"}}})
	case "GET /v1/sandbox-tools/analyze-report/versions/1":
		_ = json.NewEncoder(w).Encode(api.SandboxToolVersion{N: 1, State: api.SandboxToolReady, Description: "Summarize a report.", InputSchema: schema})
	case "GET /v1/sandbox-tools-granted":
		_ = json.NewEncoder(w).Encode(api.ListGrantedSandboxToolsResponse{Tools: []api.GrantedSandboxTool{{Name: "owner.lint", Owner: "owner",
			Tool: "lint", Version: 2, Description: "Lint a file.", InputSchema: json.RawMessage(`{"type":"object"}`)}}})
	case "POST /v1/sandbox-tools/analyze-report/calls", "POST /v1/sandbox-tools/owner.lint/calls":
		var req api.CallSandboxToolRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/sandbox-tools/"), "/calls")
		f.calls[name] = req
		c := api.SandboxToolCall{ID: "call-1", Tool: name, Version: 1, State: api.SandboxToolCallSucceeded, Output: json.RawMessage(`{"score":0.9}`)}
		if name == "owner.lint" {
			c = api.SandboxToolCall{ID: "call-2", Tool: name, Version: 2, State: api.SandboxToolCallFailed, ExitCode: &exit,
				StderrTail: "boom\n", Error: &api.SandboxToolError{Code: api.SandboxToolCallErrTool, Message: "the command exited 3"}}
		}
		_ = json.NewEncoder(w).Encode(c)
	case "GET /v1/sandbox-tools/analyze-report/calls":
		f.history = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(api.ListSandboxToolCallsResponse{Calls: []api.SandboxToolCallSummary{{ID: "call-1", Version: 1,
			State: api.SandboxToolCallSucceeded, Caller: api.SandboxToolGrantee{Kind: api.SandboxToolGranteeAccount, Label: "b@example.com"}}},
			Totals: &api.SandboxToolCallTotals{Calls: 1, Succeeded: 1}})
	case "GET /v1/sandbox-tools/analyze-report/grants":
		_ = json.NewEncoder(w).Encode(api.ListSandboxToolGrantsResponse{Grants: []api.SandboxToolGrant{{ID: "grant-1", CallsPerDay: 5}}})
	case "POST /v1/sandbox-tools/analyze-report/grants":
		if f.grantTerms = r.URL.RawQuery; !f.approved {
			p := api.NewProblem(http.StatusPreconditionRequired, api.CodeApprovalRequired, "Approval required", "ask a person")
			p.AgentApproval = &api.AgentApprovalPendingInfo{ID: "11111111-1111-4111-8111-111111111111", Category: api.AgentApprovalBilling,
				ReviewURL: "https://api.example.test/cli-auth?agent_approval=1", ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
			api.WriteProblem(w, p)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxToolGrant{ID: "grant-1", Tool: "analyze-report", CallsPerDay: 5})
	case "DELETE /v1/sandbox-tools/analyze-report/grants/grant-1":
		f.revoked = true
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func connectSandboxToolsClient(t *testing.T, f *sandboxToolsAPI) (*mcp.ClientSession, context.Context) {
	t.Helper()
	backend := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(backend.Close)
	s, err := NewServer(api.NewClient(backend.URL, testToken), Options{AllowWrites: true, Toolsets: []string{ToolsetSandboxTools},
		APIBase: backend.URL, Token: testToken})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "sandbox-tools-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, ctx
}

// adr: 20261218142233 §7
func TestSandboxToolsAreListedAndCalledByTheirOwnNames(t *testing.T) {
	f := &sandboxToolsAPI{calls: map[string]api.CallSandboxToolRequest{}}
	cs, ctx := connectSandboxToolsClient(t, f)
	list, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]*mcp.Tool{}
	for _, tool := range list.Tools {
		listed[tool.Name] = tool
	}
	for _, name := range []string{"analyze-report", "owner.lint", callSandboxToolTool, publishSandboxToolTool, listSandboxToolsTool} {
		if listed[name] == nil {
			t.Errorf("%s not listed", name)
		}
	}
	if listed["unpublished"] != nil {
		t.Error("a tool without a ready version is listed")
	}
	if tool := listed["analyze-report"]; tool != nil && !strings.Contains(tool.Description, "Summarize a report.") {
		t.Errorf("description %q", tool.Description)
	}

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "analyze-report", Arguments: map[string]any{"ticker": "ACME"}})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError || !strings.Contains(text, `"score":0.9`) {
		t.Fatalf("call = %v %s", res.IsError, text)
	}
	if got := string(f.calls["analyze-report"].Input); got != `{"ticker":"ACME"}` {
		t.Fatalf("sent input %s", got)
	}

	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "owner.lint", Arguments: map[string]any{"path": "a.py"}})
	if err != nil {
		t.Fatal(err)
	}
	text = res.Content[0].(*mcp.TextContent).Text
	if !res.IsError || !strings.Contains(text, "sandbox_tool_error") || !strings.Contains(text, "exit code 3") {
		t.Fatalf("tool error = %v %s", res.IsError, text)
	}

	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: callSandboxToolTool, Arguments: map[string]any{"name": "analyze-report",
		"input": map[string]any{"ticker": "ACME"}}})
	if err != nil || res.IsError {
		t.Fatalf("toolset call = %v, %v", res, err)
	}

	// An integer past float64's precision reaches apid unchanged.
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: callSandboxToolTool,
		Arguments: json.RawMessage(`{"name":"analyze-report","input":{"ticker":"ACME","order_id":9007199254740993}}`)})
	if err != nil || res.IsError {
		t.Fatalf("toolset call with a large integer = %v, %v", res, err)
	}
	if got := string(f.calls["analyze-report"].Input); !strings.Contains(got, "9007199254740993") {
		t.Fatalf("sent input %s, want the integer unchanged", got)
	}
}

// adr: 20261218142233 amendment 3 — the owner's agent reads a tool's calls
// and grants, and shares it only once a person approved the terms.
func TestSandboxToolSharing(t *testing.T) {
	f := &sandboxToolsAPI{calls: map[string]api.CallSandboxToolRequest{}}
	cs, ctx := connectSandboxToolsClient(t, f)
	call := func(name string, args map[string]any) (bool, string) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.IsError, res.Content[0].(*mcp.TextContent).Text
	}
	failed, text := call(listSandboxToolCallsTool, map[string]any{"name": "analyze-report", "caller": "b@example.com", "state": "succeeded"})
	if failed || !strings.Contains(text, "call-1") || !strings.Contains(text, `"totals"`) || f.history != "caller=b%40example.com&state=succeeded" {
		t.Fatalf("history = %v %s for %q", failed, text, f.history)
	}
	if failed, text = call(listSandboxToolGrantsTool, map[string]any{"name": "analyze-report"}); failed || !strings.Contains(text, "grant-1") {
		t.Fatalf("grants = %v %s", failed, text)
	}
	grant := map[string]any{"name": "analyze-report", "grantee": "b@example.com", "calls_per_day": 5}
	if failed, text = call(grantSandboxToolTool, grant); !failed || !strings.Contains(text, api.CodeApprovalRequired) || !strings.Contains(text, `"action":"await_approval"`) {
		t.Fatalf("grant without approval = %v %s", failed, text)
	}
	if f.grantTerms != "calls_per_day=5&grantee=b%40example.com" {
		t.Fatalf("the approver sees %q", f.grantTerms)
	}
	f.approved = true
	if failed, text = call(grantSandboxToolTool, grant); failed || !strings.Contains(text, "grant-1") {
		t.Fatalf("approved grant = %v %s", failed, text)
	}
	if failed, text = call(revokeSandboxToolGrantTool, map[string]any{"name": "analyze-report", "grant_id": "grant-1"}); failed || !f.revoked {
		t.Fatalf("revoke = %v %s", failed, text)
	}
	if failed, _ = call(listSandboxToolCallsTool, map[string]any{"name": "owner.lint"}); !failed {
		t.Fatal("listed the calls of a granted tool")
	}
}
