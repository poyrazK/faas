package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillCLIScheduleSetup(t *testing.T) {
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const replacement = "62ad476e-d73e-4bb7-955a-78ebe8061122"
	const privateValue = "private-fixture-value"
	const path = "/v1/orgs/acme/postgres/databases/" + databaseID + "/restore-drill-runs"
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	point := at.Add(-time.Minute)
	type receipt struct {
		Status           string                                `json:"status"`
		Code             string                                `json:"code"`
		LastStep         string                                `json:"last_completed_step"`
		ScheduleRevision string                                `json:"schedule_revision"`
		RequestID        string                                `json:"request_id"`
		RunID            string                                `json:"run_id"`
		Evidence         *api.ManagedPostgresRestoreDrillCheck `json:"evidence"`
		InspectArgs      []string                              `json:"inspect_command_args"`
		ResumeArgs       []string                              `json:"resume_command_args"`
		CheckArgs        []string                              `json:"check_command_args"`
	}

	for _, tc := range []struct {
		name                       string
		code, status, step         string
		create, start, poll, check bool
		resume                     bool
	}{
		{name: "verified", code: "restore_drill_setup_verified", status: "passed", step: "check_strict_evidence", create: true, start: true, poll: true, check: true},
		{name: "wait interrupted", code: "restore_drill_setup_wait_interrupted", status: "interrupted", step: "start_run", create: true, start: true, resume: true},
		{name: "lost run response", code: "test_run_response_lost", status: "interrupted", step: "create_schedule", create: true, start: true, resume: true},
		{name: "lost create response", code: "restore_drill_setup_create_unconfirmed", status: "needs_review", step: "plan", create: true},
		{name: "concurrent create", code: "restore_drill_schedule_already_configured", status: "blocked", step: "plan", create: true},
		{name: "cadence too slow", code: "restore_drill_cadence_exceeds_max_age", status: "blocked", step: "plan"},
		{name: "cleanup unconfirmed", code: "restore_drill_setup_cleanup_unconfirmed", status: "interrupted", step: "start_run", create: true, start: true, poll: true},
		{name: "revision changed", code: "restore_drill_schedule_revision_changed", status: "blocked", step: "wait_for_cleanup", create: true, start: true, poll: true, check: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			manifest := filepath.Join(dir, "reviewed checks.json")
			receiptPath := filepath.Join(dir, "schedule receipt.json")
			if err := os.WriteFile(manifest, []byte(`[{"name":"order_marker","kind":"row_exists","table":"public.orders","key_column":"id","key_value":"`+privateValue+`"}]`), 0600); err != nil {
				t.Fatal(err)
			}
			readDisk := func() receipt {
				t.Helper()
				data, err := os.ReadFile(receiptPath)
				var r receipt
				if err != nil || json.Unmarshal(data, &r) != nil || bytes.Contains(data, []byte(privateValue)) {
					t.Errorf("invalid saved receipt %s: %s (%v)", receiptPath, data, err)
				}
				info, err := os.Stat(receiptPath)
				if err != nil || info.Mode().Perm() != 0600 {
					t.Errorf("receipt is not private: %v (%v)", info, err)
				}
				return r
			}

			var mu sync.Mutex
			var events []string
			var admitted api.RunManagedPostgresRestoreDrillScheduleRequest
			completeRun := func() api.ManagedPostgresRestoreDrillRun {
				return api.ManagedPostgresRestoreDrillRun{
					RunID: admitted.RunID(databaseID), SourceDatabaseID: databaseID, ScheduleRevision: revision,
					Status: "passed", Step: "complete", CreatedAt: point, PointInTime: point,
					CheckedAt: &at, CleanedAt: &at, ExpiresAt: at.Add(time.Hour),
					CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{
						{Name: "order_marker", Status: "passed", Code: "restore_drill_row_check_passed"},
					},
				}
			}
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				write := func(value any) { _ = json.NewEncoder(w).Encode(value) }
				switch {
				case req.Method == http.MethodGet && req.URL.Path == path+"/schedule":
					events = append(events, "status")
					write(api.ManagedPostgresRestoreDrillSchedule{SourceDatabaseID: databaseID, Status: "disabled",
						Code: "restore_drill_schedule_disabled", NextAction: "set_schedule", Billing: "standard_branch_usage"})
				case req.Method == http.MethodGet && req.URL.Path == path+"/plan":
					events = append(events, "plan")
					write(api.ManagedPostgresRestoreDrillPlan{
						SourceDatabaseID: databaseID, Status: "ready", Code: "restore_drill_ready", NextAction: "start_restore_drill",
						EvaluatedAt: at, PointInTime: &point, CopyTTLSeconds: 7200, Billing: "standard_branch_usage",
						BranchCapacity: &api.ManagedPostgresRestoreDrillBranchCapacity{Limit: 1, Available: 1},
						CommandArgs:    []string{"gregale", "postgres", "restore-drill-run", databaseID},
					})
				case req.Method == http.MethodPut && req.URL.Path == path+"/schedule":
					events = append(events, "create")
					var set api.SetManagedPostgresRestoreDrillScheduleRequest
					if err := json.NewDecoder(req.Body).Decode(&set); err != nil || !set.CreateOnly ||
						set.EverySeconds != 86400 || len(set.Checks) != 1 || set.Checks[0].KeyValue != privateValue {
						t.Errorf("schedule creation did not carry the reviewed checks and create-only guard: %v", err)
					}
					if saved := readDisk(); saved.Status != "needs_review" || saved.ScheduleRevision != "" || len(saved.ResumeArgs) != 0 {
						t.Errorf("creation checkpoint claimed a revision: %+v", saved)
					}
					switch tc.name {
					case "lost create response":
						api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, "test_create_response_lost", "Lost response", "Creation might have committed."))
					case "concurrent create":
						api.WriteProblem(w, api.NewProblem(http.StatusConflict, "restore_drill_schedule_already_configured", "Conflict", "A schedule already exists."))
					default:
						write(api.ManagedPostgresRestoreDrillSchedule{SourceDatabaseID: databaseID, Enabled: true, Status: "scheduled",
							Code: "restore_drill_schedule_active", NextAction: "wait_for_schedule", Billing: "standard_branch_usage",
							EverySeconds: 86400, NextDueAt: &at, ScheduleRevision: revision, CheckNames: []string{"order_marker"}})
					}
				case req.Method == http.MethodPost && req.URL.Path == path+"/schedule/run-now":
					events = append(events, "start")
					var run api.RunManagedPostgresRestoreDrillScheduleRequest
					if err := json.NewDecoder(req.Body).Decode(&run); err != nil || run.Validate() != nil || run.ScheduleRevision != revision {
						t.Errorf("run was not pinned to the created revision: %+v (%v)", run, err)
					}
					if saved := readDisk(); saved.ScheduleRevision != revision || saved.RequestID != run.RequestID ||
						saved.RunID != run.RunID(databaseID) || len(saved.ResumeArgs) == 0 {
						t.Errorf("run identity was not saved before admission: %+v", saved)
					}
					first := admitted.RequestID == ""
					if first {
						admitted = run
					} else if admitted != run {
						t.Errorf("resume changed the admitted run request: first %+v, resumed %+v", admitted, run)
					}
					if first && tc.name == "lost run response" {
						api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, "test_run_response_lost", "Lost response", "The scheduled drill was admitted."))
						return
					}
					result := completeRun()
					result.Status, result.Step, result.CheckedAt, result.CleanedAt = "running", "restore", nil, nil
					result.CheckResults[0].Status, result.CheckResults[0].Code = "pending", "restore_drill_row_check_pending"
					write(result)
				case req.Method == http.MethodGet && req.URL.Path == path+"/"+admitted.RunID(databaseID):
					events = append(events, "poll")
					run := completeRun()
					if tc.name == "cleanup unconfirmed" {
						run.CleanedAt = nil
					}
					write(run)
				case req.Method == http.MethodGet && req.URL.Path == path+"/check":
					events = append(events, "check")
					if q := req.URL.Query(); q.Get("require_scheduled_checks") != "true" || q.Get("max_age") != "48h0m0s" {
						t.Errorf("setup did not check strict freshness: %s", req.URL)
					}
					run := completeRun()
					if tc.name == "revision changed" {
						run.ScheduleRevision = replacement
					}
					write(api.ManagedPostgresRestoreDrillCheck{
						SourceDatabaseID: databaseID, Status: "passed", Passed: true, Code: "restore_drill_fresh",
						EvaluatedAt: at, MaxAgeSeconds: (48 * time.Hour).Seconds(), RequireScheduledChecks: true,
						ScheduleRevision: run.ScheduleRevision, LatestAttempt: &run,
					})
				default:
					t.Errorf("unexpected request: %s %s", req.Method, req.URL)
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
			runCLI := func(args []string, wantExit int) receipt {
				t.Helper()
				stdout.Reset()
				if code := main.Run(args); code != wantExit {
					t.Fatalf("want exit %d, got %d: %s", wantExit, code, &stdout)
				}
				var r receipt
				if err := json.Unmarshal(stdout.Bytes(), &r); err != nil || bytes.Contains(stdout.Bytes(), []byte(privateValue)) {
					t.Fatalf("invalid or unsanitized setup receipt: %s (%v)", &stdout, err)
				}
				return r
			}
			age := "48h"
			if tc.name == "cadence too slow" {
				age = "12h"
			}
			args := []string{"--org", "acme", "postgres", "drill", "schedule", "setup", databaseID,
				"--every", "24h", "--max-age", age, "--checks", manifest, "--receipt-out", receiptPath, "--json"}
			if tc.name == "wait interrupted" {
				args = append(args, "--timeout", "1ns", "--poll-interval", "1h")
			} else {
				args = append(args, "--poll-interval", "1ms")
			}
			exit := 1
			if tc.status == "passed" {
				exit = 0
			}
			got := runCLI(args, exit)
			if got.Status != tc.status || got.Code != tc.code || got.LastStep != tc.step {
				t.Fatalf("unexpected setup result: %+v", got)
			}
			if disk := readDisk(); !reflect.DeepEqual(disk, got) {
				t.Fatalf("saved and emitted receipt differ: disk %+v; output %+v", disk, got)
			}
			if tc.start && (got.ScheduleRevision != revision || got.RunID == "" || got.RequestID == "") {
				t.Fatalf("receipt omitted the run identity: %+v", got)
			}
			if tc.name == "lost create response" && (got.ScheduleRevision != "" || len(got.ResumeArgs) != 0 || !slices.Contains(got.InspectArgs, "status")) {
				t.Fatalf("unknown creation offered to resume a run: %+v", got)
			}
			if tc.status == "passed" {
				pin := slices.Index(got.CheckArgs, "--schedule-revision")
				if got.Evidence == nil || !got.Evidence.Passed || !slices.Contains(got.CheckArgs, "--require-scheduled-checks") ||
					pin < 0 || !slices.Equal(got.CheckArgs[pin:], []string{"--schedule-revision", revision, "--json"}) {
					t.Fatalf("successful receipt omitted revision-pinned evidence: %+v", got)
				}
			}
			wantEvents := []string{"status", "plan"}
			for i, step := range []string{"create", "start", "poll", "check"} {
				if [...]bool{tc.create, tc.start, tc.poll, tc.check}[i] {
					wantEvents = append(wantEvents, step)
				}
			}
			if tc.resume {
				if len(got.ResumeArgs) == 0 {
					t.Fatalf("interrupted result omitted resume command: %+v", got)
				}
				resumed := runCLI(append(slices.Clone(got.ResumeArgs[1:]), "--poll-interval", "1ms"), 0)
				if resumed.RunID != got.RunID || resumed.RequestID != got.RequestID || resumed.LastStep != "check_strict_evidence" {
					t.Fatalf("resume did not verify the original run: %+v", resumed)
				}
				wantEvents = append(wantEvents, "start", "poll", "check")
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(events, wantEvents) {
				t.Fatalf("request sequence %v, want %v", events, wantEvents)
			}
		})
	}
}
