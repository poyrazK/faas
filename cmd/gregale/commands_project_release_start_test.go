package main_test

// adr: 20261223170000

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

func TestProjectReleaseStart(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		blocked    bool
		wantOK     bool
		wantStarts int
		wantOut    string
		wantErr    string
	}{
		{name: "plan", args: []string{"shop", "--plan"}, wantOK: true, wantOut: "copy variables: MODE\n    new login on the same database: DATABASE_URL\n    new key on the same bucket: ASSETS\n"},
		{name: "plan with a blocker", args: []string{"shop", "--plan"}, blocked: true, wantErr: "api: set a pin window"},
		{name: "start", args: []string{"shop", "--yes"}, wantOK: true, wantStarts: 1, wantOut: "Release r1 serves production"},
		{name: "start with a blocker", args: []string{"shop", "--yes"}, blocked: true, wantErr: "api: set a pin window"},
		{name: "needs confirmation", args: []string{"shop"}, wantErr: "not confirmed"},
		{name: "usage", args: nil, wantErr: "usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main.ResetJSONOut(t)
			t.Setenv("HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("FAAS_TOKEN", "test-token")
			plan := api.ProjectReleaseStartPlan{ProjectSlug: "shop", Environment: "production", Ready: !tc.blocked, PlanHash: "hash",
				Apps: []api.ProjectReleaseStartApp{{App: "api", DeploymentID: "d1", Variables: []string{"MODE"}, PostgresBindings: []string{"DATABASE_URL"}, BucketBindings: []string{"ASSETS"}, SecretSyncs: []string{"doppler:shop/prd"}, Checked: true}}}
			if tc.blocked {
				plan.Blockers = []api.ProjectReleaseStartBlocker{{Code: "retention_required", App: "api", Message: "set a pin window"}}
			}
			starts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/projects/shop/environments/production/release-sets/start":
					main.WriteJSONTest(w, plan)
				case "POST /v1/projects/shop/environments/production/release-sets/start":
					starts++
					var body api.StartProjectReleaseRequest
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.PlanHash != "hash" || body.ReplaceProductionValues {
						t.Errorf("request = %+v (%v)", body, err)
					}
					main.WriteJSONTest(w, api.StartProjectReleaseResponse{Release: api.ProjectReleaseSetResponse{ID: "r1"}, Plan: plan})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			var stdout, stderr bytes.Buffer
			prevOut, prevErr := *main.OsStdout, *main.OsStderr
			*main.OsStdout, *main.OsStderr = &stdout, &stderr
			t.Cleanup(func() { *main.OsStdout, *main.OsStderr = prevOut, prevErr })
			code := main.CmdProjects(append([]string{"environments", "release-sets", "start"}, tc.args...))
			if (code == 0) != tc.wantOK || starts != tc.wantStarts {
				t.Fatalf("exit %d with %d starts, want success %v and %d (stderr %q)", code, starts, tc.wantOK, tc.wantStarts, stderr.String())
			}
			if !strings.Contains(stdout.String(), tc.wantOut) {
				t.Fatalf("stdout %q does not contain %q", stdout.String(), tc.wantOut)
			}
			if tc.name != "usage" && !strings.Contains(stderr.String(), tc.wantErr) {
				t.Fatalf("stderr %q does not contain %q", stderr.String(), tc.wantErr)
			}
		})
	}
}
