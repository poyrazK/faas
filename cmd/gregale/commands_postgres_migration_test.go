package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

func TestPostgresMigrationStatus(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	dir := t.TempDir()
	path := filepath.Join(dir, "report.json")
	report := fmt.Sprintf(`{"schema_version":2,"run_id":"12345.2","base_sha":%q,"head_sha":%q,"status":"failed",
		"failed_step":"base_smoke","failed_log":"base-smoke.log","runtime_checks":{
		"base":{"status":"failed","log":"base-smoke.log"},"candidate":{"status":"passed","log":"candidate-smoke.log"}},"schema_diff":[]}`, base, head)
	if err := os.WriteFile(path, []byte(report), 0o600); err != nil {
		t.Fatal(err)
	}
	stub := `#!/bin/sh
set -eu
[ "$1 $2 $3 $4 $5 $6 $8" = 'run download 12345 --name postgres-rehearsal-12345-2 --dir --repo=acme/orders' ]
[ "$GH_PROMPT_DISABLED" = 1 ]
/bin/cp "$REHEARSAL_TEST_REPORT" "$7/report.json"
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("REHEARSAL_TEST_REPORT", path)
	var out bytes.Buffer
	oldOut := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = oldOut })
	for _, source := range [][]string{{"--report", path}, {"--repo", "acme/orders"}} {
		out.Reset()
		args := append([]string{"postgres", "migration", "status", "12345.2", "--base-sha", base, "--head-sha", head, "--json"}, source...)
		if exit := run(args); exit != 0 {
			t.Fatalf("status failed for %s: %d %s", source[0], exit, out.String())
		}
		var got postgresrehearsal.Report
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.FailedStep != "base_smoke" || got.RuntimeChecks.Candidate.Status != "passed" {
			t.Fatalf("unexpected status: %s (%v)", out.String(), err)
		}
	}
}

func TestManagedPostgresMigrationCommands(t *testing.T) {
	runID := "baa2b114-8a85-4dbd-89d5-01ce8a6d4de5"
	request := api.PostgresMigrationRehearsalRequest{AttemptID: runID, BaseSHA: strings.Repeat("a", 40), HeadSHA: strings.Repeat("b", 40)}
	const collection = "/v1/apps/orders/postgres/rehearsals"
	var writes, reads atomic.Int32
	var queued atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == collection:
			writes.Add(1)
			var got api.PostgresMigrationRehearsalRequest
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.AttemptID != runID {
				t.Errorf("unexpected plan identity: %v", err)
			}
		case r.Method == http.MethodGet && r.URL.Path == collection+"/"+runID:
			reads.Add(1)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		result := api.PostgresMigrationRehearsal{RunID: runID, Status: "passed", Step: "complete", BaseSHA: request.BaseSHA, HeadSHA: request.HeadSHA}
		if queued.Load() {
			result.Status, result.Step = "queued", "queued"
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	path := filepath.Join(t.TempDir(), "plan.json")
	plan, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, plan, 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
	for _, args := range [][]string{
		{"postgres", "migration", "run", "--app", "orders", "--plan", path, "--wait", "--json"},
		{"postgres", "migration", "status", runID, "--app", "orders", "--base-sha", request.BaseSHA, "--head-sha", request.HeadSHA, "--json"},
	} {
		out.Reset()
		if exit := run(args); exit != 0 {
			t.Fatalf("%s exit %d: %s", args[2], exit, &out)
		}
		var got api.PostgresMigrationRehearsal
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.RunID != runID || got.Status != "passed" {
			t.Fatalf("%s unexpected receipt %s: %v", args[2], &out, err)
		}
	}
	if writes.Load() != 1 || reads.Load() != 1 {
		t.Fatalf("managed commands sent %d writes and %d reads", writes.Load(), reads.Load())
	}
	queued.Store(true)
	stderr.Reset()
	if exit := run([]string{"postgres", "migration", "run", "--app", "orders", "--plan", path, "--wait", "--wait-timeout", "1ms"}); exit != 1 ||
		!strings.Contains(stderr.String(), "Stopped waiting") || !strings.Contains(stderr.String(), "migration status "+runID) ||
		writes.Load() != 2 || reads.Load() != 1 {
		t.Fatalf("wait timeout did not preserve the queued receipt. Exit %d, writes %d, reads %d: %s", exit, writes.Load(), reads.Load(), &stderr)
	}
}

func TestPostgresMigrationPullRequestStatus(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	risk := api.PostgresMigrationLockRisk{
		Code: api.PostgresMigrationIndexBuildBlocksWrites, Path: "apps/orders/migrations/002.sql", Line: 2, Table: "orders",
		NextAction: api.PostgresMigrationLockRiskAction(api.PostgresMigrationIndexBuildBlocksWrites),
	}
	probe := api.PostgresMigrationLockProbe{Outcome: api.PostgresMigrationContentionObserved,
		Path: risk.Path, Line: risk.Line, Schema: "public", Table: "orders",
		LockBudgetMS: api.PostgresMigrationLockBudgetMS, NextAction: risk.NextAction}
	traffic := api.PostgresMigrationTraffic{Outcome: api.PostgresMigrationTrafficMeasured, Path: risk.Path,
		LockBudgetMS: api.PostgresMigrationTrafficLockBudgetMS,
		Baseline:     &api.PostgresMigrationTrafficPhase{Write: &api.PostgresMigrationTrafficSample{Status: "completed", DurationMS: 2}},
		During: &api.PostgresMigrationTrafficPhase{Write: &api.PostgresMigrationTrafficSample{
			Status: "lock_timeout", DurationMS: 502, LockWaitObserved: true, BlockedByMigration: true,
		}},
	}
	setup := &api.PostgresMigrationTrafficSetup{Status: api.PostgresMigrationTrafficSetupEnabled, Code: "traffic_workload_enabled",
		Path: "apps/orders/.gregale/postgres-migration-traffic.json", Revision: "base",
		NextAction: api.PostgresMigrationTrafficSetupAction(api.PostgresMigrationTrafficSetupEnabled, "traffic_workload_enabled"),
		Measurement: &api.PostgresMigrationTrafficMeasurement{Status: api.PostgresMigrationTrafficMeasured, Code: "traffic_measurement_recorded",
			NextAction: api.PostgresMigrationTrafficMeasurementAction(api.PostgresMigrationTrafficMeasured, "traffic_measurement_recorded")},
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/orders/postgres/rehearsals/pull-requests/42" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(api.PostgresMigrationPullRequest{
			App: "orders", PR: 42, BaseSHA: base, HeadSHA: head, Status: "passed",
			LockRisks: &[]api.PostgresMigrationLockRisk{risk}, LockRisksTruncated: true, LockProbe: &probe, Traffic: &traffic,
			TrafficSetup: setup,
		})
	}))
	defer backend.Close()
	t.Setenv("FAAS_API", backend.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var out bytes.Buffer
	oldOut := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = oldOut })
	args := []string{"--json", "postgres", "migration", "status", "--app", "orders", "--pr", "42"}
	if exit := run(args); exit != 0 {
		t.Fatalf("PR status exit %d: %s", exit, &out)
	}
	var got api.PostgresMigrationPullRequest
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Status != "passed" || got.Run != nil || got.BaseSHA != base ||
		got.LockRisks == nil || len(*got.LockRisks) != 1 || (*got.LockRisks)[0] != risk || !got.LockRisksTruncated ||
		got.LockProbe == nil || *got.LockProbe != probe {
		t.Fatalf("unexpected PR status %s: %v", &out, err)
	}
	if got.Traffic == nil || got.Traffic.Path != traffic.Path || got.Traffic.During == nil ||
		got.Traffic.During.Write == nil || *got.Traffic.During.Write != *traffic.During.Write {
		t.Fatalf("unexpected traffic result: %+v", got.Traffic)
	}
	if got.TrafficSetup == nil || got.TrafficSetup.Status != setup.Status || got.TrafficSetup.Path != setup.Path ||
		got.TrafficSetup.Measurement == nil || *got.TrafficSetup.Measurement != *setup.Measurement {
		t.Fatalf("unexpected traffic setup: %+v", got.TrafficSetup)
	}
	if exit := run(append(args, "--base-sha", strings.Repeat("d", 40), "--head-sha", head)); exit == 0 {
		t.Fatal("mismatched commit pair succeeded")
	}
	out.Reset()
	if exit := run(args[1:]); exit != 0 || !strings.Contains(out.String(), `"apps/orders/migrations/002.sql" line 2`) ||
		!strings.Contains(out.String(), risk.NextAction) || !strings.Contains(out.String(), "Additional advisory findings were omitted") ||
		!strings.Contains(out.String(), "Synthetic writer lock probe: contention_observed") ||
		!strings.Contains(out.String(), `"public"."orders" · 1000 ms lock budget`) ||
		!strings.Contains(out.String(), "Traffic setup: enabled") || !strings.Contains(out.String(), "Traffic measurement: measured") ||
		!strings.Contains(out.String(), "During write: lock_timeout (502 ms), blocked by migration") {
		t.Fatalf("unexpected terminal status (exit %d): %s", exit, &out)
	}
}

func TestPostgresMigrationPullRequestRequirePass(t *testing.T) {
	base, head, advanced := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	smoke := &api.PostgresMigrationSmoke{Status: "passed"}
	passedRun := api.PostgresMigrationRehearsal{
		RunID: "3226f622-5923-4b47-b5f6-b1a645274070", BaseSHA: base, HeadSHA: head,
		Status: "passed", Step: "complete", BaseSmoke: smoke, HeadSmoke: smoke,
	}
	advancedRun := passedRun
	advancedRun.BaseSHA = advanced
	incompleteRun := passedRun
	incompleteRun.HeadSmoke = nil
	for _, tc := range []struct {
		name, liveBase, liveHead, status, code, wantStatus, wantCode string
		evidence                                                     *api.PostgresMigrationRehearsal
		wantExit                                                     int
	}{
		{"passing evidence", base, head, "passed", "", "passed", "rehearsal_passed", &passedRun, 0},
		{"failed smoke", base, head, "failed", "runtime_incompatible", "failed", "runtime_incompatible", nil, 1},
		{"pending", base, head, "queued", "", "pending", "rehearsal_pending", nil, 1},
		{"capacity block", base, head, "blocked", "database_quota_exceeded", "blocked", "database_quota_exceeded", nil, 1},
		{"expired", base, head, "expired", "rehearsal_evidence_expired", "expired", "rehearsal_evidence_expired", nil, 1},
		{"base advanced", advanced, head, "stale", "commit_pair_changed", "stale", "commit_pair_changed", nil, 1},
		{"base advanced and passed", advanced, head, "passed", "", "stale", "commit_pair_changed", &advancedRun, 1},
		{"GitHub unavailable", "", "", "unverified", "github_unavailable", "unverified", "github_unavailable", nil, 1},
		{"passing status without run", base, head, "passed", "", "unverified", "rehearsal_evidence_missing", nil, 1},
		{"passing run without candidate smoke", base, head, "passed", "", "unverified", "rehearsal_evidence_invalid", &incompleteRun, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/orders/postgres/rehearsals/pull-requests/42" {
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_ = json.NewEncoder(w).Encode(api.PostgresMigrationPullRequest{
					App: "orders", PR: 42, BaseSHA: tc.liveBase, HeadSHA: tc.liveHead,
					Status: tc.status, Code: tc.code, Run: tc.evidence,
				})
			}))
			defer backend.Close()
			t.Setenv("FAAS_API", backend.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var out bytes.Buffer
			oldOut := osStdout
			osStdout = &out
			t.Cleanup(func() { osStdout = oldOut })
			if exit := run([]string{"--json", "postgres", "migration", "status", "--app", "orders", "--pr", "42",
				"--require-pass", "--base-sha", base, "--head-sha", head}); exit != tc.wantExit {
				t.Fatalf("exit=%d, want %d: %s", exit, tc.wantExit, &out)
			}
			var got postgresrehearsal.PullRequestReadinessResult
			if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Status != tc.status || got.Readiness.Passed != (tc.wantExit == 0) ||
				got.Readiness.Status != tc.wantStatus || got.Readiness.Code != tc.wantCode {
				t.Fatalf("unexpected verdict %s: %v", &out, err)
			}
		})
	}
}

func TestPostgresMigrationRequirePassRejectsInvalidInputs(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid gate requested %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer backend.Close()
	t.Setenv("FAAS_API", backend.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	for _, args := range [][]string{
		{"--app", "orders", "--pr", "42"},
		{"--app", "orders", "--pr", "42", "--base-sha", "aaaa", "--head-sha", strings.Repeat("b", 40)},
		{"--app", "orders", "--pr", "42", "--base-sha", strings.Repeat("0", 40), "--head-sha", strings.Repeat("b", 40)},
		{"123456.1", "--report", "report.json"},
	} {
		if exit := run(append([]string{"postgres", "migration", "status", "--require-pass"}, args...)); exit != 1 {
			t.Errorf("exit=%d with %v", exit, args)
		}
	}
}

func TestPostgresMigrationPullRequestRequireTrafficPass(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	smoke := &api.PostgresMigrationSmoke{Status: "passed"}
	view := api.PostgresMigrationPullRequest{
		App: "orders", PR: 42, BaseSHA: base, HeadSHA: head, Status: "passed",
		Run: &api.PostgresMigrationRehearsal{RunID: "3226f622-5923-4b47-b5f6-b1a645274070", BaseSHA: base, HeadSHA: head,
			Status: "passed", Step: "complete", BaseSmoke: smoke, HeadSmoke: smoke},
	}
	for _, tc := range []struct {
		name, flag, expectedBase, evidence, wantCode string
		exit                                         int
	}{
		{"pass", "--require-traffic-pass", base, api.PostgresMigrationTrafficBudgetPassed, api.PostgresMigrationTrafficBudgetPassed, 0},
		{"lock violation", "--require-traffic-pass", base, api.PostgresMigrationTrafficLockTimeout, api.PostgresMigrationTrafficLockTimeout, 1},
		{"partial samples", "--require-traffic-pass", base, api.PostgresMigrationTrafficSamplesIncomplete, api.PostgresMigrationTrafficSamplesIncomplete, 1},
		{"old server", "--require-traffic-pass", base, "", api.PostgresMigrationTrafficBudgetUnavailable, 1},
		{"old base", "--require-traffic-pass", strings.Repeat("c", 40), api.PostgresMigrationTrafficBudgetPassed, "commit_pair_changed", 1},
		{"smoke only", "--require-pass", base, api.PostgresMigrationTrafficLockTimeout, "rehearsal_passed", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := view
			if tc.evidence != "" {
				budget := api.DescribePostgresMigrationTrafficBudget(tc.evidence)
				result.TrafficBudget = &budget
			}
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(result)
			}))
			defer backend.Close()
			t.Setenv("FAAS_API", backend.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var out bytes.Buffer
			oldOut := osStdout
			osStdout = &out
			t.Cleanup(func() { osStdout = oldOut })
			exit := run([]string{"--json", "postgres", "migration", "status", "--app", "orders", "--pr", "42",
				tc.flag, "--base-sha", tc.expectedBase, "--head-sha", head, "--wait", "--timeout", "1s"})
			var got postgresrehearsal.PullRequestReadinessResult
			if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Status != "passed" ||
				exit != tc.exit || got.Readiness.Passed != (tc.exit == 0) || got.Readiness.Code != tc.wantCode {
				t.Fatalf("exit=%d JSON=%s error=%v", exit, &out, err)
			}
		})
	}
}

func TestPostgresMigrationWaitRejectsInvalidFlags(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid wait requested %s", r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer backend.Close()
	t.Setenv("FAAS_API", backend.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	pair := []string{"--app", "orders", "--pr", "42", "--base-sha", strings.Repeat("a", 40), "--head-sha", strings.Repeat("b", 40)}
	for _, args := range [][]string{
		{"--wait", "--app", "orders", "--pr", "42"},
		{"--wait", "--require-pass", "--report", "report.json", "123456.1"},
		append(append([]string{}, pair...), "--require-pass", "--timeout", "5m"),
		append(append([]string{}, pair...), "--require-pass", "--wait", "--timeout", "0"),
	} {
		if exit := run(append([]string{"postgres", "migration", "status"}, args...)); exit != 1 {
			t.Errorf("exit=%d with %v", exit, args)
		}
	}
}
