package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectBackupScheduleImpactConsent(t *testing.T) {
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	appID, environmentID := uuid.NewString(), uuid.NewString()
	impact := api.ProjectBackupScheduleImpact{
		Project: "shop", ProjectID: uuid.NewString(), DatabaseID: uuid.NewString(), DatabaseName: "orders",
		EvaluatedAt: at, DailyAtUTC: "13:00", CurrentNextRunAt: at.Add(2 * time.Hour), ProposedNextRunAt: at.Add(time.Hour),
		ForecastBasis: api.BackupForecastCurrentScheduleHistory, Scope: api.BackupScheduleImpactSelectedScope,
		CoverageComplete: true, EvaluatedEnvironmentCount: 1,
		Environments: []api.ProjectBackupScheduleImpactEnvironment{{
			Environment: "production", EnvironmentID: environmentID, PolicyRevision: 1, BackupStatus: "missing",
			Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "alpha", AppID: appID}},
		}},
	}
	impact.Summarize()
	var partial atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("project preview attempted a write: %s %s", r.Method, r.URL)
			http.Error(w, "unexpected write", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/v1/projects/shop":
			_ = json.NewEncoder(w).Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: impact.ProjectID, Slug: impact.Project}})
		case "/v1/projects/shop/backup-schedule-impact", "/v1/projects/shop/backup-schedule-recommendations":
			advice := r.URL.Path == "/v1/projects/shop/backup-schedule-recommendations"
			if query := r.URL.Query(); !slices.Equal(query["environment_id"], []string{environmentID}) ||
				query.Get("database") != impact.DatabaseID ||
				(!advice && query.Get("daily_at_utc") != impact.DailyAtUTC) ||
				(advice && (query.Get("window_utc") != "13:00-13:30" || query.Get("minimum_headroom_seconds") != "900")) {
				t.Errorf("impact request escaped consent: %s", r.URL)
			}
			response := impact
			if partial.Load() {
				response.Environments = slices.Clone(impact.Environments)
				response.Environments[0].Workloads = []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "outside", AppID: uuid.NewString()}}
			}
			if advice {
				next := response
				next.DailyAtUTC, next.ProposedNextRunAt = "13:30", at.Add(90*time.Minute)
				ranked := api.ProjectBackupScheduleRecommendations{
					WindowUTC: "13:00-13:30", MinimumHeadroomSeconds: 900, Impact: response,
					Candidates: []api.ProjectBackupScheduleCandidate{response.ScheduleCandidate(900), next.ScheduleCandidate(900)},
				}
				ranked.Rank()
				_ = json.NewEncoder(w).Encode(ranked)
				return
			}
			_ = json.NewEncoder(w).Encode(response)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	opts := environmentTestOptions(server, false)
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}
	opts.AllowedApps = map[string]string{"alpha": appID}
	opts.Environments.Named = map[string]EnvironmentGrant{
		"shop/production": {Project: impact.Project, ProjectID: impact.ProjectID, Environment: "production",
			EnvironmentID: environmentID, Apps: map[string]string{"alpha": appID}},
	}
	session, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	args := map[string]any{"project": impact.Project, "database": impact.DatabaseID, "daily_at_utc": impact.DailyAtUTC}
	result := callTool(t, ctx, session, projectBackupScheduleImpactTool, args, false)
	if string(result["scope"]) != `"selected_protected_environments"` || string(result["status"]) != `"unknown"` {
		t.Fatalf("preview lost the selected scope or evidence status: %v", result)
	}
	adviceArgs := map[string]any{"project": impact.Project, "database": impact.DatabaseID, "window_utc": "13:00-13:30", "minimum_headroom_seconds": 900}
	ranked := callTool(t, ctx, session, projectBackupScheduleRecommendationsTool, adviceArgs, false)
	var evidence api.ProjectBackupScheduleImpact
	if err := json.Unmarshal(ranked["impact"], &evidence); err != nil || evidence.Scope != api.BackupScheduleImpactSelectedScope ||
		string(ranked["status"]) != `"evidence_incomplete"` || len(ranked["recommended_daily_at_utc"]) != 0 {
		t.Fatalf("recommendations lost the named consent or recommended a time with missing backups: %v (%v)", ranked, err)
	}
	adviceArgs["environment_ids"] = []string{environmentID}
	callTool(t, ctx, session, projectBackupScheduleRecommendationsTool, adviceArgs, false)
	adviceArgs["environment_ids"] = []string{environmentID, uuid.NewString()}
	if denied := callTool(t, ctx, session, projectBackupScheduleRecommendationsTool, adviceArgs, true); string(denied["code"]) != `"environment_access_denied"` {
		t.Fatalf("recommendation accepted an environment outside consent: %v", denied)
	}
	adviceArgs["environment_ids"] = []string{environmentID}
	partial.Store(true)
	adviceDenied := callTool(t, ctx, session, projectBackupScheduleRecommendationsTool, adviceArgs, true)
	if string(adviceDenied["code"]) != `"app_access_denied"` {
		t.Fatalf("partial consent disclosed recommendation or candidate evidence: %v", adviceDenied)
	}
	denied := callTool(t, ctx, session, projectBackupScheduleImpactTool, args, true)
	if string(denied["code"]) != `"app_access_denied"` {
		t.Fatalf("partial consent exposed project schedule evidence: %v", denied)
	}
	args["project"] = "ungranted"
	denied = callTool(t, ctx, session, projectBackupScheduleImpactTool, args, true)
	if string(denied["code"]) != `"environment_access_denied"` {
		t.Fatalf("ungranted project triggered an API lookup: %v", denied)
	}
}

