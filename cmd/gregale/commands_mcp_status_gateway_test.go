package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// Status skips replica rejection checks only when the gateway really enforces
// an MCP policy; otherwise a replica that admits bad tokens must be reported.
func TestMCPAppGatewayDecides(t *testing.T) {
	policy := api.EdgeRuleJWTAction{MCP: &api.MCPResourcePolicy{Resource: "https://web.example/mcp"}}
	for _, tc := range []struct {
		name          string
		rule          api.EdgeRuleResponse
		action        api.EdgeRuleJWTAction
		authorization bool
		status        int
		want          bool
	}{
		{"enforced policy", api.EdgeRuleResponse{Enabled: true, Mode: "enforce"}, policy, true, http.StatusOK, true},
		{"role without authorization", api.EdgeRuleResponse{Enabled: true, Mode: "enforce"}, policy, false, http.StatusOK, false},
		{"disabled policy", api.EdgeRuleResponse{Mode: "enforce"}, policy, true, http.StatusOK, false},
		{"expired policy", api.EdgeRuleResponse{Enabled: true, Expired: true, Mode: "enforce"}, policy, true, http.StatusOK, false},
		{"log-only policy", api.EdgeRuleResponse{Enabled: true, Mode: api.EdgeRuleModeLog}, policy, true, http.StatusOK, false},
		{"plain JWT rule", api.EdgeRuleResponse{Enabled: true, Mode: "enforce"}, api.EdgeRuleJWTAction{Issuer: "https://identity.example"}, true, http.StatusOK, false},
		{"rules unavailable", api.EdgeRuleResponse{Enabled: true, Mode: "enforce"}, policy, true, http.StatusForbidden, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.rule.Action, _ = json.Marshal(tc.action)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/apps/web/edge-rules" {
					t.Errorf("unexpected request %s", r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode([]api.EdgeRuleResponse{tc.rule})
			}))
			defer server.Close()
			if got := main.MCPAppGatewayDecides(t.Context(), main.NewClient(server.URL, "key"), "web", tc.authorization); got != tc.want {
				t.Fatalf("gateway decides = %v, want %v", got, tc.want)
			}
		})
	}
}
