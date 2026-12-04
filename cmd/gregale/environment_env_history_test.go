// adr: 20261128195037
package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// `environment env history` lists configuration versions newest first with
// the keys each changed, passes --limit through, and refuses an out-of-range
// limit before calling the API.
func TestEnvironmentEnvHistory(t *testing.T) {
	var limits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/projects/shop/environments/staging/config/versions" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		limits = append(limits, r.URL.Query().Get("limit"))
		main.WriteJSONTest(w, api.ProjectEnvironmentConfigVersionsResponse{ProjectSlug: "shop", Environment: "staging", Versions: []api.ProjectEnvironmentConfigVersion{
			{Version: 2, CreatedAt: "2026-12-03T10:00:00Z", Changes: []api.ProjectEnvironmentConfigChange{
				{Key: "LOG_LEVEL", Kind: "changed", Before: json.RawMessage(`"info"`), After: json.RawMessage(`"debug"`)},
			}},
			{Version: 1, CreatedAt: "2026-12-02T10:00:00Z", Changes: []api.ProjectEnvironmentConfigChange{
				{Key: "LOG_LEVEL", Kind: "added", After: json.RawMessage(`"info"`)},
			}},
		}})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")

	tests := []struct {
		name     string
		args     []string
		wantCode int
		want     []string
	}{
		{name: "text", args: []string{"environment", "env", "history", "shop", "staging", "--limit", "5"},
			want: []string{"v2  2026-12-03T10:00:00Z", "changed  LOG_LEVEL", "v1  2026-12-02T10:00:00Z", "added    LOG_LEVEL"}},
		{name: "json", args: []string{"--json", "environment", "env", "history", "shop", "staging"},
			want: []string{`"version": 2`, `"kind": "changed"`, `"before": "info"`}},
		{name: "limit too high", args: []string{"environment", "env", "history", "shop", "staging", "--limit", "101"}, wantCode: 1},
		{name: "limit zero", args: []string{"environment", "env", "history", "shop", "staging", "--limit", "0"}, wantCode: 1},
		{name: "extra argument", args: []string{"environment", "env", "history", "shop", "staging", "5"}, wantCode: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			main.ResetJSONOut(t)
			stdout, restore := main.CaptureStdout(t)
			code := main.Run(tt.args)
			restore()
			if code != tt.wantCode {
				t.Fatalf("exit %d, want %d", code, tt.wantCode)
			}
			out := stdout.String()
			for _, want := range tt.want {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
		})
	}
	if strings.Join(limits, ",") != "5,20" {
		t.Fatalf("limits sent = %v, want [5 20]", limits)
	}
}
