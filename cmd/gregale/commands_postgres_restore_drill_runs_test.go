package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillCLI(t *testing.T) {
	const id = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const runID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const restoreDrills = "/v1/orgs/acme/postgres/databases/" + id + "/restore-drill-runs"
	const collection = restoreDrills
	const point = "2026-11-26T09:00:00Z"
	stamp, err := time.Parse(time.RFC3339, point)
	if err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	var plans, scheduleReads, scheduleWrites, scheduleDeletes atomic.Int32
	var checkPassed atomic.Bool
	checkPassed.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result := api.ManagedPostgresRestoreDrillRun{RunID: runID, SourceDatabaseID: id, PointInTime: stamp,
			ExpectTable: "public.orders", Status: "running", Step: "restore"}
		switch {
		case r.URL.Path == restoreDrills+"/schedule":
			due := stamp.Add(24 * time.Hour)
			schedule := api.ManagedPostgresRestoreDrillSchedule{SourceDatabaseID: id, Enabled: true, Status: "scheduled",
				Code: "restore_drill_schedule_active", NextAction: "wait_for_schedule", Billing: "standard_branch_usage",
				EverySeconds: 86400, ExpectTable: "public.orders", NextDueAt: &due}
			switch r.Method {
			case http.MethodGet:
				scheduleReads.Add(1)
			case http.MethodPut:
				scheduleWrites.Add(1)
				var req api.SetManagedPostgresRestoreDrillScheduleRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ExpectTable != schedule.ExpectTable || req.EverySeconds != schedule.EverySeconds {
					t.Errorf("invalid schedule request: %+v %v", req, err)
				}
			case http.MethodDelete:
				scheduleDeletes.Add(1)
				schedule = api.ManagedPostgresRestoreDrillSchedule{SourceDatabaseID: id, Status: "disabled",
					Code: "restore_drill_schedule_disabled", NextAction: "set_schedule", Billing: "standard_branch_usage"}
			default:
				t.Errorf("unexpected schedule method %s", r.Method)
			}
			_ = json.NewEncoder(w).Encode(schedule)
			return
		case r.Method == http.MethodGet && r.URL.Path == restoreDrills+"/plan":
			plans.Add(1)
			if r.URL.Query().Get("point_in_time") != point || r.URL.Query().Get("expect_table") != "public.orders" {
				t.Errorf("unexpected plan query %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillPlan{
				SourceDatabaseID: id, Status: "ready", Code: "restore_drill_ready", EvaluatedAt: stamp.Add(time.Hour),
				PointInTime: &stamp, ExpectTable: "public.orders", CopyTTLSeconds: 7200, Billing: "standard_branch_usage",
				NextAction: "start_restore_drill", BranchCapacity: &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: 2, Used: 1, Available: 1},
				CommandArgs: []string{"gregale", "--org", "acme", "postgres", "restore-drill-run", id, "--point-in-time", point, "--expect-table", "public.orders", "--run-id", runID, "--wait", "--json"},
			})
			return
		case r.Method == http.MethodGet && r.URL.Path == restoreDrills+"/check":
			if r.URL.Query().Get("max_age") != "168h0m0s" {
				t.Errorf("unexpected age query %s", r.URL.RawQuery)
			}
			check := api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: id, EvaluatedAt: stamp.Add(time.Hour), MaxAgeSeconds: 7 * 24 * 3600,
				Status: "failed", Code: "restore_drill_failed"}
			if checkPassed.Load() {
				check.Passed, check.Status, check.Code = true, "passed", "restore_drill_fresh"
			}
			_ = json.NewEncoder(w).Encode(check)
			return
		case r.Method == http.MethodPost && r.URL.Path == collection:
			var req api.StartManagedPostgresRestoreDrillRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.RunID != runID || !req.PointInTime.Equal(stamp) || req.ExpectTable != "public.orders" {
				t.Errorf("invalid drill request: %+v %v", req, err)
			}
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodGet && r.URL.Path == collection+"/"+runID:
			result.Status, result.Step = "passed", "cleanup"
			if reads.Add(1) > 1 {
				result.Step, result.CleanedAt = "complete", &stamp
			}
		case r.Method == http.MethodGet && r.URL.Path == collection:
			if r.URL.Query().Get("limit") != "1" || r.URL.Query().Get("cursor") != runID {
				t.Errorf("unexpected pagination query %s", r.URL.RawQuery)
			}
			result.Status, result.Step, result.Code = "failed", "cleanup", "restore_drill_sql_check_failed"
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillList{SourceDatabaseID: id, Items: []api.ManagedPostgresRestoreDrillRun{result}})
			return
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	prefix := []string{"--org", "acme", "--json", "postgres"}
	if exit := main.Run(append(prefix, "restore-drill-run", id, "--point-in-time", point, "--expect-table", "public.orders",
		"--run-id", runID, "--wait", "--poll-interval", "1ms")); exit != 0 {
		t.Fatalf("wait exit=%d output=%s", exit, &stdout)
	}
	var got api.ManagedPostgresRestoreDrillRun
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Step != "complete" || got.CleanedAt == nil || reads.Load() != 2 {
		t.Fatalf("wait stopped before cleanup: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	if exit := main.Run(append(prefix, "restore-drill-status", id, runID)); exit != 0 {
		t.Fatalf("status exit=%d output=%s", exit, &stdout)
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.RunID != runID || got.Step != "complete" || reads.Load() != 3 {
		t.Fatalf("status did not read original run: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	if exit := main.Run(append(prefix, "restore-drill-list", id, "--limit", "1", "--cursor", runID)); exit != 0 {
		t.Fatalf("history exit=%d output=%s", exit, &stdout)
	}
	var page api.ManagedPostgresRestoreDrillList
	if err := json.Unmarshal(stdout.Bytes(), &page); err != nil || len(page.Items) != 1 ||
		page.Items[0].Status != "failed" || page.Items[0].Step != "cleanup" {
		t.Fatalf("history omitted failure or pending cleanup: %s (%v)", &stdout, err)
	}
	args := append(prefix, "restore-drill-check", id, "--max-age", "7d")
	for _, tc := range []struct {
		passed bool
		code   string
		exit   int
	}{{true, "restore_drill_fresh", 0}, {false, "restore_drill_failed", 1}} {
		checkPassed.Store(tc.passed)
		stdout.Reset()
		if exit := main.Run(args); exit != tc.exit {
			t.Fatalf("check exit=%d, want %d, output=%s", exit, tc.exit, &stdout)
		}
		var check api.ManagedPostgresRestoreDrillCheck
		if err := json.Unmarshal(stdout.Bytes(), &check); err != nil || check.Passed != tc.passed || check.Code != tc.code {
			t.Fatalf("check verdict: %s (%v)", &stdout, err)
		}
	}
	stdout.Reset()
	args = []string{"--org", "acme", "postgres", "restore-drill-plan", id, "--point-in-time", point, "--expect-table", "public.orders", "--json"}
	if exit := main.Run(args); exit != 0 {
		t.Fatalf("plan exit=%d output=%s", exit, &stdout)
	}
	var plan api.ManagedPostgresRestoreDrillPlan
	if err := json.Unmarshal(stdout.Bytes(), &plan); err != nil || plan.Status != "ready" || plan.NextAction != "start_restore_drill" ||
		plan.BranchCapacity == nil || plan.BranchCapacity.Available != 1 || !slices.Contains(plan.CommandArgs, runID) || plans.Load() != 1 {
		t.Fatalf("plan omitted the proposed run: %s (%v)", &stdout, err)
	}
	for _, tc := range []struct {
		command []string
		enabled bool
	}{
		{[]string{"set", id, "--every", "1d", "--expect-table", "public.orders"}, true},
		{[]string{"status", id}, true},
		{[]string{"disable", id}, false},
	} {
		stdout.Reset()
		args := append(prefix, "restore-drill-schedule")
		if exit := main.Run(append(args, tc.command...)); exit != 0 {
			t.Fatalf("schedule %s exit=%d output=%s", tc.command[0], exit, &stdout)
		}
		var got api.ManagedPostgresRestoreDrillSchedule
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Enabled != tc.enabled || got.SourceDatabaseID != id {
			t.Fatalf("schedule %s output: %s (%v)", tc.command[0], &stdout, err)
		}
	}
	if exit := main.Run(append(prefix, "restore-drill-schedule", "set", id, "--every", "1ms")); exit == 0 {
		t.Fatal("sub-hour schedule succeeded")
	}
	if scheduleReads.Load() != 1 || scheduleWrites.Load() != 1 || scheduleDeletes.Load() != 1 {
		t.Fatal("schedule commands used the wrong routes or sent an invalid cadence")
	}
}
