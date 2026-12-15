package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func TestPostgresAppRehearsalPlanRechecksBindingConsent(t *testing.T) {
	base := newLocalFixture(t, true, "")
	base.app.ID, base.app.Type = "132f079c-6114-457c-8d5a-7f771ac4d6ae", "app"
	fixture := &queryFixture{operationFixture: &operationFixture{base: base, revision: 1, values: map[string]string{}}}
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const runID = "bbf30ee2-c460-4971-a4c8-ecb375cdfe9a"
	var releaseReads atomic.Int32
	var removeDuringRead, removed, serving, useLatest, policyOnly atomic.Bool
	suggested := time.Date(2026, time.December, 13, 10, 1, 0, 0, time.UTC)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/alpha/resource-inventory":
			items := []api.AppResourceInventoryItem{}
			if !removed.Load() {
				items = append(items, api.AppResourceInventoryItem{ID: databaseID, AppID: base.app.ID,
					Scope: api.DefaultEnvScope, Name: "orders", Region: "test", State: "ready", PostgresMajor: 17, Binding: &api.AppResourceInventoryBinding{
						ID: "51942b2f-7d08-4d07-ac6e-b973fe20dfae", AppID: base.app.ID, DatabaseID: databaseID,
						Scope: api.DefaultEnvScope, EnvironmentKey: "DATABASE_URL", Access: "read_write", State: "ready",
					}})
			}
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: base.app.ID,
				Scope: api.DefaultEnvScope, Kind: "databases", Limit: 100, Total: int64(len(items)), GeneratedAt: time.Now(), Items: items})
		case "/v1/apps/alpha/postgres/app-recovery-rehearsals/" + runID:
			if removeDuringRead.Load() {
				removed.Store(true)
			}
			_ = json.NewEncoder(w).Encode(api.PostgresAppRehearsal{
				ID: runID, App: "alpha", SourceDatabaseID: databaseID, Status: "passed", Cleanup: "complete",
			})
		case "/v1/apps/alpha/release-review":
			releaseReads.Add(1)
			if removeDuringRead.Load() {
				removed.Store(true)
			}
			deployments := []string{}
			if serving.Load() {
				deployments = append(deployments, "d12e4cb2-31ef-4532-9794-ca06f46b7e4a")
			}
			_ = json.NewEncoder(w).Encode(api.AppReleaseReview{AppID: base.app.ID, Scope: api.DefaultEnvScope,
				ConfigurationHash: strings.Repeat("b", 64), ServingDeploymentIDs: deployments})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/plan":
			var at time.Time
			if useLatest.Load() {
				if r.URL.Query().Has("point_in_time") {
					t.Errorf("latest was sent as a restore point: %s", r.URL)
				}
				at = suggested
			} else {
				var err error
				at, err = time.Parse(time.RFC3339Nano, r.URL.Query().Get("point_in_time"))
				if err != nil {
					t.Errorf("invalid rehearsal point: %v", err)
				}
			}
			plan := api.ManagedPostgresRestoreDrillPlan{
				SourceDatabaseID: databaseID, EvaluatedAt: at.Add(time.Hour), PointInTime: &at,
				Status: "ready", Code: "restore_drill_ready", NextAction: "start_restore_drill", CopyTTLSeconds: 7200,
				Billing: "standard_branch_usage", CommandArgs: []string{"gregale", "postgres"},
				BranchCapacity: &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: 1, Available: 1},
				RestoreReadiness: &api.ManagedPostgresRestoreReadiness{Status: "available", Range: &api.ManagedPostgresRestoreRange{
					Earliest: at.Add(-time.Hour).Format(time.RFC3339Nano), Latest: at.Add(time.Minute).Format(time.RFC3339Nano)}},
			}
			if policyOnly.Load() {
				plan.Status, plan.Code, plan.NextAction = "unknown", "restore_history_bounds_unverified", "verify_restore_point"
				plan.CommandArgs, plan.RestoreReadiness.Range = nil, nil
				plan.RestoreReadiness.Status = "unknown"
			}
			_ = json.NewEncoder(w).Encode(plan)
		case "/v1/apps/alpha/postgres/app-recovery-rehearsals/check":
			finished, matched := suggested.Add(-3*24*time.Hour), true
			pass := &api.PostgresAppRehearsal{ID: runID, App: base.app.Slug, SourceDatabaseID: databaseID,
				Status: api.APISandboxRunPassed, Cleanup: "complete", HTTPStatus: http.StatusOK,
				BodyMatched: &matched, FinishedAt: &finished}
			_ = json.NewEncoder(w).Encode(api.PostgresAppRehearsalCheck{App: base.app.Slug, AppID: base.app.ID,
				Scope: api.DefaultEnvScope, SourceDatabaseID: databaseID, Status: "stale", Code: "rehearsal_evidence_too_old",
				Detail: "The receipt is stale.", NextAction: "plan_rehearsal", EvaluatedAt: suggested,
				MaxAgeSeconds: (24 * time.Hour).Seconds(), LatestAttempt: pass, LastSuccess: pass})
		case "/v1/apps/alpha/postgres/app-recovery-rehearsals/" + runID + "/probe":
			if r.URL.Query().Get("database_id") != databaseID || r.URL.Query().Get("scope") != api.DefaultEnvScope {
				t.Errorf("probe read selected the wrong target: %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(api.PostgresAppRehearsalProbe{RunID: runID, App: base.app.Slug, AppID: base.app.ID,
				Scope: api.DefaultEnvScope, SourceDatabaseID: databaseID, ProbePath: "/previous-recovery-proof",
				ExpectedSHA256: strings.Repeat("c", 64)})
		case "/v1/apps/alpha/postgres/app-recovery-rehearsals/preflight":
			if policyOnly.Load() {
				t.Error("unconfirmed point reached admission")
			}
			if useLatest.Load() && r.URL.Query().Get("point_in_time") != suggested.Format(time.RFC3339Nano) {
				t.Errorf("admission did not receive the confirmed point: %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(api.PostgresAppRehearsalAdmission{
				Status: "blocked", Code: api.CodePlanLimitDeveloperApps, Detail: "Every developer environment slot is in use.",
				NextAction: "free_developer_environment_slot", CheckedAt: time.Now().UTC(),
				AppCapacity: &api.PostgresAppRehearsalAppCapacity{Limit: 1, Used: 1},
			})
		default:
			fixture.serve(w, r)
		}
	}))
	defer backend.Close()

	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}, agentKey: true,
		Capabilities: []string{api.ScopeAppsRead, api.ScopeManagedPostgresRead}, Environments: &EnvironmentConsent{}}
	client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	args := postgresAppRehearsalPlanArgs{App: "alpha", Database: "orders", PointInTime: "2026-12-13T10:00:00Z",
		ProbePath: "/recovery-proof", ExpectedBodySHA256: strings.Repeat("a", 64)}
	got := callTool(t, ctx, client, postgresAppRehearsalPlanTool, args, false)
	if string(got["code"]) != "\"no_serving_release\"" || string(got["execution_status"]) != "\"unavailable\"" {
		t.Fatalf("unexpected rehearsal plan: %v", got)
	}
	lookup := postgresAppRehearsalStatusArgs{App: "alpha", Database: "orders", RunID: runID}
	receipt := callTool(t, ctx, client, postgresAppRehearsalStatusTool, lookup, false)
	if string(receipt["cleanup"]) != `"complete"` {
		t.Fatalf("rehearsal cleanup missing from status: %v", receipt)
	}
	unbound := args
	unbound.Database = "another-db"
	callTool(t, ctx, client, postgresAppRehearsalPlanTool, unbound, true)
	if releaseReads.Load() != 1 {
		t.Fatal("an unbound database reached the rehearsal planner")
	}
	removeDuringRead.Store(true)
	callTool(t, ctx, client, postgresAppRehearsalPlanTool, args, true)
	if releaseReads.Load() != 2 || !removed.Load() {
		t.Fatal("the rehearsal planner did not exercise concurrent binding removal")
	}
	removed.Store(false)
	callTool(t, ctx, client, postgresAppRehearsalStatusTool, lookup, true)
	if !removed.Load() {
		t.Fatal("rehearsal status did not exercise concurrent binding removal")
	}

	removeDuringRead.Store(false)
	removed.Store(false)
	serving.Store(true)
	got = callTool(t, ctx, client, postgresAppRehearsalPlanTool, args, false)
	var admission api.PostgresAppRehearsalAdmission
	if err := json.Unmarshal(got["admission"], &admission); err != nil || string(got["status"]) != `"ready"` ||
		string(got["execution_status"]) != `"blocked"` || admission.Code != api.CodePlanLimitDeveloperApps ||
		admission.NextAction != "free_developer_environment_slot" || admission.AppCapacity == nil ||
		admission.AppCapacity.Available != 0 {
		t.Fatalf("agent plan omitted the reason hosted execution was blocked: %v (%v)", got, err)
	}
	var liveProbe struct {
		Tool      string                  `json:"tool"`
		Arguments applicationResponseArgs `json:"arguments"`
	}
	if err := json.Unmarshal(got["verify_probe_action"], &liveProbe); err != nil || liveProbe.Tool != applicationResponseTool ||
		liveProbe.Arguments.App != args.App || liveProbe.Arguments.DeploymentID != "d12e4cb2-31ef-4532-9794-ca06f46b7e4a" ||
		liveProbe.Arguments.Path != args.ProbePath || liveProbe.Arguments.ExpectSHA256 == nil ||
		*liveProbe.Arguments.ExpectSHA256 != args.ExpectedBodySHA256 || liveProbe.Arguments.ExpectJSON != nil {
		t.Fatalf("agent plan lost the exact live probe follow-up: %v (%v)", got, err)
	}

	useLatest.Store(true)
	args.PointInTime = "latest"
	got = callTool(t, ctx, client, postgresAppRehearsalPlanTool, args, false)
	var point time.Time
	if err := json.Unmarshal(got["point_in_time"], &point); err != nil || !point.Equal(suggested) || string(got["status"]) != `"ready"` {
		t.Fatalf("MCP plan did not pin the confirmed suggestion: %v (%v)", got, err)
	}

	policyOnly.Store(true)
	got = callTool(t, ctx, client, postgresAppRehearsalPlanTool, args, false)
	if _, hasPoint := got["point_in_time"]; hasPoint || string(got["status"]) != `"unknown"` ||
		string(got["code"]) != `"restore_history_bounds_unverified"` || string(got["next_action"]) != `"verify_restore_point"` ||
		string(got["execution_status"]) != `"unavailable"` {
		t.Fatalf("MCP plan promoted a policy-only suggestion or lost the blocker: %v", got)
	}

	policyOnly.Store(false)
	missing := args
	missing.ProbePath, missing.ExpectedBodySHA256 = "", ""
	got = callTool(t, ctx, client, postgresAppRehearsalPlanTool, missing, false)
	var setup postgresdiagnosis.AppRehearsalProbeSetup
	if err := json.Unmarshal(got["probe_setup"], &setup); err != nil || string(got["code"]) != `"http_check_required"` ||
		!slices.Equal(setup.CLIFlags, []string{"--path", "--expect-body-file"}) ||
		!slices.Equal(setup.MCPFields, []string{"probe_path", "expected_body_sha256"}) {
		t.Fatalf("MCP plan omitted the first-run probe setup: %v (%v)", got, err)
	}

	args.ProbePath, args.ExpectedBodySHA256, args.ProbeFromRunID = "", "", runID
	got = callTool(t, ctx, client, postgresAppRehearsalPlanTool, args, false)
	if string(got["probe_source_run_id"]) != `"`+runID+`"` || string(got["probe_path"]) != `"/previous-recovery-proof"` {
		t.Fatalf("MCP plan lost the saved probe: %v", got)
	}

	args.ProbeFrom = "last_passing"
	callTool(t, ctx, client, postgresAppRehearsalPlanTool, args, true)
	args.ProbeFromRunID = ""
	got = callTool(t, ctx, client, postgresAppRehearsalPlanTool, args, false)
	if string(got["probe_source_run_id"]) != `"`+runID+`"` || string(got["probe_path"]) != `"/previous-recovery-proof"` ||
		string(got["point_in_time"]) != `"`+suggested.Format(time.RFC3339Nano)+`"` {
		t.Fatalf("MCP plan failed to resolve the last passing probe: %v", got)
	}
}

