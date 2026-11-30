package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func TestPostgresMigrationStatusUsesSuppliedEvidence(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("inspecting the artifact called the backend: %s", r.URL)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	args := postgresMigrationStatusArgs{RunID: "12345.2", BaseSHA: base, HeadSHA: head, Report: fmt.Sprintf(`{
		"schema_version":2,"run_id":"12345.2","base_sha":%q,"head_sha":%q,"status":"failed",
		"failed_step":"base_smoke","failed_log":"base-smoke.log","runtime_checks":{
		"base":{"status":"failed","log":"base-smoke.log"},"candidate":{"status":"passed","log":"candidate-smoke.log"}},"schema_diff":[]}`, base, head)}
	got := callTool(t, ctx, cs, getPostgresMigrationStatusTool, args, false)
	if string(got["failed_step"]) != `"base_smoke"` || !strings.Contains(string(got["runtime_checks"]), `"status":"passed"`) {
		t.Fatalf("unexpected runtime result: %v", got)
	}
	args.HeadSHA = strings.Repeat("c", 40)
	callTool(t, ctx, cs, getPostgresMigrationStatusTool, args, true)
}

func TestManagedPostgresMigrationRunReadsAppStatus(t *testing.T) {
	const id = "3226f622-5923-4b47-b5f6-b1a645274070"
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/orders/postgres/rehearsals/"+id {
			t.Errorf("unexpected managed read: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(api.PostgresMigrationRehearsal{RunID: id, BaseSHA: base, HeadSHA: head, Status: "failed", Step: "base_smoke"})
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
	args := managedMigrationRunArgs{App: "orders", RunID: id, BaseSHA: base, HeadSHA: head}
	got := callTool(t, ctx, cs, getManagedPostgresMigrationRunTool, args, false)
	if string(got["step"]) != `"base_smoke"` {
		t.Fatalf("unexpected managed rehearsal: %v", got)
	}
	args.HeadSHA = strings.Repeat("c", 40)
	callTool(t, ctx, cs, getManagedPostgresMigrationRunTool, args, true)
}

func TestPostgresMigrationPullRequestTool(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/orders/postgres/rehearsals/pull-requests/42" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(api.PostgresMigrationPullRequest{App: "orders", PR: 42, BaseSHA: base, HeadSHA: head, Status: "stale", Code: "commit_pair_changed"})
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}}, "2026-07-28")
	args := postgresMigrationPullRequestArgs{App: "orders", PR: 42, BaseSHA: base, HeadSHA: head}
	got := callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, false)
	if string(got["status"]) != `"stale"` || got["run"] != nil {
		t.Fatalf("unexpected PR projection: %v", got)
	}
	args.BaseSHA = strings.Repeat("c", 40)
	callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, true)
	args.RequirePass = true
	got = callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, false)
	var readiness postgresrehearsal.PullRequestReadiness
	if err := json.Unmarshal(got["readiness"], &readiness); err != nil || readiness.Passed ||
		readiness.Status != "stale" || readiness.Code != "commit_pair_changed" {
		t.Fatalf("unexpected gated PR projection: %v (%v)", got, err)
	}
	args.BaseSHA = ""
	callTool(t, ctx, cs, getPostgresMigrationPullRequestTool, args, true)
}
