package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillCLIPolicyPlan(t *testing.T) {
	const projectID = "849443f0-6bd5-47f3-8498-f555f1554fd5"
	const envID = "162577f3-3bb7-46eb-9f75-ac4d5f17db58"
	const orders = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const reporting = "fb2d87fd-bd52-45f2-bd07-f044553a8110"
	const app1 = "42c16ddd-e245-478d-9068-7f769c3d34d1"
	const app2 = "30cea186-fe84-4578-a753-605aa6e7735b"
	const binding1 = "8fdad5de-926c-4512-96d6-5fe014d34eb7"
	const binding2 = "04680278-994a-4861-8ee9-de670f6d047b"
	const binding3 = "40a9fb36-5a01-486d-b559-71bf7da9d697"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const runID = "e5c950ab-eb61-4a49-8ea9-2c5b35aa4f61"
	const projectRoute = "/v1/orgs/acme/projects/shop/environments/production/backup-check"
	const databaseRoute = "/v1/orgs/acme/postgres/databases/"
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	age := 48 * time.Hour
	checkAge := 60.0
	var mode atomic.Int32
	var evidenceReads atomic.Int32
	var inventoryReads atomic.Int32
	run := api.ManagedPostgresRestoreDrillRun{
		SourceDatabaseID: orders, RunID: runID, ScheduleRevision: revision, Status: "passed", Step: "complete",
		CheckedAt: &at, CleanedAt: &at, CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "marker", Status: "passed"}},
	}
	evidence := api.ManagedPostgresRestoreDrillCheck{
		SourceDatabaseID: orders, ScheduleRevision: revision, RequireScheduledChecks: true,
		LatestAttempt: &run, Status: "passed", Code: "restore_drill_fresh", Passed: true,
		EvaluatedAt: at, MaxAgeSeconds: age.Seconds(), CheckAgeSeconds: &checkAge,
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Errorf("planner or gate attempted a mutation: %s %s", req.Method, req.URL)
			http.NotFound(w, req)
			return
		}
		write := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		current := mode.Load()
		switch req.URL.Path {
		case projectRoute:
			inventoryReads.Add(1)
			if req.URL.Query().Get("max_age") != age.String() {
				t.Errorf("did not use an explicit age to read the destination inventory: %s", req.URL)
			}
			view := api.ProjectEnvironmentBackupCheckResponse{
				ProjectSlug: "shop", ProjectID: projectID, Environment: "production", EnvironmentID: envID,
				EvaluatedAt: at, InventoryComplete: true, Status: "blocked", Code: "environment_backup_check_blocked",
				MaxAgeSource: "explicit", MaxAgeSeconds: age.Seconds(),
				Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "checkout", AppID: app1}, {WorkloadSlug: "worker", AppID: app2}},
				Databases: []api.ProjectEnvironmentBackupDatabase{},
			}
			if current == 3 {
				view.Status, view.Code, view.InventoryComplete = "incomplete", "environment_backup_check_incomplete", false
				view.Workloads = []api.ProjectEnvironmentBackupWorkload{}
				write(view)
				return
			}
			row := func(db string, bindings ...api.ProjectPromotionRecoveryBinding) api.ProjectEnvironmentBackupDatabase {
				check := api.ManagedPostgresBackupCheck{
					DatabaseID: db, Status: "missing", Code: "fixture_backup_missing", Detail: "Fixture portable backup is missing.",
					EvaluatedAt: at, MaxAgeSeconds: age.Seconds(),
				}
				check.Action = check.ReadOnlyAction("acme")
				return api.ProjectEnvironmentBackupDatabase{BackupCheck: check, Bindings: bindings}
			}
			bindings := []api.ProjectPromotionRecoveryBinding{
				{WorkloadSlug: "checkout", AppID: app1, BindingID: binding1, EnvironmentKey: "DATABASE_URL", State: "active"},
				{WorkloadSlug: "worker", AppID: app2, BindingID: binding2, EnvironmentKey: "ORDERS_URL", State: "active"},
			}
			switch current {
			case 1:
				slices.Reverse(bindings)
			case 2:
				bindings[1].EnvironmentKey = "NEW_ORDERS_URL"
			}
			view.Databases = append(view.Databases, row(orders, bindings...))
			if current == 4 || current == 5 {
				view.Databases = append(view.Databases, row(reporting, api.ProjectPromotionRecoveryBinding{
					WorkloadSlug: "worker", AppID: app2, BindingID: binding3, EnvironmentKey: "REPORTING_URL", State: "active",
				}))
				slices.Reverse(view.Databases)
			}
			write(view)
		case databaseRoute + orders + "/restore-drill-runs/schedule":
			next := at.Add(time.Hour)
			write(api.ManagedPostgresRestoreDrillSchedule{
				SourceDatabaseID: orders, Enabled: true, Status: "scheduled", Code: "restore_drill_schedule_active",
				EverySeconds: 3600, NextDueAt: &next, NextAction: "wait_for_schedule", Billing: "standard_branch_usage",
				ScheduleRevision: revision, CheckNames: []string{"marker"},
			})
		case databaseRoute + reporting + "/restore-drill-runs/schedule":
			if current == 5 {
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "forbidden", "Forbidden", "Fixture schedule access."))
				return
			}
			write(api.ManagedPostgresRestoreDrillSchedule{
				SourceDatabaseID: reporting, Status: "disabled", Code: "restore_drill_schedule_disabled",
				NextAction: "set_schedule", Billing: "standard_branch_usage",
			})
		case databaseRoute + orders + "/restore-drill-runs/check":
			evidenceReads.Add(1)
			mode.CompareAndSwap(6, 2) // Rebind after the initial coverage check.
			mode.CompareAndSwap(7, 8) // Change the schedule without changing bindings.
			if current == 8 {
				changed := evidence
				changed.ScheduleRevision = "62ad476e-d73e-4bb7-955a-78ebe8061122"
				changed.Passed, changed.Status, changed.Code = false, "missing", "restore_drill_evidence_missing"
				changed.LatestAttempt, changed.CheckAgeSeconds = nil, nil
				write(changed)
				return
			}
			write(evidence)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			http.NotFound(w, req)
		}
	}))
	defer backend.Close()
	t.Setenv("FAAS_API", backend.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })

	type plannerRow struct {
		DatabaseID string                                `json:"database_id"`
		Status     string                                `json:"status"`
		Code       string                                `json:"code"`
		Bindings   []api.ProjectPromotionRecoveryBinding `json:"bindings"`
		Verify     []string                              `json:"verify_command_args"`
	}
	type plannerReport struct {
		Status    string          `json:"status"`
		Code      string          `json:"code"`
		Complete  bool            `json:"inventory_complete"`
		Policy    json.RawMessage `json:"policy"`
		Databases []plannerRow    `json:"databases"`
	}
	plan := func(pinned bool, exit int) plannerReport {
		t.Helper()
		stdout.Reset()
		args := []string{"--org", "acme", "postgres", "drill", "policy", "plan",
			"--project", "shop", "--env", "production", "--max-age", "48h", "--json"}
		if pinned {
			args = append(args, "--pin-bindings")
		}
		var got plannerReport
		if code := main.Run(args); code != exit || json.Unmarshal(stdout.Bytes(), &got) != nil {
			t.Fatalf("planner exit %d, want %d: %s", code, exit, &stdout)
		}
		return got
	}

	pinned := plan(true, 0)
	if !pinned.Complete || pinned.Status != "ready" || pinned.Code != "restore_drill_policy_plan_ready" || len(pinned.Databases) != 1 ||
		pinned.Databases[0].DatabaseID != orders || len(pinned.Databases[0].Bindings) != 2 ||
		pinned.Databases[0].Bindings[0].WorkloadSlug != "worker" || !slices.Contains(pinned.Databases[0].Verify, revision) ||
		!slices.Contains(pinned.Databases[0].Verify, "verification-"+orders+".json") {
		t.Fatalf("shared database produced an unexpected plan: %s", &stdout)
	}
	unpinned := plan(false, 0)
	if !bytes.Contains(pinned.Policy, []byte(`"bindings_sha256"`)) || bytes.Contains(unpinned.Policy, []byte(`"scope"`)) {
		t.Fatalf("unexpected policy coverage selection: pinned %s, unpinned %s", pinned.Policy, unpinned.Policy)
	}

	dir := t.TempDir()
	policyPath := filepath.Join(dir, "policy.json")
	writeRestoreDrillPolicyFixture(t, policyPath, pinned.Policy)
	writeRestoreDrillPolicyFixture(t, filepath.Join(dir, "verification-"+orders+".json"), map[string]any{
		"schema_version": 1, "organization": "acme", "source_database_id": orders, "schedule_revision": revision,
		"passed": true, "status": "passed", "run": run, "run_id": run.RunID, "evidence": evidence.WithExpectedScheduleRevision(revision),
	})

	gate := []string{"--org", "acme", "postgres", "drill", "check", "--policy", policyPath, "--json"}
	mode.Store(1)
	stdout.Reset()
	if exit := main.Run(gate); exit != 0 || !strings.Contains(stdout.String(), "restore_drill_policy_passed") || evidenceReads.Load() != 2 {
		t.Fatalf("reviewed policy with reordered bindings did not pass: %d %s", exit, &stdout)
	}
	for _, test := range []struct {
		mode int32
		code string
	}{
		{2, "restore_drill_policy_bindings_changed"},
		{3, "restore_drill_policy_inventory_incomplete"},
		{4, "restore_drill_policy_database_coverage_changed"},
	} {
		mode.Store(test.mode)
		stdout.Reset()
		stderr, restore := main.CaptureStderr(t)
		exit := main.Run(gate)
		restore()
		var problem api.Problem
		if exit != 1 || json.Unmarshal([]byte(stderr.String()), &problem) != nil || problem.Code != test.code ||
			stdout.Len() != 0 || evidenceReads.Load() != 2 {
			t.Fatalf("coverage drift did not block before evidence reads: %d %v %s %s", exit, evidenceReads.Load(), &stdout, stderr)
		}
	}
	mode.Store(6)
	stdout.Reset()
	stderr, restore := main.CaptureStderr(t)
	exit := main.Run(gate)
	restore()
	var problem api.Problem
	if exit != 1 || json.Unmarshal([]byte(stderr.String()), &problem) != nil ||
		problem.Code != "restore_drill_policy_bindings_changed" || stdout.Len() != 0 || evidenceReads.Load() != 3 {
		t.Fatalf("binding change during evidence reads did not block the gate: %d %d %s %s", exit, evidenceReads.Load(), &stdout, stderr)
	}
	mode.Store(3)
	if got := plan(true, 1); got.Complete || got.Policy != nil || got.Code != "restore_drill_policy_inventory_incomplete" {
		t.Fatalf("incomplete inventory emitted a draft: %s", &stdout)
	}
	for scenario, code := range map[int32]string{4: "restore_drill_schedule_disabled", 5: "restore_drill_policy_schedule_unavailable"} {
		mode.Store(scenario)
		if got := plan(false, 1); !got.Complete || got.Policy == nil || len(got.Databases) != 2 ||
			got.Databases[0].Status != "ready" || got.Databases[1].Code != code || len(got.Databases[1].Verify) != 0 {
			t.Fatalf("planner hid a missing or unreadable schedule: %s", &stdout)
		}
	}
	if inventoryReads.Load() != 12 {
		t.Errorf("want an additional inventory read before each otherwise passing verdict, got %d total reads", inventoryReads.Load())
	}
	mode.Store(7)
	stdout.Reset()
	if exit := main.Run(gate); exit != 1 || !strings.Contains(stdout.String(), "restore_drill_schedule_revision_changed") ||
		inventoryReads.Load() != 14 || evidenceReads.Load() != 5 {
		t.Fatalf("unchanged bindings hid a schedule change: %d %d %d %s", exit, inventoryReads.Load(), evidenceReads.Load(), &stdout)
	}
}