func TestProjectBackupScheduleChangePlanConsent(t *testing.T) {
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	proposed, expiry := at.Add(time.Hour), at.Add(2*time.Hour)
	earliest, latest := proposed.Add(20*time.Minute), proposed.Add(30*time.Minute)
	startHeadroom, completionHeadroom := expiry.Sub(proposed).Seconds(), expiry.Sub(latest).Seconds()
	environmentID, appID := uuid.NewString(), uuid.NewString()
	plan := api.ProjectBackupScheduleChangePlan{
		ID: uuid.NewString(), ExpiresAt: at.Add(10 * time.Minute), CurrentDailyAtUTC: "13:30",
		BucketAppID: appID, BucketID: uuid.NewString(), MinimumHeadroomSeconds: 900,
		Impact: api.ProjectBackupScheduleImpact{
			Project: "shop", ProjectID: uuid.NewString(), DatabaseID: uuid.NewString(), DatabaseName: "orders",
			EvaluatedAt: at, DailyAtUTC: "13:00", VerifyAfterDelivery: true,
			CurrentNextRunAt: proposed.Add(30 * time.Minute), ProposedNextRunAt: proposed,
			ForecastBasis: api.BackupForecastCurrentScheduleHistory, Scope: api.BackupScheduleImpactSelectedScope,
			CoverageComplete: true, EvaluatedEnvironmentCount: 1,
			Environments: []api.ProjectBackupScheduleImpactEnvironment{{
				Environment: "production", EnvironmentID: environmentID, PolicyRevision: 1, BackupStatus: "passed",
				Workloads:  []api.ProjectEnvironmentBackupWorkload{{AppID: appID, WorkloadSlug: "checkout"}},
				FreshUntil: &expiry, StartSecondsBeforeExpiry: &startHeadroom, CompletionSecondsBeforeExpiry: &completionHeadroom,
				CompletionForecast: &api.ProjectEnvironmentBackupCompletionForecast{
					Status: "estimated", Reason: api.BackupCompletionBeforeExpiry, SampleCount: 3,
					EarliestCompletionAt: &earliest, LatestCompletionAt: &latest,
				},
			}},
		},
	}
	plan.Impact.Summarize()
	var outside atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/shop":
			_ = json.NewEncoder(w).Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: plan.Impact.ProjectID, Slug: "shop"}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects/shop/backup-schedule-changes/plan":
			var request api.PlanProjectBackupScheduleChangeRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.DailyAtUTC != "13:00" ||
				request.MinimumHeadroomSeconds != 900 || request.Database != "orders" || !slices.Equal(request.EnvironmentIDs, []string{environmentID}) {
				t.Errorf("review did not forward consented scope: %+v (%v)", request, err)
			}
			result := plan
			if outside.Load() {
				result.BucketAppID = uuid.NewString()
			}
			_ = json.NewEncoder(w).Encode(result)
		default:
			t.Errorf("unexpected schedule plan request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	opts := environmentTestOptions(server, false)
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead, api.ScopeManagedPostgresManage, api.ScopeStorageManage}
	opts.AllowedApps = map[string]string{"checkout": appID}
	opts.Environments.Named = map[string]EnvironmentGrant{
		"shop/production": {Project: "shop", ProjectID: plan.Impact.ProjectID, Environment: "production",
			EnvironmentID: environmentID, Apps: opts.AllowedApps},
	}
	session, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	args := map[string]any{"project": "shop", "database": "orders", "daily_at_utc": "13:00", "minimum_headroom_seconds": 900}
	output := callTool(t, ctx, session, projectBackupScheduleChangePlanTool, args, false)
	if string(output["id"]) != `"`+plan.ID+`"` {
		t.Fatalf("tool lost the reviewed plan ID: %v", output)
	}
	outside.Store(true)
	denied := callTool(t, ctx, session, projectBackupScheduleChangePlanTool, args, true)
	if string(denied["code"]) != `"app_access_denied"` {
		t.Fatalf("review disclosed an unconsented destination: %v", denied)
	}
}

