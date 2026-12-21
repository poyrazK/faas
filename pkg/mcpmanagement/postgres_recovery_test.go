package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

func TestPostgresRecoveryListScopesAndDeduplicatesEvidence(t *testing.T) {
	const revision = "ac13d61e-e9e1-4c78-bb00-a384b6d29dad"
	const failedRun = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const passingRun = "d38e23e3-63d7-4827-9f8d-58db07b794e2"
	const (
		orders    = "db-orders"
		analytics = "db-analytics"
		projectID = "project-one"
		stageID   = "env-stage"
		org       = "commerce"
	)
	var phase atomic.Int32
	const (
		failOrders int32 = iota
		passOrders
		evidenceUnavailable
		inventoryUnavailable
		bindingChanged
	)
	var ordersReads, analyticsReads atomic.Int32
	var removeBinding atomic.Bool
	at := time.Now().UTC().Truncate(time.Second)
	pass := at.Add(-time.Minute)

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("recovery attempted a write: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		write := func(out any) { _ = json.NewEncoder(w).Encode(out) }
		path := strings.TrimPrefix(r.URL.Path, "/v1/orgs/"+org+"/")
		path = strings.TrimPrefix(path, "/v1/")
		switch path {
		case "projects/shop":
			write(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: projectID, Slug: "shop"},
				Workloads: []api.ProjectWorkloadResponse{{Slug: "beta"}, {Slug: "restricted"}, {Slug: "alpha"}, {Slug: "production-only"}}})
		case "projects/shop/environments/staging":
			write(api.ProjectEnvironmentResponse{ID: stageID, ProjectID: projectID, Slug: "staging"})
		case "apps/alpha", "apps/beta", "apps/restricted":
			slug := strings.TrimPrefix(path, "apps/")
			write(api.AppResponse{ID: "app-" + slug, Slug: slug, ProjectID: projectID})
		case "apps/alpha/resource-inventory", "apps/beta/resource-inventory":
			if r.URL.Query().Get("environment") != "staging" || r.URL.Query().Get("kind") != "databases" {
				t.Errorf("inventory read outside selected scope: %s", r.URL)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			slug := strings.Split(path, "/")[1]
			if slug == "beta" && phase.Load() == inventoryUnavailable {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
			if err != nil || limit <= 0 || limit > api.AppResourceInventoryMaxPage {
				t.Errorf("invalid inventory limit: %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			appID := "app-" + slug
			item := func(id, name string) api.AppResourceInventoryItem {
				return api.AppResourceInventoryItem{ID: id, Name: name, AppID: appID, Scope: "staging", Region: "test", State: "ready", PostgresMajor: 17,
					Binding: &api.AppResourceInventoryBinding{ID: slug + "-" + id, DatabaseID: id, AppID: appID, Scope: "staging",
						State: "ready", Access: "read_write", EnvironmentKey: "DATABASE_URL"}}
			}
			items := []api.AppResourceInventoryItem{}
			if slug == "alpha" || !removeBinding.Load() {
				items = append(items, item(orders, "orders"))
			}
			if slug == "beta" {
				items = append(items, item(analytics, "analytics"))
			}
			write(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID, ProjectID: projectID, EnvironmentID: stageID,
				Scope: "staging", Kind: "databases", Limit: limit, Total: int64(len(items)), Items: items, GeneratedAt: at})
		case "postgres/databases/" + orders + "/restore-drill-runs/recovery-status", "postgres/databases/" + analytics + "/restore-drill-runs/recovery-status":
			if !strings.HasPrefix(r.URL.Path, "/v1/orgs/"+org+"/") {
				t.Errorf("shared recovery evidence read through a personal route: %s", r.URL)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			db := strings.Split(path, "/")[2]
			name := "orders"
			if db == orders {
				ordersReads.Add(1)
				if phase.Load() == bindingChanged {
					removeBinding.Store(true)
				}
			} else {
				name = "analytics"
				analyticsReads.Add(1)
				if phase.Load() == evidenceUnavailable {
					api.WriteProblem(w, api.ErrCapacity("private storage error"))
					return
				}
			}
			maxAge, err := time.ParseDuration(r.URL.Query().Get("max_age"))
			if err != nil {
				t.Errorf("invalid evidence age: %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			lastPass := &api.ManagedPostgresRestoreDrillRun{RunID: "previous-pass-" + name, SourceDatabaseID: db, CheckedAt: &pass, Status: "passed"}
			if db == orders && phase.Load() != failOrders {
				lastPass.RunID, lastPass.CheckedAt = "passing-orders", &at
			}
			check := &api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: db, EvaluatedAt: at, MaxAgeSeconds: maxAge.Seconds(),
				Passed: true, Status: "passed", Code: "restore_drill_passed", LastSuccess: lastPass, LatestAttempt: lastPass}
			item := api.ManagedPostgresRecoveryItem{DatabaseID: db, Name: name, DatabaseState: "ready",
				Status: "passed", Code: "restore_drill_passed", NextAction: "none", Evidence: check}
			if db == orders {
				required := true
				item.AlertPolicy = &api.ManagedPostgresRecoveryAlertPolicy{
					MaxAgeSeconds: 172800, BlockedAfterSeconds: 1800, RequireScheduledChecks: &required,
				}
				proof := *check
				passing := &api.ManagedPostgresRestoreDrillRun{RunID: passingRun, SourceDatabaseID: db,
					ScheduleRevision: revision, CheckedAt: &at, Status: "passed",
					CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "order_marker", Status: "passed"}}}
				proof.RequireScheduledChecks, proof.ScheduleRevision = true, revision
				proof.MaxAgeSeconds = min(check.MaxAgeSeconds, 172800)
				proof.LatestAttempt, proof.LastSuccess = passing, passing
				if phase.Load() == failOrders {
					passing.CheckedAt = &pass
					proof.Passed, proof.Status, proof.Code = false, "failed", "restore_drill_failed"
					proof.LatestAttempt = &api.ManagedPostgresRestoreDrillRun{RunID: failedRun, SourceDatabaseID: db,
						ScheduleRevision: revision, Status: "failed",
						CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "order_marker", Status: "failed"}}}
					item.Status, item.Code, item.NextAction, item.NeedsAttention = "failed", proof.Code, "inspect_restore_drill_run", true
				}
				item.ScheduledEvidence = &proof
				older := &api.ManagedPostgresBackupVerification{RunID: "backup-pass", ArchiveID: "old-archive", DatabaseID: db,
					State: "passed", DeliveredAt: pass.Add(-time.Hour), CreatedAt: pass, CheckedAt: &pass}
				item.PortableBackup = &api.ManagedPostgresRecoveryBackup{State: "delivered_unverified", LastDeliveredAt: &at,
					LatestArchiveID: "new-archive", LatestRun: older, LastPassed: older, VerifyAfterDelivery: true, VerificationPending: true}
				item.PortableBackup.Action = item.PortableBackup.ReadOnlyAction(db, org)
				alert := api.ManagedPostgresRecoveryAlert{
					AlertID: "110d6f54-ef70-4d77-b7de-28c084ab46ce", ArchiveID: "94d1a8a5-1792-4ee7-8e72-7c8fa912146a",
					Condition: "backup_overdue", Code: "backup_verification_overdue",
					NextAction: "inspect_portable_backup", OpenedAt: at, EmailStatus: "sent",
				}
				alert.Action = alert.BackupReadAction(db, org)
				item.Alerts = []api.ManagedPostgresRecoveryAlert{alert}
			}
			write(api.ManagedPostgresRecoveryBrief{EvaluatedAt: at, MaxAgeSeconds: maxAge.Seconds(),
				Database: item, Action: managedpostgres.RecoveryAction(item, org)})
		default:
			t.Errorf("read outside permitted database metadata: %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(backend.Close)

	apps := map[string]string{"alpha": "app-alpha", "beta": "app-beta"}
	opts := Options{APIBase: backend.URL, Org: org, AllowedApps: apps, Capabilities: []string{api.ScopeAppsRead, api.ScopeManagedPostgresRead},
		Toolsets: []string{ToolsetDiagnose}, Environments: &EnvironmentConsent{Named: map[string]EnvironmentGrant{
			"shop/staging": {Project: "shop", Environment: "staging", ProjectID: projectID, EnvironmentID: stageID, Apps: apps},
		}}}
	cs, ctx := connectSelectedTestClient(t, api.NewClient(backend.URL, testToken).WithProjectOrganization(org), opts, "2026-07-28")
	args := postgresRecoveryListArgs{Project: "shop", Environment: "staging"}
	read := func(args postgresRecoveryListArgs) postgresRecoveryList {
		t.Helper()
		raw, err := json.Marshal(callTool(t, ctx, cs, listPostgresRecoveryTool, args, false))
		if err != nil || strings.Contains(string(raw), "restricted") || strings.Contains(string(raw), "production-only") ||
			strings.Contains(string(raw), "private storage error") {
			t.Fatalf("unsafe report: %s (%v)", raw, err)
		}
		var report postgresRecoveryList
		if err := json.Unmarshal(raw, &report); err != nil {
			t.Fatal(err)
		}
		return report
	}

	report := read(args)
	if report.Status != "attention" || !report.InventoryComplete || report.UnknownCount != 0 ||
		report.NeedsAttentionCount != 1 || len(report.Items) != 2 || report.EnvironmentID != stageID ||
		report.MaxAgeSeconds != api.ManagedPostgresRecoveryDefaultMaxAge.Seconds() ||
		ordersReads.Load() != 1 || analyticsReads.Load() != 1 {
		t.Fatalf("unexpected scoped report or duplicate reads: %+v (orders=%d analytics=%d)", report, ordersReads.Load(), analyticsReads.Load())
	}
	failed := report.Items[0]
	if failed.DatabaseID != orders || failed.LatestRunID != failedRun || failed.LastPassingAt == nil || !failed.LastPassingAt.Equal(pass) ||
		failed.Action == nil || !slices.Equal(failed.Action.CommandArgs, []string{"gregale", "--org", org, "postgres", "drill", "status", orders, failedRun, "--json"}) ||
		failed.ScheduledEvidence == nil || failed.ScheduledEvidence.ScheduleRevision != revision || failed.ScheduledEvidence.MaxAgeSeconds != 172800 ||
		failed.ScheduledEvidence.LatestAttempt == nil || len(failed.ScheduledEvidence.LatestAttempt.CheckResults) != 1 ||
		failed.ScheduledEvidence.LatestAttempt.CheckResults[0].Name != "order_marker" || len(failed.Bindings) != 2 || failed.Bindings[0].App != "alpha" || failed.Bindings[1].App != "beta" {
		t.Fatalf("failed shared database lost binding or drill evidence: %+v", failed)
	}

	backup := failed.PortableBackup
	if backup == nil || backup.State != "delivered_unverified" || !backup.VerifyAfterDelivery || !backup.VerificationPending || backup.VerifiedLatest || backup.LatestArchiveID != "new-archive" ||
		backup.LastPassed == nil || backup.LastPassed.RunID != "backup-pass" || backup.LastPassed.ArchiveID != "old-archive" ||
		backup.Action == nil || !slices.Equal(backup.Action.CommandArgs, []string{"gregale", "--org", org, "postgres", "backup", "status", orders, "--json"}) {
		t.Fatalf("scoped report lost the latest delivery and older passing verification: %+v", backup)
	}

	if len(failed.BackupAlerts) != 1 || failed.BackupAlerts[0].Code != "backup_verification_overdue" ||
		failed.BackupAlerts[0].ArchiveID != "94d1a8a5-1792-4ee7-8e72-7c8fa912146a" ||
		failed.BackupAlerts[0].Action == nil || !slices.Equal(failed.BackupAlerts[0].Action.CommandArgs, backup.Action.CommandArgs) {
		t.Fatalf("scoped report omitted the portable alert and read-only action: %+v", failed.BackupAlerts)
	}

	phase.Store(passOrders)
	report = read(args)
	if report.Status != "ready" || report.NeedsAttentionCount != 0 || report.Items[0].DatabaseID != analytics ||
		report.Items[1].LatestRunID != passingRun || report.Items[1].LastPassingAt == nil ||
		!report.Items[1].LastPassingAt.Equal(at) || report.Items[1].Action != nil {
		t.Fatalf("passing drill did not clear attention: %+v", report)
	}
	filtered := args
	filtered.App, filtered.MaxAge = "alpha", "24h"
	report = read(filtered)
	if report.App != "alpha" || report.MaxAgeSeconds != (24*time.Hour).Seconds() || len(report.Items) != 1 ||
		len(report.Items[0].Bindings) != 1 || report.Items[0].Bindings[0].App != "alpha" {
		t.Fatalf("app filter did not narrow the report: %+v", report)
	}

	phase.Store(evidenceUnavailable)
	report = read(args)
	if report.Status != "unknown" || !report.InventoryComplete || report.UnknownCount != 1 ||
		len(report.Items) != 2 || report.Items[0].DatabaseID != analytics || report.Items[0].Status != "unknown" {
		t.Fatalf("failed evidence read was not marked unknown: %+v", report)
	}
	phase.Store(inventoryUnavailable)
	report = read(args)
	if report.Status != "unknown" || report.InventoryComplete || len(report.Items) != 1 ||
		report.Items[0].DatabaseID != orders || len(report.Items[0].Bindings) != 1 {
		t.Fatalf("failed inventory read appeared complete: %+v", report)
	}
	callTool(t, ctx, cs, listPostgresRecoveryTool, postgresRecoveryListArgs{Project: "shop", Environment: "production"}, true)
	callTool(t, ctx, cs, listPostgresRecoveryTool, postgresRecoveryListArgs{Project: "shop", Environment: "staging", App: "restricted"}, true)
	phase.Store(bindingChanged)
	reply := callTool(t, ctx, cs, listPostgresRecoveryTool, args, true)
	if string(reply["code"]) != `"app_access_denied"` {
		t.Fatalf("in-flight binding removal did not invalidate report: %v", reply)
	}
}
