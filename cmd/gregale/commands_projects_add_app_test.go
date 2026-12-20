package main_test

// adr: 20261219113705

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectAddApp(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		status     int
		wantCalls  int
		wantExit   bool
		wantStderr string
		wantStop   bool
	}{
		{name: "stops-scopes", args: []string{"add-app", "shop", "web", "--stop-scopes", "--yes"}, status: http.StatusOK, wantCalls: 1, wantExit: true, wantStop: true},
		{name: "moves", args: []string{"add-app", "shop", "web", "--yes"}, status: http.StatusOK, wantCalls: 1, wantExit: true},
		{name: "needs-confirmation", args: []string{"add-app", "shop", "web"}},
		{name: "usage", args: []string{"add-app", "shop"}},
		{name: "refused", args: []string{"add-app", "shop", "web", "--yes"}, status: http.StatusConflict, wantCalls: 1, wantStderr: "deployments outside production"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main.ResetJSONOut(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FAAS_TOKEN", "test-token")
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/projects/shop/apps" {
					http.NotFound(w, r)
					return
				}
				calls++
				var body api.AddProjectAppRequest
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.App != "web" || body.StopScopes != tc.wantStop {
					t.Errorf("request body = %+v (%v), want app web, stop_scopes %v", body, err, tc.wantStop)
				}
				if tc.status != http.StatusOK {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"title":"App has deployments outside production","status":409,"code":"project_app_has_scoped_deployments","detail":"app web has deployments in staging"}`))
					return
				}
				main.WriteJSONTest(w, map[string]any{"id": "a1", "slug": "web", "type": "app", "project_id": "p1"})
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			var stdout, stderr bytes.Buffer
			prevOut, prevErr := *main.OsStdout, *main.OsStderr
			*main.OsStdout, *main.OsStderr = &stdout, &stderr
			t.Cleanup(func() { *main.OsStdout, *main.OsStderr = prevOut, prevErr })
			code := main.CmdProjects(tc.args)
			if (code == 0) != tc.wantExit {
				t.Fatalf("exit %d, want success %v (stderr %q)", code, tc.wantExit, stderr.String())
			}
			if calls != tc.wantCalls {
				t.Fatalf("API calls = %d, want %d", calls, tc.wantCalls)
			}
			if tc.wantExit && !strings.Contains(stdout.String(), "Moved web into project shop") {
				t.Fatalf("stdout = %q", stdout.String())
			}
			if tc.wantStderr != "" && !strings.Contains(stderr.String(), tc.wantStderr) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.wantStderr)
			}
		})
	}
}
