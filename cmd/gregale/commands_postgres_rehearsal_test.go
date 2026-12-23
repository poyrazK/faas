package main_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func TestPostgresRehearsalPlanCLI(t *testing.T) {
	const appID = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
	const databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
	const point = "2026-12-13T10:00:00Z"
	const servingID = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
	const bindingID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const probeRunID = "bc055def-22ce-4fd0-9a7c-e76073d81aa5"
	confirmed, err := time.Parse(time.RFC3339Nano, point)
	if err != nil {
		t.Fatal(err)
	}
	var serving atomic.Bool
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/checkout":
			_ = json.NewEncoder(w).Encode(api.AppResponse{ID: appID, Slug: "checkout", Type: "app", WorkloadClass: "http"})
		case "/v1/postgres/databases/" + databaseID + "/bindings":
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresBindingList{Items: []api.ManagedPostgresBinding{
				{AppID: appID, DatabaseID: databaseID, Scope: api.DefaultEnvScope, State: "ready"},
			}})
		case "/v1/apps/checkout/release-review":
			servingIDs := []string{}
			if serving.Load() {
				servingIDs = append(servingIDs, servingID)
			}
			_ = json.NewEncoder(w).Encode(api.AppReleaseReview{AppID: appID, Scope: api.DefaultEnvScope,
				ConfigurationHash: strings.Repeat("b", 64), ServingDeploymentIDs: servingIDs})
		case "/v1/apps/checkout/resource-inventory":
			binding := &api.AppResourceInventoryBinding{ID: bindingID, AppID: appID, DatabaseID: databaseID,
				Scope: api.DefaultEnvScope, EnvironmentKey: "DATABASE_URL", Access: "read_write", State: "ready"}
			_ = json.NewEncoder(w).Encode(api.AppResourceInventoryResponse{SchemaVersion: 1, AppID: appID,
				Scope: api.DefaultEnvScope, Kind: "databases", Total: 1,
				Items: []api.AppResourceInventoryItem{{ID: databaseID, AppID: appID, Scope: api.DefaultEnvScope, Binding: binding}}})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/plan":
			if r.URL.Query().Has("point_in_time") {
				t.Errorf("latest was sent as a timestamp: %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRestoreDrillPlan{SourceDatabaseID: databaseID,
				EvaluatedAt: confirmed.Add(time.Hour), PointInTime: &confirmed, Status: "ready", Code: "rehearsal_restore_ready",
				NextAction: "review_rehearsal_plan", CopyTTLSeconds: 7200, Billing: "standard_branch_usage",
				RestoreReadiness: &api.ManagedPostgresRestoreReadiness{
					Status: "available", Range: &api.ManagedPostgresRestoreRange{
						Earliest: confirmed.Add(-time.Hour).Format(time.RFC3339Nano), Latest: confirmed.Add(time.Minute).Format(time.RFC3339Nano)}}})
		case "/v1/apps/checkout/postgres/app-recovery-rehearsals/check":
			finished, matched := confirmed.Add(-3*24*time.Hour), true
			pass := &api.PostgresAppRehearsal{ID: probeRunID, App: "checkout", SourceDatabaseID: databaseID,
				Status: api.APISandboxRunPassed, Cleanup: "complete", HTTPStatus: http.StatusOK,
				BodyMatched: &matched, FinishedAt: &finished}
			_ = json.NewEncoder(w).Encode(api.PostgresAppRehearsalCheck{App: "checkout", AppID: appID,
				Scope: api.DefaultEnvScope, SourceDatabaseID: databaseID, Status: "stale", Code: "rehearsal_evidence_too_old",
				Detail: "The receipt is stale.", NextAction: "plan_rehearsal", EvaluatedAt: confirmed,
				MaxAgeSeconds: (24 * time.Hour).Seconds(), LatestAttempt: pass, LastSuccess: pass})
		case "/v1/apps/checkout/postgres/app-recovery-rehearsals/" + probeRunID + "/probe":
			if r.URL.Query().Get("database_id") != databaseID || r.URL.Query().Get("scope") != api.DefaultEnvScope {
				t.Errorf("probe read used the wrong target: %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(api.PostgresAppRehearsalProbe{RunID: probeRunID, App: "checkout",
				AppID: appID, Scope: api.DefaultEnvScope, SourceDatabaseID: databaseID, ProbePath: "/saved-probe",
				ExpectedSHA256: strings.Repeat("c", 64)})
		case "/v1/apps/checkout/postgres/app-recovery-rehearsals/preflight":
			if got := r.URL.Query().Get("point_in_time"); got != point {
				t.Errorf("admission did not receive the confirmed point: %q", got)
			}
			_ = json.NewEncoder(w).Encode(api.PostgresAppRehearsalAdmission{Status: api.PostgresRehearsalApprovalRequired,
				Code: "rehearsal_admission_ready", Detail: "Ready for review.", NextAction: "review_and_submit_rehearsal",
				RuntimeConfigFingerprint: strings.Repeat("e", 64),
				CheckedAt:                confirmed.Add(time.Hour), AppCapacity: &api.PostgresAppRehearsalAppCapacity{Limit: 1, Available: 1}})
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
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
	fixture := []byte("{\"fixture-only-marker\":\"café\"}\n")
	digest := fmt.Sprintf("%x", sha256.Sum256(fixture))
	file := filepath.Join(t.TempDir(), "expected response.json")
	if err := os.WriteFile(file, fixture, 0600); err != nil {
		t.Fatal(err)
	}
	if exit := main.Run([]string{"--json", "postgres", "rehearsal", "plan", databaseID,
		"--app", "checkout", "--scope", "default", "--point-in-time", point, "--path", "/recovery-proof", "--expect-sha256", digest}); exit != 0 {
		t.Fatalf("rehearsal plan exit=%d: %s", exit, &stdout)
	}
	var plan postgresdiagnosis.AppRehearsalPlan
	if err := json.Unmarshal(stdout.Bytes(), &plan); err != nil || plan.Status != "blocked" || plan.Code != "no_serving_release" ||
		plan.ExecutionStatus != "unavailable" || plan.AppID != appID || plan.SourceDatabaseID != databaseID ||
		plan.ExpectedBodySHA256 != digest || plan.ProbePath != "/recovery-proof" {
		t.Fatalf("unexpected rehearsal plan: %s (%v)", &stdout, err)
	}

	serving.Store(true)
	stdout.Reset()
	if exit := main.Run([]string{"--json", "postgres", "rehearsal", "plan", databaseID,
		"--app", "checkout", "--scope", "default", "--point-in-time", "latest", "--path", "/recovery-proof", "--expect-sha256", digest}); exit != 0 {
		t.Fatalf("latest rehearsal plan exit=%d: %s", exit, &stdout)
	}
	if err := json.Unmarshal(stdout.Bytes(), &plan); err != nil || plan.Status != "ready" ||
		plan.ExecutionStatus != api.PostgresRehearsalApprovalRequired || !plan.PointInTime.Equal(confirmed) {
		t.Fatalf("latest plan did not pin the suggested restore point for review: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	base := []string{"--json", "postgres", "rehearsal", "plan", databaseID,
		"--app", "checkout", "--scope", "default", "--point-in-time", "latest"}
	if exit := main.Run(append(slices.Clone(base), "--path", "/recovery-proof", "--expect-body-file", file)); exit != 0 {
		t.Fatalf("file-backed rehearsal plan exit=%d: %s", exit, &stdout)
	}
	var filePlan postgresdiagnosis.AppRehearsalPlan
	if err := json.Unmarshal(stdout.Bytes(), &filePlan); err != nil || filePlan.Status != "ready" ||
		filePlan.AppRehearsalRequest != plan.AppRehearsalRequest || filePlan.ExecutionStatus != plan.ExecutionStatus ||
		strings.Contains(stdout.String(), "fixture-only-marker") || strings.Contains(stdout.String(), "expected response.json") {
		t.Fatalf("file-based plan differs from the digest plan or exposed fixture data: %s (%v)", &stdout, err)
	}

	t.Run("invalid fixtures and conflicting inputs fail before API requests", func(t *testing.T) {
		dir := t.TempDir()
		tooLarge := filepath.Join(dir, "oversized")
		invalidText := filepath.Join(dir, "invalid-utf8")
		if err := os.WriteFile(tooLarge, bytes.Repeat([]byte("a"), api.DeploymentResponseCheckMaxBodyBytes+1), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(invalidText, []byte{0xff}, 0600); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			args []string
		}{
			{"explicit digest", []string{"--path", "/recovery-proof", "--expect-body-file", file, "--expect-sha256", digest}},
			{"reused probe", []string{"--path", "/recovery-proof", "--expect-body-file", file, "--probe-from", "last-passing"}},
			{"missing GET path", []string{"--expect-body-file", file}},
			{"empty file argument", []string{"--path", "/recovery-proof", "--expect-body-file="}},
			{"missing file", []string{"--path", "/recovery-proof", "--expect-body-file", filepath.Join(dir, "missing")}},
			{"directory", []string{"--path", "/recovery-proof", "--expect-body-file", dir}},
			{"oversized file", []string{"--path", "/recovery-proof", "--expect-body-file", tooLarge}},
			{"invalid UTF-8", []string{"--path", "/recovery-proof", "--expect-body-file", invalidText}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				before := requests.Load()
				stdout.Reset()
				if exit := main.Run(append(slices.Clone(base), tc.args...)); exit == 0 || requests.Load() != before {
					t.Fatalf("invalid inputs produced exit %d and %d API requests", exit, requests.Load()-before)
				}
			})
		}
	})

	for _, probeSource := range []string{probeRunID, "last-passing"} {
		stdout.Reset()
		if exit := main.Run([]string{"--json", "postgres", "rehearsal", "plan", databaseID,
			"--app", "checkout", "--scope", "default", "--point-in-time", "latest", "--probe-from", probeSource}); exit != 0 {
			t.Fatalf("reused rehearsal plan with %s exit=%d: %s", probeSource, exit, &stdout)
		}
		if err := json.Unmarshal(stdout.Bytes(), &plan); err != nil || plan.Status != "ready" ||
			plan.ProbeSourceRunID != probeRunID || plan.ProbePath != "/saved-probe" || plan.ExpectedBodySHA256 != strings.Repeat("c", 64) ||
			!plan.PointInTime.Equal(confirmed) {
			t.Fatalf("plan lost the saved probe, its provenance, or restore point: %s (%v)", &stdout, err)
		}
	}
}

