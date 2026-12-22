package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestPostgresRestoreDrillCLIRowChecks(t *testing.T) {
	const id = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const runID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const privateKey = "private-row-marker"
	file := filepath.Join(t.TempDir(), "checks.json")
	if err := os.WriteFile(file, []byte(`[{"name":"earlier","kind":"row_exists","table":"public.orders","key_column":"id","key_value":"`+privateKey+`"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	var mismatch, omitEvidence atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result := api.ManagedPostgresRestoreDrillRun{RunID: runID, SourceDatabaseID: id, Status: "running", Step: "restore",
			CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "earlier", Status: "pending", Code: "restore_drill_row_check_pending"}}}
		switch r.Method {
		case http.MethodPost:
			var req api.StartManagedPostgresRestoreDrillRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Checks) != 1 ||
				req.Checks[0].KeyValue != privateKey || req.Checks[0].Kind != api.RestoreDrillRowExists {
				t.Error("CLI did not send the row assertion")
			}
			w.WriteHeader(http.StatusAccepted)
		case http.MethodGet:
			result.Status, result.Step = "passed", "complete"
			result.CheckResults[0].Status, result.CheckResults[0].Code = "passed", "restore_drill_row_check_passed"
			if mismatch.Load() {
				result.Status, result.Code = "failed", "restore_drill_row_checks_failed"
				result.CheckResults[0].Status, result.CheckResults[0].Code = "failed", "restore_drill_row_missing"
			}
			if omitEvidence.Load() {
				result.CheckResults = nil
			}
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	prior := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = prior })
	args := []string{"--org", "acme", "--json", "postgres", "drill", "run", id, "--point-in-time", "2026-11-26T09:00:00Z",
		"--checks", file, "--run-id", runID, "--wait", "--poll-interval", "1ms"}
	for _, test := range []struct {
		mismatch, omit bool
		wantExit       int
		code           string
	}{
		{false, false, 0, "restore_drill_row_check_passed"},
		{true, false, 1, "restore_drill_row_missing"},
		{false, true, 1, "restore_drill_row_check_pending"},
	} {
		mismatch.Store(test.mismatch)
		omitEvidence.Store(test.omit)
		stdout.Reset()
		if exit := main.Run(args); exit != test.wantExit {
			t.Fatalf("exit=%d, want %d, output=%s", exit, test.wantExit, &stdout)
		}
		if bytes.Contains(stdout.Bytes(), []byte(privateKey)) || !bytes.Contains(stdout.Bytes(), []byte(test.code)) {
			t.Fatalf("unexpected receipt: %s", &stdout)
		}
	}
}

func TestPostgresRestoreDrillCLIScheduledEvidence(t *testing.T) {
	const id = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const runID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const privateKey = "private-scheduled-marker"
	file := filepath.Join(t.TempDir(), "checks.json")
	if err := os.WriteFile(file, []byte(`[{"name":"marker","kind":"row_exists","table":"public.orders","key_column":"id","key_value":"`+privateKey+`"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	collection := "/v1/orgs/acme/postgres/databases/" + id + "/restore-drill-runs"
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	var missing, legacy, noRevision, unavailable atomic.Bool
	var checkReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == collection+"/schedule":
			var req api.SetManagedPostgresRestoreDrillScheduleRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.EverySeconds != 86400 ||
				len(req.Checks) != 1 || req.Checks[0].KeyValue != privateKey {
				t.Error("CLI did not send the scheduled row check")
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillSchedule{
				SourceDatabaseID: id, Enabled: true, Status: "scheduled", Code: "restore_drill_schedule_active",
				NextAction: "wait_for_schedule", Billing: "standard_branch_usage", EverySeconds: 86400,
				NextDueAt: &at, ScheduleRevision: revision, CheckNames: []string{"marker"},
			})
		case r.Method == http.MethodGet && r.URL.Path == collection+"/check":
			checkReads.Add(1)
			if r.URL.Query().Get("require_scheduled_checks") != "true" {
				t.Error("CLI omitted the scheduled evidence requirement")
			}
			if r.URL.Query().Has("schedule_revision") || r.URL.Query().Has("expected_schedule_revision") {
				t.Error("CLI sent a revision parameter to the read endpoint")
			}
			result := api.ManagedPostgresRestoreDrillCheck{
				SourceDatabaseID: id, RequireScheduledChecks: !legacy.Load(), ScheduleRevision: revision,
				EvaluatedAt: at, MaxAgeSeconds: 48 * 3600,
				Status: "missing", Code: "restore_drill_evidence_missing",
			}
			switch {
			case unavailable.Load():
				result.ScheduleRevision, result.Status, result.Code = "", "unavailable", "restore_drill_evidence_unavailable"
			case noRevision.Load():
				result.ScheduleRevision = ""
			case missing.Load():
				result.RunNowCommandArgs = result.ScheduledRunNowArgs("acme")
			default:
				result.Passed, result.Status, result.Code = true, "passed", "restore_drill_fresh"
				result.LatestAttempt = &api.ManagedPostgresRestoreDrillRun{SourceDatabaseID: id, RunID: runID,
					Status: "passed", ScheduleRevision: revision,
					CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "marker", Status: "passed", Code: "restore_drill_row_check_passed"}},
				}
			}
			_ = json.NewEncoder(w).Encode(result)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	prefix := []string{"--org", "acme", "--json", "postgres", "drill"}
	if code := main.Run(append(prefix, "schedule", "set", id, "--every", "24h", "--checks", file)); code != 0 ||
		!bytes.Contains(stdout.Bytes(), []byte(revision)) || bytes.Contains(stdout.Bytes(), []byte(privateKey)) {
		t.Fatalf("schedule exit=%d output=%s", code, &stdout)
	}
	args := append(prefix, "check", id, "--max-age", "48h", "--require-scheduled-checks")
	for _, tc := range []struct {
		missing, legacy bool
		exit            int
	}{
		{false, false, 0},
		{true, false, 1},
		{false, true, 1},
	} {
		missing.Store(tc.missing)
		legacy.Store(tc.legacy)
		stdout.Reset()
		if code := main.Run(args); code != tc.exit {
			t.Fatalf("gate exit=%d want=%d output=%s", code, tc.exit, &stdout)
		}
	}

	legacy.Store(false)
	const olderRevision = "62ad476e-d73e-4bb7-955a-78ebe8061122"
	for _, tc := range []struct {
		name, expected, observed, code   string
		missing, noRevision, unavailable bool
		passed, runArgs, attempt         bool
	}{
		{name: "match", expected: revision, observed: revision, code: "restore_drill_fresh", passed: true, attempt: true},
		{name: "different passing revision", expected: olderRevision, observed: revision, code: "restore_drill_schedule_revision_changed"},
		{name: "matching revision awaiting evidence", expected: revision, observed: revision, code: "restore_drill_evidence_missing", missing: true, runArgs: true},
		{name: "different revision awaiting evidence", expected: olderRevision, observed: revision, code: "restore_drill_schedule_revision_changed", missing: true},
		{name: "no active row-check schedule", expected: revision, code: "restore_drill_schedule_revision_changed", noRevision: true},
		{name: "evidence unavailable", expected: revision, code: "restore_drill_evidence_unavailable", unavailable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			missing.Store(tc.missing)
			noRevision.Store(tc.noRevision)
			unavailable.Store(tc.unavailable)
			stdout.Reset()
			before := checkReads.Load()
			exit := main.Run(append(slices.Clone(args), "--schedule-revision", tc.expected))
			if (exit == 0) != tc.passed || checkReads.Load() != before+1 {
				t.Fatalf("pinned check exit=%d reads=%d output=%s", exit, checkReads.Load()-before, &stdout)
			}
			var got api.ManagedPostgresRestoreDrillPinnedCheck
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil ||
				got.ExpectedScheduleRevision != tc.expected || got.ObservedScheduleRevision == nil ||
				*got.ObservedScheduleRevision != tc.observed || got.ScheduleRevision != tc.observed ||
				got.Passed != tc.passed || got.Code != tc.code || (len(got.RunNowCommandArgs) != 0) != tc.runArgs ||
				(got.LatestAttempt != nil) != tc.attempt {
				t.Fatalf("invalid pinned verdict: %s (%v)", &stdout, err)
			}
		})
	}
	for _, invalid := range [][]string{
		{"--require-scheduled-checks", "--schedule-revision", ""},
		{"--require-scheduled-checks", "--schedule-revision", "not-a-uuid"},
		{"--schedule-revision", revision},
	} {
		stdout.Reset()
		before := checkReads.Load()
		base := append(slices.Clone(prefix), "check", id, "--max-age", "48h")
		if exit := main.Run(append(base, invalid...)); exit == 0 || checkReads.Load() != before {
			t.Fatalf("invalid pin %v reached server, exit=%d", invalid, exit)
		}
	}
}

func TestPostgresRestoreDrillCLIScheduleRunNow(t *testing.T) {
	const id = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	request := api.RunManagedPostgresRestoreDrillScheduleRequest{
		RequestID: "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10", ScheduleRevision: revision,
	}
	path := "/v1/orgs/acme/postgres/databases/" + id + "/restore-drill-runs"
	runID := request.RunID(id)
	var starts, reads atomic.Int32
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		run := api.ManagedPostgresRestoreDrillRun{SourceDatabaseID: id, ScheduleRevision: revision, RunID: runID,
			Status: "running", Step: "restore",
			CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "marker", Status: "pending"}},
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == path+"/schedule/run-now":
			var got api.RunManagedPostgresRestoreDrillScheduleRequest
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got != request {
				t.Errorf("request: %+v %v", got, err)
			}
			if starts.Add(1) == 1 {
				w.WriteHeader(http.StatusAccepted)
			}
		case r.Method == http.MethodGet && r.URL.Path == path+"/"+runID:
			run.Status, run.Step, run.CheckResults[0].Status = "passed", "cleanup", "passed"
			if reads.Add(1)%2 == 0 {
				run.Step = "complete"
			}
			if fail.Load() {
				run.Status, run.CheckResults[0].Status = "failed", "failed"
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(run)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	before := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = before })
	args := []string{"--org", "acme", "--json", "postgres", "drill", "schedule", "run-now", id,
		"--schedule-revision", revision, "--request-id", request.RequestID, "--wait", "--poll-interval", "1ms"}
	for _, expected := range []int{0, 1} {
		fail.Store(expected != 0)
		stdout.Reset()
		if code := main.Run(args); code != expected {
			t.Fatalf("exit=%d want=%d output=%s", code, expected, &stdout)
		}
		var run api.ManagedPostgresRestoreDrillRun
		if err := json.Unmarshal(stdout.Bytes(), &run); err != nil || run.Step != "complete" || run.RunID != runID {
			t.Fatalf("receipt: %s (%v)", &stdout, err)
		}
	}
	if reads.Load() != 4 {
		t.Fatal("wait did not follow both starts through cleanup")
	}
}

