package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentPostgresPromotionBackupHandoff(t *testing.T) {
	const (
		destination = "/v1/projects/shop/environments/production"
		databaseID  = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
		batchID     = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
		operationID = "d38e23e3-63d7-4827-9f8d-58db07b794e2"
		archiveID   = "6fc50af6-56e0-496d-9ac8-48bc8747b380"
		runID       = "e0e6e05a-761b-4403-bcf9-be3dde9ac415"
		approvalID  = "e7d7621e-46a6-44f2-a605-2fb366aeb2e4"
		credential  = "retained-browser-approval-credential"
	)
	fixture, _ := newEnvironmentFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	expiry := now.Add(5 * time.Minute)
	digest := strings.Repeat("b", 64)
	policy := api.ProjectPromotionBackupPolicy{Revision: 1, MaxAgeSeconds: 86400}
	bindings := []api.ProjectPromotionRecoveryBinding{{AppID: "app-one", WorkloadSlug: "alpha", BindingID: "binding-one", EnvironmentKey: "DATABASE_URL"}}
	plan := api.ProjectEnvironmentBackupBatchPlan{
		BatchID: batchID, PlanDigest: digest, ProjectSlug: "shop", ProjectID: fixture.projectID, Environment: "production", EnvironmentID: fixture.productionID,
		Policy: policy, Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "alpha", AppID: "app-one"}},
		Databases: []api.ProjectEnvironmentBackupBatchDatabase{{
			DatabaseID: databaseID, Bindings: bindings, Action: "refresh", Code: "backup_archive_stale",
			Plan: &api.ManagedPostgresBackupRefreshPlan{DatabaseID: databaseID, BucketAppID: "app-one", BucketID: "bucket-one", PlanDigest: digest},
		}},
	}
	report := func(ready bool, current api.ProjectPromotionBackupPolicy) api.ProjectEnvironmentBackupCheckResponse {
		check := api.ManagedPostgresBackupCheck{
			DatabaseID: databaseID, EvaluatedAt: now, MaxAgeSeconds: float64(current.MaxAgeSeconds),
			LatestArchiveID: "replacement-unverified", Status: "unverified", Code: "backup_verification_missing", Detail: "The new archive needs verification.",
		}
		result := api.ProjectEnvironmentBackupCheckResponse{
			ProjectSlug: plan.ProjectSlug, ProjectID: plan.ProjectID, Environment: plan.Environment, EnvironmentID: plan.EnvironmentID,
			EvaluatedAt: now, InventoryComplete: true, Status: "blocked", Code: "environment_backup_check_blocked",
			MaxAgeSeconds: check.MaxAgeSeconds, MaxAgeSource: "policy", Policy: &current, Workloads: plan.Workloads,
		}
		if ready {
			capture, delivery, checked := now.Add(-time.Hour), now.Add(-30*time.Minute), now.Add(-time.Minute)
			age := now.Sub(capture).Seconds()
			check.Passed, check.LatestArchiveID, check.Status, check.Code, check.Detail = true, archiveID, "passed", "backup_archive_fresh", "The archive is verified."
			check.CapturedAt, check.LastDeliveredAt, check.CheckedAt, check.ArchiveAgeSeconds = &capture, &delivery, &checked, &age
			check.LastPassed = &api.ManagedPostgresBackupVerification{
				DatabaseID: databaseID, ArchiveID: archiveID, RunID: runID, State: "passed",
				CapturedAt: &capture, DeliveredAt: delivery, CheckedAt: &checked, FinishedAt: &checked,
			}
			deadline := capture.Add(time.Duration(current.MaxAgeSeconds) * time.Second)
			remaining := deadline.Sub(now).Seconds()
			result.Status, result.Code = "ready", "environment_backup_check_passed"
			result.FreshUntil, result.SecondsRemaining, result.FirstExpiringDatabaseID = &deadline, &remaining, databaseID
		}
		check.Action = check.ReadOnlyAction("")
		result.Databases = []api.ProjectEnvironmentBackupDatabase{{BackupCheck: check, Bindings: bindings}}
		result.NextSteps = result.BackupNextSteps()
		return result
	}

	type submission struct {
		key  string
		body api.PromoteProjectEnvironmentRequest
	}
	var mutex sync.Mutex
	var approved, finished, newArchive, stalePlan, expiredApproval, changedPolicy bool
	var submissions []submission
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mutex.Lock()
		defer mutex.Unlock()
		current := policy
		if changedPolicy {
			current.Revision++
		}
		switch r.URL.Path {
		case destination:
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentResponse{ID: fixture.productionID, ProjectID: fixture.projectID,
				Slug: "production", Protected: true, PromotionBackupPolicy: &current})
		case destination + "/promotion-preview", "/v1/projects/shop/environments/staging/promotion-preview":
			hash, from, to := fixture.hash, "staging", "production"
			if stalePlan {
				hash = strings.Repeat("f", 64)
			}
			if strings.Contains(r.URL.Path, "/staging/") {
				from, to = to, from
			}
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentPromotionPreviewResponse{
				ProjectSlug: "shop", FromEnvironment: from, ToEnvironment: to, ApprovalRequired: true,
				CanPromote: true, PromotionHash: hash, PromotionToken: "original-preview", PromotionBackupPolicy: &current,
			})
		case destination + "/approval-requests/exchange":
			if !approved || r.Method != http.MethodPost {
				t.Errorf("unexpected approval exchange: %s", r.Method)
			}
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentApprovalResponse{
				ApprovalID: approvalID, ApprovalToken: credential, Environment: "production", TokenKind: "promotion", ExpiresAt: expiry.Format(time.RFC3339),
			})
		case destination + "/approvals/" + approvalID:
			status := "pending"
			if expiredApproval {
				status = "expired"
			}
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentApprovalStatusResponse{
				ApprovalID: approvalID, Environment: "production", TokenKind: "promotion", ExpiresAt: expiry.Format(time.RFC3339), Status: status,
			})
		case destination + "/backup-check":
			_ = json.NewEncoder(w).Encode(report(finished && !newArchive, current))
		case destination + "/backup-refreshes/" + batchID:
			if r.Method != http.MethodGet {
				t.Errorf("handoff called the batch with %s", r.Method)
			}
			batch := api.ProjectEnvironmentBackupBatch{
				Plan: plan, State: "running", CreatedAt: now,
				Items: []api.ProjectEnvironmentBackupBatchItem{{DatabaseID: databaseID, OperationID: operationID}},
			}
			if finished {
				evidence := report(!newArchive, current)
				batch.State, batch.FinishedAt, batch.Check = "finished", &now, &evidence
				batch.Items[0].Refresh = &api.ProjectEnvironmentBackupRefreshStatus{OperationID: operationID, State: "passed", ArchiveID: archiveID}
			}
			_ = json.NewEncoder(w).Encode(batch)
		case destination + "/promote":
			attempt := submission{key: r.Header.Get("Idempotency-Key")}
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&attempt.body) != nil || finished && !newArchive {
				t.Errorf("unexpected promotion admission call")
			}
			submissions = append(submissions, attempt)
			problem := api.NewProblem(http.StatusConflict, api.CodePromotionBackupRequired, "Backup required", "The current archive needs verification.")
			problem.PromotionBackupGate = &api.ProjectPromotionBackupGate{Policy: current, Status: "blocked"}
			api.WriteProblem(w, problem)
		default:
			fixture.serve(w, r)
		}
	}))
	t.Cleanup(backend.Close)
	store, _, _ := testStateStore(t)
	opts := environmentTestOptions(backend, true)
	opts.planStore, opts.planNamespace = store, "backup-handoff"
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeDeployWrite, api.ScopeManagedPostgresRead, api.ScopeManagedPostgresManage, api.ScopeStorageManage}
	session, ctx := connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	promotionID := environmentPlanID(t, callTool(t, ctx, session, "gregale_plan_environment_promotion", environmentPlanArgs(), false))
	apply := applyEnvironmentPromotionArgs{PlanID: promotionID}
	pending := callTool(t, ctx, session, applyEnvironmentPromotionTool, apply, false)
	if string(pending["status"]) != `"approval_pending"` {
		t.Fatalf("expected browser approval: %v", pending)
	}
	mutex.Lock()
	approved = true
	mutex.Unlock()
	refused := callTool(t, ctx, session, applyEnvironmentPromotionTool, apply, true)
	if string(refused["code"]) != `"promotion_backup_required"` {
		t.Fatalf("initial apply did not encounter the backup gate: %v", refused)
	}

	// Rebuild the MCP server from the encrypted connection state.
	session, ctx = connectConfiguredTestServer(t, backend, opts, "2026-07-28")
	statusArgs := map[string]any{"project": "shop", "environment": "production", "batch_id": batchID, "promotion_plan_id": promotionID}
	get := func(action, code string) (environmentPromotionBackupHandoff, map[string]json.RawMessage) {
		t.Helper()
		out := callTool(t, ctx, session, getEnvironmentBackupBatchTool, statusArgs, false)
		raw, _ := json.Marshal(out)
		var handoff environmentPromotionBackupHandoff
		if err := json.Unmarshal(out["promotion_handoff"], &handoff); err != nil || handoff.Action != action ||
			handoff.Code != code || handoff.PlanID != promotionID || strings.Contains(string(raw), credential) {
			t.Fatalf("unexpected handoff: %s (%v)", raw, err)
		}
		return handoff, out
	}
	_, waiting := get("wait", "environment_backup_check_blocked")
	if !strings.Contains(string(waiting["backup_check"]), "backup_verification_missing") {
		t.Fatalf("waiting handoff lost the database reason: %v", waiting)
	}
	mutex.Lock()
	finished = true
	mutex.Unlock()
	retry, _ := get("retry", "backups_ready")
	if retry.Tool != applyEnvironmentPromotionTool || !reflect.DeepEqual(retry.Arguments, map[string]any{"plan_id": promotionID}) ||
		retry.FreshUntil == nil || !retry.FreshUntil.Equal(now.Add(23*time.Hour)) || retry.RetryUntil == nil || !retry.RetryUntil.Equal(expiry) {
		t.Fatalf("retry did not preserve the plan and bounded readiness: %+v", retry)
	}
	mutex.Lock()
	if len(submissions) != 1 {
		t.Fatalf("read-only handoff submitted a promotion: %+v", submissions)
	}
	newArchive = true
	mutex.Unlock()
	refused = callTool(t, ctx, session, retry.Tool, retry.Arguments, true)
	if string(refused["code"]) != `"promotion_backup_required"` {
		t.Fatalf("new delivery did not fence the original retry: %v", refused)
	}
	get("wait", "environment_backup_check_blocked")
	mutex.Lock()
	if len(submissions) != 2 || submissions[0] != submissions[1] || submissions[1].key == "" ||
		submissions[1].body.ApprovalToken != credential || submissions[1].body.PromotionToken != "original-preview" {
		t.Fatal("retry changed the original request, key, or private approval")
	}
	newArchive, stalePlan = false, true
	mutex.Unlock()
	get("replan", "plan_stale")
	mutex.Lock()
	stalePlan, changedPolicy = false, true
	mutex.Unlock()
	get("replan", "backup_policy_changed")
	mutex.Lock()
	changedPolicy, expiredApproval = false, true
	mutex.Unlock()
	get("renew_approval", "approval_expired")

	otherPlan := callTool(t, ctx, session, "gregale_plan_environment_promotion", planEnvironmentPromotionArgs{
		Project: "shop", FromEnvironment: "production", ToEnvironment: "staging", Reason: "review a separate promotion destination",
	}, false)
	statusArgs["promotion_plan_id"] = environmentPlanID(t, otherPlan)
	denied := callTool(t, ctx, session, getEnvironmentBackupBatchTool, statusArgs, true)
	if string(denied["code"]) != `"invalid_plan"` || len(denied["promotion_handoff"]) != 0 {
		t.Fatalf("another destination's plan produced a handoff: %v", denied)
	}
}
