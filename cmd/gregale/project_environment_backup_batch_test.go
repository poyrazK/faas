package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectEnvironmentBackupBatchCLI(t *testing.T) {
	resetJSONOut(t)
	oldOut, oldErr, oldJSON := osStdout, osStderr, jsonOutput
	var out, errOut bytes.Buffer
	osStdout, osStderr, jsonOutput = &out, &errOut, true
	t.Cleanup(func() { osStdout, osStderr, jsonOutput = oldOut, oldErr, oldJSON })

	const target = "/v1/projects/shop/environments/production/backup-refreshes/"
	const batchID = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const operationID = "d38e23e3-63d7-4827-9f8d-58db07b794e2"
	digest := strings.Repeat("a", 64)
	now := time.Now().UTC()
	plan := api.ProjectEnvironmentBackupBatchPlan{
		BatchID: batchID, PlanDigest: digest, ProjectSlug: "shop", ProjectID: "project-id", Environment: "production", EnvironmentID: "environment-id",
		Policy:    api.ProjectPromotionBackupPolicy{Revision: 1, MaxAgeSeconds: 86400},
		Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "api", AppID: "app-id"}},
		Databases: []api.ProjectEnvironmentBackupBatchDatabase{{
			DatabaseID: databaseID, Action: "refresh", Code: "backup_archive_stale",
			Bindings: []api.ProjectPromotionRecoveryBinding{{WorkloadSlug: "api", AppID: "app-id", BindingID: "binding", EnvironmentKey: "DATABASE_URL"}},
			Plan: &api.ManagedPostgresBackupRefreshPlan{
				DatabaseID: databaseID, PlanDigest: digest, BucketID: "bucket-id", BucketAppID: "app-id", DailyAtUTC: "03:00",
			},
		}},
	}
	batch := api.ProjectEnvironmentBackupBatch{
		Plan: plan, State: "waiting", Code: "queued", CreatedAt: now,
		Items: []api.ProjectEnvironmentBackupBatchItem{{DatabaseID: databaseID, OperationID: operationID}},
	}
	completed := api.ProjectEnvironmentBackupBatch{
		Plan: plan, State: "finished", CreatedAt: now, FinishedAt: &now,
		Items: []api.ProjectEnvironmentBackupBatchItem{{
			DatabaseID: databaseID, OperationID: operationID,
			Refresh: &api.ProjectEnvironmentBackupRefreshStatus{OperationID: operationID, State: "passed", ArchiveID: "6fc50af6-56e0-496d-9ac8-48bc8747b380"},
		}},
		Check: &api.ProjectEnvironmentBackupCheckResponse{
			ProjectSlug: plan.ProjectSlug, ProjectID: plan.ProjectID, Environment: plan.Environment, EnvironmentID: plan.EnvironmentID,
			EvaluatedAt: now, Status: "not_applicable", Code: "environment_backup_check_no_bindings",
			InventoryComplete: true, MaxAgeSource: "policy", MaxAgeSeconds: 86400, Policy: &plan.Policy,
			Workloads: []api.ProjectEnvironmentBackupWorkload{}, Databases: []api.ProjectEnvironmentBackupDatabase{},
		},
	}
	var applies atomic.Int32
	var finishOnPoll atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == target+"plan":
			writeJSONTest(w, plan)
		case r.Method == http.MethodGet && r.URL.Path == target+batchID:
			if finishOnPoll.Load() {
				writeJSONTest(w, completed)
				return
			}
			writeJSONTest(w, batch)
		case r.Method == http.MethodPost && r.URL.Path == target+batchID:
			applies.Add(1)
			var request api.StartManagedPostgresBackupRefreshRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.PlanDigest != digest {
				t.Errorf("unexpected apply body: %+v (%v)", request, err)
			}
			writeJSONTest(w, batch)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	run := func(mode string, args ...string) int {
		out.Reset()
		errOut.Reset()
		return cmdProjectsEnvironments(append([]string{"backup-refresh", mode, "shop", "production"}, args...))
	}
	if code := run("plan"); code != 0 || !strings.Contains(out.String(), batchID) {
		t.Fatalf("plan: exit=%d, stdout=%s, stderr=%s", code, &out, &errOut)
	}
	if code := run("apply", batchID, "--plan-digest", digest); code == 0 || applies.Load() != 0 {
		t.Fatalf("apply bypassed confirmation: exit=%d, requests=%d", code, applies.Load())
	}
	for range 2 {
		if code := run("apply", batchID, "--plan-digest", digest, "--yes"); code != 0 || !strings.Contains(out.String(), operationID) {
			t.Fatalf("apply: exit=%d, stdout=%s, stderr=%s", code, &out, &errOut)
		}
	}
	if code := run("status", batchID); code != 0 || !strings.Contains(out.String(), "queued") || applies.Load() != 2 {
		t.Fatalf("status: exit=%d, stdout=%s, stderr=%s, applies=%d", code, &out, &errOut, applies.Load())
	}
	finishOnPoll.Store(true)
	if code := run("apply", batchID, "--plan-digest", digest, "--yes", "--wait", "--timeout", "15s"); code != 0 ||
		applies.Load() != 3 || !strings.Contains(out.String(), "finished") {
		t.Fatalf("wait should poll without advancing: exit=%d, stdout=%s, stderr=%s, applies=%d", code, &out, &errOut, applies.Load())
	}

}
