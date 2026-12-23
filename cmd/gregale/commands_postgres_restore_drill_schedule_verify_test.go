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
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRestoreDrillCLIScheduleVerify(t *testing.T) {
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	const changedRevision = "62ad476e-d73e-4bb7-955a-78ebe8061122"
	const existingRun = "e5c950ab-eb61-4a49-8ea9-2c5b35aa4f61"
	const nextRun = "86ae7d13-fb97-4843-8205-d87bf8fb781d"
	const path = "/v1/orgs/acme/postgres/databases/" + databaseID + "/restore-drill-runs"
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	type receipt struct {
		Passed     bool                                        `json:"passed"`
		Status     string                                      `json:"status"`
		Code       string                                      `json:"code"`
		Origin     string                                      `json:"run_origin"`
		Revision   string                                      `json:"schedule_revision"`
		RequestID  string                                      `json:"request_id"`
		RunID      string                                      `json:"run_id"`
		Run        *api.ManagedPostgresRestoreDrillRun         `json:"run"`
		Evidence   *api.ManagedPostgresRestoreDrillPinnedCheck `json:"evidence"`
		ResumeArgs []string                                    `json:"resume_command_args"`
		CheckArgs  []string                                    `json:"check_command_args"`
	}

	scenarios := []struct {
		name, initial, origin, status, code string
		initialEvents, resumedEvents        []string
	}{
		{"reuse fresh proof", "fresh", "reused", "passed", "restore_drill_schedule_verified", []string{"check", "check"}, nil},
		{"wait for cleanup", "cleanup", "joined", "passed", "restore_drill_schedule_verified", []string{"check", "poll", "check"}, nil},
		{"start missing drill", "missing", "started", "passed", "restore_drill_schedule_verified", []string{"check", "start", "poll", "check"}, nil},
		{"start after stale cleanup", "stale_cleanup", "started", "passed", "restore_drill_schedule_verified", []string{"check", "poll", "check", "start", "poll", "check"}, nil},
		{"recover lost admission", "missing", "started", "interrupted", "test_admission_response_lost", []string{"check", "start"}, []string{"check", "poll", "check"}},
		{"follow newer pending run", "pending", "joined", "passed", "restore_drill_schedule_verified", []string{"check", "poll", "check", "poll", "check"}, nil},
		{"follow newer pending after failure", "pending", "joined", "passed", "restore_drill_schedule_verified", []string{"check", "poll", "check", "poll", "check"}, nil},
		{"read superseded request", "missing", "started", "interrupted", "test_admission_response_lost", []string{"check", "start"}, []string{"check", "lookup", "check"}},
		{"resume joined run", "pending", "joined", "interrupted", "restore_drill_verify_wait_interrupted", []string{"check", "check"}, []string{"check", "poll", "check"}},
		{"join on source busy", "missing", "joined", "passed", "restore_drill_schedule_verified", []string{"check", "start", "check", "poll", "check"}, nil},
		{"reject review drift", "changed", "", "blocked", "restore_drill_schedule_revision_changed", []string{"check"}, nil},
		{"reject drift after run", "missing", "started", "blocked", "restore_drill_schedule_revision_changed", []string{"check", "start", "poll", "check"}, nil},
		{"require confirmed cleanup", "no_cleanup_proof", "joined", "interrupted", "restore_drill_verify_cleanup_unconfirmed", []string{"check", "check"}, nil},
	}
	for _, tc := range scenarios {
		t.Run(tc.name, func(t *testing.T) {
			receiptPath := filepath.Join(t.TempDir(), "verification receipt.json")
			readDisk := func() receipt {
				t.Helper()
				data, err := os.ReadFile(receiptPath)
				var out receipt
				if err != nil || json.Unmarshal(data, &out) != nil {
					t.Errorf("could not read verification checkpoint: %s (%v)", data, err)
				}
				info, err := os.Stat(receiptPath)
				if err != nil || info.Mode().Perm() != 0600 {
					t.Errorf("verification checkpoint is not private: %v (%v)", info, err)
				}
				return out
			}

			var mu sync.Mutex
			var events []string
			var admitted api.RunManagedPostgresRestoreDrillScheduleRequest
			var current, superseded *api.ManagedPostgresRestoreDrillRun
			currentRevision := revision
			stale := tc.initial == "stale_cleanup"
			newRun := func(id, status, step string) api.ManagedPostgresRestoreDrillRun {
				run := api.ManagedPostgresRestoreDrillRun{
					SourceDatabaseID: databaseID, RunID: id, ScheduleRevision: currentRevision,
					Status: status, Step: step, PointInTime: at.Add(-time.Minute), CreatedAt: at,
					CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "marker", Status: "pending"}},
				}
				if status == "passed" {
					run.CheckedAt = &at
					run.CheckResults[0].Status = "passed"
				}
				if step == "complete" && tc.initial != "no_cleanup_proof" {
					run.CleanedAt = &at
				}
				return run
			}
			switch tc.initial {
			case "fresh", "no_cleanup_proof":
				run := newRun(existingRun, "passed", "complete")
				current = &run
			case "cleanup", "stale_cleanup":
				run := newRun(existingRun, "passed", "cleanup")
				current = &run
			case "pending":
				run := newRun(existingRun, "running", "restore")
				current = &run
			case "changed":
				currentRevision = changedRevision
				run := newRun(existingRun, "passed", "complete")
				current = &run
			}
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				write := func(value any) { _ = json.NewEncoder(w).Encode(value) }
				switch {
				case req.Method == http.MethodGet && req.URL.Path == path+"/check":
					events = append(events, "check")
					if q := req.URL.Query(); q.Get("require_scheduled_checks") != "true" || q.Get("max_age") != "48h0m0s" {
						t.Errorf("verification did not request strict freshness: %s", req.URL)
					}
					check := api.ManagedPostgresRestoreDrillCheck{
						SourceDatabaseID: databaseID, RequireScheduledChecks: true, EvaluatedAt: at,
						MaxAgeSeconds: (48 * time.Hour).Seconds(), ScheduleRevision: currentRevision, LatestAttempt: current,
						Status: "missing", Code: "restore_drill_evidence_missing",
					}
					if current != nil {
						switch {
						case current.Status == "running":
							check.Status, check.Code = "pending", "restore_drill_pending"
						case stale:
							check.Status, check.Code = "stale", "restore_drill_evidence_stale"
						default:
							check.Status, check.Code, check.Passed = "passed", "restore_drill_fresh", true
						}
					}
					write(check)
				case req.Method == http.MethodPost && req.URL.Path == path+"/schedule/run-now":
					events = append(events, "start")
					var run api.RunManagedPostgresRestoreDrillScheduleRequest
					if err := json.NewDecoder(req.Body).Decode(&run); err != nil || run.Validate() != nil || run.ScheduleRevision != revision {
						t.Errorf("admission did not pin the reviewed revision: %+v (%v)", run, err)
					}
					if saved := readDisk(); saved.RequestID != run.RequestID || saved.RunID != run.RunID(databaseID) ||
						saved.Revision != revision || len(saved.ResumeArgs) == 0 {
						t.Errorf("request identity was not saved before admission: %+v", saved)
					}
					if admitted.RequestID != "" {
						t.Errorf("verification attempted a second admission: %+v", run)
					}
					admitted = run
					stale = false
					if tc.name == "join on source busy" {
						pending := newRun(existingRun, "running", "restore")
						current = &pending
						api.WriteProblem(w, api.NewProblem(http.StatusConflict, "restore_drill_source_busy", "Busy source", "Another run is in progress."))
						return
					}
					pending := newRun(run.RunID(databaseID), "running", "restore")
					current = &pending
					if tc.name == "recover lost admission" || tc.name == "read superseded request" {
						api.WriteProblem(w, api.NewProblem(http.StatusBadGateway, "test_admission_response_lost", "Lost response", "The scheduled drill was admitted."))
						return
					}
					write(current)
				case req.Method == http.MethodGet && current != nil && req.URL.Path == path+"/"+current.RunID:
					events = append(events, "poll")
					saved := readDisk()
					if saved.RunID != current.RunID {
						t.Errorf("selected run was not checkpointed before waiting: %+v", saved)
					}
					done := newRun(current.RunID, "passed", "complete")
					if tc.name == "reject drift after run" {
						currentRevision = changedRevision
						replacement := newRun(existingRun, "passed", "complete")
						current = &replacement
					} else if current.RunID == existingRun && strings.HasPrefix(tc.name, "follow newer pending") {
						if tc.name == "follow newer pending after failure" {
							done.Status, done.CheckedAt = "failed", nil
							done.CheckResults[0].Status = "failed"
						}
						next := newRun(nextRun, "running", "restore")
						current = &next
					} else {
						current = &done
					}
					write(done)
				case req.Method == http.MethodGet && superseded != nil && req.URL.Path == path+"/"+superseded.RunID:
					events = append(events, "lookup")
					write(superseded)
				default:
					t.Errorf("unexpected verification request %s %s", req.Method, req.URL)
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
			runCLI := func(args []string, exit int) receipt {
				t.Helper()
				stdout.Reset()
				if code := main.Run(args); code != exit {
					t.Fatalf("want exit %d, got %d: %s", exit, code, &stdout)
				}
				var result receipt
				if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
					t.Fatalf("invalid verification receipt: %s (%v)", &stdout, err)
				}
				return result
			}
			args := []string{"--org", "acme", "postgres", "drill", "schedule", "verify", databaseID,
				"--schedule-revision", revision, "--max-age", "48h", "--receipt-out", receiptPath, "--json"}
			if tc.name == "resume joined run" {
				args = append(args, "--timeout", "1ns", "--poll-interval", "1h")
			} else {
				args = append(args, "--poll-interval", "1ms")
			}
			exit := 1
			if tc.status == "passed" {
				exit = 0
			}
			got := runCLI(args, exit)
			if got.Status != tc.status || got.Code != tc.code || got.Origin != tc.origin ||
				got.Revision != revision || got.Passed != (exit == 0) {
				t.Fatalf("unexpected verification receipt: %+v", got)
			}
			if disk := readDisk(); disk.Code != got.Code || disk.RunID != got.RunID || !slices.Equal(disk.ResumeArgs, got.ResumeArgs) {
				t.Fatalf("checkpoint did not record final verdict: %+v", disk)
			}
			if got.Passed && (got.Run == nil || got.Run.CleanedAt == nil || got.Evidence == nil ||
				got.Evidence.LatestAttempt.RunID != got.RunID || !slices.Contains(got.CheckArgs, revision)) {
				t.Fatalf("passing receipt omitted cleanup or strict proof: %+v", got)
			}
			if tc.name == "reuse fresh proof" {
				stdout.Reset()
				args := []string{"--org", "acme", "postgres", "drill", "check", databaseID,
					"--verification-receipt", receiptPath, "--max-age", "48h", "--json"}
				if code := main.Run(args); code != 0 {
					t.Fatalf("freshness check rejected a receipt saved by schedule verify: exit %d, output %s", code, &stdout)
				}
				var live api.ManagedPostgresRestoreDrillPinnedCheck
				if err := json.Unmarshal(stdout.Bytes(), &live); err != nil || !live.Passed || live.ExpectedScheduleRevision != revision {
					t.Fatalf("unexpected receipt-backed verdict: %s (%v)", &stdout, err)
				}
			}
			if tc.code == "restore_drill_schedule_revision_changed" && (got.Evidence == nil ||
				got.Evidence.ObservedScheduleRevision == nil || *got.Evidence.ObservedScheduleRevision != changedRevision ||
				got.Evidence.ExpectedScheduleRevision != revision || len(got.ResumeArgs) != 0) {
				t.Fatalf("drift receipt omitted revisions: %+v", got)
			}
			if len(tc.resumedEvents) > 0 {
				if len(got.ResumeArgs) == 0 {
					t.Fatal("interrupted verification did not give a resume command")
				}
				mu.Lock()
				if current != nil {
					done := newRun(current.RunID, "passed", "complete")
					switch tc.name {
					case "resume joined run":
						current = &done
					case "read superseded request":
						superseded = &done
						next := newRun(nextRun, "passed", "complete")
						current, stale = &next, true
					}
				}
				mu.Unlock()
				resumeExit, resumeCode := 0, "restore_drill_schedule_verified"
				if tc.name == "read superseded request" {
					resumeExit, resumeCode = 1, "restore_drill_evidence_stale"
				}
				resumed := runCLI(append(slices.Clone(got.ResumeArgs[1:]), "--poll-interval", "1ms"), resumeExit)
				if resumed.Code != resumeCode || resumed.Passed != (resumeExit == 0) ||
					resumed.RunID != got.RunID || resumed.RequestID != got.RequestID {
					t.Fatalf("resume did not report the same run: %+v", resumed)
				}
			}
			want := append(slices.Clone(tc.initialEvents), tc.resumedEvents...)
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(events, want) {
				t.Fatalf("verification requests %v, want %v", events, want)
			}
		})
	}
}

