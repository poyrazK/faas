package mcpmanagement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// Prod journey on rc.398 (2026-12-06): the SDK validated arguments against a
// schema that made json.RawMessage an array of integers, so every object an
// agent sent as rows, values or function arguments was refused before the
// handler ran. Calls go through a real MCP session here: the other data
// tool tests call the handlers directly and skip that validation.
func TestDataToolsAcceptJSONObjectsOverMCP(t *testing.T) {
	var bodies []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.DataAPIMCPRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		bodies = append(bodies, string(req.Body))
		_ = json.NewEncoder(w).Encode(api.DataAPIMCPResponse{App: "notes-data", Status: 200, Body: json.RawMessage(`[{"id":1}]`)})
	}))
	t.Cleanup(backend.Close)
	s, _, err := newManagementServer(api.NewClient(backend.URL, testToken), Options{APIBase: backend.URL, Token: testToken, agentKey: true, Capabilities: []string{api.ScopeDataRead}, Toolsets: []string{ToolsetAll}, AllowWrites: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client, err := mcp.NewClient(&mcp.Implementation{Name: "schema-test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	calls := []struct {
		tool string
		args map[string]any
		body string
	}{
		{"gregale_insert_data", map[string]any{"app": "notes-data", "relation": "notes", "rows": map[string]any{"title": "one"}}, `{"title":"one"}`},
		{"gregale_insert_data", map[string]any{"app": "notes-data", "relation": "notes", "rows": []any{map[string]any{"title": "a"}, map[string]any{"title": "b"}}}, `[{"title":"a"},{"title":"b"}]`},
		{"gregale_update_data", map[string]any{"app": "notes-data", "relation": "notes", "filter": "id=eq.1", "values": map[string]any{"done": true}}, `{"done":true}`},
	}
	for _, c := range calls {
		bodies = nil
		result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
		if err != nil {
			t.Fatalf("%s: %v", c.tool, err)
		}
		raw, _ := json.Marshal(result)
		if strings.Contains(string(raw), "validating") {
			t.Fatalf("%s refused its arguments: %s", c.tool, raw)
		}
		if len(bodies) != 1 || bodies[0] != c.body {
			t.Fatalf("%s sent %q, want %q (result %s)", c.tool, bodies, c.body, raw)
		}
	}
	result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: "gregale_call_data_function", Arguments: map[string]any{"app": "notes-data", "function": "search", "arguments": map[string]any{"q": "milk"}}})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(result); strings.Contains(string(raw), "validating") {
		t.Fatalf("gregale_call_data_function refused an arguments object: %s", raw)
	}
}

// Each hosted session builds a new server, and the SDK keeps every provided
// input schema by pointer for the life of the process. One input type must
// yield one schema pointer, or that cache grows with every session.
func TestToolInputSchemaIsSharedPerType(t *testing.T) {
	if toolInputSchema[dataInsertArgs]() != toolInputSchema[dataInsertArgs]() {
		t.Fatal("toolInputSchema built a new schema for a type it has already described")
	}
}
