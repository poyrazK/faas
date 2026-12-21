package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentPostgresPromotionBackupHandoff(t *testing.T) {
	t.Run("batch", func(t *testing.T) {
		testEnvironmentPostgresPromotionBackupHandoff(t, false)
	})
	t.Run("schedule_recovery", func(t *testing.T) {
		testEnvironmentPostgresPromotionBackupHandoff(t, true)
	})
}

func testEnvironmentPostgresPromotionBackupHandoff(t *testing.T, scheduleRecovery bool) {
	t.Helper()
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
	fixture := &environmentFixture{
		projectID: uuid.NewString(), productionID: uuid.NewString(), stagingID: uuid.NewString(),
		hash: strings.Repeat("a", 64), appID: uuid.NewString(), account: "account-one",
	}
	now := time.Now().UTC().Truncate(time.Second)
	expiry := now.Add(5 * time.Minute)
	digest := strings.Repeat("b", 64)
	policy := api.ProjectPromotionBackupPolicy{Revision: 1, MaxAgeSeconds: 86400}
	bindings := []api.ProjectPromotionRecoveryBinding{{AppID: fixture.appID, WorkloadSlug: "alpha", BindingID: "binding-one", EnvironmentKey: "DATABASE_URL"}}
	plan := api.ProjectEnvironmentBackupBatchPlan{
		BatchID: batchID, PlanDigest: digest, ProjectSlug: "shop", ProjectID: fixture.projectID, Environment: "production", EnvironmentID: fixture.productionID,
		Policy: policy, Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "alpha", AppID: fixture.appID}},
		Databases: []api.ProjectEnvironmentBackupBatchDatabase{{
			DatabaseID: databaseID, Bindings: bindings, Action: "refresh", Code: "backup_archive_stale",
			Plan: &api.ManagedPostgresBackupRefreshPlan{DatabaseID: databaseID, BucketAppID: fixture.appID, BucketID: "bucket-one", PlanDigest: digest},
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
	otherEnvironmentID := uuid.NewString()
	reviewedEnvironmentIDs := []string{fixture.productionID, otherEnvironmentID}
	slices.Sort(reviewedEnvironmentIDs)
	schedule := api.ProjectBackupScheduleFirstRun{
		PlanID: uuid.NewString(), Project: plan.ProjectSlug, ProjectID: plan.ProjectID, Database: "orders", DatabaseID: databaseID,
		Scope: api.BackupScheduleImpactSelectedScope, ReviewedEnvironmentIDs: reviewedEnvironmentIDs,
		Status: "delivery_failed", ErrorCode: "source_unavailable", ScheduleRevision: uuid.NewString(),
		Environments: []api.ProjectBackupScheduleFirstRunEnvironment{
			{Environment: plan.Environment, EnvironmentID: plan.EnvironmentID, Workloads: plan.Workloads},
			{Environment: "qa", EnvironmentID: otherEnvironmentID, Workloads: plan.Workloads},
		},
	}.RecoveryScope("")
	recoveryPath := "/v1/projects/shop/backup-schedule-changes/" + schedule.PlanID + "/recovery-status"

	type submission struct {
		key  string
		body api.PromoteProjectEnvironmentRequest
	}
	var mutex sync.Mutex
	var approved, finished, newArchive, stalePlan, expiredApproval, changedPolicy bool
	var recoveryFailed, recoveryStarted, hiddenWorkload, hiddenIssue bool
	batchState := "running"
	hiddenAppID := uuid.NewString()
	otherDatabaseID, wrongDestinationPlanID, otherDatabasePlanID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	var submissions []submission
	receipt := func() api.BackupScheduleRecoveryReceipt {
		if !recoveryStarted {
			return api.BackupScheduleRecoveryReceipt{Status: api.BackupScheduleRecoveryNotStarted}
		}
		result := api.BackupScheduleRecoveryReceipt{Status: api.BackupScheduleRecoveryInProgress,
			OperationID: operationID, RefreshState: "verifying", StartedAt: &now}
		switch {
		case recoveryFailed:
			result.Status, result.RefreshState, result.FinishedAt = api.BackupScheduleRecoveryFailed, "failed", &now
			result.ErrorCode = "verification_failed"
		case finished:
			result.Status, result.RefreshState, result.FinishedAt = api.BackupScheduleRecoveryVerified, "passed", &now
			result.ArchiveID, result.VerificationRunID = archiveID, runID
		}
		return result
	}
	issue := func(scope api.ProjectBackupScheduleRecoveryScope, at time.Time) api.ProjectBackupScheduleHistoryItem {
		headroom, linked := int64(1800), receipt()
		status := scope.RecoveryStatusCheck("")
		item := api.ProjectBackupScheduleHistoryItem{
			PlanID: scope.PlanID, Database: scope.Database, DatabaseID: scope.DatabaseID,
			RevisionStatus: api.BackupScheduleRevisionActive, ScheduleRevision: scope.ScheduleRevision,
			Scope: scope.Scope, ReviewedEnvironmentIDs: scope.ReviewedEnvironmentIDs, Environments: scope.Environments,
			FirstRunStatus: scope.FirstRunStatus, ErrorCode: scope.FirstRunErrorCode, HeadroomGate: api.BackupScheduleHeadroomFailed,
			AppliedAt: at, PreviousDailyAtUTC: "03:00", DailyAtUTC: "02:00", FirstRun: scope.FirstRun,
			ScheduledAt: &now, MinimumHeadroomSeconds: &headroom, Recovery: &linked, RecoveryStatus: &status,
		}
		run := item.IssueDiagnosticRun(scope.Project)
		item.RecoveryNextStep = run.NextRecoveryStep("", &linked, true)
		item.FollowUp = run.RecoveryFollowUp("", false)
		return item
	}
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
			evidence := report(finished && !newArchive, current)
			if hiddenWorkload {
				evidence.Workloads = append(slices.Clone(evidence.Workloads), api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "outside", AppID: hiddenAppID})
			}
			_ = json.NewEncoder(w).Encode(evidence)
		case destination + "/backup-refreshes/" + batchID:
			if r.Method != http.MethodGet {
				t.Errorf("handoff called the batch with %s", r.Method)
			}
			batch := api.ProjectEnvironmentBackupBatch{
				Plan: plan, State: batchState, CreatedAt: now,
				Items: []api.ProjectEnvironmentBackupBatchItem{{DatabaseID: databaseID, OperationID: operationID}},
			}
			if finished {
				evidence := report(!newArchive, current)
				batch.State, batch.FinishedAt, batch.Check = "finished", &now, &evidence
				batch.Items[0].Refresh = &api.ProjectEnvironmentBackupRefreshStatus{OperationID: operationID, State: "passed", ArchiveID: archiveID}
			} else if batchState == "running" {
				progress := batch.ProgressAt(now)
				minimum, maximum := int64(480), int64(600)
				progress.EstimateStatus, progress.RemainingMinSeconds, progress.RemainingMaxSeconds = "estimated", &minimum, &maximum
				batch.Progress = &progress
			}
			_ = json.NewEncoder(w).Encode(batch)
		case "/v1/projects/shop/backup-schedule-issues":
			if r.Method != http.MethodGet || r.URL.Query().Get("diagnose") != "true" {
				t.Errorf("expected a diagnosed issues lookup: %s %s", r.Method, r.URL)
			}
			page := api.ProjectBackupScheduleIssuePage{Project: schedule.Project, ProjectID: schedule.ProjectID, CoverageComplete: true}
			switch r.URL.Query().Get("cursor") {
			case "":
				otherDestination := schedule
				otherDestination.PlanID = wrongDestinationPlanID
				otherDestination.ReviewedEnvironmentIDs = []string{otherEnvironmentID}
				otherDestination.Environments = schedule.Environments[1:]
				otherDestination.FirstRun = (api.ProjectBackupScheduleHistoryItem{PlanID: otherDestination.PlanID, DatabaseID: databaseID}).FirstRunCheck(schedule.Project, "")

				otherDatabase := schedule
				otherDatabase.PlanID, otherDatabase.DatabaseID = otherDatabasePlanID, otherDatabaseID
				otherDatabase.FirstRun = (api.ProjectBackupScheduleHistoryItem{PlanID: otherDatabase.PlanID, DatabaseID: otherDatabaseID}).FirstRunCheck(schedule.Project, "")
				page.Items = []api.ProjectBackupScheduleHistoryItem{issue(otherDestination, now), issue(otherDatabase, now.Add(-time.Minute))}
				page.NextCursor = "matching-page"
			case "matching-page":
				match := issue(schedule, now.Add(-2*time.Minute))
				if hiddenIssue {
					match.Environments = slices.Clone(match.Environments)
					match.Environments[1].Workloads = []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "outside", AppID: hiddenAppID}}
				}
				page.Items = []api.ProjectBackupScheduleHistoryItem{match}
			default:
				t.Errorf("wrong cursor: %s", r.URL)
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(page)
		case recoveryPath:
			database := r.URL.Query().Get("database")
			if r.Method != http.MethodGet || database != schedule.Database && database != databaseID {
				t.Errorf("unexpected recovery status request: %s %s", r.Method, r.URL)
			}
			reply := api.ProjectBackupScheduleRecoveryStatus{
				ProjectBackupScheduleRecoveryScope: schedule, Recovery: receipt(), PromotionChecks: schedule.RecoveryPromotionChecks(""),
			}
			if r.URL.Query().Get("check_promotion") == "true" {
				evidence, other := report(!newArchive, current), report(false, current)
				if hiddenWorkload {
					evidence.Workloads = append(slices.Clone(evidence.Workloads), api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "outside", AppID: hiddenAppID})
				}
				other.Environment, other.EnvironmentID = "qa", otherEnvironmentID
				other.NextSteps = other.BackupNextSteps()
				bound := true
				reply.PromotionRecheck = &api.BackupSchedulePromotionRecheck{Environments: []api.BackupSchedulePromotionEnvironmentCheck{
					{Environment: plan.Environment, EnvironmentID: plan.EnvironmentID, Status: evidence.Status,
						ReasonCode: evidence.Code, ReviewedDatabaseBound: &bound, BackupCheck: &evidence},
					{Environment: other.Environment, EnvironmentID: other.EnvironmentID, Status: other.Status,
						ReasonCode: other.Code, ReviewedDatabaseBound: &bound, BackupCheck: &other},
				}}
				reply.PromotionRecheck.Status = reply.PromotionRecheck.Verdict()
			}
			_ = json.NewEncoder(w).Encode(reply)
		case destination + "/promote":
			attempt := submission{key: r.Header.Get("Idempotency-Key")}
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&attempt.body) != nil || finished && !newArchive {
				t.Errorf("unexpected promotion admission call")
			}
			submissions = append(submissions, attempt)
			problem := api.NewProblem(http.StatusConflict, api.CodePromotionBackupRequired, "Backup required", "The current archive needs verification.")
			problem.PromotionBackupGate = &api.ProjectPromotionBackupGate{Policy: current, Status: "blocked",
				Blockers: []api.ProjectPromotionBackupBlocker{{DatabaseID: databaseID, Status: "unverified",
					Code: "backup_verification_missing", Bindings: bindings}},
			}
			api.WriteProblem(w, problem)
		default:
			fixture.serve(w, r)
		}
	}))
	t.Cleanup(backend.Close)
	store, _, _ := testStateStore(t)
	opts := environmentTestOptions(backend, true)
	opts.AllowedApps["alpha"] = fixture.appID
	for environment, id := range map[string]string{"production": fixture.productionID, "staging": fixture.stagingID, "qa": otherEnvironmentID} {
		opts.Environments.Named["shop/"+environment] = EnvironmentGrant{
			Project: "shop", ProjectID: fixture.projectID, Environment: environment,
			EnvironmentID: id, Apps: opts.AllowedApps, Write: environment == "production",
		}
	}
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
	var diagnosis Recovery
	var diagnosePage func() promotionBackupScheduleIssuesPage
	if scheduleRecovery {
		if err := json.Unmarshal(refused["recovery"], &diagnosis); err != nil || diagnosis.Action != "inspect" ||
			diagnosis.Tool != projectBackupScheduleIssuesTool || !reflect.DeepEqual(diagnosis.Arguments, map[string]any{
			"project": "shop", "promotion_plan_id": promotionID,
		}) {
			t.Fatalf("refusal lost the exact recovery diagnosis: %s (%v)", refused["recovery"], err)
		}
		diagnosePage = func() promotionBackupScheduleIssuesPage {
			t.Helper()
			result := callTool(t, ctx, session, diagnosis.Tool, diagnosis.Arguments, false)
			raw, _ := json.Marshal(result)
			var page promotionBackupScheduleIssuesPage
			if err := json.Unmarshal(raw, &page); err != nil || page.PromotionRecovery.PlanID != promotionID ||
				page.PromotionRecovery.EnvironmentID != fixture.productionID || strings.Contains(string(raw), credential) ||
				strings.Contains(string(raw), hiddenAppID) || strings.Contains(string(raw), otherDatabaseID) || strings.Contains(string(raw), wrongDestinationPlanID) {
				t.Fatalf("diagnosis crossed promotion scope or lost its evidence: %s (%v)", raw, err)
			}
			return page
		}
		first := diagnosePage()
		if first.NextCursor != "matching-page" || len(first.Items) != 0 || len(first.PromotionRecovery.NextSteps) != 0 ||
			first.PromotionRecovery.Fallback.Tool != environmentBackupCheckTool ||
			!reflect.DeepEqual(first.PromotionRecovery.Fallback.Arguments, map[string]any{"project": "shop", "environment": "production"}) {
			t.Fatalf("diagnosis lost the cursor or destination fallback: %+v", first)
		}
		diagnosis.Arguments["cursor"] = first.NextCursor
		match := diagnosePage()
		want := promotionBackupScheduleStep{DatabaseID: databaseID, Code: api.BackupScheduleRecoveryPreviewStep,
			Recovery: Recovery{Action: "inspect", Tool: projectBackupScheduleRecoveryTool,
				Arguments: map[string]any{"project": "shop", "plan_id": schedule.PlanID, "database": databaseID}}}
		if len(match.Items) != 1 || match.Items[0].PlanID != schedule.PlanID ||
			!reflect.DeepEqual(match.PromotionRecovery.NextSteps, []promotionBackupScheduleStep{want}) {
			t.Fatalf("diagnosis lost the exact recovery preview: %+v", match)
		}
		mutex.Lock()
		hiddenIssue = true
		mutex.Unlock()
		hidden := diagnosePage()
		if hidden.CoverageComplete || len(hidden.Items) != 0 || len(hidden.PromotionRecovery.NextSteps) != 0 ||
			hidden.PromotionRecovery.Fallback.Tool != environmentBackupCheckTool {
			t.Fatalf("diagnosis offered an unconsented recovery: %+v", hidden)
		}
		mutex.Lock()
		hiddenIssue = false
		mutex.Unlock()
	}
	statusTool := getEnvironmentBackupBatchTool
	statusArgs := map[string]any{"project": "shop", "environment": "production", "batch_id": batchID, "promotion_plan_id": promotionID}
	if scheduleRecovery {
		statusTool = projectBackupScheduleRecoveryStatusTool
		statusArgs = map[string]any{"project": "shop", "plan_id": schedule.PlanID, "database": schedule.Database}
		plain := callTool(t, ctx, session, statusTool, statusArgs, false)
		if plain["promotion_handoff"] != nil || plain["promotion_recheck"] != nil {
			t.Fatalf("plain recovery status added promotion guidance: %v", plain)
		}
		statusArgs["promotion_environment_id"] = otherEnvironmentID
		withoutPlan := callTool(t, ctx, session, statusTool, statusArgs, true)
		if string(withoutPlan["code"]) != `"invalid_argument"` {
			t.Fatalf("destination guard without a promotion plan was accepted: %v", withoutPlan)
		}
		statusArgs["promotion_plan_id"] = promotionID
		wrongDestination := callTool(t, ctx, session, statusTool, statusArgs, true)
		if string(wrongDestination["code"]) != `"promotion_destination_mismatch"` || wrongDestination["promotion_handoff"] != nil {
			t.Fatalf("mismatched reviewed destination returned a handoff: %v", wrongDestination)
		}
		statusArgs["promotion_environment_id"] = fixture.productionID
	}
	get := func(action, code string) (environmentPromotionBackupHandoff, map[string]json.RawMessage) {
		t.Helper()
		out := callTool(t, ctx, session, statusTool, statusArgs, false)
		raw, _ := json.Marshal(out)
		var handoff environmentPromotionBackupHandoff
		if err := json.Unmarshal(out["promotion_handoff"], &handoff); err != nil || handoff.Action != action ||
			handoff.Code != code || handoff.PlanID != promotionID || strings.Contains(string(raw), credential) {
			t.Fatalf("unexpected handoff: %s (%v)", raw, err)
		}
		if scheduleRecovery && handoff.EnvironmentID != fixture.productionID {
			t.Fatalf("handoff did not confirm the requested destination: %+v", handoff)
		}
		if (handoff.PollAfterSeconds == 0) != (handoff.PollUntil == nil) || action != "wait" && handoff.PollUntil != nil {
			t.Fatalf("polling fields must appear together on a wait handoff: %+v", handoff)
		}
		return handoff, out
	}
	assertPoll := func(wait environmentPromotionBackupHandoff, seconds int64) {
		t.Helper()
		if wait.Tool != statusTool || wait.PollAfterSeconds != seconds || wait.PollUntil == nil || !wait.PollUntil.Equal(expiry) ||
			wait.RetryUntil != nil {
			t.Fatalf("unexpected poll window: %+v", wait)
		}
	}
	if scheduleRecovery {
		wait, _ := get("wait", "backup_schedule_recovery_not_started")
		if wait.Tool != "" || len(wait.Arguments) != 0 || wait.PollUntil != nil {
			t.Fatalf("recovery that needs admission offered polling: %+v", wait)
		}
		mutex.Lock()
		recoveryStarted = true
		mutex.Unlock()
		steps := diagnosePage().PromotionRecovery.NextSteps
		if len(steps) != 1 || steps[0].Code != api.BackupScheduleRecoveryPollStep ||
			steps[0].Recovery.Tool != statusTool || steps[0].Recovery.Arguments["promotion_plan_id"] != promotionID {
			t.Fatalf("diagnosis lost the exact promotion handoff: %+v", steps)
		}
		statusFromDiagnosis := callTool(t, ctx, session, steps[0].Recovery.Tool, steps[0].Recovery.Arguments, false)
		if !strings.Contains(string(statusFromDiagnosis["promotion_handoff"]), "backup_schedule_recovery_in_progress") {
			t.Fatalf("diagnosed status call lost the handoff: %s", statusFromDiagnosis["promotion_handoff"])
		}
		wait, _ = get("wait", "backup_schedule_recovery_in_progress")
		if wait.Tool != statusTool || !reflect.DeepEqual(wait.Arguments, map[string]any{
			"project": "shop", "plan_id": schedule.PlanID, "database": databaseID, "promotion_plan_id": promotionID,
			"promotion_environment_id": fixture.productionID,
		}) {
			t.Fatalf("pending recovery lost the exact poll arguments: %+v", wait)
		}
		assertPoll(wait, 10)
		mutex.Lock()
		hiddenWorkload = true
		mutex.Unlock()
		wait, _ = get("wait", api.BackupSchedulePromotionConsentIncomplete)
		if wait.PollUntil != nil {
			t.Fatalf("active recovery offered polling outside consent: %+v", wait)
		}
		mutex.Lock()
		hiddenWorkload, recoveryFailed = false, true
		mutex.Unlock()
		wait, _ = get("wait", "backup_schedule_recovery_failed")
		if wait.Tool != "" || wait.RetryUntil != nil || wait.PollUntil != nil {
			t.Fatalf("failed recovery offered another call: %+v", wait)
		}
		mutex.Lock()
		recoveryFailed = false
		mutex.Unlock()
	} else {
		wait, waiting := get("wait", "environment_backup_check_blocked")
		if !strings.Contains(string(waiting["backup_check"]), "backup_verification_missing") {
			t.Fatalf("waiting handoff lost the database reason: %v", waiting)
		}
		assertPoll(wait, 60)
		mutex.Lock()
		batchState = "waiting"
		mutex.Unlock()
		wait, _ = get("wait", "environment_backup_check_blocked")
		assertPoll(wait, 15)
		mutex.Lock()
		hiddenWorkload = true
		mutex.Unlock()
		wait, _ = get("wait", api.BackupSchedulePromotionConsentIncomplete)
		if wait.PollUntil != nil {
			t.Fatalf("waiting batch offered polling outside consent: %+v", wait)
		}
		mutex.Lock()
		hiddenWorkload, batchState = false, "awaiting_resume"
		mutex.Unlock()
		wait, _ = get("wait", "environment_backup_check_blocked")
		if wait.PollUntil != nil {
			t.Fatalf("batch awaiting operator resume offered polling: %+v", wait)
		}
	}
	mutex.Lock()
	finished = true
	mutex.Unlock()
	retry, ready := get("retry", "backups_ready")
	if retry.Tool != applyEnvironmentPromotionTool || !reflect.DeepEqual(retry.Arguments, map[string]any{"plan_id": promotionID}) ||
		retry.FreshUntil == nil || !retry.FreshUntil.Equal(now.Add(23*time.Hour)) || retry.RetryUntil == nil || !retry.RetryUntil.Equal(expiry) {
		t.Fatalf("retry did not preserve the plan and bounded readiness: %+v", retry)
	}
	if scheduleRecovery {
		var recheck api.BackupSchedulePromotionRecheck
		if err := json.Unmarshal(ready["promotion_recheck"], &recheck); err != nil ||
			recheck.Status != api.BackupSchedulePromotionBlocked || recheck.Environments[0].Status != api.BackupSchedulePromotionReady {
			t.Fatalf("retry must follow the exact destination's evidence: %s (%v)", ready["promotion_recheck"], err)
		}
		testScopedRecoveryHandoffCredential(t, backend, opts, recoveryHandoffReleaseRecord{
			SchemaVersion: 1, ProjectID: fixture.projectID, SchedulePlanID: schedule.PlanID, DatabaseID: databaseID,
			OperationID: operationID, PromotionPlanID: promotionID, EnvironmentID: fixture.productionID,
			ReviewedCommitSHA: strings.Repeat("c", 40),
		}, otherEnvironmentID, retry)
		mutex.Lock()
		hiddenWorkload = true
		mutex.Unlock()
		_, redacted := get("wait", api.BackupSchedulePromotionConsentIncomplete)
		if strings.Contains(string(redacted["promotion_recheck"]), hiddenAppID) {
			t.Fatalf("handoff disclosed unconsented evidence: %s", redacted["promotion_recheck"])
		}
		mutex.Lock()
		hiddenWorkload = false
		mutex.Unlock()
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
	wait, _ := get("wait", "environment_backup_check_blocked")
	if wait.PollUntil != nil {
		t.Fatalf("terminal backup work offered polling: %+v", wait)
	}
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
	delete(statusArgs, "promotion_environment_id")
	denied := callTool(t, ctx, session, statusTool, statusArgs, true)
	if string(denied["code"]) != `"invalid_plan"` || len(denied["promotion_handoff"]) != 0 {
		t.Fatalf("another destination's plan produced a handoff: %v", denied)
	}
	if scheduleRecovery {
		opts.Capabilities = slices.DeleteFunc(slices.Clone(opts.Capabilities), func(scope string) bool { return scope == api.ScopeDeployWrite })
		readOnly, readCtx := connectConfiguredTestServer(t, backend, opts, "2026-07-28")
		statusArgs["promotion_plan_id"] = promotionID
		statusArgs["promotion_environment_id"] = fixture.productionID
		denied = callTool(t, readCtx, readOnly, statusTool, statusArgs, true)
		if string(denied["code"]) != `"write_access_denied"` || denied["promotion_handoff"] != nil {
			t.Fatalf("read-only connection got promotion retry guidance: %v", denied)
		}
	}
}

