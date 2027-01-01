// adr: 20261224104108

package mcphosting_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/mcphosting"
)

// A server of the official SDK without sessions answers a single request,
// with no handshake before it, as JSON and as a stream.
func TestEncodeRequestNeedsNoHandshake(t *testing.T) {
	type in struct {
		Text string `json:"text"`
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "echo", Version: "1"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "echo"}, func(_ context.Context, _ *mcp.CallToolRequest, a in) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: a.Text}}}, nil, nil
	})
	for _, asJSON := range []bool{true, false} {
		srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: asJSON}))
		t.Cleanup(srv.Close)
		accepted := 0
		for _, version := range []string{mcphosting.ProtocolVersion, mcphosting.LegacyProtocolVersion} {
			ask := func(method string, params map[string]any) json.RawMessage {
				t.Helper()
				body, headers, err := mcphosting.EncodeRequest(version, "call-1", method, params, nil)
				if err != nil {
					t.Fatal(err)
				}
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, bytes.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				for name, value := range headers {
					req.Header.Set(name, value)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = resp.Body.Close() }()
				raw, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%s %s: %d %s", version, method, resp.StatusCode, raw)
				result, _ := market.MCPAnswer(raw, json.RawMessage(`"call-1"`))
				return result
			}
			if ask("tools/list", nil) == nil {
				continue // this server does not speak the version
			}
			accepted++
			if got := ask("tools/call", map[string]any{"name": "echo", "arguments": map[string]any{"text": "hi"}}); !market.MCPResultComplete(got) || !bytes.Contains(got, []byte(`"hi"`)) {
				t.Errorf("%s: called: %s", version, got)
			}
			if got := ask("tools/call", map[string]any{"name": "echo", "arguments": map[string]any{"text": 1}}); market.MCPResultComplete(got) {
				t.Errorf("%s: a refused input counts as a result: %s", version, got)
			}
		}
		if accepted == 0 {
			t.Error("the SDK's server answers neither version")
		}
	}
}
