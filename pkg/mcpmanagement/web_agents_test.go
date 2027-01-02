package mcpmanagement

// adr: 20261223163000

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

type webAgentsAPI struct {
	created api.CreateWebAgentRequest
	changed api.WebAgentSettingsChange
	tests   []api.WebAgentTest
	started api.StartWebAgentTestRequest
	calls   []string
	same    bool // the change is what the agent has
	service api.ConnectWebAgentServiceRequest
	keyless bool // the service needs a key nobody gave
}

func (f *webAgentsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(into, v any) {
		if into != nil {
			_ = json.NewDecoder(r.Body).Decode(into)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	call := r.Method + " " + r.URL.Path
	f.calls = append(f.calls, call)
	agent := api.WebAgent{App: "shop-agent", ScriptTag: `<script src="https://shop-agent.gregale.dev/agent.js" defer></script>`, Revision: 4, NeedsKey: true}
	now := time.Now()
	switch call {
	case "POST /v1/web-agents":
		reply(&f.created, agent)
	case "GET /v1/apps/shop-agent/web-agent", "POST /v1/apps/shop-agent/web-agent/versions/2/restore":
		reply(nil, agent)
	case "PATCH /v1/apps/shop-agent/web-agent":
		if !f.same {
			agent.Revision++
		}
		reply(&f.changed, agent)
	case "POST /v1/apps/shop-agent/web-agent/update":
		reply(nil, agent)
	case "GET /v1/apps/shop-agent/web-agent/tests":
		reply(nil, api.WebAgentTestList{Items: f.tests})
	case "PUT /v1/apps/shop-agent/web-agent/tests":
		var list api.WebAgentTestList
		reply(&list, list)
		f.tests = list.Items
	case "POST /v1/apps/shop-agent/web-agent/test-runs":
		reply(&f.started, api.WebAgentTestRun{ID: "run-1", State: api.WebAgentTestQueued})
	case "GET /v1/apps/shop-agent/web-agent/test-runs/run-1":
		reply(nil, api.WebAgentTestRun{ID: "run-1", State: api.WebAgentTestFailed, FinishedAt: &now, Results: []api.WebAgentTestResult{{State: api.WebAgentTestFailed, Reason: "It does not say when."}}})
	case "POST /v1/apps/shop-agent/web-agent/key-requests":
		reply(nil, api.SecretEntryResponse{EntryURL: "https://console.test/cli-auth?secret=x", Ticket: "x", ExchangeCode: strings.Repeat("c", 43), ExpiresAt: now.Add(time.Minute).Format(time.RFC3339Nano)})
	case "POST /v1/apps/shop-agent/secret-requests/status":
		reply(nil, api.SecretEntryStatus{Status: api.SecretEntrySet, App: "shop-agent", Key: api.WebAgentKeyName})
	case "POST /v1/apps/shop-agent/web-agent/services/inspect":
		if f.keyless {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"status":422,"code":"validation","title":"The service needs a key","detail":"send it as authorization"}`))
			return
		}
		reply(nil, api.WebAgentServiceOffer{Kind: "mcp", Actions: []api.WebAgentServiceActionOffer{{Name: "book"}}})
	case "PUT /v1/apps/shop-agent/web-agent/services/calendar":
		reply(&f.service, agent)
	case "DELETE /v1/apps/shop-agent/web-agent/services/calendar":
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status":404,"code":"not_found"}`))
	}
}