func TestPostgresRehearsalVerifyProbeCLI(t *testing.T) {
	const (
		appID         = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		databaseID    = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		bindingID     = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
		deployID      = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
		instanceID    = "cee3fd48-70e6-4f7f-a57a-a0785a8e6a29"
		projectID     = "91bac70e-390d-4835-a7f2-660ff6ef4cec"
		environmentID = "40b650fc-c6df-4d96-b029-bb5fb9ca09da"
		body          = "fixture-only-marker\n"
		path          = "/recovery-proof"
	)
	for _, tc := range []struct {
		name, code, drift    string
		body                 string
		httpStatus           int
		truncated, malformed bool
		exit, reviews, gets  int
	}{
		{name: "exact body", code: "matched", body: body, httpStatus: 200, reviews: 2, gets: 1},
		{name: "missing final newline", code: "body_mismatch", body: strings.TrimSuffix(body, "\n"), httpStatus: 200, exit: 2, reviews: 2, gets: 1},
		{name: "truncated body", code: "body_truncated", body: body, truncated: true, httpStatus: 200, exit: 2, reviews: 2, gets: 1},
		{name: "redirect", code: "http_status", body: body, httpStatus: 302, exit: 2, reviews: 2, gets: 1},
		{name: "replacement environment", drift: "before", exit: 5, reviews: 1},
		{name: "serving release changes during GET", drift: "after", body: body, httpStatus: 200, exit: 5, reviews: 2, gets: 1},
		{name: "invalid digest", malformed: true, exit: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
			if tc.malformed {
				digest = "invalid"
			}
			plan := postgresdiagnosis.AppRehearsalPlan{
				AppRehearsalRequest: postgresdiagnosis.AppRehearsalRequest{
					PointInTime: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC), ProbePath: path, ExpectedBodySHA256: digest,
				},
				Status: "ready", ExecutionStatus: "blocked", App: "checkout", AppID: appID,
				Scope: "staging", ProjectID: projectID, EnvironmentID: environmentID,
				ServingDeploymentID: deployID, ConfigurationHash: strings.Repeat("b", 64), SourceDatabaseID: databaseID,
				SourceBinding: &api.AppResourceInventoryBinding{ID: bindingID, AppID: appID, DatabaseID: databaseID,
					Scope: "staging", EnvironmentKey: "DATABASE_URL"},
			}
			saved, err := json.Marshal(plan)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(t.TempDir(), "plan.json")
			if err := os.WriteFile(file, saved, 0600); err != nil {
				t.Fatal(err)
			}

			var reviews, gets, requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				encode := func(v any) { _ = json.NewEncoder(w).Encode(v) }
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/apps/checkout/release-review":
					if r.URL.Query().Get("environment") != "staging" {
						t.Errorf("review used the wrong environment: %s", r.URL)
					}
					read := reviews.Add(1)
					review := api.AppReleaseReview{AppID: appID, Scope: "staging", ProjectID: projectID, EnvironmentID: environmentID,
						ConfigurationHash: plan.ConfigurationHash, ServingDeploymentIDs: []string{deployID}}
					if tc.drift == "before" {
						review.EnvironmentID = instanceID
					}
					if tc.drift == "after" && read == 2 {
						review.ServingDeploymentIDs = []string{instanceID}
					}
					encode(review)
				case "GET /v1/deployments/" + deployID:
					encode(api.DeploymentResponse{ID: deployID, AppID: appID, Scope: "staging", Status: "live"})
				case "GET /v1/apps/checkout":
					encode(api.AppResponse{ID: appID, Slug: "checkout", ProjectID: projectID})
				case "GET /v1/deployments/response-check/capabilities":
					encode(api.DeploymentResponseCheckCapabilities{ProtocolVersion: api.DeploymentResponseCheckProtocolVersion, Available: true})
				case "POST /v1/apps/checkout/deployments/" + deployID + "/response-check":
					gets.Add(1)
					var got api.DeploymentResponseCheckRequest
					want := api.DeploymentResponseCheckRequest{AppID: appID, Scope: "staging", ProjectID: projectID, EnvironmentID: environmentID, Path: path}
					if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got != want || r.Header.Get("Idempotency-Key") != "" {
						t.Errorf("unexpected native GET request: %+v (%v)", got, err)
					}
					encode(api.DeploymentResponseCheckResult{AppID: appID, Scope: "staging", ProjectID: projectID, EnvironmentID: environmentID,
						DeploymentID: deployID, InstanceID: instanceID, HTTPStatus: tc.httpStatus, Body: tc.body, BodyTruncated: tc.truncated})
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

			stderr, err := os.Create(filepath.Join(t.TempDir(), "probe-error.json"))
			if err != nil {
				t.Fatal(err)
			}
			previousStderr := os.Stderr
			os.Stderr = stderr
			t.Cleanup(func() {
				os.Stderr = previousStderr
				_ = stderr.Close()
			})

			if exit := main.Run([]string{"--json", "postgres", "rehearsal", "verify-probe", "--plan", file}); exit != tc.exit ||
				reviews.Load() != int32(tc.reviews) || gets.Load() != int32(tc.gets) || tc.malformed && requests.Load() != 0 {
				t.Fatalf("exit=%d, reviews=%d, live checks=%d, requests=%d: %s", exit, reviews.Load(), gets.Load(), requests.Load(), &stdout)
			}
			if tc.code != "" {
				var evidence map[string]json.RawMessage
				if err := json.Unmarshal(stdout.Bytes(), &evidence); err != nil || string(evidence["code"]) != fmt.Sprintf("%q", tc.code) ||
					string(evidence["source"]) != `"live_deployment"` || string(evidence["deployment_id"]) != fmt.Sprintf("%q", deployID) ||
					string(evidence["environment_id"]) != fmt.Sprintf("%q", environmentID) ||
					string(evidence["verified"]) != fmt.Sprint(tc.exit == 0) || evidence["body"] != nil || strings.Contains(stdout.String(), "fixture-only-marker") {
					t.Fatalf("incorrect live probe result: %s (%v)", &stdout, err)
				}
			} else if stdout.Len() != 0 {
				t.Fatalf("unverified live evidence leaked to stdout: %s", &stdout)
			}
			if tc.drift != "" {
				if _, err := stderr.Seek(0, 0); err != nil {
					t.Fatal(err)
				}
				var problem api.Problem
				if err := json.NewDecoder(stderr).Decode(&problem); err != nil ||
					problem.Code != "deployment_changed" || problem.Status != http.StatusConflict {
					t.Fatalf("drift lost its machine-readable reason: %+v (%v)", problem, err)
				}
			}
			if after, err := os.ReadFile(file); err != nil || !bytes.Equal(saved, after) {
				t.Fatalf("live verification modified the reviewed plan (%v)", err)
			}
		})
	}
}