func TestProjectBackupScheduleFirstRunConsent(t *testing.T) {
	projectID, environmentID, appID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	due := time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)
	status := api.ProjectBackupScheduleFirstRun{
		PlanID: uuid.NewString(), Project: "shop", ProjectID: projectID,
		Database: "orders", DatabaseID: uuid.NewString(), Status: "scheduled",
		Scope: api.BackupScheduleImpactSelectedScope, ScheduleRevision: uuid.NewString(), ScheduledAt: &due,
		ReviewedEnvironmentIDs: []string{environmentID},
		Notification:           &api.BackupScheduleFirstRunNotification{Status: api.BackupScheduleNotificationWaiting},
		WebhookDelivery: &api.BackupScheduleFirstRunWebhookDelivery{
			Status: api.BackupScheduleWebhookWaiting, AppID: appID, WebhookID: uuid.NewString(),
		},
		Environments: []api.ProjectBackupScheduleFirstRunEnvironment{{
			Environment: "production", EnvironmentID: environmentID, PolicyRevision: 1,
			Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "checkout", AppID: appID}},
		}},
	}
	var outside, failed, missed, outsideSelection atomic.Bool
	var recoveryStage atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/shop":
			_ = json.NewEncoder(w).Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: projectID, Slug: "shop"}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/shop/backup-schedule-changes/"+status.PlanID+"/first-run" &&
			r.URL.Query().Get("database") == "orders":
			response := status
			if failed.Load() || missed.Load() {
				response.Status, response.VerificationRunID = "verification_failed", uuid.NewString()
				response.Notification = &api.BackupScheduleFirstRunNotification{Status: api.BackupScheduleNotificationQueued}
				delivery := *response.WebhookDelivery
				delivery.Status = api.BackupScheduleWebhookQueued
				response.WebhookDelivery = &delivery
			}
			if missed.Load() {
				started, delivered, completed := due.Add(time.Minute), due.Add(2*time.Minute), due.Add(3*time.Minute)
				response.Environments = slices.Clone(response.Environments)
				response.Environments[0].FreshUntil = &completed
				response.RunID = uuid.NewString()
				response.StartedAt, response.DeliveredAt, response.CompletedAt = &started, &delivered, &completed
				response.CompareVerifiedHeadroom()
			}
			if outsideSelection.Load() {
				response.ReviewedEnvironmentIDs = []string{environmentID, uuid.NewString()}
			}
			if outside.Load() {
				response.Environments = slices.Clone(status.Environments)
				response.Environments[0].Workloads = []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "outside", AppID: uuid.NewString()}}
			}
			if !response.Done() {
				response.PendingDiagnostics = &api.BackupSchedulePendingDiagnostics{
					ReasonCode: api.BackupSchedulePendingScheduledStart, ObservedAt: due.Add(-time.Minute),
				}
				response.PendingDiagnostics.FollowUp = response.PendingDiagnosticFollowUp("")
			}
			if stage := recoveryStage.Load(); stage > 0 {
				response.Status, response.ErrorCode, response.VerificationRunID = "delivery_failed", "export_unavailable", ""
				response.Recovery = &api.BackupScheduleRecoveryReceipt{Status: api.BackupScheduleRecoveryNotStarted}
				if stage == 2 {
					end := due.Add(time.Minute)
					response.Recovery = &api.BackupScheduleRecoveryReceipt{
						Status: api.BackupScheduleRecoveryVerified, RefreshState: "passed", OperationID: uuid.NewString(),
						StartedAt: &due, FinishedAt: &end, ArchiveID: uuid.NewString(), VerificationRunID: uuid.NewString(),
					}
				}
				response.RecoveryNextStep = response.NextRecoveryStep("", response.Recovery, true)
			}
			response.FollowUp = response.RecoveryFollowUp("", false)
			_ = json.NewEncoder(w).Encode(response)
		default:
			t.Errorf("unexpected first-run lookup: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	opts := environmentTestOptions(server, false)
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}
	opts.AllowedApps = map[string]string{"checkout": appID}
	opts.Environments.Named = map[string]EnvironmentGrant{
		"shop/production": {Project: "shop", ProjectID: projectID, Environment: "production", EnvironmentID: environmentID, Apps: opts.AllowedApps},
	}
	session, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	args := map[string]any{"project": "shop", "database": "orders", "plan_id": status.PlanID}
	output := callTool(t, ctx, session, projectBackupScheduleFirstRunTool, args, false)
	var notification api.BackupScheduleFirstRunNotification
	if err := json.Unmarshal(output["notification"], &notification); err != nil ||
		notification.Status != api.BackupScheduleNotificationWaiting ||
		string(output["status"]) != `"scheduled"` || string(output["headroom_gate"]) != `"pending"` {
		t.Fatalf("tool lost first-run status: %v", output)
	}
	var diagnostic api.BackupSchedulePendingDiagnostics
	if err := json.Unmarshal(output["pending_diagnostics"], &diagnostic); err != nil ||
		diagnostic.ReasonCode != api.BackupSchedulePendingScheduledStart || diagnostic.FollowUp == nil ||
		diagnostic.FollowUp.APIPath != "/v1/projects/shop/backup-schedule-changes/"+status.PlanID+"/first-run?database="+status.DatabaseID {
		t.Fatalf("tool lost the pending reason or exact follow-up: %v (%v)", output, err)
	}
	var webhook api.BackupScheduleFirstRunWebhookDelivery
	if err := json.Unmarshal(output["webhook_delivery"], &webhook); err != nil || webhook != *status.WebhookDelivery {
		t.Fatalf("tool lost webhook delivery status: %v (%v)", output, err)
	}
	failed.Store(true)
	output = callTool(t, ctx, session, projectBackupScheduleFirstRunTool, args, false)
	var action api.BackupScheduleFirstRunFollowUp
	if err := json.Unmarshal(output["follow_up"], &action); err != nil || action.Code != "inspect_backup_verification" ||
		!slices.Contains(action.CommandArgs, "--run-id") {
		t.Fatalf("tool lost the exact verification follow-up: %v (%v)", output, err)
	}
	outsideSelection.Store(true)
	output = callTool(t, ctx, session, projectBackupScheduleFirstRunTool, args, false)
	if len(output["reviewed_environment_ids"]) != 0 || len(output["follow_up"]) == 0 {
		t.Fatalf("first run disclosed unconsented selectors or lost its scoped inspection: %v", output)
	}
	outsideSelection.Store(false)
	missed.Store(true)
	output = callTool(t, ctx, session, projectBackupScheduleFirstRunTool, args, false)
	if err := json.Unmarshal(output["follow_up"], &action); err != nil || action.MCPTool != projectBackupScheduleRecommendationsTool ||
		action.MCPArgs == nil || !slices.Equal(action.MCPArgs.EnvironmentIDs, []string{environmentID}) {
		t.Fatalf("tool lost the consented earlier window: %v (%v)", output, err)
	}
	outsideSelection.Store(true)
	output = callTool(t, ctx, session, projectBackupScheduleFirstRunTool, args, false)
	if len(output["follow_up"]) != 0 || len(output["reviewed_environment_ids"]) != 0 || string(output["status"]) != `"missed_headroom"` {
		t.Fatalf("tool disclosed an unconsented preview or lost the verdict: %v", output)
	}
	outsideSelection.Store(false)
	missed.Store(false)
	outside.Store(true)
	denied := callTool(t, ctx, session, projectBackupScheduleFirstRunTool, args, true)
	if string(denied["code"]) != `"app_access_denied"` {
		t.Fatalf("first-run result disclosed a workload outside consent: %v", denied)
	}
	outside.Store(false)
	recoveryStage.Store(1)
	output = callTool(t, ctx, session, projectBackupScheduleFirstRunTool, args, false)
	if len(output["recovery_next_step"]) != 0 || len(output["recovery"]) == 0 {
		t.Fatalf("read-only MCP connection exposed a preview action or omitted the receipt: %v", output)
	}
	recoveryStage.Store(2)
	output = callTool(t, ctx, session, projectBackupScheduleFirstRunTool, args, false)
	var step api.BackupScheduleRecoveryNextStep
	if err := json.Unmarshal(output["recovery_next_step"], &step); err != nil || step.Code != api.BackupScheduleRecoveryRecheckStep ||
		step.MCPTool != projectBackupScheduleRecoveryStatusTool || step.MCPArgs == nil || !step.MCPArgs.CheckPromotion ||
		step.MCPArgs.PlanID != status.PlanID || step.MCPArgs.Database != status.DatabaseID {
		t.Fatalf("MCP lost the exact promotion recheck: %v (%v)", output, err)
	}
	outsideSelection.Store(true)
	output = callTool(t, ctx, session, projectBackupScheduleFirstRunTool, args, false)
	if len(output["recovery_next_step"]) != 0 || len(output["recovery"]) != 0 {
		t.Fatalf("MCP exposed recovery evidence outside selected environment consent: %v", output)
	}

}