func TestPostgresAppRehearsalStatusChecksNamedEnvironment(t *testing.T) {
	const (
		appID         = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		projectID     = "91bac70e-390d-4835-a7f2-660ff6ef4cec"
		environmentID = "40b650fc-c6df-4d96-b029-bb5fb9ca09da"
		databaseID    = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		runID         = "bbf30ee2-c460-4971-a4c8-ecb375cdfe9a"
	)
	base := newLocalFixture(t, true, "")
	base.app.ID, base.app.Type, base.app.ProjectID = appID, "app", projectID
	fixture := &queryFixture{operationFixture: &operationFixture{base: base, revision: 1, values: map[string]string{}}}
	var staleReceipt, staleEvidence atomic.Bool
	var previews atomic.Int32
	point := time.Date(2026, time.December, 13, 13, 23, 45, 123456000, time.FixedZone("UTC+3", 3*60*60))
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		write := func(out any) { _ = json.NewEncoder(w).Encode(out) }
		switch r.URL.Path {
		case "/v1/projects/shop":
			write(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: projectID, Slug: "shop"},
				Workloads: []api.ProjectWorkloadResponse{{Slug: "alpha"}}})
		case "/v1/projects/shop/environments/staging":
			write(api.ProjectEnvironmentResponse{ID: environmentID, ProjectID: projectID, Slug: "staging"})
		case "/v1/apps/alpha/resource-inventory":
			if r.URL.Query().Get("environment") != "staging" {
				t.Errorf("inventory did not use the consented environment: %s", r.URL)
				http.NotFound(w, r)
				return
			}
			write(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, ProjectID: projectID, EnvironmentID: environmentID,
				Scope: "staging", Kind: "databases", Limit: 100, Total: 1, GeneratedAt: time.Now(),
				Items: []api.AppResourceInventoryItem{{ID: databaseID, Name: "orders", AppID: appID, Scope: "staging",
					State: "ready", Region: "test", PostgresMajor: 17, Binding: &api.AppResourceInventoryBinding{
						ID: "51942b2f-7d08-4d07-ac6e-b973fe20dfae", AppID: appID, DatabaseID: databaseID,
						Scope: "staging", EnvironmentKey: "DATABASE_URL", Access: "read_write", State: "ready",
					}}}})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/recovery-status":
			if r.URL.Query().Get("max_age") != api.ManagedPostgresRecoveryDefaultMaxAge.String() {
				t.Errorf("recovery brief used the wrong drill age: %s", r.URL)
			}
			now := time.Now().UTC()
			age := api.ManagedPostgresRecoveryDefaultMaxAge.Seconds()
			write(api.ManagedPostgresRecoveryBrief{EvaluatedAt: now, MaxAgeSeconds: age,
				Database: api.ManagedPostgresRecoveryItem{DatabaseID: databaseID, Status: "passed", Code: "restore_drill_evidence_passed",
					NextAction: "none", Evidence: &api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: databaseID,
						EvaluatedAt: now, MaxAgeSeconds: age, Status: "passed"}}})
		case "/v1/apps/alpha/database-switches/restore-preview":
			previews.Add(1)
			q := r.URL.Query()
			if q.Get("scope") != "staging" || q.Get("database_id") != databaseID || q.Get("point_in_time") != "2026-12-13T10:23:45.123456Z" ||
				q.Get("rehearsal_run_id") != runID || q.Get("name") != "orders-recovered" {
				t.Errorf("wrong rehearsal-driven switch preview: %s", r.URL)
			}
			write(api.DatabaseRestoreSwitchPreview{
				App: "alpha", AppID: appID, Scope: "staging", SourceDatabase: api.ReleaseDatabaseRef{ID: databaseID, Name: "orders"},
				TargetName: q.Get("name"), PointInTime: q.Get("point_in_time"), Status: "blocked",
				Code: "restore_switch_target_exists", Detail: "A database already uses the requested name.", Bindings: []api.DatabaseRestoreSwitchBinding{},
				Rehearsal: &api.DatabaseRestoreSwitchRehearsal{RunID: runID, Status: "matched", Code: "restore_rehearsal_matched", Detail: "Passed."},
			})
		case "/v1/apps/alpha/postgres/app-recovery-rehearsals/" + runID:
			finished, matched := point.UTC().Add(time.Hour), true
			receipt := api.PostgresAppRehearsal{
				ID: runID, App: "alpha", SourceDatabaseID: databaseID, Status: "passed", Cleanup: "complete",
				Scope: "staging", ProjectID: projectID, EnvironmentID: environmentID, SourceStatus: "current",
				PointInTime: point, HTTPStatus: http.StatusOK, BodyMatched: &matched, FinishedAt: &finished, NextAction: "review_restore_switch",
			}
			if staleReceipt.Load() {
				receipt.EnvironmentID, receipt.SourceStatus = "ba083677-fc71-4040-abd7-189546a54828", "changed"
			}
			write(receipt)
		case "/v1/apps/alpha/postgres/app-recovery-rehearsals/check":
			q := r.URL.Query()
			if q.Get("scope") != "staging" || q.Get("database_id") != databaseID || q.Get("max_age") != (24*time.Hour).String() {
				t.Errorf("evidence read selected the wrong target: %s", r.URL)
			}
			out := api.PostgresAppRehearsalCheck{
				App: "alpha", AppID: appID, Scope: "staging", ProjectID: projectID, EnvironmentID: environmentID, SourceDatabaseID: databaseID,
				Status: "missing", Code: "rehearsal_evidence_missing", Detail: "No evidence.", NextAction: "plan_rehearsal",
				EvaluatedAt: time.Now().UTC(), MaxAgeSeconds: (24 * time.Hour).Seconds(),
			}
			if staleReceipt.Load() {
				out.EnvironmentID = "ba083677-fc71-4040-abd7-189546a54828"
			}
			if staleEvidence.Load() {
				now := time.Now().UTC()
				finished, matched := now.Add(-time.Hour), true
				out.Status, out.Code, out.NextAction = "stale", "rehearsal_release_changed", "plan_rehearsal"
				out.LastSuccess = &api.PostgresAppRehearsal{ID: runID, App: "alpha", Scope: "staging", ProjectID: projectID,
					EnvironmentID: out.EnvironmentID, SourceDatabaseID: databaseID, Status: "passed", HTTPStatus: http.StatusOK,
					BodyMatched: &matched, Cleanup: "complete", FinishedAt: &finished}
			}
			write(out)
		default:
			fixture.serve(w, r)
		}
	}))
	t.Cleanup(backend.Close)

	apps := map[string]string{"alpha": appID}
	opts := Options{APIBase: backend.URL, Token: testToken, Toolsets: []string{ToolsetDiagnose}, agentKey: true, AllowedApps: apps,
		Capabilities: []string{api.ScopeAppsRead, api.ScopeManagedPostgresRead},
		Environments: &EnvironmentConsent{Named: map[string]EnvironmentGrant{
			"shop/staging": {Project: "shop", Environment: "staging", ProjectID: projectID, EnvironmentID: environmentID, Apps: apps},
		}}}
	client, ctx := connectSelectedTestServer(t, backend, opts, "2026-07-28")
	lookup := postgresAppRehearsalStatusArgs{App: "alpha", Database: "orders", RunID: runID, Project: "shop", Environment: "staging"}
	receipt := callTool(t, ctx, client, postgresAppRehearsalStatusTool, lookup, false)
	if string(receipt["environment_id"]) != `"`+environmentID+`"` || string(receipt["source_status"]) != `"current"` {
		t.Fatalf("status lost the consented environment identity: %v", receipt)
	}
	var switchFollowUp struct {
		Tool           string                           `json:"tool"`
		Arguments      postgresRestoreSwitchPreviewArgs `json:"arguments"`
		RequiredInputs []string                         `json:"required_inputs"`
	}
	if err := json.Unmarshal(receipt["restore_switch_follow_up"], &switchFollowUp); err != nil ||
		switchFollowUp.Tool != postgresRestoreSwitchPreviewTool ||
		switchFollowUp.Arguments != (postgresRestoreSwitchPreviewArgs{App: "alpha", Database: databaseID,
			Project: "shop", Environment: "staging", RehearsalRunID: runID}) ||
		!slices.Equal(switchFollowUp.RequiredInputs, []string{"target_name"}) {
		t.Fatalf("status lost the exact switch preview continuation: %v (%v)", receipt, err)
	}
	switchArgs := switchFollowUp.Arguments
	switchArgs.TargetName = "orders-recovered"
	preview := callTool(t, ctx, client, postgresRestoreSwitchPreviewTool, switchArgs, false)
	if string(preview["point_in_time"]) != `"2026-12-13T10:23:45.123456Z"` ||
		string(preview["code"]) != `"restore_switch_target_exists"` || previews.Load() != 1 {
		t.Fatalf("the derived preview lost its exact point or admission blocker: %v", preview)
	}
	check := postgresAppRehearsalCheckArgs{App: "alpha", Database: "orders", Project: "shop", Environment: "staging", MaxAge: "24h"}
	evidence := callTool(t, ctx, client, postgresAppRehearsalCheckTool, check, false)
	if string(evidence["status"]) != `"missing"` || string(evidence["environment_id"]) != `"`+environmentID+`"` {
		t.Fatalf("rehearsal check lost its verdict or environment: %v", evidence)
	}
	briefArgs := postgresRecoveryStatusArgs{App: "alpha", Database: "orders", Project: "shop", Environment: "staging", RehearsalMaxAge: "24h"}
	brief := callTool(t, ctx, client, postgresRecoveryStatusTool, briefArgs, false)
	var database api.ManagedPostgresRecoveryItem
	var rehearsal api.PostgresAppRehearsalCheck
	var followUp struct {
		Tool      string                        `json:"tool"`
		Arguments postgresAppRehearsalCheckArgs `json:"arguments"`
	}
	if dbErr, runErr, followErr := json.Unmarshal(brief["database"], &database),
		json.Unmarshal(brief["app_rehearsal"], &rehearsal), json.Unmarshal(brief["rehearsal_follow_up"], &followUp); dbErr != nil || runErr != nil || followErr != nil || database.Status != "passed" || rehearsal.Status != "missing" ||
		rehearsal.EnvironmentID != environmentID || followUp.Tool != postgresAppRehearsalCheckTool ||
		followUp.Arguments != (postgresAppRehearsalCheckArgs{App: "alpha", Database: databaseID, Project: "shop", Environment: "staging", MaxAge: "24h0m0s"}) {
		t.Fatalf("app brief lost its independent verdicts or exact follow-up: %v (%v, %v, %v)", brief, dbErr, runErr, followErr)
	}

	staleEvidence.Store(true)
	brief = callTool(t, ctx, client, postgresRecoveryStatusTool, briefArgs, false)
	var replan struct {
		Tool      string                       `json:"tool"`
		Arguments postgresAppRehearsalPlanArgs `json:"arguments"`
	}
	if err := json.Unmarshal(brief["rehearsal_plan_follow_up"], &replan); err != nil || replan.Tool != postgresAppRehearsalPlanTool ||
		replan.Arguments != (postgresAppRehearsalPlanArgs{App: "alpha", Database: databaseID, Project: "shop", Environment: "staging",
			PointInTime: "latest", ProbeFromRunID: runID}) {
		t.Fatalf("stale app evidence lost its replanning arguments: %v (%v)", brief, err)
	}

	staleReceipt.Store(true)
	callTool(t, ctx, client, postgresRestoreSwitchPreviewTool, switchArgs, true)
	if previews.Load() != 1 {
		t.Fatal("a receipt for a replaced environment reached switch preview")
	}
	callTool(t, ctx, client, postgresAppRehearsalStatusTool, lookup, true)
	callTool(t, ctx, client, postgresAppRehearsalCheckTool, check, true)
	callTool(t, ctx, client, postgresRecoveryStatusTool, briefArgs, true)
}
