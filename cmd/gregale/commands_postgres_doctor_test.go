package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresDoctor(t *testing.T) {
	const (
		databaseID  = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		databases   = "/v1/postgres/databases"
		appPath     = "/v1/apps/checkout"
		reviewPath  = appPath + "/release-review"
		app         = `{"id":"app-1","slug":"checkout","project_id":"project-1"}`
		servingID   = "20dec9b9-b8b0-420a-9078-78e638ec56ed"
		canaryID    = "37f3d1d0-b8b0-420a-9078-78e638ec56ed"
		runtimeJSON = `[{"id":"b-runtime","database_id":"` + databaseID + `","app_id":"app-1","scope":"staging","environment_key":"DATABASE_URL","access":"read_write","state":"ready","credential_generation":1}]`
	)
	cases := []struct {
		name, scope, org, key, hold, release, releaseScope string
		deploymentStatus                                   string
		bindings                                           string
		bindingsStatus                                     int
		serving, probes                                    []string
		checks                                             [3]string
		wantBindings                                       int
		wantHealthy                                        bool
	}{
		{
			name: "ready idle database with exact staging binding", scope: "staging", release: "succeeded",
			bindings: `[
				{"id":"b-prod","database_id":"` + databaseID + `","app_id":"app-1","scope":"production","environment_key":"DATABASE_URL","access":"migration","state":"ready"},
				{"id":"b-other","database_id":"` + databaseID + `","app_id":"app-2","scope":"staging","environment_key":"DATABASE_URL","access":"migration","state":"ready"},
				{"id":"b-runtime","database_id":"` + databaseID + `","app_id":"app-1","scope":"staging","environment_key":"DATABASE_URL","access":"read_write","state":"ready","credential_generation":1},
				{"id":"b-migration","database_id":"` + databaseID + `","app_id":"app-1","scope":"staging","environment_key":"MIGRATION_DATABASE_URL","access":"migration","state":"ready","credential_generation":1}
			]`,
			checks: [3]string{"database_idle", "binding_ready", "release_command_succeeded"}, wantBindings: 2, wantHealthy: true,
		},
		{
			name: "failed migration leaves the older release serving", scope: "staging", release: "failed", deploymentStatus: "failed",
			bindings: runtimeJSON, serving: []string{servingID}, probes: []string{servingID},
			checks: [3]string{"database_idle", "binding_ready", "release_command_unsuccessful"}, wantBindings: 1,
		},
		{
			name: "traffic split offers exactly scoped probes for both releases", scope: "staging", org: "acme", release: "succeeded", deploymentStatus: "live",
			key: "ORDERS_DATABASE_URL", bindings: strings.ReplaceAll(runtimeJSON, "DATABASE_URL", "ORDERS_DATABASE_URL"),
			serving: []string{servingID, canaryID}, probes: []string{servingID, canaryID},
			checks: [3]string{"database_idle", "binding_ready", "release_command_succeeded"}, wantBindings: 1, wantHealthy: true,
		},
		{
			name: "compute hold takes precedence and release-only binding cannot serve", scope: "default", hold: "compute_ceiling", release: "failed",
			bindings: `[{"id":"b-migration","database_id":"` + databaseID + `","app_id":"app-1","environment_key":"DATABASE_URL","access":"migration","state":"ready"}]`,
			serving:  []string{servingID},
			checks:   [3]string{"compute_ceiling", "release_only_binding", "release_command_unsuccessful"}, wantBindings: 1,
		},
		{
			name: "organization uses its own routes with custom key and no deployment", scope: "staging", org: "acme", key: "ORDERS_DATABASE_URL",
			bindings: `[{"id":"b-runtime","database_id":"` + databaseID + `","app_id":"app-1","scope":"staging","environment_key":"ORDERS_DATABASE_URL","access":"session","state":"ready"}]`,
			serving:  []string{},
			checks:   [3]string{"database_idle", "binding_ready", "no_deployment"}, wantBindings: 1, wantHealthy: true,
		},
		{
			name: "unavailable binding read and the wrong deployment scope", scope: "staging", release: "succeeded", releaseScope: "production",
			bindingsStatus: http.StatusForbidden,
			checks:         [3]string{"database_idle", "bindings_unavailable", "release_metadata_unavailable"},
		},
		{
			name: "rotation and release in progress", scope: "staging", release: "restoring",
			bindings: `[{"id":"b-runtime","database_id":"` + databaseID + `","app_id":"app-1","scope":"staging","environment_key":"DATABASE_URL","access":"read_only","state":"ready","rotation_pending":true}]`,
			serving:  []string{servingID},
			checks:   [3]string{"database_idle", "binding_rotation_pending", "release_command_pending"}, wantBindings: 1,
		},
		{
			name: "binding from another scope is absent here", scope: "staging", release: "none",
			bindings: `[{"id":"b-runtime","database_id":"` + databaseID + `","app_id":"app-1","scope":"default","environment_key":"DATABASE_URL","access":"read_write","state":"ready"}]`,
			checks:   [3]string{"database_idle", "runtime_binding_missing", "no_release_command_evidence"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			databasePath := databases
			args := []string{}
			if tc.org != "" {
				databasePath = "/v1/orgs/" + tc.org + "/postgres/databases"
				args = append(args, "--org", tc.org)
			}
			ref := "orders"
			if tc.org != "" {
				ref = databaseID
			}
			args = append(args, "postgres", "doctor", ref, "--app", "checkout", "--scope", tc.scope, "--json")
			if tc.key != "" {
				args = append(args, "--env", tc.key)
			}
			deploymentID := ""
			if tc.release != "" {
				deploymentID = "deployment-1"
			}
			var listCalls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet {
					t.Errorf("unexpected write %s %s", req.Method, req.URL)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				switch req.URL.Path {
				case databasePath:
					listCalls.Add(1)
					_, _ = w.Write([]byte(`{"items":[{"id":"` + databaseID + `","name":"orders"}]}`))
				case databasePath + "/" + databaseID:
					_, _ = w.Write([]byte(`{"id":"` + databaseID + `","name":"orders","state":"ready","hold":"` + tc.hold + `","scale_to_zero":true,"connection_url":"private-dsn","health":{"enabled":true,"fresh":true,"status":"healthy","compute_state":"suspended"}}`))
				case databasePath + "/" + databaseID + "/restore-drill-runs/recovery-status":
					if tc.bindingsStatus != 0 {
						http.NotFound(w, req)
						return
					}
					at := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
					age := api.ManagedPostgresRecoveryDefaultMaxAge.Seconds()
					command := []string{"gregale"}
					if tc.org != "" {
						command = append(command, "--org", tc.org)
					}
					command = append(command, "postgres", "restore-drill-plan", databaseID, "--json")
					_ = json.NewEncoder(w).Encode(api.ManagedPostgresRecoveryBrief{
						EvaluatedAt: at, MaxAgeSeconds: age,
						Database: api.ManagedPostgresRecoveryItem{DatabaseID: databaseID, Status: "missing",
							Code: "restore_drill_evidence_missing", NextAction: "plan_restore_drill",
							Evidence: &api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: databaseID, EvaluatedAt: at, MaxAgeSeconds: age}},
						Action: &api.ManagedPostgresRecoveryAction{DatabaseID: databaseID, Code: "plan_restore_drill", CommandArgs: command},
					})
				case databasePath + "/" + databaseID + "/bindings":
					if tc.bindingsStatus != 0 {
						w.WriteHeader(tc.bindingsStatus)
						_, _ = w.Write([]byte(`{"status":403,"code":"forbidden","detail":"private-upstream-detail"}`))
						return
					}
					_, _ = w.Write([]byte(`{"items":` + tc.bindings + `}`))
				case appPath:
					_, _ = w.Write([]byte(app))
				case reviewPath:
					wantScope := tc.scope
					if wantScope == "default" {
						wantScope = ""
					}
					if got := req.URL.Query().Get("environment"); got != wantScope {
						t.Errorf("review environment = %q, want %q", got, wantScope)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"app_id": "app-1", "scope": tc.scope, "latest_deployment_id": deploymentID, "serving_deployment_ids": tc.serving,
					})
				case "/v1/deployments/deployment-1":
					if deploymentID == "" {
						t.Error("read a deployment without an ID from the review")
					}
					scope := tc.scope
					if tc.releaseScope != "" {
						scope = tc.releaseScope
					}
					release := `null`
					if tc.release != "none" {
						release = `{"status":"` + tc.release + `"}`
					}
					_, _ = w.Write([]byte(`{"id":"deployment-1","app_id":"app-1","scope":"` + scope + `","status":"` + tc.deploymentStatus + `","release":` + release + `,"error":"private-release-output"}`))
				default:
					t.Errorf("unexpected request %s %s", req.Method, req.URL)
					http.NotFound(w, req)
				}
			}))
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var out bytes.Buffer
			previousOut := osStdout
			osStdout = &out
			t.Cleanup(func() { osStdout = previousOut })

			if exit := run(args); (exit == 0) != tc.wantHealthy || exit > 1 {
				t.Fatalf("exit = %d, want healthy=%t\n%s", exit, tc.wantHealthy, &out)
			}
			var report postgresDoctorReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatalf("decode doctor report: %v\n%s", err, &out)
			}
			if report.Healthy != tc.wantHealthy || report.Database.ID != databaseID || report.AppID != "app-1" || report.Scope != tc.scope || report.Organization != tc.org || len(report.Bindings) != tc.wantBindings {
				t.Fatalf("unexpected report target or status: %+v", report)
			}
			if tc.bindingsStatus != 0 {
				if report.Recovery == nil || report.Recovery.Code != "restore_recovery_status_unavailable" || report.Recovery.Action != nil {
					t.Fatalf("unavailable recovery evidence changed or added a command: %+v", report.Recovery)
				}
			} else if report.Recovery == nil || report.Recovery.Code != "restore_drill_evidence_missing" ||
				report.Recovery.Action == nil || report.Recovery.Action.DatabaseID != databaseID || report.Recovery.Action.Code != "plan_restore_drill" {
				t.Fatalf("missing first-drill guidance: %+v", report.Recovery)
			}
			if report.DeploymentID != deploymentID || report.DeploymentStatus != tc.deploymentStatus ||
				(report.ServingDeploymentIDs == nil) != (tc.serving == nil) || !slices.Equal(report.ServingDeploymentIDs, tc.serving) {
				t.Fatalf("unexpected attempted or serving releases: %+v", report)
			}
			if len(report.ConnectivityProbes) != len(tc.probes) {
				t.Fatalf("probes = %+v, want %v", report.ConnectivityProbes, tc.probes)
			}
			for i, id := range tc.probes {
				probe := report.ConnectivityProbes[i]
				want := []string{"gregale"}
				if tc.org != "" {
					want = append(want, "--org", tc.org)
				}
				key := "DATABASE_URL"
				if tc.key != "" {
					key = tc.key
				}
				want = append(want, "app", "binding", "verify", "checkout", "--release", id, "--postgres", key)
				if probe.DeploymentID != id || !probe.MayWakeDatabase || !slices.Equal(probe.Argv, want) {
					t.Errorf("probe = %+v, want %v and wake indication", probe, want)
				}
			}
			if tc.deploymentStatus == "failed" && len(tc.probes) == 1 {
				var human bytes.Buffer
				renderPostgresDoctor(&human, report)
				for _, want := range []string{
					"Latest attempted release " + deploymentID + " [failed] (release command failed)",
					"Currently serving: " + servingID,
					"Optional connection probes may wake the database.",
					"Recovery status missing (restore_drill_evidence_missing)",
					"gregale postgres restore-drill-plan " + databaseID + " --json",
					"gregale app binding verify checkout --release " + servingID + " --postgres DATABASE_URL",
				} {
					if !strings.Contains(human.String(), want) {
						t.Errorf("human report missing %q:\n%s", want, &human)
					}
				}
			}
			if len(report.Checks) != len(tc.checks) {
				t.Fatalf("checks = %+v, want %v", report.Checks, tc.checks)
			}
			for i, wantCode := range tc.checks {
				check := report.Checks[i]
				if check.Code != wantCode || (check.Status != "ok" && check.Status != "na" && check.NextAction == "") {
					t.Errorf("check %d = %+v, want code %s and next action if needed", i, check, wantCode)
				}
			}
			if strings.Contains(out.String(), "private-") {
				t.Fatalf("report exposed unrelated server data: %s", &out)
			}
			if got := listCalls.Load(); (ref == databaseID && got != 0) || (ref != databaseID && got != 1) {
				t.Errorf("database list called %d times for reference %q", got, ref)
			}
		})
	}
}