func TestPostgresRestoreDrillCLIScheduleRunRecoversLostResponse(t *testing.T) {
	const database = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const revision = "60f67df8-8b56-4e98-aae6-d3675b459e07"
	path := "/v1/orgs/acme/postgres/databases/" + database + "/restore-drill-runs/schedule/run-now"
	var mu sync.Mutex
	var requests []api.RunManagedPostgresRestoreDrillScheduleRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var request api.RunManagedPostgresRestoreDrillScheduleRequest
		if req.Method != http.MethodPost || req.URL.Path != path || json.NewDecoder(req.Body).Decode(&request) != nil {
			t.Errorf("unexpected request: %s %s", req.Method, req.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests = append(requests, request)
		if len(requests) == 1 {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = conn.Close()
			return
		}
		now := time.Now().UTC()
		_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillRun{
			SourceDatabaseID: database, RunID: request.RunID(database), ScheduleRevision: request.ScheduleRevision,
			Status: "passed", Step: "complete", CheckedAt: &now, CleanedAt: &now,
		})
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	code, stdout, stderr := runHTTPDebugCLI(t, "--org", "acme", "--json", "postgres", "drill", "schedule", "run",
		database, "--schedule-revision", revision, "--wait", "--timeout", "9m", "--poll-interval", "1ms")
	var receipt struct {
		Code      string   `json:"code"`
		RequestID string   `json:"request_id"`
		RunID     string   `json:"run_id"`
		Resume    []string `json:"resume_command_args"`
	}
	err := json.Unmarshal([]byte(stdout), &receipt)
	mu.Lock()
	first := slices.Clone(requests)
	mu.Unlock()
	if code != 3 || !strings.Contains(stderr, "transport_error") || err != nil || len(first) != 1 ||
		receipt.Code != "restore_drill_schedule_run_unconfirmed" || receipt.RequestID != first[0].RequestID ||
		receipt.RunID != first[0].RunID(database) || !slices.Contains(receipt.Resume, "--wait") ||
		!slices.Contains(receipt.Resume, "9m0s") || !slices.Contains(receipt.Resume, "1ms") {
		t.Fatalf("lost submission receipt: exit=%d stdout=%s stderr=%s requests=%+v (%v)", code, stdout, stderr, first, err)
	}
	code, stdout, stderr = runHTTPDebugCLI(t, receipt.Resume[1:]...)
	mu.Lock()
	defer mu.Unlock()
	if code != 0 || len(requests) != 2 || requests[0] != requests[1] || !strings.Contains(stdout, receipt.RunID) {
		t.Fatalf("resume did not recover the original run: exit=%d stdout=%s stderr=%s requests=%+v", code, stdout, stderr, requests)
	}
}
