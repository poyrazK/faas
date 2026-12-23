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

func TestPostgresDiagnosisUsesScopedMetadata(t *testing.T) {
	const live = "20dec9b9-b8b0-420a-9078-78e638ec56ed"
	f := &namedStageFixture{envID: "env-staging", latest: "stage-failed", current: live, hash: strings.Repeat("a", 64)}
	var dbReads atomic.Int32
	var retentionLimited, unbindDuringRecovery, bindingRemoved atomic.Bool
	retentionLimited.Store(true)
	verified := api.ManagedPostgresRestoreVerification{
		Status: "verified", Code: "restore_lineage_verified", Detail: "Provider lineage was verified for a restored copy.",
		PointInTime: "2026-11-25T12:00:00Z", VerifiedAt: "2026-11-26T12:00:00Z", TargetDatabaseID: "restored-copy", TargetState: "deleted",
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Errorf("unexpected mutation %s %s", req.Method, req.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch req.URL.Path {
		case "/v1/apps/alpha/resource-inventory":
			if req.URL.Query().Get("environment") != "staging" {
				t.Errorf("inventory request outside staging: %s", req.URL)
			}
			items := []api.AppResourceInventoryItem{}
			if !bindingRemoved.Load() {
				items = append(items, api.AppResourceInventoryItem{ID: "db-1", AppID: "app-one", Scope: "staging", Name: "orders",
					Region: "test", State: "ready", PostgresMajor: 17, Binding: &api.AppResourceInventoryBinding{ID: "binding-1", DatabaseID: "db-1",
						AppID: "app-one", Scope: "staging", Access: "read_write", State: "ready", EnvironmentKey: "ORDERS_URL"}})
			}
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{
				SchemaVersion: 1, AppID: "app-one", ProjectID: "project-one", EnvironmentID: "env-staging",
				Scope: "staging", Kind: "databases", Limit: 100, Total: int64(len(items)), GeneratedAt: time.Now(), Items: items,
			})
		case "/v1/postgres/databases/db-1":
			dbReads.Add(1)
			day := int64(86400)
			ready := api.UnknownManagedPostgresRestoreReadiness(7 * day)
			var verification *api.ManagedPostgresRestoreVerification
			if retentionLimited.Load() {
				verification = &verified
				ready.Status, ready.Code, ready.Detail = "limited", "restore_history_limited", "Observed 24 hours."
				ready.EffectiveWindowSeconds = &day
				ready.Range = &api.ManagedPostgresRestoreRange{Earliest: "2026-11-25T12:00:00Z", Latest: "2026-11-26T12:00:00Z"}
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabase{ID: "db-1", Name: "orders", State: "ready", ScaleToZero: true,
				RestoreWindowSeconds: 7 * day, RestoreReadiness: &ready, RestoreRange: ready.Range,
				LatestRestoreVerification: verification,
				Health:                    &api.ManagedPostgresHealth{Enabled: true, Fresh: true, Status: "healthy", ComputeState: "suspended"}})
		case "/v1/postgres/databases/db-1/restore-drill-runs/recovery-status":
			if unbindDuringRecovery.Load() {
				bindingRemoved.Store(true)
			}
			at := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
			age := api.ManagedPostgresRecoveryDefaultMaxAge.Seconds()
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRecoveryBrief{
				EvaluatedAt: at, MaxAgeSeconds: age,
				Database: api.ManagedPostgresRecoveryItem{DatabaseID: "db-1", Status: "missing",
					Code: "restore_drill_evidence_missing", NextAction: "plan_restore_drill",
					Evidence: &api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: "db-1", EvaluatedAt: at, MaxAgeSeconds: age}},
				Action: &api.ManagedPostgresRecoveryAction{DatabaseID: "db-1", Code: "plan_restore_drill",
					CommandArgs: []string{"gregale", "postgres", "restore-drill-plan", "db-1", "--json"}},
			})
		case "/v1/deployments/stage-failed":
			_ = json.NewEncoder(w).Encode(api.DeploymentResponse{ID: "stage-failed", AppID: "app-one", Scope: "staging", Status: "failed",
				Release: &api.DeploymentRelease{Status: "failed"}, Error: "private-release-output"})
		default:
			f.serve(w, req)
		}
	}))
	defer backend.Close()
	opts := environmentTestOptions(backend, false)
	delete(opts.Environments.Named, "shop/production")
	opts.agentKey, opts.Token, opts.AllowWrites = true, testToken, false
	opts.Capabilities = []string{api.ScopeManagedPostgresRead}
	opts.Toolsets = []string{ToolsetDiagnose}
	cs, ctx := connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	args := postgresDiagnosisArgs{App: "alpha", Project: "shop", Environment: "staging", BindingKey: "ORDERS_URL"}
	decode := func(out map[string]json.RawMessage) postgresdiagnosis.Report {
		t.Helper()
		raw, err := json.Marshal(out)
		if err != nil || strings.Contains(string(raw), "private-release-output") {
			t.Fatalf("unsafe tool response: %s, %v", raw, err)
		}
		var report postgresdiagnosis.Report
		if err := json.Unmarshal(raw, &report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	report := decode(callTool(t, ctx, cs, diagnosePostgresTool, args, false))
	if report.Healthy || report.Database.ID != "db-1" || report.EnvironmentID != "env-staging" ||
		report.DeploymentID != "stage-failed" || !slices.Equal(report.ServingDeploymentIDs, []string{live}) ||
		report.Checks[0].Code != "database_idle" || report.Checks[2].Code != "release_command_unsuccessful" ||
		len(report.ConnectivityProbes) != 1 || report.ConnectivityProbes[0].DeploymentID != live {
		t.Fatalf("unexpected diagnosis: %+v", report)
	}
	if got := report.RestoreReadiness; got == nil || got.Status != "limited" || got.Code != "restore_history_limited" ||
		got.ConfiguredWindowSeconds != 7*86400 || got.EffectiveWindowSeconds == nil || *got.EffectiveWindowSeconds != 86400 ||
		got.Range == nil || got.Range.Earliest != "2026-11-25T12:00:00Z" {
		t.Fatalf("unexpected limited restore window: %+v", got)
	}
	if got := report.Recovery; got == nil || got.Code != "restore_drill_evidence_missing" ||
		got.Action == nil || !slices.Equal(got.Action.CommandArgs, []string{"gregale", "postgres", "restore-drill-plan", "db-1", "--json"}) {
		t.Fatalf("missing first-drill recovery guidance: %+v", got)
	}
	if got := report.LatestRestoreVerification; got == nil || *got != verified {
		t.Fatalf("unexpected latest restore verification: %+v", got)
	}
	retentionLimited.Store(false)
	report = decode(callTool(t, ctx, cs, diagnosePostgresTool, args, false))
	if got := report.RestoreReadiness; got == nil || got.Status != "unknown" || got.Code != "restore_window_unknown" ||
		got.Range != nil || got.EffectiveWindowSeconds != nil {
		t.Fatalf("unknown retention showed restore bounds: %+v", got)
	}
	if got := report.LatestRestoreVerification; got == nil || *got != api.UnknownManagedPostgresRestoreVerification() {
		t.Fatalf("missing restore verification should be unknown: %+v", got)
	}
	args.BindingKey = "MISSING_URL"
	report = decode(callTool(t, ctx, cs, diagnosePostgresTool, args, false))
	if report.Database.ID != "" || report.RestoreReadiness != nil || report.LatestRestoreVerification != nil || report.Recovery != nil ||
		report.Checks[1].Code != "runtime_binding_missing" || dbReads.Load() != 2 {
		t.Fatalf("missing binding report read a database: %+v (reads %d)", report, dbReads.Load())
	}
	args.Environment = "production"
	callTool(t, ctx, cs, diagnosePostgresTool, args, true)
	if dbReads.Load() != 2 {
		t.Fatal("diagnosis escaped environment consent")
	}
	args.Environment, args.BindingKey = "staging", "ORDERS_URL"
	unbindDuringRecovery.Store(true)
	callTool(t, ctx, cs, diagnosePostgresTool, args, true)
	if !bindingRemoved.Load() || dbReads.Load() != 3 {
		t.Fatal("diagnosis did not exercise binding removal while reading recovery")
	}
	m, _ := newQueryFixture(t, []string{api.ScopeDataRead})
	if m.toolNames[diagnosePostgresTool] {
		t.Fatal("diagnosis listed without postgres:read")
	}
}