func connectWebAgents(t *testing.T, opts Options) (*webAgentsAPI, func(string, map[string]any) (string, bool), map[string]bool) {
	t.Helper()
	f := &webAgentsAPI{}
	backend := httptest.NewServer(f)
	t.Cleanup(backend.Close)
	opts.APIBase, opts.Token, opts.Toolsets = backend.URL, testToken, []string{ToolsetWebAgents}
	s, err := NewServer(api.NewClient(backend.URL, testToken), opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "web-agents-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return f, func(name string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}, listedTools(t, ctx, cs)
}

// An assistant goes from a site's address to a tested agent.
func TestWebAgentTools(t *testing.T) {
	f, call, listed := connectWebAgents(t, Options{AllowWrites: true})
	if !listed["gregale_get_secret_request"] {
		t.Error("nothing follows the key page")
	}
	expect := func(name string, args map[string]any, says ...string) {
		t.Helper()
		out, failed := call(name, args)
		for _, want := range says {
			if failed || !strings.Contains(out, want) {
				t.Errorf("%s = %v %s; want %q", name, failed, out, want)
			}
		}
	}
	expect(createWebAgentTool, map[string]any{"site": "https://shop.test", "instructions": "Sell boats.", "daily_cost_usd": 1.5}, "agent.js", requestWebAgentKeyTool)
	if !f.created.KeyLater || f.created.AnthropicKey != "" || *f.created.DailyCostLimitMillicents != 150_000 || *f.created.Settings.Instructions != "Sell boats." || f.created.Settings.Greeting != nil {
		t.Errorf("created %+v", f.created)
	}
	out, failed := call(requestWebAgentKeyTool, map[string]any{"app": "shop-agent", "reason": "To answer visitors"})
	var asked struct {
		Result struct {
			RequestID string `json:"request_id"`
			EntryURL  string `json:"entry_url"`
		} `json:"result"`
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal([]byte(out), &asked); err != nil || failed || !strings.Contains(out, "https://console.test/cli-auth") {
		t.Fatalf("key request = %v %s", failed, out)
	}
	id := asked.RequestID
	if id == "" {
		id = asked.Result.RequestID
	}
	expect("gregale_get_secret_request", map[string]any{"request_id": id, "wait_seconds": 0}, `"set"`)

	expect(testWebAgentTool, map[string]any{"app": "shop-agent", "greeting": "Ahoy", "publish": true, "tests": []map[string]any{{"question": "Do you ship?", "expect": "Two days"}}}, "run-1", getWebAgentTestTool)
	if len(f.tests) != 1 || f.tests[0].Expect != "Two days" || !f.started.Publish || *f.started.Settings.Greeting != "Ahoy" || f.started.Settings.Name != nil {
		t.Errorf("tests %+v, started %+v", f.tests, f.started)
	}
	expect(getWebAgentTestTool, map[string]any{"app": "shop-agent", "run_id": "run-1"}, "does not say when")
	expect(getWebAgentTool, map[string]any{"app": "shop-agent"}, "agent.js", "Do you ship?")
	expect(changeWebAgentTool, map[string]any{"app": "shop-agent", "answers": []map[string]any{{"question": "q", "answer": "a"}}}, "restore revision 4")
	if f.changed.Answers == nil || (*f.changed.Answers)[0].Answer != "a" || f.changed.Name != nil {
		t.Errorf("changed %+v", f.changed)
	}
	f.same = true
	expect(changeWebAgentTool, map[string]any{"app": "shop-agent", "name": "x"}, "nothing changed")
	expect(updateWebAgentTool, map[string]any{"app": "shop-agent"}, "being deployed")
	expect(changeWebAgentTool, map[string]any{"app": "shop-agent", "restore_revision": 2}, "shop-agent")
}

func TestWebAgentToolsRefuse(t *testing.T) {
	f, call, _ := connectWebAgents(t, Options{AllowWrites: true})
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{createWebAgentTool, map[string]any{"site": "https://shop.test", "daily_cost_usd": 0}},
		{changeWebAgentTool, map[string]any{"app": "shop-agent"}},
		{changeWebAgentTool, map[string]any{"app": "shop-agent", "name": "x", "restore_revision": 2}},
		{changeWebAgentTool, map[string]any{"app": "../x", "name": "x"}},
		{testWebAgentTool, map[string]any{"app": "shop-agent", "publish": true}},
		{requestWebAgentKeyTool, map[string]any{"app": "shop-agent", "reason": ""}},
	} {
		if out, failed := call(tc.tool, tc.args); !failed {
			t.Errorf("%s %v = %s", tc.tool, tc.args, out)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %v", f.calls)
	}
	if out, failed := call(getWebAgentTool, map[string]any{"app": "other"}); !failed || !strings.Contains(out, createWebAgentTool) {
		t.Errorf("no such agent = %s", out)
	}

	_, _, listed := connectWebAgents(t, Options{})
	if !listed[getWebAgentTool] || !listed[getWebAgentTestTool] || listed[createWebAgentTool] || listed[changeWebAgentTool] || listed[testWebAgentTool] || listed[requestWebAgentKeyTool] {
		t.Errorf("read-only tools = %v", listed)
	}
	_, _, listed = connectWebAgents(t, Options{AllowWrites: true, AllowedApps: map[string]string{"shop-agent": "id"}})
	if listed[createWebAgentTool] || !listed[changeWebAgentTool] {
		t.Errorf("tools for one app = %v", listed)
	}
}

// A key never passes through the assistant: the user enters it in the CLI.
func TestWebAgentServiceTools(t *testing.T) {
	f, call, _ := connectWebAgents(t, Options{AllowWrites: true})
	source := map[string]any{"app": "shop-agent", "mcp": "https://calendar.test/mcp"}
	if out, failed := call(inspectWebAgentServiceTool, source); failed || !strings.Contains(out, "book") || !strings.Contains(out, connectWebAgentServiceTool) {
		t.Errorf("inspect = %s", out)
	}
	with := map[string]any{"app": "shop-agent", "name": "calendar", "mcp": "https://calendar.test/mcp", "actions": []map[string]any{{"name": "book", "fill": map[string]string{"email": "user.claims.email"}}}}
	if out, failed := call(connectWebAgentServiceTool, with); failed || f.service.MCP != "https://calendar.test/mcp" || len(f.service.Actions) != 1 || f.service.Actions[0].Fill["email"] != "user.claims.email" {
		t.Errorf("connect = %s; sent %+v", out, f.service)
	}
	if out, failed := call(disconnectWebAgentServiceTool, map[string]any{"app": "shop-agent", "name": "calendar"}); failed {
		t.Errorf("disconnect = %s", out)
	}
	f.keyless = true
	if out, failed := call(inspectWebAgentServiceTool, source); !failed || !strings.Contains(out, "gregale agent tools connect") {
		t.Errorf("a service with a key = %s", out)
	}
	_, _, listed := connectWebAgents(t, Options{})
	if listed[inspectWebAgentServiceTool] || listed[connectWebAgentServiceTool] || listed[disconnectWebAgentServiceTool] {
		t.Errorf("read-only tools = %v", listed)
	}
}