func TestPostgresRestoreDrillCLIScheduleUpdate(t *testing.T) {
	const id = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const updatedRevision = "ed9b63c8-4c50-41e0-8e28-66580e87ca42"
	const path = "/v1/orgs/acme/postgres/databases/" + id + "/restore-drill-runs/schedule"
	at := time.Now().UTC()
	var reads, writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			t.Errorf("unexpected schedule path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		schedule := api.ManagedPostgresRestoreDrillSchedule{
			SourceDatabaseID: id, Enabled: true, Status: "scheduled", Code: "restore_drill_schedule_active",
			NextAction: "wait_for_schedule", Billing: "standard_branch_usage", EverySeconds: 86400,
			NextDueAt: &at, ScheduleRevision: revision, CheckNames: []string{"marker"},
		}
		every := 43200
		switch r.Method {
		case http.MethodGet:
			reads.Add(1)
			if r.URL.Query().Get("every_seconds") != "43200" || r.URL.Query().Has("clear_checks") {
				t.Errorf("unexpected preview query %s", r.URL.RawQuery)
			}
			req := api.UpdateManagedPostgresRestoreDrillScheduleRequest{EverySeconds: &every}
			schedule.UpdatePreview = &api.ManagedPostgresRestoreDrillScheduleUpdatePreview{
				EverySeconds: every, NextDueAt: at.Add(12 * time.Hour), CheckNames: schedule.CheckNames,
				ChangesRevision: true, StrictEvidence: "fresh_run_required", ApplyCommandArgs: req.CommandArgs(id, "acme", revision),
			}
		case http.MethodPatch:
			writes.Add(1)
			var req api.UpdateManagedPostgresRestoreDrillScheduleRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.EverySeconds == nil ||
				*req.EverySeconds != every || req.ScheduleRevision != revision || req.ClearChecks {
				t.Errorf("unexpected partial update: %+v %v", req, err)
			}
			schedule.EverySeconds, schedule.ScheduleRevision = every, updatedRevision
		default:
			t.Errorf("unexpected schedule request method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(w).Encode(schedule)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	args := []string{"--org", "acme", "postgres", "drill", "schedule", "update", id, "--every", "12h"}
	if exit := main.Run(args); exit == 0 || reads.Load() != 0 || writes.Load() != 0 {
		t.Fatalf("unreviewed update reached the API: %d", exit)
	}
	if exit := main.Run(append(slices.Clone(args), "--dry-run", "--json")); exit != 0 || reads.Load() != 1 || writes.Load() != 0 {
		t.Fatalf("preview attempted a write or failed: %d %s", exit, &stdout)
	}
	var preview api.ManagedPostgresRestoreDrillSchedule
	if err := json.Unmarshal(stdout.Bytes(), &preview); err != nil || preview.UpdatePreview == nil ||
		!slices.Equal(preview.UpdatePreview.CheckNames, []string{"marker"}) {
		t.Fatalf("preview lost retained checks or its apply arguments: %s %v", &stdout, err)
	}
	stdout.Reset()
	if exit := main.Run(preview.UpdatePreview.ApplyCommandArgs[1:]); exit != 0 || reads.Load() != 1 || writes.Load() != 1 {
		t.Fatalf("pinned update failed: %d %s", exit, &stdout)
	}
	var updated api.ManagedPostgresRestoreDrillSchedule
	if err := json.Unmarshal(stdout.Bytes(), &updated); err != nil || updated.ScheduleRevision != updatedRevision ||
		!slices.Equal(updated.CheckNames, []string{"marker"}) {
		t.Fatalf("applied receipt lost retained checks: %s %v", &stdout, err)
	}
}

func TestPostgresRestoreDrillCLISchedulePlan(t *testing.T) {
	const id = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const privateMarker = "private-check-value"
	const path = "/v1/orgs/acme/postgres/databases/" + id + "/restore-drill-runs"
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	point := at.Add(-time.Minute)
	manifest := filepath.Join(t.TempDir(), "reviewed checks.json")
	if err := os.WriteFile(manifest, []byte(`[{"name":"marker","kind":"row_exists","table":"public.orders","key_column":"id","key_value":"`+privateMarker+`"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	var schedules, plans atomic.Int32
	var active, capacityBlocked atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.ContentLength > 0 || r.URL.RawQuery != "" && r.URL.RawQuery != "expect_table=public.orders" {
			t.Errorf("schedule plan sent a write or unexpected input: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case path + "/schedule":
			schedules.Add(1)
			view := api.ManagedPostgresRestoreDrillSchedule{SourceDatabaseID: id, Status: "disabled",
				Code: "restore_drill_schedule_disabled", NextAction: "set_schedule", Billing: "standard_branch_usage"}
			if active.Load() {
				view.Enabled, view.EverySeconds, view.NextDueAt, view.ScheduleRevision = true, 86400, &at, revision
				view.Status, view.Code, view.NextAction = "scheduled", "restore_drill_schedule_active", "wait_for_schedule"
			}
			_ = json.NewEncoder(w).Encode(view)
		case path + "/plan":
			plans.Add(1)
			plan := api.ManagedPostgresRestoreDrillPlan{
				SourceDatabaseID: id, Status: "ready", Code: "restore_drill_ready", NextAction: "start_restore_drill",
				EvaluatedAt: at, ExpectTable: "public.orders", PointInTime: &point, CopyTTLSeconds: 7200, Billing: "standard_branch_usage",
				BranchCapacity: &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: 1, Available: 1},
				CommandArgs:    []string{"gregale", "postgres", "restore-drill-run", id},
			}
			if capacityBlocked.Load() {
				plan.Status, plan.Code, plan.NextAction = "blocked", "restore_drill_branch_limit", "free_branch_slot"
				plan.CommandArgs, plan.PointInTime = nil, nil
				plan.BranchCapacity = &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: 1, Used: 1}
			}
			_ = json.NewEncoder(w).Encode(plan)
		default:
			t.Errorf("unexpected read %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	t.Setenv("FAAS_API", backend.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })

	read := func(age string) api.ManagedPostgresRestoreDrillScheduleSetupPlan {
		t.Helper()
		stdout.Reset()
		if exit := main.Run([]string{"--org", "acme", "postgres", "drill", "schedule", "plan", id,
			"--every", "24h", "--max-age", age, "--expect-table", "public.orders", "--checks", manifest, "--json"}); exit != 0 {
			t.Fatalf("plan exit=%d %s", exit, &stdout)
		}
		var out api.ManagedPostgresRestoreDrillScheduleSetupPlan
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || bytes.Contains(stdout.Bytes(), []byte(privateMarker)) {
			t.Fatalf("invalid or unsanitized setup plan: %s (%v)", &stdout, err)
		}
		return out
	}
	ready := read("48h")
	if ready.Status != "ready" || !ready.CanRunImmediately || !slices.Equal(ready.CheckNames, []string{"marker"}) ||
		ready.ProjectedFirstDueAt == nil || !ready.ProjectedFirstDueAt.Equal(at.Add(24*time.Hour)) || len(ready.Steps) != 3 {
		t.Fatalf("plan omitted first verification readiness: %+v", ready)
	}
	if !slices.Contains(ready.Steps[0].CommandArgs, "--create-only") || !slices.Contains(ready.Steps[0].CommandArgs, manifest) ||
		!slices.Contains(ready.Steps[1].CommandArgsTemplate, "<SCHEDULE_REVISION>") ||
		!slices.Contains(ready.Steps[2].CommandArgs, "--require-scheduled-checks") {
		t.Fatalf("setup steps omitted the safety or evidence arguments: %+v", ready.Steps)
	}
	warn := read("12h")
	if warn.Status != "attention" || warn.Code != "restore_drill_cadence_exceeds_max_age" ||
		warn.NextAction != "adjust_cadence_or_max_age" || len(warn.Warnings) != 1 || len(warn.Steps) != 0 {
		t.Fatalf("cadence longer than the freshness limit appeared ready: %+v", warn)
	}
	equal := read("24h")
	if equal.Status != "attention" || equal.Code != "restore_drill_cadence_has_no_freshness_margin" {
		t.Fatalf("cadence equal to the freshness limit appeared ready: %+v", equal)
	}
	capacityBlocked.Store(true)
	blocked := read("48h")
	if blocked.Status != "blocked" || blocked.CanRunImmediately || blocked.NextAction != "free_branch_slot" {
		t.Fatalf("full branch allowance appeared ready: %+v", blocked)
	}
	active.Store(true)
	existing := read("48h")
	if existing.Status != "blocked" || existing.ExistingRevision != revision || existing.NextAction != "inspect_schedule" ||
		len(existing.Steps) != 1 || existing.Steps[0].Code != "inspect_schedule" || schedules.Load() != 5 || plans.Load() != 4 {
		t.Fatalf("existing schedule offered a fresh setup: %+v", existing)
	}
}

func TestPostgresRestoreDrillCLIScheduleReplaceChecks(t *testing.T) {
	const id = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const newRevision = "62ad476e-d73e-4bb7-955a-78ebe8061122"
	const key = "private-review-key"
	const path = "/v1/orgs/acme/postgres/databases/" + id + "/restore-drill-runs/schedule"
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	manifest := filepath.Join(t.TempDir(), "reviewed checks.json")
	checks := []api.ManagedPostgresRestoreDrillRowCheck{
		{Name: "kept", Kind: api.RestoreDrillRowExists, Table: "public.orders", KeyColumn: "id", KeyValue: key},
		{Name: "added", Kind: api.RestoreDrillRowAbsent, Table: "public.orders", KeyColumn: "id", KeyValue: "private-absent"},
	}
	writeChecks := func(values []api.ManagedPostgresRestoreDrillRowCheck) {
		t.Helper()
		data, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifest, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeChecks(checks)
	var previews, applies atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.UpdateManagedPostgresRestoreDrillScheduleRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !slices.Equal(req.Checks, checks) || r.URL.RawQuery != "" {
			t.Errorf("malformed replacement request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		out := api.ManagedPostgresRestoreDrillSchedule{SourceDatabaseID: id, Enabled: true, Status: "scheduled",
			Code: "restore_drill_schedule_active", NextAction: "wait_for_schedule", Billing: "standard_branch_usage",
			EverySeconds: 86400, NextDueAt: &at, ScheduleRevision: revision, CheckNames: []string{"kept", "removed"}}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == path+"/preview-update":
			previews.Add(1)
			if req.ScheduleRevision != "" || req.ReviewDigest != "" || r.Header.Get("Idempotency-Key") != "" {
				t.Error("preview supplied an apply guard or recorded a mutation key")
			}
			out.UpdatePreview = &api.ManagedPostgresRestoreDrillScheduleUpdatePreview{
				EverySeconds: 86400, NextDueAt: at.Add(24 * time.Hour), CheckNames: []string{"kept", "added"},
				CheckChanges: &api.ManagedPostgresRestoreDrillCheckChanges{
					Added: []string{"added"}, Removed: []string{"removed"}, Modified: []string{"kept"},
				},
				ChangesRevision: true, StrictEvidence: "fresh_run_required",
				ReviewDigest: req.ChecksReviewDigest(id, revision), ApplyCommandArgs: req.CommandArgs(id, "acme", revision),
			}
		case r.Method == http.MethodPatch && r.URL.Path == path:
			applies.Add(1)
			if req.ScheduleRevision != revision || req.ReviewDigest != req.ChecksReviewDigest(id, revision) {
				t.Error("apply omitted the revision or manifest fence")
			}
			out.ScheduleRevision, out.CheckNames = newRevision, []string{"kept", "added"}
			out.UpdateVerification = out.VerifyReplacementChecksArgs("acme")
			out.UpdateVerification.PinnedCheckCommandTemplate = nil // Legacy servers return only the unpinned template.
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer backend.Close()
	t.Setenv("FAAS_API", backend.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })

	args := []string{"--org", "acme", "postgres", "drill", "schedule", "update", id, "--checks", manifest, "--dry-run", "--json"}
	if exit := main.Run(args); exit != 0 {
		t.Fatalf("preview exit %d, output %s", exit, &stdout)
	}
	var out api.ManagedPostgresRestoreDrillSchedule
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.UpdatePreview == nil ||
		bytes.Contains(stdout.Bytes(), []byte(key)) || previews.Load() != 1 {
		t.Fatalf("invalid or unsanitized preview: %s (%v)", &stdout, err)
	}
	preview := out.UpdatePreview
	if !slices.Contains(preview.ApplyCommandArgs, manifest) || !slices.Contains(preview.ApplyCommandArgs, preview.ReviewDigest) ||
		preview.CheckChanges == nil || !slices.Equal(preview.CheckChanges.Modified, []string{"kept"}) {
		t.Fatalf("preview omitted exact review arguments or check changes: %+v", preview)
	}

	changed := slices.Clone(checks)
	changed[0].KeyValue = "unreviewed"
	writeChecks(changed)
	stdout.Reset()
	apply := preview.ApplyCommandArgs[1:]
	if exit := main.Run(apply); exit == 0 || applies.Load() != 0 {
		t.Fatalf("changed manifest reached apply: %d %s", exit, &stdout)
	}
	writeChecks(checks)
	stdout.Reset()
	if exit := main.Run(apply); exit != 0 || applies.Load() != 1 {
		t.Fatalf("reviewed manifest failed apply: %d %s", exit, &stdout)
	}
	out = api.ManagedPostgresRestoreDrillSchedule{}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.ScheduleRevision != newRevision || out.UpdateVerification == nil ||
		!slices.Contains(out.UpdateVerification.RunNowCommandArgs, newRevision) ||
		!slices.Equal(out.UpdateVerification.StrictCheckCommandTemplate, []string{
			"gregale", "--org", "acme", "postgres", "drill", "check", id, "--max-age", "<MAX_AGE>",
			"--require-scheduled-checks", "--schedule-revision", newRevision, "--json",
		}) ||
		bytes.Contains(stdout.Bytes(), []byte(key)) {
		t.Fatalf("update omitted verification or echoed the key: %s (%v)", &stdout, err)
	}
}
