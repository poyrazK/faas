package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261209184217 — `mcp server email get|set` reads and writes the
// app's consumer-email setting.
func TestMCPEmailGetAndSet(t *testing.T) {
	enabled := false
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/search/consumer-email" {
			http.NotFound(w, r)
			return
		}
		calls = append(calls, r.Method)
		if r.Method == http.MethodPut {
			var req api.PutMCPConsumerEmailRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Enabled == nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			enabled = *req.Enabled
		}
		_ = json.NewEncoder(w).Encode(api.MCPConsumerEmailResponse{App: "search", Enabled: enabled})
	}))
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API_MONETIZATION_ENABLED", "1")
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))

	if code, out, stderr := runCLI(t, "mcp", "email", "set", "--app", "search", "on"); code != 0 || !strings.Contains(out, "Consumer email for search: on") {
		t.Fatalf("set on: exit %d out %q stderr %q", code, out, stderr)
	}
	if code, out, stderr := runCLI(t, "mcp", "email", "get", "--app", "search"); code != 0 || !strings.Contains(out, "Consumer email for search: on") {
		t.Fatalf("get: exit %d out %q stderr %q", code, out, stderr)
	}
	if code, out, stderr := runCLI(t, "mcp", "email", "set", "--app", "search", "off"); code != 0 || !strings.Contains(out, "search: off") {
		t.Fatalf("set off: exit %d out %q stderr %q", code, out, stderr)
	}
	if strings.Join(calls, ",") != "PUT,GET,PUT" {
		t.Errorf("calls = %v", calls)
	}
	for _, bad := range [][]string{{"mcp", "email", "set", "--app", "search", "maybe"}, {"mcp", "email", "get"}, {"mcp", "email"}} {
		if code, _, _ := runCLI(t, bad...); code == 0 {
			t.Errorf("%v accepted", bad)
		}
	}
}