func TestProjectBackupScheduleHistoryConsent(t *testing.T) {
	projectID, appID, environmentID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	item := api.ProjectBackupScheduleHistoryItem{
		PlanID: uuid.NewString(), DatabaseID: uuid.NewString(), Database: "orders",
		PreviousDailyAtUTC: "03:00", DailyAtUTC: "02:00", AppliedAt: time.Now().UTC(),
		ScheduleRevision: uuid.NewString(), RevisionStatus: api.BackupScheduleRevisionActive,
		FirstRunStatus: "verification_failed", HeadroomGate: api.BackupScheduleHeadroomFailed,
		Scope: api.BackupScheduleImpactSelectedScope, ReviewedEnvironmentIDs: []string{environmentID},
		Environments: []api.ProjectBackupScheduleHistoryEnvironment{{
			Environment: "production", EnvironmentID: environmentID,
			Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "checkout", AppID: appID}},
		}},
	}
	item.FirstRun = item.FirstRunCheck("shop", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected history method: %s", r.Method)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/v1/projects/shop":
			_ = json.NewEncoder(w).Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: projectID, Slug: "shop"}})
		case "/v1/projects/shop/backup-schedule-changes", "/v1/projects/shop/backup-schedule-issues":
			response := item
			if r.URL.Path == "/v1/projects/shop/backup-schedule-issues" {
				observed := time.Now().UTC()
				deadline := observed.Add(-time.Minute)
				response.FirstRunStatus, response.HeadroomGate = "verifying", api.BackupScheduleHeadroomPending
				response.IssueCode = api.BackupScheduleIssueFirstRunOverdue
				response.DeadlineAt, response.ObservedAt, response.LimitingEnvironmentID = &deadline, &observed, environmentID
				if r.URL.Query().Get("diagnose") != "true" {
					t.Errorf("issue request did not enable bulk diagnostics: %s", r.URL)
				}
				minimumHeadroom := int64(1800)
				response.ScheduledAt, response.MinimumHeadroomSeconds, response.VerificationRunID = &deadline, &minimumHeadroom, uuid.NewString()
				response.PendingDiagnostics = &api.BackupSchedulePendingDiagnostics{ReasonCode: api.BackupSchedulePendingVerificationQueued, ObservedAt: observed}
				response.PendingDiagnostics.FollowUp = response.IssueDiagnosticRun("shop").PendingDiagnosticFollowUp("")
			}
			page := api.ProjectBackupScheduleHistoryPage{Project: "shop", ProjectID: projectID, CoverageComplete: true}
			switch r.URL.Query().Get("cursor") {
			case "":
				response.ReviewedEnvironmentIDs = []string{environmentID, uuid.NewString()}
				page.NextCursor = "more"
			case "more":
				response.Environments = slices.Clone(item.Environments)
				response.Environments[0].Workloads = []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "outside", AppID: uuid.NewString()}}
				page.NextCursor = "visible"
			case "visible":
			default:
				t.Errorf("unexpected history cursor: %s", r.URL.Query().Get("cursor"))
			}
			page.Items = []api.ProjectBackupScheduleHistoryItem{response}
			_ = json.NewEncoder(w).Encode(page)
		default:
			t.Errorf("unexpected history request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	opts := environmentTestOptions(server, false)
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead}
	opts.AllowedApps = map[string]string{"checkout": appID}
	opts.Environments.Named = map[string]EnvironmentGrant{
		"shop/production": {Project: "shop", ProjectID: projectID, Environment: "production", EnvironmentID: environmentID, Apps: opts.AllowedApps},
	}
	session, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	for _, tool := range []string{projectBackupScheduleHistoryTool, projectBackupScheduleIssuesTool} {
		t.Run(tool, func(t *testing.T) {
			args := map[string]any{"project": "shop", "limit": 1}
			if tool == projectBackupScheduleHistoryTool {
				args["database"] = "orders"
			} else {
				args["diagnose"] = true
			}
			for _, cursor := range []string{"more", "visible"} {
				output := callTool(t, ctx, session, tool, args, false)
				if string(output["items"]) != "[]" || string(output["coverage_complete"]) != "false" ||
					string(output["next_cursor"]) != `"`+cursor+`"` {
					t.Fatalf("tool exposed evidence outside consent or lost pagination: %v", output)
				}
				args["cursor"] = cursor
			}
			output := callTool(t, ctx, session, tool, args, false)
			var visible []api.ProjectBackupScheduleHistoryItem
			if err := json.Unmarshal(output["items"], &visible); err != nil || len(visible) != 1 ||
				visible[0].PlanID != item.PlanID || visible[0].FirstRun.APIPath != item.FirstRun.APIPath ||
				string(output["coverage_complete"]) != "true" {
				t.Fatalf("tool lost the consented result: %v (%v)", output, err)
			}
			if tool == projectBackupScheduleIssuesTool && (visible[0].IssueCode != api.BackupScheduleIssueFirstRunOverdue ||
				visible[0].HeadroomGate != api.BackupScheduleHeadroomPending || visible[0].LimitingEnvironmentID != environmentID ||
				!visible[0].ObservedAt.After(*visible[0].DeadlineAt) || visible[0].PendingDiagnostics == nil ||
				visible[0].PendingDiagnostics.FollowUp.Code != "inspect_backup_verification") {
				t.Fatalf("tool lost the overdue evidence: %+v", visible[0])
			}
		})
	}
}