func TestPostgresRehearsalPreviewSwitchCLI(t *testing.T) {
	const (
		appID         = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		databaseID    = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		deploymentID  = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
		projectID     = "91bac70e-390d-4835-a7f2-660ff6ef4cec"
		environmentID = "40b650fc-c6df-4d96-b029-bb5fb9ca09da"
		runID         = "bc055def-22ce-4fd0-9a7c-e76073d81aa5"
	)
	point := time.Date(2026, time.December, 13, 13, 23, 45, 123456000, time.FixedZone("UTC+3", 3*60*60))
	pointUTC := "2026-12-13T10:23:45.123456Z"
	for _, tc := range []struct {
		name, scope       string
		replaced, blocked bool
		exit, previews    int
	}{
		{name: "exact named target", scope: "staging", previews: 1},
		{name: "wrong selected scope", scope: "production", exit: 5},
		{name: "replaced environment", scope: "staging", replaced: true, exit: 5},
		{name: "cleanup blocked by authoritative preview", scope: "staging", blocked: true, previews: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var previews, submissions atomic.Int32
			var stale atomic.Bool
			expires := time.Now().UTC().Truncate(time.Second).Add(10 * time.Minute)
			hash := fmt.Sprintf("v1.%d.%s", expires.Unix(), strings.Repeat("a", 64))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				encode := func(out any) { _ = json.NewEncoder(w).Encode(out) }
				if r.Method == http.MethodPost && r.URL.Path == "/v1/apps/checkout/database-switches" {
					submissions.Add(1)
					var req api.CreateDatabaseSwitchRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.DatabaseID != databaseID ||
						req.Name != "orders-recovered" || req.Scope != "staging" || req.PointInTime != pointUTC ||
						req.RehearsalRunID != runID || req.ExpectedPlanHash != hash || req.ExpectedRehearsalTarget == nil ||
						*req.ExpectedRehearsalTarget != (api.DatabaseRestoreSwitchTarget{
							AppID: appID, DeploymentID: deploymentID, ProjectID: projectID, EnvironmentID: environmentID,
						}) {
						t.Errorf("saved plan submitted unexpected inputs: %+v (%v)", req, err)
					}
					if stale.Load() {
						api.WriteProblem(w, api.NewProblem(http.StatusConflict, "restore_switch_plan_changed", "Restore switch plan changed", "The release changed."))
						return
					}
					w.WriteHeader(http.StatusAccepted)
					encode(api.DatabaseSwitch{ID: runID})
					return
				}
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutation: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				switch r.URL.Path {
				case "/v1/apps/checkout/postgres/app-recovery-rehearsals/" + runID:
					receipt := api.PostgresAppRehearsal{
						ID: runID, App: "checkout", Scope: "staging", ProjectID: projectID, EnvironmentID: environmentID,
						SourceDatabaseID: databaseID, PointInTime: point,
					}
					encode(receipt)
				case "/v1/apps/checkout/release-review":
					if r.URL.Query().Get("environment") != "staging" {
						t.Errorf("wrong release scope: %s", r.URL)
					}
					review := api.AppReleaseReview{AppID: appID, Scope: "staging", ProjectID: projectID, EnvironmentID: environmentID}
					if tc.replaced {
						review.EnvironmentID = deploymentID
					}
					encode(review)
				case "/v1/apps/checkout/database-switches/restore-preview":
					previews.Add(1)
					q := r.URL.Query()
					for key, want := range map[string]string{"database_id": databaseID, "scope": "staging",
						"point_in_time": pointUTC, "name": "orders-recovered", "rehearsal_run_id": runID} {
						if q.Get(key) != want {
							t.Errorf("preview query %s = %q, want %q", key, q.Get(key), want)
						}
					}
					matched, finished := true, point.UTC().Add(time.Hour)
					preview := api.DatabaseRestoreSwitchPreview{
						App: "checkout", AppID: appID, Scope: "staging", ServingDeploymentID: deploymentID,
						SourceDatabase: api.ReleaseDatabaseRef{ID: databaseID, Name: "orders"},
						PointInTime:    pointUTC, TargetName: "orders-recovered",
						Status: "ready", Code: "restore_switch_ready", Detail: "Ready for review.",
						Bindings: []api.DatabaseRestoreSwitchBinding{{ID: appID, EnvironmentKey: "DATABASE_URL"}},
						PlanHash: hash, PlanExpiresAt: &expires,
						Rehearsal: &api.DatabaseRestoreSwitchRehearsal{RunID: runID, Status: "matched", Code: "restore_rehearsal_matched",
							Detail: "Passed.", RunStatus: api.APISandboxRunPassed, HTTPStatus: http.StatusOK,
							BodyMatched: &matched, Cleanup: "complete", FinishedAt: &finished},
					}
					if tc.blocked {
						preview.Status, preview.Code = "blocked", "restore_rehearsal_cleanup_pending"
						preview.Rehearsal.Status, preview.Rehearsal.Cleanup = "blocked", "pending"
						preview.PlanHash, preview.PlanExpiresAt = "", nil
					}
					encode(preview)
				default:
					t.Errorf("unexpected read: %s", r.URL)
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
			args := []string{"postgres", "rehearsal", "preview-switch", runID, "--app", "checkout", "--env", tc.scope,
				"--name", "orders-recovered"}
			exit := main.Run(append([]string{"--json"}, args...))
			if exit != tc.exit || previews.Load() != int32(tc.previews) {
				t.Fatalf("exit=%d after %d previews: %s", exit, previews.Load(), &stdout)
			}
			if exit != 0 {
				return
			}
			var preview struct {
				api.DatabaseRestoreSwitchPreview
				SavedPlan *struct {
					Version int `json:"version"`
				} `json:"saved_plan"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &preview); err != nil || preview.Rehearsal == nil ||
				preview.Rehearsal.RunID != runID || preview.PointInTime != pointUTC || (preview.PlanHash == "") != tc.blocked ||
				(preview.SavedPlan == nil) != tc.blocked || preview.SavedPlan != nil && preview.SavedPlan.Version != 1 {
				t.Fatalf("unexpected preview: %s (%v)", &stdout, err)
			}
			original := bytes.Clone(stdout.Bytes())
			planFile := filepath.Join(t.TempDir(), "switch.json")
			writePlan := func(raw []byte) {
				t.Helper()
				if err := os.WriteFile(planFile, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			writePlan(original)
			var stderr string
			apply := func(args []string, wantExit int, wantCode string) {
				t.Helper()
				stdout.Reset()
				errFile, err := os.Create(filepath.Join(filepath.Dir(planFile), "apply.stderr"))
				if err != nil {
					t.Fatal(err)
				}
				previous := os.Stderr
				os.Stderr = errFile
				code := main.Run(append([]string{"--json"}, args...))
				os.Stderr = previous
				_ = errFile.Close()
				raw, err := os.ReadFile(errFile.Name())
				if err != nil {
					t.Fatal(err)
				}
				stderr = string(raw)
				var problem api.Problem
				if code != wantExit || wantCode != "" && (json.Unmarshal(raw, &problem) != nil || problem.Code != wantCode) {
					t.Fatalf("apply exited %d, want %d (%s). stdout=%s stderr=%s", code, wantExit, wantCode, &stdout, stderr)
				}
			}
			restoreArgs := []string{"postgres", "restore", "--plan", planFile, "--no-wait"}
			approved := slices.Concat(restoreArgs, []string{"--yes"})
			if tc.blocked {
				apply(approved, 1, "invalid_restore_switch_plan")
				if submissions.Load() != 0 {
					t.Fatal("blocked preview reached the switch API")
				}
				return
			}
			stdout.Reset()
			if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), "postgres restore "+databaseID) ||
				!strings.Contains(stdout.String(), "--rehearsal-run "+runID+" --plan-hash "+hash) ||
				strings.Contains(stdout.String(), "--yes") {
				t.Fatalf("reviewed application handoff was lost: exit=%d %s", exit, &stdout)
			}
			apply(slices.Concat(approved, []string{"--switch", "other"}), 1, "invalid_request")
			apply(restoreArgs, 1, "invalid_request")
			apply(append([]string{"--org", "other-workspace"}, approved...), 5, "restore_switch_plan_context_mismatch")
			t.Setenv("FAAS_API", server.URL+"/another-installation")
			apply(approved, 5, "restore_switch_plan_context_mismatch")
			t.Setenv("FAAS_API", server.URL)

			expired := expires.Add(-20 * time.Minute)
			expiredPlan := bytes.ReplaceAll(original, []byte(hash), []byte(fmt.Sprintf("v1.%d.%s", expired.Unix(), strings.Repeat("a", 64))))
			expiredPlan = bytes.ReplaceAll(expiredPlan, []byte(expires.Format(time.RFC3339)), []byte(expired.Format(time.RFC3339)))
			writePlan(expiredPlan)
			apply(approved, 5, "restore_switch_plan_expired")
			if submissions.Load() != 0 || !strings.Contains(stderr, "preview-switch "+runID) {
				t.Fatalf("expired plan was submitted or lacks a fresh preview command: %s", stderr)
			}
			writePlan(original)
			stale.Store(true)
			apply(approved, 5, "restore_switch_plan_changed")
			if submissions.Load() != 1 || !strings.Contains(stderr, "preview-switch "+runID) {
				t.Fatalf("stale plan retried or lacks a fresh preview command: %s", stderr)
			}
			stale.Store(false)
			apply(approved, 0, "")
			if submissions.Load() != 2 || previews.Load() != 2 || !strings.Contains(stdout.String(), runID) {
				t.Fatalf("expected a receipt and no automatic refresh: %s", &stdout)
			}
		})
	}
}

func TestPostgresRehearsalRunAndStatusCLI(t *testing.T) {
	t.Run("default scope", func(t *testing.T) {
		testPostgresRehearsalRunAndStatusCLI(t, api.DefaultEnvScope, "", "")
	})
	t.Run("named environment", func(t *testing.T) {
		testPostgresRehearsalRunAndStatusCLI(t, "staging", "91bac70e-390d-4835-a7f2-660ff6ef4cec", "40b650fc-c6df-4d96-b029-bb5fb9ca09da")
	})
}

func testPostgresRehearsalRunAndStatusCLI(t *testing.T, scope, projectID, environmentID string) {
	t.Helper()
	const (
		appID      = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		databaseID = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		bindingID  = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
		releaseID  = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
		runID      = "bbf30ee2-c460-4971-a4c8-ecb375cdfe9a"
	)
	point := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	digest, config, fingerprint := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("e", 64)
	plan := postgresdiagnosis.AppRehearsalPlan{
		App: "checkout", AppID: appID, Scope: scope, ProjectID: projectID, EnvironmentID: environmentID, Status: "ready",
		SourceDatabaseID: databaseID, ServingDeploymentID: releaseID, ConfigurationHash: config,
		Admission: &api.PostgresAppRehearsalAdmission{RuntimeConfigFingerprint: fingerprint},
		SourceBinding: &api.AppResourceInventoryBinding{
			ID: bindingID, DatabaseID: databaseID, AppID: appID, Scope: scope, EnvironmentKey: "DATABASE_URL",
		},
		AppRehearsalRequest: postgresdiagnosis.AppRehearsalRequest{PointInTime: point, ProbePath: "/proof", ExpectedBodySHA256: digest},
	}
	encoded, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(file, encoded, 0600); err != nil {
		t.Fatal(err)
	}
	var puts, gets, submissionProblem atomic.Int32
	var attempted atomic.Value
	var holdStatus, loseSubmission, completeSubmission atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, found := strings.CutPrefix(r.URL.Path, "/v1/apps/checkout/postgres/app-recovery-rehearsals/")
		if !found || !api.ValidPostgresAppRehearsalID(id) || (r.Method != http.MethodPut && id != runID) {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		result := api.PostgresAppRehearsal{ID: id, App: "checkout", SourceDatabaseID: databaseID, DeploymentID: releaseID, PointInTime: point}
		if environmentID != "" {
			result.Scope, result.ProjectID, result.EnvironmentID = scope, projectID, environmentID
			result.SourceStatus = "current"
		}
		switch r.Method {
		case http.MethodPut:
			puts.Add(1)
			attempted.Store(id)
			var request api.StartPostgresAppRehearsalRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !request.Valid() ||
				request.AppID != appID || request.SourceDatabaseID != databaseID || request.SourceBindingID != bindingID ||
				request.DeploymentID != releaseID || request.ConfigurationHash != config || request.RuntimeConfigFingerprint != fingerprint ||
				request.SourceScope() != scope || request.ProjectID != projectID || request.EnvironmentID != environmentID ||
				!request.PointInTime.Equal(point) || request.ExpectedSHA256 != digest || request.ProbePath != "/proof" {
				t.Errorf("approved request did not match the reviewed plan: %+v (%v)", request, err)
			}
			if status := int(submissionProblem.Swap(0)); status != 0 {
				api.WriteProblem(w, api.NewProblem(status, "rehearsal_submission_fixture", "Submission fixture", "The fixture returned a submission problem."))
				return
			}
			if loseSubmission.Swap(false) {
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte("{"))
				return
			}
			if completeSubmission.Load() {
				matched := true
				result.Status, result.Cleanup, result.BodyMatched = "passed", "complete", &matched
				result.HTTPStatus = http.StatusOK
			} else {
				result.Status, result.Cleanup = "queued", "pending"
				w.WriteHeader(http.StatusAccepted)
			}
		case http.MethodGet:
			gets.Add(1)
			if holdStatus.Load() {
				<-r.Context().Done()
				return
			}
			matched := false
			result.Status, result.Cleanup, result.BodyMatched = "failed", "complete", &matched
			result.HTTPStatus, result.FailureCode = http.StatusOK, "rehearsal_http_body_mismatch"
		default:
			t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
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
	args := []string{"--json", "postgres", "rehearsal", "run", "--plan", file, "--run-id", runID}
	if exit := main.Run(args); exit == 0 || puts.Load() != 0 {
		t.Fatalf("unapproved rehearsal submitted: exit %d, writes %d", exit, puts.Load())
	}
	stdout.Reset()
	if exit := main.Run(append(args, "--yes")); exit != 0 || puts.Load() != 1 || !strings.Contains(stdout.String(), `"pending"`) {
		t.Fatalf("submit exit=%d, writes=%d: %s", exit, puts.Load(), &stdout)
	}
	stdout.Reset()
	if exit := main.Run([]string{"--json", "postgres", "rehearsal", "status", runID, "--app", "checkout"}); exit != 0 || gets.Load() != 1 {
		t.Fatalf("status exit=%d, reads=%d: %s", exit, gets.Load(), &stdout)
	}
	var receipt api.PostgresAppRehearsal
	if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil || receipt.Status != "failed" || receipt.Cleanup != "complete" ||
		receipt.BodyMatched == nil || *receipt.BodyMatched || receipt.EnvironmentID != environmentID || receipt.ProjectID != projectID {
		t.Fatalf("status lost the failure, cleanup verdict or environment: %s (%v)", &stdout, err)
	}

	approved := append(args, "--yes")
	for _, extra := range [][]string{{"--timeout", "25m"}, {"--wait", "--timeout", "0s"}} {
		stdout.Reset()
		if exit := main.Run(append(approved, extra...)); exit != 1 || puts.Load() != 1 {
			t.Fatalf("invalid wait submitted: exit=%d, writes=%d", exit, puts.Load())
		}
	}

	checkWait := func(wantStatus, wantVerdict, wantAction string) {
		t.Helper()
		var result struct {
			api.PostgresAppRehearsal
			WaitStatus string `json:"wait_status"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.ID != runID || result.App != "checkout" ||
			result.WaitStatus != wantStatus || result.Status != wantVerdict || result.NextAction != wantAction {
			t.Fatalf("unexpected wait receipt: %s (%v)", &stdout, err)
		}
		if wantStatus == "complete" && (result.Cleanup != "complete" || result.EnvironmentID != environmentID) {
			t.Fatalf("final receipt lost cleanup or environment identity: %s", &stdout)
		}
	}

	stdout.Reset()
	if exit := main.Run(append(approved, "--wait")); exit != 2 || puts.Load() != 2 || gets.Load() != 2 {
		t.Fatalf("run wait did not return the HTTP failure: exit=%d, writes=%d, reads=%d: %s", exit, puts.Load(), gets.Load(), &stdout)
	}
	checkWait("complete", "failed", "")

	stdout.Reset()
	holdStatus.Store(true)
	if exit := main.Run(append(approved, "--wait", "--timeout", "1s")); exit != 3 || puts.Load() != 3 {
		t.Fatalf("run wait did not time out after accepting the run: exit=%d, writes=%d: %s", exit, puts.Load(), &stdout)
	}
	checkWait("timed_out", "queued", "resume_status")
	holdStatus.Store(false)

	stdout.Reset()
	if exit := main.Run([]string{"--json", "postgres", "rehearsal", "status", runID, "--app", "checkout", "--wait"}); exit != 2 || puts.Load() != 3 {
		t.Fatalf("status did not resume the timed-out run without a new write: exit=%d, writes=%d: %s", exit, puts.Load(), &stdout)
	}
	checkWait("complete", "failed", "")

	stdout.Reset()
	reads := gets.Load()
	loseSubmission.Store(true)
	if exit := main.Run(append(approved, "--wait")); exit == 0 || puts.Load() != 4 || gets.Load() != reads {
		t.Fatalf("unconfirmed submission looked accepted: exit=%d, writes=%d, reads=%d: %s", exit, puts.Load(), gets.Load(), &stdout)
	}
	checkWait("submission_unconfirmed", "", "retry_submission")

	stdout.Reset()
	completeSubmission.Store(true)
	if exit := main.Run(append(approved, "--wait")); exit != 0 || puts.Load() != 5 || gets.Load() != reads {
		t.Fatalf("retry did not reuse a completed receipt: exit=%d, writes=%d, reads=%d: %s", exit, puts.Load(), gets.Load(), &stdout)
	}
	checkWait("complete", "passed", "")

	automatic := []string{"--json", "postgres", "rehearsal", "run", "--plan", file, "--yes"}
	for _, status := range []int{0, http.StatusRequestTimeout} {
		stdout.Reset()
		if status == 0 {
			loseSubmission.Store(true)
		} else {
			submissionProblem.Store(int32(status))
		}
		if exit := main.Run(automatic); exit == 0 || gets.Load() != reads {
			t.Fatalf("unconfirmed submission looked accepted: exit=%d reads=%d", exit, gets.Load())
		}
		var result struct {
			ID         string `json:"id"`
			WaitStatus string `json:"wait_status"`
			NextAction string `json:"next_action"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil ||
			!api.ValidPostgresAppRehearsalID(result.ID) || result.ID != attempted.Load() || result.ID == runID ||
			result.WaitStatus != "submission_unconfirmed" || result.NextAction != "retry_submission" {
			t.Fatalf("lost the generated retry ID after status %d: %s (%v)", status, &stdout, err)
		}
	}
	stdout.Reset()
	submissionProblem.Store(http.StatusConflict)
	if exit := main.Run(automatic); exit == 0 || stdout.Len() != 0 {
		t.Fatalf("a rejected submission produced a recovery receipt: exit=%d output=%s", exit, &stdout)
	}
}

func TestPostgresRehearsalWaitCLI(t *testing.T) {
	const runID = "bbf30ee2-c460-4971-a4c8-ecb375cdfe9a"
	point := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	matched, mismatch := true, false
	for _, tc := range []struct {
		name, status, cleanup, budget, waitStatus string
		bodyMatched                               *bool
		failureCode, sourceStatus                 string
		terminalAfterFirstRead                    bool
		exit                                      int
	}{
		{"success waits for cleanup", "passed", "complete", "8s", "complete", &matched, "", "", true, 0},
		{"failed check", "failed", "complete", "5s", "complete", &mismatch, "rehearsal_http_body_mismatch", "", false, 2},
		{"timeout keeps verdict", "passed", "pending", "1s", "timed_out", &matched, "", "", false, 3},
		{"source review retries then reports drift", "passed", "complete", "8s", "complete", &matched, "", "changed", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/checkout/postgres/app-recovery-rehearsals/"+runID {
					t.Errorf("unexpected wait request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				cleanup, sourceStatus := tc.cleanup, tc.sourceStatus
				if reads.Add(1) == 1 && tc.terminalAfterFirstRead {
					if sourceStatus == "" {
						cleanup = "pending"
					} else {
						sourceStatus = "unavailable"
					}
				}
				receipt := api.PostgresAppRehearsal{ID: runID, App: "checkout", PointInTime: point,
					Status: tc.status, Cleanup: cleanup, HTTPStatus: http.StatusOK, BodyMatched: tc.bodyMatched, FailureCode: tc.failureCode,
					SourceStatus: sourceStatus}
				if sourceStatus == "changed" {
					receipt.SourceCode, receipt.NextAction = "rehearsal_environment_changed", "refresh_rehearsal_plan"
				}
				if tc.failureCode != "" {
					receipt.FailurePhase, receipt.NextAction = "probe", "review_http_check"
				}
				_ = json.NewEncoder(w).Encode(receipt)
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var stdout bytes.Buffer
			previous := *main.OsStdout
			*main.OsStdout = &stdout
			t.Cleanup(func() { *main.OsStdout = previous })
			exit := main.Run([]string{"--json", "postgres", "rehearsal", "status", runID, "--app", "checkout", "--wait", "--timeout", tc.budget})
			var receipt struct {
				api.PostgresAppRehearsal
				WaitStatus string `json:"wait_status"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil || exit != tc.exit ||
				receipt.WaitStatus != tc.waitStatus || receipt.Status != tc.status || receipt.Cleanup != tc.cleanup ||
				receipt.SourceStatus != tc.sourceStatus {
				t.Fatalf("wait exit=%d receipt=%s (%v)", exit, &stdout, err)
			}
			if tc.terminalAfterFirstRead && reads.Load() < 2 {
				t.Fatal("returned before cleanup or source verification completed")
			}
			if tc.exit == 3 && receipt.NextAction != "resume_status" {
				t.Fatalf("timeout did not tell the caller how to resume: %s", &stdout)
			}
			if tc.failureCode != "" && (receipt.FailurePhase != "probe" || receipt.NextAction != "review_http_check") {
				t.Fatalf("failed check lost its phase or next action: %s", &stdout)
			}
			if tc.sourceStatus == "changed" && (!receipt.HTTPCheckPassed() || receipt.NextAction != "refresh_rehearsal_plan") {
				t.Fatalf("stale source lost its historical verdict or next action: %s", &stdout)
			}
		})
	}
}

func TestPostgresRehearsalCheckCLI(t *testing.T) {
	const (
		appID         = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		projectID     = "91bac70e-390d-4835-a7f2-660ff6ef4cec"
		environmentID = "40b650fc-c6df-4d96-b029-bb5fb9ca09da"
		databaseID    = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		runID         = "bbf30ee2-c460-4971-a4c8-ecb375cdfe9a"
	)
	var pending atomic.Bool
	matched, age := true, float64(3600)
	at := time.Now().UTC().Truncate(time.Second)
	finished := at.Add(-time.Hour)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("evidence check tried to write: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/checkout":
			_ = json.NewEncoder(w).Encode(api.AppResponse{ID: appID, Slug: "checkout", Type: "app", ProjectID: projectID})
		case "/v1/postgres/databases/" + databaseID + "/bindings":
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresBindingList{Items: []api.ManagedPostgresBinding{
				{AppID: appID, DatabaseID: databaseID, Scope: "staging", State: "ready"},
			}})
		case "/v1/apps/checkout/postgres/app-recovery-rehearsals/check":
			q := r.URL.Query()
			if q.Get("scope") != "staging" || q.Get("database_id") != databaseID || q.Get("max_age") != (24*time.Hour).String() {
				t.Errorf("evidence check did not pin the selected scope, database and age: %s", r.URL)
			}
			pass := api.PostgresAppRehearsal{ID: runID, App: "checkout", Scope: "staging", ProjectID: projectID, EnvironmentID: environmentID,
				SourceDatabaseID: databaseID, SourceStatus: "current", Status: "passed", Cleanup: "complete",
				HTTPStatus: http.StatusOK, BodyMatched: &matched, CreatedAt: finished.Add(-time.Minute), FinishedAt: &finished}
			out := api.PostgresAppRehearsalCheck{App: "checkout", AppID: appID, Scope: "staging", ProjectID: projectID, EnvironmentID: environmentID,
				SourceDatabaseID: databaseID, Passed: true, Status: "passed", Code: "rehearsal_evidence_passed", Detail: "Current evidence.",
				NextAction: "none", EvaluatedAt: at, MaxAgeSeconds: (24 * time.Hour).Seconds(), EvidenceRunID: runID,
				EvidenceAgeSeconds: &age, LatestAttempt: &pass, LastSuccess: &pass}
			if pending.Load() {
				later := pass
				later.ID, later.Status, later.Cleanup = "7e064376-dad4-4d80-9f88-4e28010137fe", "running", "pending"
				later.CreatedAt, later.FinishedAt, later.HTTPStatus, later.BodyMatched = at, nil, 0, nil
				out.LatestAttempt, out.EvidenceRunID, out.EvidenceAgeSeconds = &later, "", nil
				out.Passed, out.Status, out.Code, out.NextAction = false, "pending", "rehearsal_evidence_pending", "wait_for_rehearsal"
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			t.Errorf("unexpected evidence check endpoint: %s", r.URL)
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

	args := []string{"--json", "postgres", "rehearsal", "check", databaseID, "--app", "checkout", "--env", "staging", "--max-age", "24h"}
	for _, tc := range []struct {
		status string
		exit   int
	}{{"passed", 0}, {"pending", 1}} {
		pending.Store(tc.exit != 0)
		stdout.Reset()
		exit := main.Run(args)
		var out api.PostgresAppRehearsalCheck
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || exit != tc.exit || out.Status != tc.status ||
			out.LastSuccess == nil || out.LastSuccess.ID != runID {
			t.Fatalf("check exit=%d receipt=%s (%v)", exit, &stdout, err)
		}
		if tc.exit == 0 && out.EvidenceRunID != runID || tc.exit != 0 && (out.EvidenceRunID != "" || out.LatestAttempt == nil || out.LatestAttempt.ID == runID) {
			t.Fatalf("check qualified the wrong attempt: %+v", out)
		}
	}
}
