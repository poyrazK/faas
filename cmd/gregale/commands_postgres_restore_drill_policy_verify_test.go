package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillCLIPolicyVerify(t *testing.T) {
	t.Run("checkpoint", func(t *testing.T) { testPostgresRestoreDrillPolicyVerify(t, false) })
	t.Run("lost_runner", func(t *testing.T) { testPostgresRestoreDrillPolicyVerify(t, true) })
}

func TestPostgresRestoreDrillCLIPolicyPreflight(t *testing.T) {
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const drifted = "678d17e9-5c75-45b8-96bd-97f6d65028e5"
	const runID = "e5c950ab-eb61-4a49-8ea9-2c5b35aa4f61"
	const prefix = "/v1/orgs/acme/postgres/databases/"
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	ids := []string{
		"51942b2f-7d08-4d07-ac6e-b973fe20dfae", "49121775-3a37-445a-9558-63484f0c9852",
		"62ad476e-d73e-4bb7-955a-78ebe8061122", "8aa90e84-87bc-4f94-be15-d81a4cd9230d",
		"5e2e0fd9-a459-408d-a387-b41c6b11200b", "43ec4ae9-d914-43d5-a878-ab8f25014531",
	}
	work := t.TempDir()
	var inputs, planned []map[string]any
	for _, id := range ids {
		inputs = append(inputs, map[string]any{"database_id": id, "max_age": "24h", "verification_receipt": filepath.Join("proof", id+".json")})
		planned = append(planned, map[string]any{"database_id": id, "status": "ready", "schedule_revision": revision})
	}
	slices.Reverse(planned)
	planPath, policyPath := filepath.Join(work, "plan.json"), filepath.Join(work, "policy.json")
	saveInputs := func(databases, review []map[string]any) {
		policy := map[string]any{"schema_version": 1, "databases": databases}
		writeRestoreDrillPolicyFixture(t, policyPath, policy)
		writeRestoreDrillPolicyFixture(t, planPath, map[string]any{
			"schema_version": 1, "organization": "acme", "inventory_complete": true, "policy": policy, "databases": review,
		})
	}
	saveInputs(inputs, planned)
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path, ok := strings.CutPrefix(req.URL.Path, prefix)
		id, route, hasRoute := strings.Cut(path, "/restore-drill-runs")
		i := slices.Index(ids, id)
		if ok && hasRoute && i == 3 && req.Method == http.MethodGet {
			request := api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: runID, ScheduleRevision: revision}
			if route == "/"+request.RunID(id) {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "fixture_run_missing", "Run missing", "No run has that ID."))
				return
			}
		}
		if !ok || !hasRoute || i < 0 || req.Method != http.MethodGet || route != "/check" {
			t.Errorf("unexpected request in preflight: %s %s", req.Method, req.URL)
			http.NotFound(w, req)
			return
		}
		reads.Add(1)
		if i == 5 {
			api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "fixture_unavailable", "Unavailable", "Try again."))
			return
		}
		check := api.ManagedPostgresRestoreDrillCheck{
			SourceDatabaseID: id, ScheduleRevision: revision, RequireScheduledChecks: true,
			EvaluatedAt: at, MaxAgeSeconds: 86400, Status: "missing", Code: "restore_drill_evidence_missing",
		}
		switch i {
		case 0, 1:
			check.Passed, check.Status, check.Code = true, "passed", "restore_drill_fresh"
			check.LatestAttempt = &api.ManagedPostgresRestoreDrillRun{
				SourceDatabaseID: id, RunID: runID, ScheduleRevision: revision, Step: "cleanup", Status: "passed", CheckedAt: &at,
				CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "marker", Status: "passed"}},
			}
			if i == 0 {
				check.LatestAttempt.Step, check.LatestAttempt.CleanedAt = "complete", &at
			}
		case 4:
			check.ScheduleRevision = drifted
		}
		_ = json.NewEncoder(w).Encode(check)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })

	type preflightRow struct {
		DatabaseID  string   `json:"database_id"`
		Decision    string   `json:"decision"`
		Code        string   `json:"code"`
		Observed    string   `json:"observed_schedule_revision"`
		WithinLimit *bool    `json:"within_admission_limit"`
		FollowUp    []string `json:"follow_up_command_args"`
	}
	type preflightReport struct {
		DryRun    bool           `json:"dry_run"`
		Status    string         `json:"status"`
		Code      string         `json:"code"`
		Needed    int            `json:"admissions_needed"`
		Attempts  int            `json:"admissions_attempted"`
		Databases []preflightRow `json:"databases"`
	}
	preflight := func(limit string, wantExit int) preflightReport {
		t.Helper()
		stdout.Reset()
		var report preflightReport
		if exit := main.Run([]string{"--org", "acme", "postgres", "drill", "policy", "verify", "--dry-run", "--json",
			"--plan", planPath, "--policy", policyPath, "--max-new-drills", limit}); exit != wantExit ||
			json.Unmarshal(stdout.Bytes(), &report) != nil || !report.DryRun || report.Attempts != 0 {
			t.Fatalf("unexpected preflight result (exit %d): %s", exit, &stdout)
		}
		return report
	}
	mixed := preflight("1", 1)
	want := []string{"reuse", "wait", "start", "start", "review", "unavailable"}
	if mixed.Needed != 2 || mixed.Status != "blocked" || len(mixed.Databases) != len(want) {
		t.Fatalf("unexpected mixed report: %s", &stdout)
	}
	for i, row := range mixed.Databases {
		if row.Decision != want[i] || row.DatabaseID != ids[i] || len(row.FollowUp) == 0 {
			t.Fatalf("unexpected preflight row %d: %+v", i, row)
		}
	}
	if row := mixed.Databases[4]; row.Code != "restore_drill_schedule_revision_changed" || row.Observed != drifted {
		t.Fatalf("preflight missed schedule drift: %+v", row)
	}
	if start, next := mixed.Databases[2].WithinLimit, mixed.Databases[3].WithinLimit; start == nil || !*start || next == nil || *next {
		t.Fatalf("admission cap was not applied in policy order: %s", &stdout)
	}
	if got := mixed.Databases[1].FollowUp; !slices.Equal(got[len(got)-4:], []string{"status", ids[1], runID, "--json"}) {
		t.Fatalf("wait follow-up did not identify the pending run: %q", got)
	}
	if _, err := os.Stat(filepath.Join(work, "proof")); !os.IsNotExist(err) {
		t.Fatalf("preflight created a receipt directory: %v", err)
	}

	// An unresolved admission consumes one projected attempt when replayed.
	receiptPath := filepath.Join(work, "proof", ids[3]+".json")
	if err := os.Mkdir(filepath.Dir(receiptPath), 0700); err != nil {
		t.Fatal(err)
	}
	request := api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: runID, ScheduleRevision: revision}
	writeRestoreDrillPolicyFixture(t, receiptPath, map[string]any{
		"schema_version": 1, "organization": "acme", "source_database_id": ids[3], "schedule_revision": revision,
		"status": "interrupted", "request_id": request.RequestID, "run_id": request.RunID(ids[3]),
		"resume_command_args": []string{"saved-command-is-never-run"},
	})
	before, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	saveInputs(inputs[:4], planned[2:])
	limited := preflight("1", 1)
	if limited.Code != "restore_drill_policy_preflight_admission_limit_exceeded" || limited.Needed != 2 || limited.Databases[3].Decision != "replay" {
		t.Fatalf("preflight missed the projected replay or admission limit: %s", &stdout)
	}
	if ready := preflight("2", 0); ready.Status != "ready" || ready.Needed != 2 {
		t.Fatalf("unexpected ready preflight: %s", &stdout)
	}
	after, err := os.ReadFile(receiptPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("preflight changed the saved checkpoint: %v", err)
	}
	if files, err := os.ReadDir(filepath.Dir(receiptPath)); err != nil || len(files) != 1 || reads.Load() != 14 {
		t.Fatalf("preflight made extra reads or receipt files: reads=%d files=%v error=%v", reads.Load(), files, err)
	}

	if err := os.Symlink(filepath.Join(work, "proof"), filepath.Join(work, "proof-alias")); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][2]string{
		{"proof/receipt.json", "proof/receipt.json/child.json"},
		{"proof/receipt.json/child.json", "proof/receipt.json"},
		{"proof/receipt.json", "proof-alias/receipt.json/child.json"},
		{"plan.json/child.json", "proof/receipt.json"},
	} {
		inputs[0]["verification_receipt"], inputs[1]["verification_receipt"] = paths[0], paths[1]
		saveInputs(inputs[:2], planned[len(planned)-2:])
		stdout.Reset()
		if exit := main.Run([]string{"--org", "acme", "postgres", "drill", "policy", "verify", "--json",
			"--plan", planPath, "--policy", policyPath, "--max-new-drills", "1"}); exit != 1 || reads.Load() != 14 || stdout.Len() != 0 {
			t.Fatalf("conflicting paths %q reached verification (exit %d): %s", paths, exit, &stdout)
		}
	}
}

