package api_test

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAppAgentTokenScopesStayAppBound(t *testing.T) {
	for _, scopes := range [][]string{nil, {api.ScopeAppsRead}, {api.ScopeDeployWrite, api.ScopeEnvWrite}, {api.ScopeSecretsRequest, api.ScopeStorageManage}, {api.ScopeUsageRead}, {api.ScopePreviewsRequest}} {
		got, err := api.NormalizeAppAgentScopes(scopes)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(got, api.ScopeAgent) || !slices.Contains(got, api.ScopeAppsRead) {
			t.Fatalf("missing agent/read identity: %v", got)
		}
	}
	for _, scope := range []string{api.ScopeAdmin, api.ScopeManagedPostgresManage, api.ScopeSecretsWrite, "unknown"} {
		if _, err := api.NormalizeAppAgentScopes([]string{scope}); err == nil {
			t.Errorf("app-agent token accepted %s", scope)
		}
	}
	scopes, err := api.NormalizeAppAgentScopes([]string{api.ScopePreviewsRequest})
	if err != nil || !slices.Contains(scopes, api.ScopePreviewsRequest) || slices.Contains(scopes, api.ScopeDeployWrite) {
		t.Fatalf("preview inspection must stay opt-in and independent of deployment: %v, %v", scopes, err)
	}
	if _, err := api.NormalizeCreateKeyScopes([]string{api.ScopeAgent, api.ScopePreviewsRequest}); err == nil {
		t.Fatal("account agent acquired the app-bound preview grant")
	}
	if err := api.ValidateDeployTokenScopes([]string{api.ScopePreviewsRequest}); err == nil {
		t.Fatal("non-agent deploy token acquired the preview grant")
	}
	if err := api.ValidateDeployTokenScopes([]string{api.ScopeAppsRead}); err == nil {
		t.Fatal("ordinary deploy token gained inspection scope")
	}
	if err := api.ValidateDeployTokenScopes([]string{api.ScopeAgent}); err == nil {
		t.Fatal("agent token without read scope accepted")
	}
}

func TestLogsOnlyIsAnExclusiveAppTokenScope(t *testing.T) {
	t.Parallel()
	scopes, err := api.NormalizeAppAgentScopes([]string{api.ScopeLogsRead})
	if err != nil || !api.IsAppLogsOnlyScope(scopes) {
		t.Fatalf("logs-only normalization = %v, %v", scopes, err)
	}
	if _, err := api.NormalizeCreateKeyScopes([]string{api.ScopeLogsRead}); err == nil {
		t.Fatal("account keys must not mint an app logs-only scope")
	}
	for _, extra := range []string{api.ScopeAppsRead, api.ScopeAgent, api.ScopeDeployWrite, api.ScopeEnvRead, api.ScopeSecretsRead} {
		if _, err := api.NormalizeAppAgentScopes([]string{api.ScopeLogsRead, extra}); err == nil {
			t.Fatalf("logs-only scope combined with %s", extra)
		}
	}
}
