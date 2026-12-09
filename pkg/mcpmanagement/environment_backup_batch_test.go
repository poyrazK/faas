package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentPostgresBackupBatchApprovalReplay(t *testing.T) {
	const batchID = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const operationID = "d38e23e3-63d7-4827-9f8d-58db07b794e2"
	const target = "/v1/projects/shop/environments/production"
	digest := strings.Repeat("b", 64)
	now := time.Now().UTC()
	expires := now.Add(time.Hour)
	plan := api.ProjectEnvironmentBackupBatchPlan{
		IncludeAtRisk: true, BatchID: batchID, PlanDigest: digest, ProjectSlug: "shop", ProjectID: "project-one", Environment: "production", EnvironmentID: "env-production",
		Policy:    api.ProjectPromotionBackupPolicy{Revision: 1, MaxAgeSeconds: 86400},
		Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "alpha", AppID: "app-one"}},
		Databases: []api.ProjectEnvironmentBackupBatchDatabase{{
			DatabaseID: databaseID, Action: "refresh", Code: api.BackupScheduleStartsAfterExpiry, FreshUntil: &expires,
			Bindings: []api.ProjectPromotionRecoveryBinding{{AppID: "app-one", WorkloadSlug: "alpha", EnvironmentKey: "DATABASE_URL", BindingID: "binding"}},
			Plan:     &api.ManagedPostgresBackupRefreshPlan{DatabaseID: databaseID, PlanDigest: digest, BucketID: "bucket-id", BucketAppID: "app-one", NextRunAt: expires.Add(time.Hour)},
		}},
	}
	batch := api.ProjectEnvironmentBackupBatch{
		Plan: plan, State: "awaiting_resume", CreatedAt: now,
		Items: []api.ProjectEnvironmentBackupBatchItem{{DatabaseID: databaseID, OperationID: operationID}},
	}
	progress := batch.ProgressAt(now)
	progress.EstimateStatus, progress.EstimateReason = "unknown", "awaiting_resume"
	batch.Progress = &progress
	check := api.ProjectEnvironmentBackupCheckResponse{
		ProjectSlug: plan.ProjectSlug, ProjectID: plan.ProjectID, Environment: plan.Environment, EnvironmentID: plan.EnvironmentID,
		EvaluatedAt: now, Status: "not_applicable", Code: "environment_backup_check_no_bindings",
		InventoryComplete: true, MaxAgeSource: "policy", MaxAgeSeconds: 86400, Policy: &plan.Policy,
		Workloads: plan.Workloads, Databases: []api.ProjectEnvironmentBackupDatabase{},
	}
	fixture, _ := newEnvironmentFixture(t)
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case target + "/backup-check":
			_ = json.NewEncoder(w).Encode(check)
		case target + "/backup-refreshes/plan":
			if r.URL.Query().Get("include_at_risk") != "true" {
				t.Errorf("proactive plan request lost its selection: %s", r.URL)
			}
			_ = json.NewEncoder(w).Encode(plan)
		case target + "/backup-refreshes/" + batchID:
			if r.Method == http.MethodGet {
				if attempts.Load() < 2 {
					api.WriteProblem(w, api.NewProblem(http.StatusNotFound, "not_found", "Batch not found", "Preview only."))
					return
				}
			} else {
				var request api.StartProjectEnvironmentBackupBatchRequest
				if err := json.NewDecoder(r.Body).Decode(&request); r.Method != http.MethodPost || err != nil || request.PlanDigest != digest || !request.IncludeAtRisk {
					t.Errorf("unexpected batch apply: %s %+v (%v)", r.Method, request, err)
				}
				if attempts.Add(1) == 1 {
					p := api.NewProblem(http.StatusPreconditionRequired, api.CodeApprovalRequired, "Approval required", "Review this backup batch.")
					p.AgentApproval = &api.AgentApprovalPendingInfo{ID: "batch-approval", Category: api.AgentApprovalProduction, ReviewURL: "https://gregale.dev/cli-auth?agent_approval=batch-approval"}
					api.WriteProblem(w, p)
					return
				}
			}
			_ = json.NewEncoder(w).Encode(batch)
		default:
			fixture.serve(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	opts := environmentTestOptions(srv, true)
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead, api.ScopeManagedPostgresManage, api.ScopeStorageManage}
	session, ctx := connectConfiguredTestServer(t, srv, opts, "2026-07-28")
	args := map[string]any{"project": "shop", "environment": "production", "include_at_risk": true}
	review := callTool(t, ctx, session, planEnvironmentBackupBatchTool, args, false)
	args["batch_id"], args["plan_digest"] = review["batch_id"], review["plan_digest"]
	pending := callTool(t, ctx, session, applyEnvironmentBackupBatchTool, args, true)
	var recovery Recovery
	if err := json.Unmarshal(pending["recovery"], &recovery); err != nil || recovery.Tool != waitForApprovalTool || !recovery.ReuseInputs || attempts.Load() != 1 {
		t.Fatalf("missing human approval handoff: %v", pending)
	}
	for range 2 {
		result := callTool(t, ctx, session, applyEnvironmentBackupBatchTool, args, false)
		if string(result["state"]) != `"awaiting_resume"` || !strings.Contains(string(result["items"]), operationID) {
			t.Fatalf("apply lost the durable child identity: %v", result)
		}
	}
	delete(args, "plan_digest")
	delete(args, "include_at_risk")
	result := callTool(t, ctx, session, getEnvironmentBackupBatchTool, args, false)
	var status api.ProjectEnvironmentBackupBatchProgress
	if err := json.Unmarshal(result["progress"], &status); err != nil || status.EstimateStatus != "unknown" ||
		status.EstimateReason != "awaiting_resume" || status.TotalDatabases != 1 ||
		status.EarliestReviewedExpiry == nil || !status.EarliestReviewedExpiry.Equal(expires) {
		t.Fatalf("status lost structured progress: %v (%v)", result, err)
	}
	if !strings.Contains(string(result["items"]), operationID) || attempts.Load() != 3 {
		t.Fatalf("status changed the batch: %v", result)
	}
}