func TestProjectBackupScheduleRecoveryConsent(t *testing.T) {
	appID, environmentID, bucketAppID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	run := api.ProjectBackupScheduleFirstRun{
		PlanID: uuid.NewString(), Project: "shop", ProjectID: uuid.NewString(), Database: "orders", DatabaseID: uuid.NewString(),
		Scope: api.BackupScheduleImpactSelectedScope, ReviewedEnvironmentIDs: []string{environmentID},
		Status: "delivery_failed", ErrorCode: "source_unavailable", ScheduleRevision: uuid.NewString(),
		Environments: []api.ProjectBackupScheduleFirstRunEnvironment{{
			Environment: "production", EnvironmentID: environmentID,
			Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "checkout", AppID: appID}},
		}},
	}
	at := time.Now().UTC()
	preview := run.RecoveryPreview("", at)
	refresh := api.ManagedPostgresBackupRefreshPlan{
		DatabaseID: run.DatabaseID, BucketAppID: bucketAppID, BucketID: uuid.NewString(),
		DailyAtUTC: "02:00", NextRunAt: at.Add(time.Hour), PlanDigest: strings.Repeat("a", 64),
	}
	approval := preview.LinkedApproval("", uuid.NewString(), refresh.PlanDigest)
	preview.Status, preview.ReasonCode = api.BackupScheduleRecoveryReady, api.BackupScheduleRecoveryRefreshReady
	preview.RefreshPlan, preview.Approval = &refresh, &approval
	var calls, statusReads, recheckReads atomic.Int32
	outsideAppID, outsideDatabaseID := uuid.NewString(), uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("recovery tool sent a mutation: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/v1/projects/shop":
			_ = json.NewEncoder(w).Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: run.ProjectID, Slug: "shop"}})
		case "/v1/projects/shop/backup-schedule-changes/" + run.PlanID + "/recovery-status":
			status := api.ProjectBackupScheduleRecoveryStatus{
				ProjectBackupScheduleRecoveryScope: preview.ProjectBackupScheduleRecoveryScope,
				Recovery: api.BackupScheduleRecoveryReceipt{Status: api.BackupScheduleRecoveryInProgress,
					OperationID: approval.OperationID, RefreshState: "delivering", StartedAt: &at,
					WebhookDelivery: &api.BackupScheduleFirstRunWebhookDelivery{
						AppID: outsideAppID, WebhookID: uuid.NewString(), Status: api.BackupScheduleWebhookWaiting,
					}},
			}
			if r.URL.Query().Get("check_promotion") == "true" {
				workloads := run.Environments[0].Workloads
				report := api.ProjectEnvironmentBackupCheckResponse{
					ProjectSlug: run.Project, ProjectID: run.ProjectID, Environment: "production", EnvironmentID: environmentID,
					EvaluatedAt: at, InventoryComplete: true, Status: "not_applicable", Code: "environment_backup_check_no_bindings",
					MaxAgeSeconds: 86400, MaxAgeSource: "policy", Policy: &api.ProjectPromotionBackupPolicy{Revision: 1, MaxAgeSeconds: 86400},
					Workloads: workloads, Databases: []api.ProjectEnvironmentBackupDatabase{},
				}
				if recheckReads.Add(1) == 2 {
					report.Workloads = append(slices.Clone(workloads), api.ProjectEnvironmentBackupWorkload{WorkloadSlug: "outside", AppID: outsideAppID})
					report.Status, report.Code = "blocked", "environment_backup_check_blocked"
					backup := api.ManagedPostgresBackupCheck{DatabaseID: outsideDatabaseID, Status: "missing",
						Code: "backup_archive_missing", Detail: "No archive is available.", EvaluatedAt: at, MaxAgeSeconds: 86400}
					backup.Action = backup.ReadOnlyAction("")
					report.Databases = []api.ProjectEnvironmentBackupDatabase{{BackupCheck: backup,
						Bindings: []api.ProjectPromotionRecoveryBinding{{BindingID: uuid.NewString(), WorkloadSlug: "outside", AppID: outsideAppID}}}}
					report.NextSteps = report.BackupNextSteps()
				}
				bound := false
				status.PromotionRecheck = &api.BackupSchedulePromotionRecheck{Environments: []api.BackupSchedulePromotionEnvironmentCheck{{
					Environment: "production", EnvironmentID: environmentID, Status: report.Status, ReasonCode: report.Code,
					ReviewedDatabaseBound: &bound, BackupCheck: &report,
				}}}
				status.PromotionRecheck.Status = status.PromotionRecheck.Verdict()
			} else if statusReads.Add(1) == 2 {
				status.ReviewedEnvironmentIDs = []string{environmentID, uuid.NewString()}
			}
			status.PromotionChecks = status.RecoveryPromotionChecks("")
			_ = json.NewEncoder(w).Encode(status)
		case "/v1/projects/shop/backup-schedule-changes/" + run.PlanID + "/recovery-preview":
			if r.URL.Query().Get("database") != run.DatabaseID {
				t.Errorf("recovery tool lost the database scope: %s", r.URL)
			}
			reply := preview
			switch calls.Add(1) {
			case 2:
				copyOfPlan := refresh
				copyOfPlan.BucketAppID = uuid.NewString()
				reply.RefreshPlan = &copyOfPlan
			case 3:
				reply.ReviewedEnvironmentIDs = []string{environmentID, uuid.NewString()}
			}
			_ = json.NewEncoder(w).Encode(reply)
		default:
			t.Errorf("unexpected recovery request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	opts := environmentTestOptions(server, false)
	opts.Capabilities = []string{api.ScopeAppsRead, api.ScopeProjectEnvironmentRead, api.ScopeManagedPostgresRead, api.ScopeManagedPostgresManage, api.ScopeStorageManage}
	opts.AllowedApps = map[string]string{"checkout": appID, "archive": bucketAppID}
	opts.Environments.Named = map[string]EnvironmentGrant{
		"shop/production": {Project: "shop", ProjectID: run.ProjectID, Environment: "production", EnvironmentID: environmentID,
			Apps: map[string]string{"checkout": appID}},
	}
	session, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	args := map[string]any{"project": "shop", "database": run.DatabaseID, "plan_id": run.PlanID}
	result := callTool(t, ctx, session, projectBackupScheduleRecoveryTool, args, false)
	var approved api.ProjectBackupScheduleRecoveryApproval
	if err := json.Unmarshal(result["approval"], &approved); err != nil || approved.OperationID != approval.OperationID ||
		!slices.Equal(approved.CommandArgs, approval.CommandArgs) {
		t.Fatalf("tool lost the exact approval handoff: %v (%v)", result, err)
	}
	for _, code := range []string{"app_access_denied", "environment_access_denied"} {
		denied := callTool(t, ctx, session, projectBackupScheduleRecoveryTool, args, true)
		if string(denied["code"]) != `"`+code+`"` || denied["approval"] != nil {
			t.Fatalf("tool exposed approval outside consent: %v", denied)
		}
	}
	status := callTool(t, ctx, session, projectBackupScheduleRecoveryStatusTool, args, false)
	var receipt api.BackupScheduleRecoveryReceipt
	if err := json.Unmarshal(status["recovery"], &receipt); err != nil || receipt.OperationID != approval.OperationID ||
		receipt.Status != api.BackupScheduleRecoveryInProgress || receipt.WebhookDelivery != nil {
		t.Fatalf("status lost the admitted operation or exposed an unconsented webhook: %v (%v)", status, err)
	}
	denied := callTool(t, ctx, session, projectBackupScheduleRecoveryStatusTool, args, true)
	if string(denied["code"]) != `"environment_access_denied"` || strings.Contains(string(denied["recovery"]), "operation_id") {
		t.Fatalf("status exposed a receipt outside consent: %v", denied)
	}
	args["check_promotion"] = true
	status = callTool(t, ctx, session, projectBackupScheduleRecoveryStatusTool, args, false)
	var recheck api.BackupSchedulePromotionRecheck
	if err := json.Unmarshal(status["promotion_recheck"], &recheck); err != nil || recheck.Status != api.BackupSchedulePromotionReady ||
		len(recheck.Environments) != 1 || recheck.Environments[0].BackupCheck == nil {
		t.Fatalf("status omitted the consented promotion recheck: %v (%v)", status, err)
	}
	status = callTool(t, ctx, session, projectBackupScheduleRecoveryStatusTool, args, false)
	raw := status["promotion_recheck"]
	if err := json.Unmarshal(raw, &recheck); err != nil || recheck.Status != api.BackupSchedulePromotionIncomplete ||
		len(recheck.Environments) != 1 || recheck.Environments[0].ReasonCode != api.BackupSchedulePromotionConsentIncomplete ||
		strings.Contains(string(raw), outsideAppID) || strings.Contains(string(raw), outsideDatabaseID) {
		t.Fatalf("status exposed a current workload or blocker outside consent: %s (%v)", raw, err)
	}

}