func testPostgresRestoreDrillPolicyVerify(t *testing.T, lostRunner bool) {
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const freshRunID = "e5c950ab-eb61-4a49-8ea9-2c5b35aa4f61"
	const newerRunID = "86ae7d13-fb97-4843-8205-d87bf8fb781d"
	const prefix = "/v1/orgs/acme/postgres/databases/"
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	ids := []string{"51942b2f-7d08-4d07-ac6e-b973fe20dfae", "49121775-3a37-445a-9558-63484f0c9852", "62ad476e-d73e-4bb7-955a-78ebe8061122"}
	ages := []time.Duration{24 * time.Hour, 48 * time.Hour, 72 * time.Hour}
	work := t.TempDir()
	var inputs, planned []map[string]any
	for i, id := range ids {
		inputs = append(inputs, map[string]any{"database_id": id, "max_age": ages[i].String(), "verification_receipt": filepath.Join("proof", id+".json")})
		planned = append(planned, map[string]any{
			"database_id": id, "status": "ready", "schedule_revision": revision,
			"verify_command_args": []string{"unexpected-executable", "never-run"},
		})
	}
	slices.Reverse(planned)
	policyPath, planPath := filepath.Join(work, "recovery gate.json"), filepath.Join(work, "reviewed plan.json")
	policy := map[string]any{"schema_version": 1, "databases": inputs}
	writeRestoreDrillPolicyFixture(t, policyPath, policy)
	writeRestoreDrillPolicyFixture(t, planPath, map[string]any{
		"schema_version": 1, "organization": "acme", "inventory_complete": true, "policy": policy, "databases": planned,
	})

	type receiptRow struct {
		DatabaseID string   `json:"database_id"`
		Status     string   `json:"status"`
		Code       string   `json:"code"`
		RunOrigin  string   `json:"run_origin"`
		RequestID  string   `json:"request_id"`
		RunID      string   `json:"run_id"`
		Passed     bool     `json:"passed"`
		Resumable  bool     `json:"resumable"`
		ResumeArgs []string `json:"resume_command_args"`
	}
	type batchReport struct {
		Passed     bool         `json:"passed"`
		Admissions int          `json:"admissions_attempted"`
		Databases  []receiptRow `json:"databases"`
	}
	readSaved := func(id string) receiptRow {
		t.Helper()
		path := filepath.Join(work, "proof", id+".json")
		var result receiptRow
		raw, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(raw, &result) != nil {
			t.Errorf("invalid checkpoint for %s: %s (%v)", id, raw, err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Errorf("checkpoint is not private: %v %v", info, err)
		}
		return result
	}

	newRun := func(database, id string, completed bool) api.ManagedPostgresRestoreDrillRun {
		run := api.ManagedPostgresRestoreDrillRun{
			SourceDatabaseID: database, RunID: id, ScheduleRevision: revision, Status: "running", Step: "restore",
			CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "marker", Status: "pending"}},
		}
		if completed {
			run.Status, run.Step, run.CheckedAt, run.CleanedAt = "passed", "complete", &at, &at
			run.CheckResults[0].Status = "passed"
		}
		return run
	}
	var mu sync.Mutex
	runs := map[string]api.ManagedPostgresRestoreDrillRun{ids[0]: newRun(ids[0], freshRunID, true)}
	requests := make(map[string][]string)
	created := make(map[string]int)
	var superseded *api.ManagedPostgresRestoreDrillRun
	var supersededReads int
	var supersedeOnPoll, staleAdmission, failJoinedRun bool
	recoveryUnavailable := lostRunner
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		path, ok := strings.CutPrefix(req.URL.Path, prefix)
		id, route, hasRoute := strings.Cut(path, "/restore-drill-runs")
		index := slices.Index(ids, id)
		if !ok || !hasRoute || index < 0 {
			t.Errorf("unexpected verification request %s %s", req.Method, req.URL)
			http.NotFound(w, req)
			return
		}
		current, exists := runs[id]
		switch {
		case req.Method == http.MethodGet && route == "/check":
			if q := req.URL.Query(); q.Get("max_age") != ages[index].String() || q.Get("require_scheduled_checks") != "true" {
				t.Errorf("unexpected policy age or evidence mode: %s", req.URL)
			}
			check := api.ManagedPostgresRestoreDrillCheck{
				SourceDatabaseID: id, ScheduleRevision: revision, RequireScheduledChecks: true,
				EvaluatedAt: at, MaxAgeSeconds: ages[index].Seconds(), Status: "missing", Code: "restore_drill_evidence_missing",
			}
			// The first admitted run remains invisible until its request is replayed.
			hidden := index == 1 && len(requests[id]) == 1 && current.Step != "complete" &&
				current.RunID == (api.RunManagedPostgresRestoreDrillScheduleRequest{RequestID: requests[id][0], ScheduleRevision: revision}).RunID(id)
			if exists && !hidden {
				check.LatestAttempt = &current
				if current.Status == "passed" {
					check.Passed, check.Status, check.Code = true, "passed", "restore_drill_fresh"
				} else if current.Status == "running" {
					check.Status, check.Code = "pending", "restore_drill_pending"
				} else if current.Status == "failed" {
					check.Status, check.Code = "failed", "restore_drill_failed"
				}
				if index == 1 && staleAdmission {
					age := ages[index] + time.Minute
					checked, seconds := at.Add(-age), age.Seconds()
					current.CheckedAt, check.CheckAgeSeconds = &checked, &seconds
					check.Passed, check.Status, check.Code = false, "stale", "restore_drill_evidence_stale"
				}
			}
			_ = json.NewEncoder(w).Encode(check)
		case req.Method == http.MethodPost && route == "/schedule/run-now":
			var request api.RunManagedPostgresRestoreDrillScheduleRequest
			if err := json.NewDecoder(req.Body).Decode(&request); err != nil || request.Validate() != nil || request.ScheduleRevision != revision {
				t.Errorf("invalid admission request: %+v (%v)", request, err)
			}
			saved := readSaved(id)
			if saved.RequestID != request.RequestID || saved.RunID != request.RunID(id) {
				t.Errorf("request was not checkpointed before admission: %+v", saved)
			}
			requests[id] = append(requests[id], request.RequestID)
			if !exists {
				created[id]++
				current = newRun(id, request.RunID(id), false)
				runs[id] = current
				if index == 1 {
					api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, "fixture_admission_response_lost", "Lost response", "The run was admitted."))
					return
				}
			} else if current.RunID != request.RunID(id) {
				t.Errorf("retry submitted a new request for a previously admitted drill: %s", id)
			}
			_ = json.NewEncoder(w).Encode(current)
		case req.Method == http.MethodGet && exists && route == "/"+current.RunID:
			if index == 1 && recoveryUnavailable {
				api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "fixture_run_unavailable", "Run unavailable", "Try the lookup again."))
				return
			}
			current = newRun(id, current.RunID, true)
			runs[id] = current
			if index == 1 && supersedeOnPoll {
				runs[id] = newRun(id, freshRunID, true)
				if failJoinedRun {
					current.Status, current.CheckedAt = "failed", nil
					current.CheckResults[0].Status = "failed"
				}
				supersedeOnPoll = false
			}
			_ = json.NewEncoder(w).Encode(current)
		case req.Method == http.MethodGet && superseded != nil && id == superseded.SourceDatabaseID && route == "/"+superseded.RunID:
			supersededReads++
			_ = json.NewEncoder(w).Encode(superseded)
		case req.Method == http.MethodGet && strings.HasPrefix(route, "/"):
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "fixture_run_missing", "Run missing", "No run has that ID."))
		default:
			t.Errorf("unexpected verification request %s %s", req.Method, req.URL)
			http.NotFound(w, req)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")

	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	verify := func(limit string, wantExit int, extra ...string) batchReport {
		t.Helper()
		stdout.Reset()
		args := []string{"--org", "acme", "postgres", "drill", "policy", "verify", "--json",
			"--plan", planPath, "--policy", policyPath, "--max-new-drills", limit, "--poll-interval", "1ms"}
		if lostRunner {
			args = append(args, "--request-key", strings.Repeat("a", 64))
		}
		code := main.Run(append(args, extra...))
		var result batchReport
		if code != wantExit || json.Unmarshal(stdout.Bytes(), &result) != nil || len(result.Databases) != len(ids) ||
			result.Passed != (code == 0) {
			t.Fatalf("verification gave exit %d: %s", code, &stdout)
		}
		for i, row := range result.Databases {
			if row.DatabaseID != ids[i] {
				t.Fatalf("databases did not follow policy order: %s", &stdout)
			}
		}
		return result
	}
	first := verify("1", 1)
	checkpoint := first.Databases[1]
	if first.Admissions != 1 || first.Databases[0].RunOrigin != "reused" || !checkpoint.Resumable || checkpoint.RequestID == "" ||
		checkpoint.Code != "fixture_admission_response_lost" || first.Databases[2].Code != "restore_drill_policy_admission_limit_reached" {
		t.Fatalf("unexpected initial batch: %+v", first)
	}
	expectedFinalAdmissions := 0
	if lostRunner {
		// The new runner shares the reviewed inputs. Its receipt directory is empty.
		if err := os.RemoveAll(filepath.Join(work, "proof")); err != nil {
			t.Fatal(err)
		}
		unavailable := verify("0", 1, "--recover")
		row := unavailable.Databases[1]
		if unavailable.Admissions != 0 || row.Code != "restore_drill_recovery_run_unavailable" || !row.Resumable ||
			row.RunID != checkpoint.RunID || unavailable.Databases[2].Code != "restore_drill_recovery_run_missing" ||
			unavailable.Databases[0].RunOrigin != "reused" {
			t.Fatalf("unexpected recovery verdicts: %+v", unavailable)
		}
		if saved := readSaved(ids[1]); !slices.Contains(saved.ResumeArgs, "--run-id") || slices.Contains(saved.ResumeArgs, "--request-id") {
			t.Fatalf("expected a read-only resume command: %q", saved.ResumeArgs)
		}
		// A different workflow identity cannot look up the lost admission.
		changed := filepath.Join(work, "changed")
		if err := os.Mkdir(changed, 0700); err != nil {
			t.Fatal(err)
		}
		changedPolicy := filepath.Join(changed, "policy.json")
		writeRestoreDrillPolicyFixture(t, changedPolicy, policy)
		mismatch := verify("0", 1, "--recover", "--policy", changedPolicy, "--request-key", strings.Repeat("b", 64))
		if row := mismatch.Databases[1]; row.Code != "restore_drill_recovery_run_missing" || row.RunID == checkpoint.RunID || mismatch.Admissions != 0 {
			t.Fatalf("recovery crossed request identities: %+v", mismatch)
		}
		mu.Lock()
		recoveryUnavailable = false
		runs[ids[2]] = newRun(ids[2], freshRunID, true)
		mu.Unlock()
		recovered := verify("0", 0, "--recover")
		row = recovered.Databases[1]
		if recovered.Admissions != 0 || !row.Passed || row.RunOrigin != "recovered" ||
			row.RequestID != checkpoint.RequestID || row.RunID != checkpoint.RunID {
			t.Fatalf("retry did not recover the admitted run: %+v", recovered)
		}
		mu.Lock()
		staleAdmission = true
		mu.Unlock()
		for range 2 {
			stale := verify("1", 1)
			if row := stale.Databases[1]; stale.Admissions != 0 || row.Resumable ||
				row.Code != "restore_drill_evidence_stale" || row.RequestID != checkpoint.RequestID || row.RunID != checkpoint.RunID {
				t.Fatalf("retry should report the stale admission without replaying the request: %+v", stale)
			}
		}
		mu.Lock()
		staleAdmission = false
		previous := runs[ids[1]]
		superseded = &previous
		runs[ids[1]] = newRun(ids[1], newerRunID, true)
		mu.Unlock()
		if err := os.Remove(filepath.Join(work, "proof", ids[1]+".json")); err != nil {
			t.Fatal(err)
		}
		recovered = verify("0", 0, "--recover")
		mu.Lock()
		lookedUpOriginal := supersededReads == 1
		mu.Unlock()
		if row := recovered.Databases[1]; !lookedUpOriginal || recovered.Admissions != 0 || row.RunID != newerRunID || row.RunOrigin != "reused" {
			t.Fatalf("retry did not use the new proof after reading the original completed run: %+v", recovered)
		}
		for _, code := range []string{"restore_drill_evidence_stale", "restore_drill_failed"} {
			mu.Lock()
			current := newRun(ids[1], newerRunID, true)
			staleAdmission = code == "restore_drill_evidence_stale"
			if !staleAdmission {
				current.Status, current.CheckedAt = "failed", nil
				current.CheckResults[0].Status = "failed"
			}
			runs[ids[1]] = current
			mu.Unlock()
			blocked := verify("1", 1)
			if row := blocked.Databases[1]; blocked.Admissions != 0 || row.Resumable || row.Code != code ||
				row.RequestID != checkpoint.RequestID || row.RunID != checkpoint.RunID {
				t.Fatalf("retry consumed admission on a superseded request: %+v", blocked)
			}
		}
		mu.Lock()
		staleAdmission = false
		runs[ids[1]] = newRun(ids[1], newerRunID, true)
		mu.Unlock()
	} else {
		recovered := verify("0", 1)
		if recovered.Admissions != 0 || recovered.Databases[1].RunOrigin != "resumed" || !recovered.Databases[1].Passed ||
			recovered.Databases[1].RequestID != checkpoint.RequestID || recovered.Databases[1].RunID != checkpoint.RunID ||
			recovered.Databases[2].Code != "restore_drill_policy_admission_limit_reached" {
			t.Fatalf("zero-admission retry did not recover the admitted run: %+v", recovered)
		}
		last := verify("1", 0)
		if last.Admissions != 1 || last.Databases[2].RunOrigin != "started" {
			t.Fatalf("batch did not verify the final database: %+v", last)
		}
		// A saved admission can remain unresolved while a later scheduled run is visible.
		writeRestoreDrillPolicyFixture(t, filepath.Join(work, "proof", ids[1]+".json"), map[string]any{
			"schema_version": 1, "organization": "acme", "source_database_id": ids[1], "schedule_revision": revision,
			"status": "interrupted", "request_id": checkpoint.RequestID, "run_id": checkpoint.RunID,
			"resume_command_args": []string{"saved-command-is-never-run"},
		})
		mu.Lock()
		runs[ids[1]] = newRun(ids[1], newerRunID, false)
		mu.Unlock()
		joined := verify("0", 0)
		if row := joined.Databases[1]; joined.Admissions != 0 || row.RunID != newerRunID || row.RunOrigin != "joined" {
			t.Fatalf("zero-admission retry did not join the visible run: %+v", joined)
		}
		writeRestoreDrillPolicyFixture(t, filepath.Join(work, "proof", ids[1]+".json"), map[string]any{
			"schema_version": 1, "organization": "acme", "source_database_id": ids[1], "schedule_revision": revision,
			"status": "interrupted", "run_id": newerRunID, "run_origin": "joined",
			"resume_command_args": []string{"saved-command-is-never-run"},
		})
		mu.Lock()
		previous := runs[ids[1]]
		superseded = &previous
		runs[ids[1]] = newRun(ids[1], freshRunID, true)
		mu.Unlock()
		resumed := verify("0", 0)
		mu.Lock()
		lookedUpJoinedRun := supersededReads == 1
		mu.Unlock()
		if row := resumed.Databases[1]; !lookedUpJoinedRun || resumed.Admissions != 0 || row.RunID != freshRunID || row.RunOrigin != "reused" {
			t.Fatalf("ordinary retry did not reuse the newer proof after reading the saved run: %+v", resumed)
		}
		for _, fail := range []bool{false, true} {
			mu.Lock()
			runs[ids[1]] = newRun(ids[1], newerRunID, false)
			supersedeOnPoll, failJoinedRun = true, fail
			mu.Unlock()
			joined = verify("0", 0)
			if row := joined.Databases[1]; joined.Admissions != 0 || row.RunID != freshRunID || row.RunOrigin != "reused" {
				t.Fatalf("initial join did not reuse proof that passed while it was waiting (original failed: %t): %+v", fail, joined)
			}
		}
		expectedFinalAdmissions = 1
	}
	if again := verify("0", 0); again.Admissions != 0 {
		t.Fatalf("passing receipts triggered new admissions: %+v", again)
	}
	stdout.Reset()
	if exit := main.Run([]string{"--org", "acme", "postgres", "drill", "check", "--policy", policyPath, "--json"}); exit != 0 ||
		!strings.Contains(stdout.String(), "restore_drill_policy_passed") {
		t.Fatalf("release gate did not accept receipts: exit %d, %s", exit, &stdout)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(requests[ids[1]], []string{checkpoint.RequestID}) || created[ids[1]] != 1 ||
		created[ids[2]] != expectedFinalAdmissions || len(requests[ids[0]]) != 0 {
		t.Fatalf("incorrect admissions or identities: requests %v, created %v", requests, created)
	}
}
