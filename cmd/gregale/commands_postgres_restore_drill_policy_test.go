package main_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillCLICheckPolicy(t *testing.T) {
	const org = "acme"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const drifted = "62ad476e-d73e-4bb7-955a-78ebe8061122"
	const runID = "e5c950ab-eb61-4a49-8ea9-2c5b35aa4f61"
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	ids := make([]string, 6)
	for i := range ids {
		ids[i] = fmt.Sprintf("00000000-0000-4000-8000-%012d", i+1)
	}
	ages := []time.Duration{24 * time.Hour, 72 * time.Hour, 48 * time.Hour, 24 * time.Hour, 24 * time.Hour, 24 * time.Hour}
	wantCodes := []string{"restore_drill_fresh", "restore_drill_evidence_stale", "restore_drill_schedule_revision_changed",
		"restore_drill_verification_receipt_invalid", "restore_drill_verification_receipt_target_mismatch", "fixture_forbidden"}

	scenarios := []struct {
		name               string
		count, exit        int
		expiresMidCheck    bool
		confirmationChange string
		changePolicy       func(map[string]any, []map[string]any)
		flags              []string
	}{
		{name: "all pass", count: 2},
		{name: "single database passes", count: 1},
		{name: "evidence expires during another database check", count: 2, exit: 1, expiresMidCheck: true},
		{name: "reviewed revision changed during checks", count: 2, exit: 1, confirmationChange: "revision"},
		{name: "latest passing run changed during checks", count: 2, exit: 1, confirmationChange: "run"},
		{name: "mixed verdicts in policy order", count: len(ids), exit: 1},
		{name: "empty policy", exit: 1, changePolicy: func(p map[string]any, _ []map[string]any) {
			p["databases"] = []any{}
		}},
		{name: "duplicate database", exit: 1, changePolicy: func(p map[string]any, targets []map[string]any) {
			p["databases"] = []any{targets[0], targets[0]}
		}},
		{name: "invalid freshness limit", exit: 1, changePolicy: func(_ map[string]any, targets []map[string]any) {
			targets[0]["max_age"] = "0h"
		}},
		{name: "unknown policy field", exit: 1, changePolicy: func(p map[string]any, _ []map[string]any) {
			p["verify_everything"] = true
		}},
		{name: "single database age override", exit: 1, flags: []string{"--max-age", "24h"}},
		{name: "single database positional", exit: 1, flags: []string{ids[0]}},
	}
	for _, tc := range scenarios {
		t.Run(tc.name, func(t *testing.T) {
			limits := slices.Clone(ages)
			firstDeadline := make(chan time.Time, 1)
			if tc.expiresMidCheck {
				limits[0] = time.Second
			}
			orgPath := "/v1/orgs/" + org + "/postgres/databases/"
			var mu sync.Mutex
			var firstCheckedAt time.Time
			reads := make(map[string]int)
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				ref, ok := strings.CutPrefix(req.URL.Path, orgPath)
				id, suffix := strings.CutSuffix(ref, "/restore-drill-runs/check")
				i := slices.Index(ids, id)
				if req.Method != http.MethodGet || !ok || !suffix || i < 0 || i >= tc.count || i == 3 || i == 4 {
					t.Errorf("unexpected policy request %s %s", req.Method, req.URL)
					http.NotFound(w, req)
					return
				}
				mu.Lock()
				reads[id]++
				readNumber := reads[id]
				if tc.expiresMidCheck && i == 0 && readNumber == 1 {
					firstCheckedAt = time.Now().UTC().Add(-900 * time.Millisecond)
				}
				checkedFirst := firstCheckedAt
				mu.Unlock()
				q := req.URL.Query()
				if q.Get("max_age") != limits[i].String() || q.Get("require_scheduled_checks") != "true" {
					t.Errorf("did not use %s policy limit and strict checks: %s", limits[i], req.URL)
				}
				if i == 5 {
					api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "fixture_forbidden", "Forbidden", "Private fixture detail."))
					return
				}
				check := api.ManagedPostgresRestoreDrillCheck{
					SourceDatabaseID: id, ScheduleRevision: revision, RequireScheduledChecks: true,
					EvaluatedAt: at, MaxAgeSeconds: limits[i].Seconds(), Status: "passed", Code: "restore_drill_fresh", Passed: true,
				}
				age := 3600.0
				checkedAt := at
				if tc.expiresMidCheck {
					if i == 0 {
						checkedAt, check.EvaluatedAt = checkedFirst, time.Now().UTC()
						age = check.EvaluatedAt.Sub(checkedAt).Seconds()
						if readNumber == 1 {
							firstDeadline <- checkedAt.Add(limits[i])
						} else {
							check.Passed, check.Status, check.Code = false, "stale", wantCodes[1]
						}
					} else if readNumber == 1 {
						select {
						case deadline := <-firstDeadline:
							time.Sleep(time.Until(deadline) + 100*time.Millisecond)
						case <-req.Context().Done():
							return
						}
					}
				} else if tc.count == len(ids) && i == 1 {
					check.Passed, check.Status, check.Code = false, "stale", wantCodes[i]
					age = limits[i].Seconds() + 1
				}
				latestRunID := runID
				if i == 2 || i == 0 && readNumber == 2 && tc.confirmationChange == "revision" {
					check.ScheduleRevision = drifted
				}
				if i == 0 && readNumber == 2 && tc.confirmationChange == "run" {
					latestRunID = "86ae7d13-fb97-4843-8205-d87bf8fb781d"
				}
				check.CheckAgeSeconds = &age
				check.LatestAttempt = &api.ManagedPostgresRestoreDrillRun{
					SourceDatabaseID: id, RunID: latestRunID, ScheduleRevision: check.ScheduleRevision, Status: "passed", Step: "complete",
					CheckedAt: &checkedAt, CleanedAt: &checkedAt, CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "marker", Status: "passed"}},
				}
				_ = json.NewEncoder(w).Encode(check)
			}))
			defer backend.Close()
			t.Setenv("FAAS_API", backend.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")

			directory := t.TempDir()
			targets := make([]map[string]any, max(1, tc.count))
			for i := range targets {
				file := fmt.Sprintf("receipt %d.json", i)
				targets[i] = map[string]any{"database_id": ids[i], "verification_receipt": file, "max_age": limits[i].String()}
				if i == 3 {
					continue
				}
				receiptOrg := org
				if i == 4 {
					receiptOrg = "other"
				}
				run := api.ManagedPostgresRestoreDrillRun{
					SourceDatabaseID: ids[i], RunID: runID, ScheduleRevision: revision, Status: "passed", Step: "complete",
					CheckedAt: &at, CleanedAt: &at, CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "marker", Status: "passed"}},
				}
				evidence := api.ManagedPostgresRestoreDrillCheck{
					SourceDatabaseID: ids[i], ScheduleRevision: revision, RequireScheduledChecks: true,
					LatestAttempt: &run, Status: "passed", Passed: true,
				}.WithExpectedScheduleRevision(revision)
				writeRestoreDrillPolicyFixture(t, filepath.Join(directory, file), map[string]any{
					"schema_version": 1, "organization": receiptOrg, "source_database_id": ids[i], "schedule_revision": revision,
					"passed": true, "status": "passed", "run": run, "run_id": run.RunID, "evidence": evidence,
				})
			}
			policy := map[string]any{"schema_version": 1, "databases": targets}
			if tc.changePolicy != nil {
				tc.changePolicy(policy, targets)
			}
			policyPath := filepath.Join(directory, "recovery policy.json")
			writeRestoreDrillPolicyFixture(t, policyPath, policy)

			var stdout bytes.Buffer
			previous := *main.OsStdout
			*main.OsStdout = &stdout
			t.Cleanup(func() { *main.OsStdout = previous })
			stderr, restore := main.CaptureStderr(t)
			args := []string{"--org", org, "postgres", "drill", "check", "--policy", policyPath, "--json"}
			exit := main.Run(append(args, tc.flags...))
			restore()
			if exit != tc.exit {
				t.Fatalf("policy exit %d, want %d: %s %s", exit, tc.exit, &stdout, stderr)
			}
			mu.Lock()
			defer mu.Unlock()
			if tc.count == 0 {
				var problem api.Problem
				if json.Unmarshal([]byte(stderr.String()), &problem) != nil || problem.Code != "restore_drill_policy_invalid" ||
					len(reads) != 0 || stdout.Len() != 0 {
					t.Fatalf("invalid policy made requests or lacked typed error: %v %s %s", reads, &stdout, stderr)
				}
				return
			}

			var report struct {
				SchemaVersion int    `json:"schema_version"`
				Organization  string `json:"organization"`
				Code          string `json:"code"`
				Passed        bool   `json:"passed"`
				Databases     []struct {
					DatabaseID    string   `json:"database_id"`
					Code          string   `json:"code"`
					MaxAgeSeconds float64  `json:"max_age_seconds"`
					CheckAge      float64  `json:"check_age_seconds"`
					Expected      string   `json:"expected_schedule_revision"`
					Observed      *string  `json:"observed_schedule_revision"`
					FollowUp      []string `json:"follow_up_command_args"`
				} `json:"databases"`
			}
			wantCode := "restore_drill_policy_passed"
			if exit != 0 {
				wantCode = "restore_drill_policy_blocked"
			}
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || report.SchemaVersion != 1 || report.Organization != org ||
				report.Code != wantCode || report.Passed != (exit == 0) || len(report.Databases) != tc.count || stderr.String() != "" {
				t.Fatalf("unexpected policy report: %s %s (%v)", &stdout, stderr, err)
			}
			for i, result := range report.Databases {
				code := "restore_drill_fresh"
				if tc.count == len(ids) {
					code = wantCodes[i]
				}
				if i == 0 {
					switch {
					case tc.expiresMidCheck:
						code = "restore_drill_evidence_stale"
						if result.CheckAge <= result.MaxAgeSeconds {
							t.Errorf("expired verdict omitted its final age: %+v", result)
						}
					case tc.confirmationChange == "revision":
						code = "restore_drill_schedule_revision_changed"
					case tc.confirmationChange == "run":
						code = "restore_drill_policy_evidence_changed"
					}
				}
				if result.DatabaseID != ids[i] || result.Code != code || result.MaxAgeSeconds != limits[i].Seconds() {
					t.Errorf("database %d has unexpected verdict: %+v", i, result)
				}
				wantReads := 1
				if i == 3 || i == 4 {
					wantReads = 0
				} else if tc.count == 2 {
					wantReads = 2
				}
				if reads[ids[i]] != wantReads {
					t.Errorf("%s received %d reads, want %d", ids[i], reads[ids[i]], wantReads)
				}
				if (i == 2 || i == 0 && tc.confirmationChange == "revision") &&
					(result.Expected != revision || result.Observed == nil || *result.Observed != drifted) {
					t.Errorf("schedule drift omitted revision identities: %+v", result)
				}
				if code != "restore_drill_fresh" && !slices.Equal(result.FollowUp, []string{"gregale", "--org", org, "postgres", "recovery", "status", ids[i], "--json"}) {
					t.Errorf("missing read-only follow-up: %+v", result)
				}
			}
		})
	}
}

func writeRestoreDrillPolicyFixture(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
