package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillCLICheckVerificationReceipt(t *testing.T) {
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const otherDatabase = "49121775-3a37-445a-9558-63484f0c9852"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const changedRevision = "62ad476e-d73e-4bb7-955a-78ebe8061122"
	const laterRunID = "24a9fb36-5a01-486d-b559-71bf7da9d697"
	const path = "/v1/orgs/acme/postgres/databases/" + databaseID + "/restore-drill-runs/check"
	const invalid = "restore_drill_verification_receipt_invalid"
	const mismatch = "restore_drill_verification_receipt_target_mismatch"
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	run := api.ManagedPostgresRestoreDrillRun{
		SourceDatabaseID: databaseID, RunID: "e5c950ab-eb61-4a49-8ea9-2c5b35aa4f61", ScheduleRevision: revision,
		Status: "passed", Step: "complete", CreatedAt: at, CheckedAt: &at, CleanedAt: &at,
		CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "marker", Status: "passed"}},
	}
	evidence := api.ManagedPostgresRestoreDrillCheck{
		SourceDatabaseID: databaseID, ScheduleRevision: revision, LatestAttempt: &run,
		Passed: true, Status: "passed", Code: "restore_drill_fresh", RequireScheduledChecks: true,
		EvaluatedAt: at, MaxAgeSeconds: (48 * time.Hour).Seconds(),
	}.WithExpectedScheduleRevision(revision)

	tests := []struct {
		name, org, database, code string
		flags                     []string
		changeReceipt             func(map[string]any)
		duplicateVersion          bool
		liveStatus, liveRevision  string
	}{
		{name: "pass using newer evidence", code: "restore_drill_fresh", liveStatus: "passed", liveRevision: revision},
		{name: "live revision changed", code: "restore_drill_schedule_revision_changed", liveStatus: "passed", liveRevision: changedRevision},
		{name: "live proof is stale", code: "restore_drill_evidence_stale", liveStatus: "stale", liveRevision: revision},
		{name: "wrong organization", org: "other", database: "orders", code: mismatch},
		{name: "wrong database", database: otherDatabase, code: mismatch},
		{name: "conflicting revision", flags: []string{"--schedule-revision", changedRevision}, code: "invalid_request"},
		{name: "strict checks disabled", flags: []string{"--require-scheduled-checks=false"}, code: "invalid_request"},
		{name: "ambiguous receipt", duplicateVersion: true, code: invalid},
		{name: "interrupted receipt", code: invalid, changeReceipt: func(r map[string]any) {
			r["status"], r["passed"] = "interrupted", false
		}},
		{name: "receipt with unconfirmed cleanup", code: invalid, changeReceipt: func(r map[string]any) {
			incomplete := run
			incomplete.CleanedAt = nil
			r["run"] = incomplete
		}},
		{name: "receipt with inconsistent revision", code: invalid, changeReceipt: func(r map[string]any) {
			inconsistent := evidence
			inconsistent.ExpectedScheduleRevision = changedRevision
			r["evidence"] = inconsistent
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				requests.Add(1)
				if tc.liveStatus == "" || req.Method != http.MethodGet || req.URL.Path != path {
					t.Errorf("unexpected request %s %s", req.Method, req.URL)
					http.NotFound(w, req)
					return
				}
				if q := req.URL.Query(); q.Get("require_scheduled_checks") != "true" || q.Get("max_age") != "12h0m0s" {
					t.Errorf("expected an independent strict 12h check, got %s", req.URL)
				}
				laterRun := run
				laterRun.RunID, laterRun.ScheduleRevision = laterRunID, tc.liveRevision
				live := api.ManagedPostgresRestoreDrillCheck{
					SourceDatabaseID: databaseID, ScheduleRevision: tc.liveRevision, LatestAttempt: &laterRun,
					Status: tc.liveStatus, Passed: tc.liveStatus == "passed", Code: "restore_drill_fresh",
					RequireScheduledChecks: true, EvaluatedAt: at.Add(time.Hour), MaxAgeSeconds: (12 * time.Hour).Seconds(),
				}
				if !live.Passed {
					live.Code = "restore_drill_evidence_stale"
				}
				_ = json.NewEncoder(w).Encode(live)
			}))
			defer backend.Close()
			t.Setenv("FAAS_API", backend.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")

			receipt := map[string]any{
				"schema_version": 1, "source_database_id": databaseID, "organization": "acme",
				"schedule_revision": revision, "status": "passed", "passed": true, "run_id": run.RunID,
				"run": run, "evidence": evidence,
				"check_command_args": []string{"gregale", "postgres", "drill", "schedule", "run-now", otherDatabase},
			}
			if tc.changeReceipt != nil {
				tc.changeReceipt(receipt)
			}
			data, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			if tc.duplicateVersion {
				data = append([]byte(`{"schema_version":2,`), data[1:]...)
			}
			receiptPath := filepath.Join(t.TempDir(), "verification receipt.json")
			if err := os.WriteFile(receiptPath, data, 0600); err != nil {
				t.Fatal(err)
			}

			var stdout bytes.Buffer
			previous := *main.OsStdout
			*main.OsStdout = &stdout
			t.Cleanup(func() { *main.OsStdout = previous })
			stderr, restoreStderr := main.CaptureStderr(t)
			org, database := tc.org, tc.database
			if org == "" {
				org = "acme"
			}
			if database == "" {
				database = databaseID
			}
			args := []string{"--org", org, "postgres", "drill", "check", database,
				"--verification-receipt", receiptPath, "--max-age", "12h", "--json"}
			exit := main.Run(append(args, tc.flags...))
			restoreStderr()

			if tc.liveStatus == "" {
				var problem api.Problem
				if err := json.Unmarshal([]byte(stderr.String()), &problem); err != nil || problem.Code != tc.code ||
					exit != 1 || requests.Load() != 0 || stdout.Len() != 0 {
					t.Fatalf("expected local %s problem, got exit %d, %d requests, stdout %q, stderr %q (%v)",
						tc.code, exit, requests.Load(), stdout.String(), stderr.String(), err)
				}
				return
			}
			var verdict api.ManagedPostgresRestoreDrillPinnedCheck
			passed := tc.code == "restore_drill_fresh"
			if err := json.Unmarshal(stdout.Bytes(), &verdict); err != nil || verdict.Code != tc.code ||
				verdict.Passed != passed || (exit == 0) != passed || requests.Load() != 1 ||
				verdict.ExpectedScheduleRevision != revision || verdict.ObservedScheduleRevision == nil ||
				*verdict.ObservedScheduleRevision != tc.liveRevision || verdict.MaxAgeSeconds != (12*time.Hour).Seconds() ||
				(passed && (verdict.LatestAttempt == nil || verdict.LatestAttempt.RunID != laterRunID)) {
				t.Fatalf("unexpected live verdict (exit %d), stdout %q, stderr %q (%v)", exit, stdout.String(), stderr.String(), err)
			}
		})
	}
}
