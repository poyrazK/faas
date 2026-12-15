package api_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestNormalizeAgentRunScopes(t *testing.T) {
	key := []string{api.ScopeAgent, api.ScopeDeployWrite, api.ScopeSandboxesWrite, api.ScopeAppsRead}
	cases := []struct {
		name      string
		requested []string
		want      []string
		wantErr   string
	}{
		{name: "none keeps all", requested: nil, want: nil},
		{name: "narrows and keeps agent", requested: []string{api.ScopeSandboxesWrite}, want: []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeSandboxesWrite}},
		{name: "dedupes", requested: []string{api.ScopeSandboxesWrite, " sandboxes:write", api.ScopeAgent}, want: []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeSandboxesWrite}},
		{name: "cannot widen", requested: []string{api.ScopeEnvWrite}, wantErr: `scope "env:write" is not one of the agent connection's scopes`},
		{name: "cannot add admin", requested: []string{api.ScopeAdmin}, wantErr: `scope "admin"`},
		{name: "unknown", requested: []string{"bogus"}, wantErr: `scope "bogus"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := api.NormalizeAgentRunScopes(tc.requested, key)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestNarrowAgentRunScopes(t *testing.T) {
	cases := []struct {
		name     string
		key, run []string
		want     []string
	}{
		{name: "no run scopes is the key's", key: []string{api.ScopeAgent, api.ScopeDeployWrite}, want: []string{api.ScopeAgent, api.ScopeDeployWrite}},
		{name: "intersection in key order", key: []string{api.ScopeAgent, api.ScopeDeployWrite, api.ScopeSandboxesWrite},
			run: []string{api.ScopeSandboxesWrite, api.ScopeAgent}, want: []string{api.ScopeAgent, api.ScopeSandboxesWrite}},
		{name: "scope the key lost is lost", key: []string{api.ScopeAgent},
			run: []string{api.ScopeAgent, api.ScopeSandboxesWrite}, want: []string{api.ScopeAgent}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := api.NarrowAgentRunScopes(tc.key, tc.run); !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
