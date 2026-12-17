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
	"syscall"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillCLIPolicyParallelVerify(t *testing.T) {
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const prefix = "/v1/orgs/acme/postgres/databases/"
	const existing = "e5c950ab-eb61-4a49-8ea9-2c5b35aa4f61"
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	ids := []string{"51942b2f-7d08-4d07-ac6e-b973fe20dfae", "49121775-3a37-445a-9558-63484f0c9852", "62ad476e-d73e-4bb7-955a-78ebe8061122"}
	work := t.TempDir()
	proof := filepath.Join(work, "proof")
	var targets, rows []map[string]any
	for _, id := range ids {
		targets = append(targets, map[string]any{"database_id": id, "max_age": "24h", "verification_receipt": filepath.Join("proof", id+".json")})
		rows = append(rows, map[string]any{"database_id": id, "status": "ready", "schedule_revision": revision})
	}
	slices.Reverse(rows)
	policyPath, planPath := filepath.Join(work, "policy.json"), filepath.Join(work, "plan.json")
	policy := map[string]any{"schema_version": 1, "databases": targets}
	writeRestoreDrillPolicyFixture(t, policyPath, policy)
	writeRestoreDrillPolicyFixture(t, planPath, map[string]any{
		"schema_version": 1, "organization": "acme", "inventory_complete": true, "policy": policy, "databases": rows,
	})

	pollingFirst, checkedThird := make(chan struct{}), make(chan struct{})
	var firstPoll, thirdCheck sync.Once
	var recovering, firstComplete, secondComplete, thirdComplete atomic.Bool
	var admitted atomic.Pointer[api.RunManagedPostgresRestoreDrillScheduleRequest]
	var admissions, recoveredLookups atomic.Int32
	run := func(database, id string, complete bool) api.ManagedPostgresRestoreDrillRun {
		r := api.ManagedPostgresRestoreDrillRun{
			SourceDatabaseID: database, RunID: id, ScheduleRevision: revision, Status: "passed", Step: "cleanup", CheckedAt: &at,
			CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "marker", Status: "passed"}},
		}
		if complete {
			r.Step, r.CleanedAt = "complete", &at
		}
		return r
	}
	check := func(index int) api.ManagedPostgresRestoreDrillCheck {
		id := ids[index]
		out := api.ManagedPostgresRestoreDrillCheck{
			SourceDatabaseID: id, ScheduleRevision: revision, RequireScheduledChecks: true, EvaluatedAt: at,
			MaxAgeSeconds: 86400, Status: "missing", Code: "restore_drill_evidence_missing",
		}
		var attempt api.ManagedPostgresRestoreDrillRun
		switch index {
		case 0:
			if start := admitted.Load(); start != nil {
				attempt = run(id, start.RunID(id), firstComplete.Load())
			}
		case 1:
			attempt = run(id, existing, secondComplete.Load())
		case 2:
			if recovering.Load() {
				attempt = run(id, existing, thirdComplete.Load())
				if !thirdComplete.Load() {
					attempt.Status, attempt.Step, attempt.CheckedAt = "running", "restore", nil
					attempt.CheckResults[0].Status = "pending"
				}
			} else {
				thirdCheck.Do(func() {
					data, err := os.ReadFile(filepath.Join(proof, ids[1]+".json"))
					if err != nil || !bytes.Contains(data, []byte(`"passed": true`)) {
						t.Errorf("the second receipt should be ready before the third target starts: %v %s", err, data)
					}
					dir, err := os.OpenFile(proof, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
					if err != nil {
						t.Error(err)
					} else {
						defer func() { _ = dir.Close() }()
						if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
							t.Error("the first target lost its directory lock while waiting for cleanup")
						}
					}
					close(checkedThird)
				})
			}
		}
		if attempt.RunID != "" {
			out.LatestAttempt = &attempt
			if attempt.Status == "passed" {
				out.Passed, out.Status, out.Code = true, "passed", "restore_drill_fresh"
			} else {
				out.Status, out.Code = "pending", "restore_drill_pending"
			}
		}
		return out
	}
	waitFor := func(req *http.Request, event <-chan struct{}, problem string) bool {
		select {
		case <-event:
			return true
		case <-req.Context().Done():
			t.Error(problem)
			return false
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path, ok := strings.CutPrefix(req.URL.Path, prefix)
		id, route, hasRoute := strings.Cut(path, "/restore-drill-runs")
		i := slices.Index(ids, id)
		if !ok || !hasRoute || i < 0 {
			t.Errorf("unexpected verification route %s %s", req.Method, req.URL)
			http.NotFound(w, req)
			return
		}
		switch {
		case req.Method == http.MethodGet && route == "/check":
			_ = json.NewEncoder(w).Encode(check(i))
		case req.Method == http.MethodPost && route == "/schedule/run-now":
			count := admissions.Add(1)
			var start api.RunManagedPostgresRestoreDrillScheduleRequest
			if err := json.NewDecoder(req.Body).Decode(&start); err != nil || start.Validate() != nil ||
				start.ScheduleRevision != revision || i != 0 || count != 1 || recovering.Load() {
				t.Errorf("unexpected admission for %s: %v %v", id, start, err)
				http.NotFound(w, req)
				return
			}
			admitted.Store(&start)
			_ = json.NewEncoder(w).Encode(run(id, start.RunID(id), false))
		case req.Method == http.MethodGet && i == 0:
			start := admitted.Load()
			if start == nil {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "fixture_run_missing", "Run missing", "Admission has not started."))
				return
			}
			if route != "/"+start.RunID(id) {
				t.Errorf("looked up the wrong first run: %s", route)
				http.NotFound(w, req)
				return
			}
			if recovering.Load() {
				recoveredLookups.Add(1)
				firstComplete.Store(true)
				_ = json.NewEncoder(w).Encode(run(id, start.RunID(id), true))
			} else {
				firstPoll.Do(func() { close(pollingFirst) })
				if waitFor(req, checkedThird, "the first wait finished before the other worker could complete") {
					api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "fixture_poll_interrupted", "Interrupted poll", "Resume with the saved identity."))
				}
			}
		case req.Method == http.MethodGet && i == 1 && route == "/"+existing && !recovering.Load():
			if waitFor(req, pollingFirst, "the second worker could not wait while the first was waiting") {
				secondComplete.Store(true)
				_ = json.NewEncoder(w).Encode(run(id, existing, true))
			}
		case req.Method == http.MethodGet && i == 2 && route == "/"+existing && recovering.Load():
			thirdComplete.Store(true)
			_ = json.NewEncoder(w).Encode(run(id, existing, true))
		case req.Method == http.MethodGet:
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "fixture_run_missing", "Run missing", "This target used scheduled evidence."))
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

	type row struct {
		DatabaseID string `json:"database_id"`
		Code       string `json:"code"`
		RunID      string `json:"run_id"`
		RequestID  string `json:"request_id"`
		RunOrigin  string `json:"run_origin"`
		Passed     bool   `json:"passed"`
		Resumable  bool   `json:"resumable"`
	}
	type report struct {
		Admissions int   `json:"admissions_attempted"`
		Databases  []row `json:"databases"`
	}
	verify := func(limit string, wantExit int, extra ...string) report {
		t.Helper()
		stdout.Reset()
		args := []string{"--org", "acme", "postgres", "drill", "policy", "verify", "--json",
			"--plan", planPath, "--policy", policyPath, "--concurrency", "2", "--request-key", strings.Repeat("a", 64),
			"--max-new-drills", limit, "--timeout", "8s", "--poll-interval", "5ms"}
		var value report
		if exit := main.Run(append(args, extra...)); exit != wantExit || json.Unmarshal(stdout.Bytes(), &value) != nil || len(value.Databases) != len(ids) {
			t.Fatalf("unexpected parallel verification (exit %d): %s", exit, &stdout)
		}
		for i, row := range value.Databases {
			if row.DatabaseID != ids[i] {
				t.Fatalf("results are out of policy order: %s", &stdout)
			}
		}
		return value
	}
	first := verify("1", 1)
	if first.Admissions != 1 || !first.Databases[0].Resumable || first.Databases[0].Code != "restore_drill_verify_wait_interrupted" ||
		!first.Databases[1].Passed || first.Databases[1].RunOrigin != "joined" || first.Databases[2].Code != "restore_drill_policy_admission_limit_reached" {
		t.Fatalf("parallel verification did not preserve the wait, successful receipt, or shared cap: %s", &stdout)
	}
	if err := os.RemoveAll(proof); err != nil {
		t.Fatal(err)
	}
	recovering.Store(true)
	retry := verify("0", 0, "--recover")
	recovered := retry.Databases[0]
	if retry.Admissions != 0 || !recovered.Passed || recovered.RunOrigin != "recovered" ||
		recovered.RunID != first.Databases[0].RunID || recovered.RequestID != first.Databases[0].RequestID ||
		admissions.Load() != 1 || recoveredLookups.Load() != 1 {
		t.Fatalf("a fresh runner did not recover the exact admission: %s", &stdout)
	}
	if joined := retry.Databases[2]; !joined.Passed || joined.RunOrigin != "joined" || joined.RunID != existing ||
		joined.RequestID != "" || !thirdComplete.Load() {
		t.Fatalf("recovery did not rejoin the active scheduled drill: %s", &stdout)
	}
	stdout.Reset()
	if exit := main.Run([]string{"--org", "acme", "postgres", "drill", "check", "--policy", policyPath, "--json"}); exit != 0 ||
		!strings.Contains(stdout.String(), "restore_drill_policy_passed") {
		t.Fatalf("the release gate did not accept recovered receipts (exit %d): %s", exit, &stdout)
	}
}
