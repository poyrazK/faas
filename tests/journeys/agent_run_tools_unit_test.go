package journeys

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// TestHarnessAgentToolsScript runs the agent run tools journey's harness
// script against an MCP server set up as the capability gateway's is.
func TestHarnessAgentToolsScript(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	if len(agentToolsScript) > api.AgentHarnessArgMaxBytes {
		t.Fatalf("the script is %d bytes; a harness argument holds %d", len(agentToolsScript), api.AgentHarnessArgMaxBytes)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "gregale-capabilities", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: browseTool, InputSchema: map[string]any{"type": "object"}},
		func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args struct{ URL string }
			_ = json.Unmarshal(req.Params.Arguments, &args)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: args.URL}}, IsError: args.URL == "refused"}, nil
		})
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true}))
	defer ts.Close()

	dir := t.TempDir()
	event, result := filepath.Join(dir, "event.json"), filepath.Join(dir, "result.json")
	raw, _ := json.Marshal(map[string]any{"calls": []any{
		map[string]any{"name": browseTool, "arguments": map[string]any{"url": "page"}},
		map[string]any{"name": browseTool, "arguments": map[string]any{"url": "refused"}}}})
	if err := os.WriteFile(event, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(python, "-c", agentToolsScript, event, result)
	cmd.Env = append(os.Environ(), api.AgentCapabilityMCPURLEnv+"="+ts.URL+api.AgentCapabilityMCPPath, "NO_PROXY=127.0.0.1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("script: %v: %s", err, out)
	}
	var got agentToolsResult
	if raw, err = os.ReadFile(result); err != nil || json.Unmarshal(raw, &got) != nil {
		t.Fatalf("result %s: %v", raw, err)
	}
	if !slices.Equal(got.Tools, []string{browseTool}) || len(got.Calls) != 2 || got.Calls[0].Error || got.Calls[0].Text != "page" || !got.Calls[1].Error {
		t.Fatalf("result = %+v", got)
	}
}