func TestPromotionBackupPollingWindow(t *testing.T) {
	now := time.Date(2026, time.December, 4, 10, 0, 0, 0, time.UTC)
	wait := environmentPromotionBackupHandoff{PlanID: "plan", Action: "wait", Code: "backup_batch_in_progress", Tool: getEnvironmentBackupBatchTool}
	for _, tc := range []struct {
		name       string
		planExpiry time.Time
		approval   time.Time
		action     string
		code       string
		until      time.Time
	}{
		{"plan_only", now.Add(time.Minute), time.Time{}, "wait", wait.Code, now.Add(time.Minute)},
		{"earlier_approval", now.Add(time.Minute), now.Add(30 * time.Second), "wait", wait.Code, now.Add(30 * time.Second)},
		{"earlier_plan", now.Add(30 * time.Second), now.Add(time.Minute), "wait", wait.Code, now.Add(30 * time.Second)},
		{"no_time_for_poll", now.Add(10 * time.Second), time.Time{}, "wait", wait.Code, time.Time{}},
		{"no_time_before_approval", now.Add(time.Minute), now.Add(9 * time.Second), "wait", wait.Code, time.Time{}},
		{"plan_expired", now, now.Add(time.Minute), "replan", "plan_expired", time.Time{}},
		{"approval_expired", now.Add(time.Minute), now, "renew_approval", "approval_expired", time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := wait.withPolling(environmentPlan{ID: wait.PlanID, ExpiresAt: tc.planExpiry,
				ApprovalRequired: true, approvalExpiresAt: tc.approval}, now, 10)
			if got.Action != tc.action || got.Code != tc.code || (got.PollUntil == nil) != tc.until.IsZero() ||
				got.PollUntil == nil && got.PollAfterSeconds != 0 ||
				got.PollUntil != nil && (!got.PollUntil.Equal(tc.until) || got.PollAfterSeconds != 10) ||
				got.Action != "wait" && got.Tool != "" {
				t.Fatalf("unexpected poll guidance: %+v", got)
			}
		})
	}
}

func TestBackupBatchPollAfterSecondsUsesObservedEstimate(t *testing.T) {
	now := time.Now()
	minimum := int64(120)
	progress := api.ProjectEnvironmentBackupBatchProgress{
		EvaluatedAt: now, EstimateStatus: "estimated", RemainingMinSeconds: &minimum,
	}
	if fresh, aged, elapsed := backupBatchPollAfterSeconds(&progress, now),
		backupBatchPollAfterSeconds(&progress, now.Add(20*time.Second)),
		backupBatchPollAfterSeconds(&progress, now.Add(2*time.Minute)); fresh != 30 || aged != 25 || elapsed != 10 {
		t.Fatalf("unexpected delays from a 120-second estimate: fresh=%d aged=%d elapsed=%d", fresh, aged, elapsed)
	}
}
