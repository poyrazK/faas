package main_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/mcphosting"
)

// adr: 20261129075023 — publish runs the behavior checks against the live
// server first and refuses checks it already fails or that call a tool
// without readOnlyHint.
func TestMCPListingRunChecks(t *testing.T) {
	count := 3
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req.Method != "tools/call" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"content":[],"structuredContent":{"count":%d}}}`, req.ID, count)
	}))
	defer server.Close()
	client, err := mcphosting.NewClient(server.URL+"/mcp", "", mcphosting.ProtocolVersion)
	if err != nil {
		t.Fatal(err)
	}
	catalog := mcphosting.Catalog{Tools: []mcphosting.Tool{
		{Name: "search", InputSchema: map[string]any{"type": "object"}, Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
		{Name: "refund", InputSchema: map[string]any{"type": "object"}},
	}}
	checks := []byte(`{"version":1,"cases":[{"name":"counts","kind":"tool","target":"search","expected_result":{"structuredContent":{"count":3}}}]}`)
	canonical, sum, err := main.MCPListingRunChecks(context.Background(), client, catalog, checks)
	if err != nil || len(sum) != 64 || !strings.Contains(string(canonical), `"match":"subset"`) {
		t.Fatalf("passing checks: %s %q %v", canonical, sum, err)
	}
	count = 2
	if _, _, err := main.MCPListingRunChecks(context.Background(), client, catalog, checks); err == nil || !strings.Contains(err.Error(), "1 of 1 checks fail") {
		t.Fatalf("failing checks = %v", err)
	}
	refund := []byte(`{"version":1,"cases":[{"name":"refunds","kind":"tool","target":"refund","expected_result":{}}]}`)
	if _, _, err := main.MCPListingRunChecks(context.Background(), client, catalog, refund); err == nil || !strings.Contains(err.Error(), "readOnlyHint") {
		t.Fatalf("mutating tool check = %v", err)
	}
}
