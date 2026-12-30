package main_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcphosting"
)

func TestMCPReviewedToolCatalogGatesFixtureExecution(t *testing.T) {
	var cfg mcphosting.Config
	cfg.Auth.ToolScopes = mcphosting.ToolScopePolicy{"add": {}, "subtract": {}}
	for _, tc := range []struct {
		name  string
		tools []string
		ok    bool
	}{
		{"reviewed set", []string{"subtract", "add"}, true},
		{"extra tool", []string{"add", "subtract", "delete_everything"}, false},
		{"substituted tool", []string{"add", "delete_everything"}, false},
		{"missing tool", []string{"add"}, false},
		{"duplicate tool", []string{"add", "add"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := mcphosting.Report{OK: true}
			for _, name := range tc.tools {
				report.Tools = append(report.Tools, mcphosting.Tool{Name: name})
			}
			if err := main.ValidateMCPReviewedToolCatalogForTest(cfg, report); (err == nil) != tc.ok {
				t.Fatalf("gate: %v", err)
			}
		})
	}
}

// The gateway adds account_usage and account_plans to a signed-in caller's
// tools/list when the owner turned them on.
func TestMCPReviewedServerToolsLeavesOutGatewayAccountTools(t *testing.T) {
	account := []string{api.MCPAccountToolUsage, api.MCPAccountToolPlans}
	for _, tc := range []struct {
		name     string
		reviewed []string
		tools    []string
		status   int
		on       bool
		reads    int
		ok       bool
	}{
		{name: "account tools on", tools: append([]string{"add"}, account...), status: 200, on: true, reads: 1, ok: true},
		{name: "account tools on with an unreviewed tool", tools: append([]string{"add", "delete_everything"}, account...), status: 200, on: true, reads: 1},
		{name: "account tools on with a missing tool", tools: account, status: 200, on: true, reads: 1},
		{name: "account tools off: the names are the server's own", tools: append([]string{"add"}, account...), status: 200, reads: 1},
		{name: "no sign-up", tools: append([]string{"add"}, account...), status: 404, reads: 1},
		{name: "settings unreadable", tools: append([]string{"add"}, account...), status: 403, on: true, reads: 1},
		{name: "account tools reviewed by name", reviewed: account, tools: append([]string{"add"}, account...), ok: true},
		{name: "no account tools listed", tools: []string{"add"}, ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reads++
				if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/shop/consumer-signup" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				if tc.status == http.StatusOK {
					main.WriteJSONTest(w, api.ConsumerSignupSettingsResponse{App: "shop", AccountTools: tc.on})
				}
			}))
			defer server.Close()
			cfg := mcphosting.Config{}
			cfg.Auth.ToolScopes = mcphosting.ToolScopePolicy{"add": {}}
			for _, name := range tc.reviewed {
				cfg.Auth.ToolScopes[name] = []string{}
			}
			report := mcphosting.Report{OK: true}
			for _, name := range tc.tools {
				report.Tools = append(report.Tools, mcphosting.Tool{Name: name})
			}
			err := main.ValidateMCPReviewedServerTools(context.Background(), main.NewClient(server.URL, "token"), "shop", cfg, report)
			if (err == nil) != tc.ok || reads != tc.reads {
				t.Fatalf("gate: %v, %d settings reads (want %d)", err, reads, tc.reads)
			}
			if len(report.Tools) != len(tc.tools) || report.Tools[0].Name != tc.tools[0] {
				t.Fatalf("the caller's report changed: %+v", report.Tools)
			}
		})
	}
}
