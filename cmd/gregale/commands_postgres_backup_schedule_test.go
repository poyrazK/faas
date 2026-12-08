package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresBackupScheduleVerificationCLI(t *testing.T) {
	const database = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const bucket = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	requests := make(chan api.SetManagedPostgresBackupScheduleRequest, 3)
	const databasesPath = "/v1/orgs/commerce/postgres/databases"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == databasesPath {
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabaseList{
				Items: []api.ManagedPostgresDatabase{{ID: database, Name: "orders"}},
			})
			return
		}
		if r.Method != http.MethodPut || r.URL.Path != databasesPath+"/"+database+"/backup-schedule" {
			t.Errorf("unexpected schedule request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		var request api.SetManagedPostgresBackupScheduleRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- request
		_ = json.NewEncoder(w).Encode(api.ManagedPostgresBackupSchedule{
			DatabaseID: database, BucketID: bucket, State: "scheduled", DailyAtUTC: "03:00", NextRunAt: time.Now(),
			VerifyAfterDelivery: request.VerifyAfterDelivery != nil && *request.VerifyAfterDelivery,
		})
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })

	base := []string{"--org", "commerce", "postgres", "backup-schedule", database, "--daily-at", "03:00", "--bucket-app", "archive", "--bucket", bucket, "--json"}
	for _, tc := range []struct {
		flag    string
		enabled bool
	}{
		{flag: "--verify-after-delivery", enabled: true},
		{flag: "--verify-after-delivery=false"},
		{},
	} {
		args := append([]string(nil), base...)
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		stdout.Reset()
		if exit := main.Run(args); exit != 0 {
			t.Fatalf("schedule exit=%d output=%s", exit, &stdout)
		}
		select {
		case request := <-requests:
			if request.BucketID != bucket || request.BucketApp != "archive" || request.DailyAtUTC != "03:00" ||
				(tc.flag == "") != (request.VerifyAfterDelivery == nil) ||
				request.VerifyAfterDelivery != nil && *request.VerifyAfterDelivery != tc.enabled {
				t.Fatalf("schedule request = %+v", request)
			}
		default:
			t.Fatal("schedule request missing")
		}
		var result api.ManagedPostgresBackupSchedule
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.VerifyAfterDelivery != tc.enabled {
			t.Fatalf("schedule output = %s (%v)", &stdout, err)
		}
	}
}

func TestPostgresBackupSchedulePreviewCLI(t *testing.T) {
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	proposed, expiry := at.Add(time.Hour), at.Add(2*time.Hour)
	earliest, latest := proposed.Add(25*time.Minute), proposed.Add(40*time.Minute)
	startHeadroom, completionHeadroom := expiry.Sub(proposed).Seconds(), expiry.Sub(latest).Seconds()
	fixture := api.ProjectEnvironmentBackupSchedulePreview{
		Project: "shop", ProjectID: uuid.NewString(), Environment: "production", EnvironmentID: uuid.NewString(),
		DatabaseID: uuid.NewString(), DatabaseName: "orders", PolicyRevision: 1,
		Workloads:   []api.ProjectEnvironmentBackupWorkload{{AppID: uuid.NewString(), WorkloadSlug: "checkout"}},
		EvaluatedAt: at, BackupStatus: "passed", DailyAtUTC: "13:00", VerifyAfterDelivery: true,
		CurrentNextRunAt: proposed.Add(30 * time.Minute), ProposedNextRunAt: proposed, FreshUntil: &expiry,
		ForecastBasis: api.BackupForecastCurrentScheduleHistory, StartSecondsBeforeExpiry: &startHeadroom,
		CompletionSecondsBeforeExpiry: &completionHeadroom,
		CompletionForecast: &api.ProjectEnvironmentBackupCompletionForecast{
			Status: "estimated", Reason: api.BackupCompletionBeforeExpiry, SampleCount: 3,
			EarliestCompletionAt: &earliest, LatestCompletionAt: &latest,
		},
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/commerce/projects/shop/environments/production/backup-schedule-preview" ||
			r.URL.Query().Get("database") != "orders" || r.URL.Query().Get("daily_at_utc") != "13:00" {
			t.Errorf("preview did not use the requested scoped read: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(fixture)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	args := []string{"--org", "commerce", "postgres", "backup-schedule", "orders", "--plan", "--daily-at", "13:00", "--project", "shop", "--environment", "production"}
	if exit := main.Run(append(args, "--json")); exit != 0 {
		t.Fatalf("preview JSON exit=%d output=%s", exit, &stdout)
	}
	var result api.ProjectEnvironmentBackupSchedulePreview
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.DatabaseID != fixture.DatabaseID ||
		result.CompletionForecast == nil || result.CompletionForecast.Reason != api.BackupCompletionBeforeExpiry ||
		result.CompletionSecondsBeforeExpiry == nil || *result.CompletionSecondsBeforeExpiry != completionHeadroom {
		t.Fatalf("preview output = %s (%v)", &stdout, err)
	}
	stdout.Reset()
	if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), "Time before expiry at latest estimated completion\t20m0s") {
		t.Fatalf("preview text exit=%d output=%s", exit, &stdout)
	}
	for _, flag := range []string{"--off", "--verify-after-delivery=false", "--bucket=elsewhere"} {
		if exit := main.Run(append(args, flag)); exit == 0 {
			t.Fatalf("preview accepted mutation flag %s", flag)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("preview issued %d requests, expected two GETs", calls.Load())
	}
}

func TestPostgresBackupScheduleImpactCLI(t *testing.T) {
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	proposed, expiry := at.Add(time.Hour), at.Add(2*time.Hour)
	earliest, latest := proposed.Add(25*time.Minute), proposed.Add(40*time.Minute)
	startHeadroom, completionHeadroom := expiry.Sub(proposed).Seconds(), expiry.Sub(latest).Seconds()
	fixture := api.ProjectBackupScheduleImpact{
		Project: "shop", ProjectID: uuid.NewString(), DatabaseID: uuid.NewString(), DatabaseName: "orders",
		EvaluatedAt: at, DailyAtUTC: "13:00", VerifyAfterDelivery: true,
		CurrentNextRunAt: proposed.Add(30 * time.Minute), ProposedNextRunAt: proposed,
		ForecastBasis: api.BackupForecastCurrentScheduleHistory, Scope: api.BackupScheduleImpactProjectScope,
		CoverageComplete: true, EvaluatedEnvironmentCount: 1,
		Environments: []api.ProjectBackupScheduleImpactEnvironment{{
			Environment: "production", EnvironmentID: uuid.NewString(), PolicyRevision: 1, BackupStatus: "passed",
			Workloads:  []api.ProjectEnvironmentBackupWorkload{{AppID: uuid.NewString(), WorkloadSlug: "checkout"}},
			FreshUntil: &expiry, StartSecondsBeforeExpiry: &startHeadroom, CompletionSecondsBeforeExpiry: &completionHeadroom,
			CompletionForecast: &api.ProjectEnvironmentBackupCompletionForecast{
				Status: "estimated", Reason: api.BackupCompletionBeforeExpiry, SampleCount: 3,
				EarliestCompletionAt: &earliest, LatestCompletionAt: &latest,
			},
		}},
	}
	fixture.Summarize()
	lateHeadroom := completionHeadroom - (30 * time.Minute).Seconds()
	recommendations := api.ProjectBackupScheduleRecommendations{
		WindowUTC: "13:00-13:30", MinimumHeadroomSeconds: 900, Impact: fixture,
		Candidates: []api.ProjectBackupScheduleCandidate{
			fixture.ScheduleCandidate(900),
			{DailyAtUTC: "13:30", ProposedNextRunAt: proposed.Add(30 * time.Minute), Status: "at_risk",
				LimitingEnvironmentID: fixture.LimitingEnvironmentID, MinimumCompletionSecondsBeforeExpiry: &lateHeadroom},
		},
	}
	recommendations.Rank()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method == http.MethodGet && r.URL.Path == "/v1/orgs/commerce/projects/shop/backup-schedule-recommendations" {
			query := r.URL.Query()
			if query.Get("database") != "orders" || query.Get("window_utc") != recommendations.WindowUTC ||
				query.Get("minimum_headroom_seconds") != "900" {
				t.Errorf("schedule recommendations lost the project scope or window: %s", r.URL)
			}
			response := recommendations
			if ids := query["environment_id"]; len(ids) != 0 {
				if len(ids) != 1 || ids[0] != fixture.Environments[0].EnvironmentID {
					t.Errorf("schedule recommendations did not preserve the exact environment: %v", ids)
				}
				response.Impact.Scope = api.BackupScheduleImpactSelectedScope
			}
			_ = json.NewEncoder(w).Encode(response)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/commerce/projects/shop/backup-schedule-impact" ||
			r.URL.Query().Get("database") != "orders" || r.URL.Query().Get("daily_at_utc") != "13:00" ||
			r.URL.Query().Has("environment_id") {
			t.Errorf("project preview did not use the scoped GET: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(fixture)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	args := []string{"--org", "commerce", "postgres", "backup-schedule", "orders", "--plan", "--daily-at", "13:00", "--project", "shop", "--all-environments"}
	if exit := main.Run(append(args, "--json")); exit != 0 {
		t.Fatalf("project preview JSON exit=%d output=%s", exit, &stdout)
	}
	var result api.ProjectBackupScheduleImpact
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || !result.CoverageComplete ||
		result.LimitingEnvironmentID != fixture.LimitingEnvironmentID || result.MinimumCompletionSecondsBeforeExpiry == nil ||
		*result.MinimumCompletionSecondsBeforeExpiry != completionHeadroom {
		t.Fatalf("project preview lost the limiting environment: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), "Least known completion headroom\tproduction (20m0s)") {
		t.Fatalf("project preview text exit=%d output=%s", exit, &stdout)
	}
	if exit := main.Run(append(args, "--environment", "production")); exit == 0 || calls.Load() != 2 {
		t.Fatalf("CLI accepted conflicting scope flags or sent an extra request: exit=%d calls=%d", exit, calls.Load())
	}
	stdout.Reset()
	windowArgs := []string{"--org", "commerce", "postgres", "backup-schedule", "orders", "--plan", "--project", "shop", "--all-environments", "--window", "13:00-13:30", "--min-headroom", "15m"}
	if exit := main.Run(append(windowArgs, "--json")); exit != 0 {
		t.Fatalf("schedule recommendations JSON exit=%d output=%s", exit, &stdout)
	}
	var ranked api.ProjectBackupScheduleRecommendations
	if err := json.Unmarshal(stdout.Bytes(), &ranked); err != nil || ranked.RecommendedDailyAtUTC != "13:00" ||
		len(ranked.Candidates) != 2 || ranked.Candidates[1].Status != "at_risk" {
		t.Fatalf("schedule recommendations JSON lost the ranked candidate evidence: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	if exit := main.Run(windowArgs); exit != 0 || !strings.Contains(stdout.String(), "Recommended UTC start\t13:00") {
		t.Fatalf("schedule recommendations text exit=%d output=%s", exit, &stdout)
	}
	for _, conflict := range []string{"--daily-at=13:00", "--off", "--min-headroom=500ms", "--environment=production", "--environment-id=" + fixture.Environments[0].EnvironmentID} {
		if exit := main.Run(append(windowArgs, conflict)); exit == 0 {
			t.Fatalf("schedule recommendations accepted conflicting flag %s", conflict)
		}
	}
	selected := []string{"--org", "commerce", "postgres", "backup-schedule", "orders", "--plan", "--project", "shop",
		"--environment-id", fixture.Environments[0].EnvironmentID, "--window", "13:00-13:30", "--min-headroom", "15m", "--json"}
	stdout.Reset()
	if exit := main.Run(selected); exit != 0 {
		t.Fatalf("selected schedule recommendations exit=%d output=%s", exit, &stdout)
	}
	if err := json.Unmarshal(stdout.Bytes(), &ranked); err != nil || ranked.Impact.Scope != api.BackupScheduleImpactSelectedScope {
		t.Fatalf("recommendations lost the selected scope: %s (%v)", &stdout, err)
	}
	if calls.Load() != 5 {
		t.Fatalf("expected five read-only requests, saw %d", calls.Load())
	}
}

func TestPostgresBackupScheduleReviewCLI(t *testing.T) {
	at := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	proposed, expiry := at.Add(time.Hour), at.Add(3*time.Hour)
	earliest, latest := proposed.Add(25*time.Minute), proposed.Add(40*time.Minute)
	startHeadroom, completionHeadroom := expiry.Sub(proposed).Seconds(), expiry.Sub(latest).Seconds()
	plan := api.ProjectBackupScheduleChangePlan{
		ID: uuid.NewString(), ExpiresAt: at.Add(10 * time.Minute), CurrentDailyAtUTC: "13:30",
		BucketAppID: uuid.NewString(), BucketID: uuid.NewString(), MinimumHeadroomSeconds: 1800,
		Impact: api.ProjectBackupScheduleImpact{
			Project: "shop", ProjectID: uuid.NewString(), DatabaseID: uuid.NewString(), DatabaseName: "orders",
			EvaluatedAt: at, DailyAtUTC: "13:00", VerifyAfterDelivery: true,
			CurrentNextRunAt: proposed.Add(30 * time.Minute), ProposedNextRunAt: proposed,
			ForecastBasis: api.BackupForecastCurrentScheduleHistory, Scope: api.BackupScheduleImpactProjectScope,
			CoverageComplete: true, EvaluatedEnvironmentCount: 1,
			Environments: []api.ProjectBackupScheduleImpactEnvironment{{
				Environment: "production", EnvironmentID: uuid.NewString(), PolicyRevision: 1, BackupStatus: "passed",
				Workloads:  []api.ProjectEnvironmentBackupWorkload{{AppID: uuid.NewString(), WorkloadSlug: "checkout"}},
				FreshUntil: &expiry, StartSecondsBeforeExpiry: &startHeadroom, CompletionSecondsBeforeExpiry: &completionHeadroom,
				CompletionForecast: &api.ProjectEnvironmentBackupCompletionForecast{
					Status: "estimated", Reason: api.BackupCompletionBeforeExpiry, SampleCount: 3,
					EarliestCompletionAt: &earliest, LatestCompletionAt: &latest,
				},
			}},
		},
	}
	plan.Impact.Summarize()
	webhook := api.BackupScheduleFirstRunWebhookRef{App: "ci-hooks", WebhookID: uuid.NewString()}
	var calls atomic.Int32
	const path = "/v1/orgs/commerce/projects/shop/backup-schedule-changes"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost {
			t.Errorf("unexpected schedule review method: %s", r.Method)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case path + "/plan":
			var body api.PlanProjectBackupScheduleChangeRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Database != "orders" ||
				body.DailyAtUTC != "13:00" || body.MinimumHeadroomSeconds != 1800 || len(body.EnvironmentIDs) != 0 {
				t.Errorf("review request: %+v (%v)", body, err)
			}
			_ = json.NewEncoder(w).Encode(plan)
		case path + "/" + plan.ID + "/apply":
			var body api.ApplyProjectBackupScheduleChangeRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Database != "orders" || !body.NotifyFirstRun ||
				body.FirstRunWebhook == nil || *body.FirstRunWebhook != webhook ||
				body.FirstRunOverdueWebhook == nil || *body.FirstRunOverdueWebhook != webhook {
				t.Errorf("apply request: %+v (%v)", body, err)
			}
			_ = json.NewEncoder(w).Encode(api.ProjectBackupScheduleChangeReceipt{
				PlanID: plan.ID, ProjectID: plan.Impact.ProjectID, DatabaseID: plan.Impact.DatabaseID, Database: "orders",
				Status: "applied", AppliedAt: at.Add(time.Minute), DailyAtUTC: "13:00", NextRunAt: proposed, NotifyFirstRun: true,
				FirstRunWebhook: &webhook, FirstRunOverdueWebhook: &webhook,
			})
		default:
			t.Errorf("unexpected schedule review request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	args := []string{"--org", "commerce", "postgres", "backup-schedule", "orders", "--project", "shop"}
	review := append(append([]string{}, args...), "--plan", "--review", "--all-environments", "--daily-at", "13:00", "--min-headroom", "30m", "--json")
	if exit := main.Run(review); exit != 0 || !strings.Contains(stdout.String(), plan.ID) {
		t.Fatalf("schedule review exit=%d output=%s", exit, &stdout)
	}
	stdout.Reset()
	webhookArg := webhook.App + "/" + strings.ReplaceAll(webhook.WebhookID, "-", "")
	apply := append(append([]string{}, args...), "--apply", plan.ID, "--notify-first-run", "--first-run-webhook", webhookArg, "--first-run-overdue-webhook", webhookArg, "--json")
	if exit := main.Run(apply); exit != 0 {
		t.Fatalf("schedule apply exit=%d output=%s", exit, &stdout)
	}
	var receipt api.ProjectBackupScheduleChangeReceipt
	if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil || receipt.Status != "applied" || receipt.PlanID != plan.ID ||
		!receipt.NotifyFirstRun || receipt.FirstRunWebhook == nil || *receipt.FirstRunWebhook != webhook ||
		receipt.FirstRunOverdueWebhook == nil || *receipt.FirstRunOverdueWebhook != webhook {
		t.Fatalf("schedule apply returned a different receipt: %s (%v)", &stdout, err)
	}
	if exit := main.Run(append(apply, "--bucket=elsewhere")); exit == 0 || calls.Load() != 2 {
		t.Fatalf("apply accepted an unreviewed destination or sent a request: exit=%d calls=%d", exit, calls.Load())
	}
	if exit := main.Run(append(review, "--notify-first-run")); exit == 0 || calls.Load() != 2 {
		t.Fatalf("review accepted the apply-only notification flag: exit=%d calls=%d", exit, calls.Load())
	}
	if exit := main.Run(append(review, "--first-run-webhook", webhookArg)); exit == 0 || calls.Load() != 2 {
		t.Fatalf("review accepted the apply-only webhook flag: exit=%d calls=%d", exit, calls.Load())
	}
}

func TestPostgresBackupScheduleFirstRunCLI(t *testing.T) {
	at := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	started, delivered, completed, deadline := at.Add(time.Minute), at.Add(2*time.Minute), at.Add(3*time.Minute), at.Add(time.Hour)
	result := api.ProjectBackupScheduleFirstRun{
		PlanID: uuid.NewString(), Project: "shop", ProjectID: uuid.NewString(), Database: "orders", DatabaseID: uuid.NewString(),
		Scope: api.BackupScheduleImpactProjectScope, Status: "verifying", ScheduleRevision: uuid.NewString(),
		ScheduledAt: &at, StartedAt: &started, DeliveredAt: &delivered, RunID: uuid.NewString(), VerificationRunID: uuid.NewString(),
		MinimumHeadroomSeconds: 1800,
		Environments: []api.ProjectBackupScheduleFirstRunEnvironment{{
			Environment: "production", EnvironmentID: uuid.NewString(), PolicyRevision: 1, FreshUntil: &deadline,
			Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "checkout", AppID: uuid.NewString()}},
		}},
	}
	var calls atomic.Int32
	var forcedStatus atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/commerce/projects/shop/backup-schedule-changes/"+result.PlanID+"/first-run" ||
			r.URL.Query().Get("database") != "orders" {
			t.Errorf("unexpected first-run request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		response := result
		requestCount := calls.Add(1)
		status, _ := forcedStatus.Load().(string)
		if status == "catalog_unavailable" || requestCount == 2 {
			w.Header().Set("Retry-After", "1")
			api.WriteProblem(w, api.ErrCapacity("The first-run receipt could not be read."))
			return
		}
		switch {
		case status == "missed_headroom":
			response.Environments = append([]api.ProjectBackupScheduleFirstRunEnvironment(nil), result.Environments...)
			response.CompletedAt = &deadline
			response.CompareVerifiedHeadroom()
		case status == "inconsistent_gate":
			response.Status, response.HeadroomGate = "verifying", api.BackupScheduleHeadroomPassed
		case status == "inconsistent_follow_up":
			response.Status = "verification_failed"
		case status != "":
			response.Status = status
		case requestCount >= 2:
			response.Environments = append([]api.ProjectBackupScheduleFirstRunEnvironment(nil), result.Environments...)
			response.CompletedAt = &completed
			response.CompareVerifiedHeadroom()
		}
		notification := api.BackupScheduleNotificationWaiting
		if response.Done() {
			notification = api.BackupScheduleNotificationQueued
		}
		response.Notification = &api.BackupScheduleFirstRunNotification{Status: notification}
		webhookStatus := api.BackupScheduleWebhookWaiting
		if response.Done() {
			webhookStatus = api.BackupScheduleWebhookQueued
		}
		response.WebhookDelivery = &api.BackupScheduleFirstRunWebhookDelivery{
			Status: webhookStatus, AppID: uuid.NewString(), WebhookID: uuid.NewString(),
		}
		response.OverdueWebhookDelivery = &api.BackupScheduleFirstRunWebhookDelivery{
			Status: api.BackupScheduleWebhookPending, AppID: uuid.NewString(), WebhookID: uuid.NewString(), DeliveryID: uuid.NewString(), Attempt: 1,
		}
		response.FollowUp = response.RecoveryFollowUp("commerce", true)
		if status == "inconsistent_follow_up" {
			response.FollowUp.CommandArgs[2] = "different-org"
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	args := []string{"--org", "commerce", "postgres", "backup-schedule", "orders", "--project", "shop", "--check-plan", result.PlanID, "--json"}
	if exit := main.Run(append(args, "--require-headroom", "--wait", "--timeout", "10s")); exit != 0 {
		t.Fatalf("wait for first backup exit=%d output=%s", exit, &stdout)
	}
	var checked api.ProjectBackupScheduleFirstRun
	if err := json.Unmarshal(stdout.Bytes(), &checked); err != nil || checked.Status != "met_headroom" || checked.HeadroomGate != api.BackupScheduleHeadroomPassed ||
		checked.Notification == nil || checked.Notification.Status != api.BackupScheduleNotificationQueued ||
		checked.WebhookDelivery == nil || checked.WebhookDelivery.Status != api.BackupScheduleWebhookQueued ||
		checked.OverdueWebhookDelivery == nil || checked.OverdueWebhookDelivery.Attempt != 1 ||
		checked.MinimumActualHeadroomSeconds == nil || *checked.MinimumActualHeadroomSeconds != deadline.Sub(completed).Seconds() {
		t.Fatalf("first-run check lost verification headroom: %s (%v)", &stdout, err)
	}
	if exit := main.Run(append(args, "--daily-at", "14:00")); exit == 0 || calls.Load() != 3 {
		t.Fatalf("first-run check accepted schedule settings or sent a request: exit=%d calls=%d", exit, calls.Load())
	}
	if exit := main.Run([]string{"postgres", "backup-schedule", "orders", "--require-headroom"}); exit == 0 || calls.Load() != 3 {
		t.Fatalf("gate accepted a missing plan or sent a request: exit=%d calls=%d", exit, calls.Load())
	}

	for _, test := range []struct {
		status string
		gate   api.BackupScheduleHeadroomGate
	}{
		{"verifying", api.BackupScheduleHeadroomPending},
		{"missed_headroom", api.BackupScheduleHeadroomFailed},
		{"delivery_failed", api.BackupScheduleHeadroomFailed},
		{"verification_failed", api.BackupScheduleHeadroomFailed},
		{"superseded", api.BackupScheduleHeadroomUnavailable},
		{"verification_unavailable", api.BackupScheduleHeadroomUnavailable},
	} {
		t.Run(test.status, func(t *testing.T) {
			forcedStatus.Store(test.status)
			stdout.Reset()
			exit := main.Run(append(args, "--require-headroom"))
			var result api.ProjectBackupScheduleFirstRun
			if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || exit != 1 ||
				result.Status != test.status || result.HeadroomGate != test.gate {
				t.Fatalf("gate exit=%d output=%s (%v)", exit, &stdout, err)
			}
			if test.status == "missed_headroom" && (result.MinimumActualHeadroomSeconds == nil ||
				*result.MinimumActualHeadroomSeconds != 0 || result.LimitingEnvironmentID == "") {
				t.Fatalf("gate lost the missed deadline evidence: %s", &stdout)
			}
			if test.status == "missed_headroom" && (result.FollowUp == nil || result.FollowUp.Code != "preview_earlier_backup_schedule") {
				t.Fatalf("gate lost the recovery action: %s", &stdout)
			}
		})
	}

	forcedStatus.Store("missed_headroom")
	stdout.Reset()
	if exit := main.Run(args); exit != 0 {
		t.Fatalf("observational lookup exit=%d output=%s", exit, &stdout)
	}

	forcedStatus.Store("inconsistent_gate")
	stdout.Reset()
	if exit := main.Run(append(args, "--require-headroom")); exit == 0 || stdout.Len() != 0 {
		t.Fatalf("gate trusted a verdict inconsistent with the first-run status: exit=%d output=%s", exit, &stdout)
	}
	forcedStatus.Store("inconsistent_follow_up")
	stdout.Reset()
	if exit := main.Run(args); exit == 0 || stdout.Len() != 0 {
		t.Fatalf("lookup trusted a follow-up in another organization: exit=%d output=%s", exit, &stdout)
	}

	t.Run("timeout_preserves_last_receipt", func(t *testing.T) {
		forcedStatus.Store("verifying")
		timeoutOutput, readStderr, restoreIO := main.SwapIO(t)
		defer restoreIO()
		exit := main.Run(append(args, "--require-headroom", "--wait", "--timeout", "2s"))
		var pending api.ProjectBackupScheduleFirstRun
		if err := json.Unmarshal(timeoutOutput.Bytes(), &pending); err != nil || exit != 3 || pending.HeadroomGate != api.BackupScheduleHeadroomPending {
			t.Fatalf("timeout lost the last pending verdict: exit=%d output=%s (%v)", exit, timeoutOutput, err)
		}
		var problem api.Problem
		stderr := readStderr()
		if err := json.Unmarshal([]byte(stderr), &problem); err != nil || problem.Code != "backup_schedule_first_run_wait_timeout" {
			t.Fatalf("timeout did not report the wait deadline: %s (%v)", stderr, err)
		}
	})

	t.Run("timeout_before_first_receipt", func(t *testing.T) {
		forcedStatus.Store("catalog_unavailable")
		initialOutput, initialStderr, restoreInitialIO := main.SwapIO(t)
		defer restoreInitialIO()
		exit := main.Run(append(args, "--wait", "--timeout", "1s"))
		var problem api.Problem
		if stderr := initialStderr(); json.Unmarshal([]byte(stderr), &problem) != nil ||
			exit != 3 || initialOutput.Len() != 0 || problem.Code != "backup_schedule_first_run_wait_timeout" {
			t.Fatalf("initial read did not stop at the wait deadline: exit=%d stdout=%s stderr=%s", exit, initialOutput, stderr)
		}
	})
}

func TestPostgresBackupScheduleHistoryCLI(t *testing.T) {
	item := api.ProjectBackupScheduleHistoryItem{
		PlanID: uuid.NewString(), DatabaseID: uuid.NewString(), Database: "orders",
		PreviousDailyAtUTC: "03:00", DailyAtUTC: "02:00", AppliedAt: time.Now().UTC(),
		ScheduleRevision: uuid.NewString(), RevisionStatus: api.BackupScheduleRevisionReplaced,
		FirstRunStatus: "met_headroom", HeadroomGate: api.BackupScheduleHeadroomPassed,
		Scope: api.BackupScheduleImpactProjectScope,
		Environments: []api.ProjectBackupScheduleHistoryEnvironment{{
			Environment: "production", EnvironmentID: uuid.NewString(),
			Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "checkout", AppID: uuid.NewString()}},
		}},
	}
	item.FirstRun = item.FirstRunCheck("shop", "commerce")
	projectID := uuid.NewString()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/commerce/projects/shop/backup-schedule-changes" ||
			query.Get("database") != "orders" || query.Get("limit") != "1" {
			t.Errorf("unexpected history request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		page := api.ProjectBackupScheduleHistoryPage{Project: "shop", ProjectID: projectID, CoverageComplete: true}
		switch query.Get("cursor") {
		case "":
			page.Items, page.NextCursor = []api.ProjectBackupScheduleHistoryItem{item}, "next-page"
		case "next-page":
			page.Items = []api.ProjectBackupScheduleHistoryItem{}
		default:
			t.Errorf("unexpected history cursor: %s", query.Get("cursor"))
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	stdout, _, restoreIO := main.SwapIO(t)
	defer restoreIO()
	args := []string{"--org", "commerce", "postgres", "backup-schedule", "orders", "--project", "shop", "--history", "--limit", "1"}
	if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), "03:00 → 02:00 UTC") ||
		!strings.Contains(stdout.String(), strings.Join(item.FirstRun.CommandArgs, " ")) ||
		!strings.Contains(stdout.String(), "--cursor next-page") {
		t.Fatalf("history text exit=%d output=%s", exit, stdout)
	}
	stdout.Reset()
	if exit := main.Run(append(args, "--cursor", "next-page", "--json")); exit != 0 {
		t.Fatalf("history JSON exit=%d output=%s", exit, stdout)
	}
	var page api.ProjectBackupScheduleHistoryPage
	if err := json.Unmarshal(stdout.Bytes(), &page); err != nil || page.Items == nil || len(page.Items) != 0 || page.NextCursor != "" {
		t.Fatalf("history JSON lost the final page: %s (%v)", stdout, err)
	}
	for _, conflicting := range [][]string{{"--check-plan", item.PlanID, "--require-headroom"}, {"--apply", item.PlanID}, {"--cursor", ""}} {
		if exit := main.Run(append(args, conflicting...)); exit == 0 || calls.Load() != 2 {
			t.Fatalf("history accepted conflicting flags %v: exit=%d requests=%d", conflicting, exit, calls.Load())
		}
	}
}

func TestPostgresBackupScheduleIssuesCLI(t *testing.T) {
	projectID, environmentID := uuid.NewString(), uuid.NewString()
	observed := time.Now().UTC().Truncate(time.Second)
	deadline := observed.Add(-5 * time.Minute)
	item := api.ProjectBackupScheduleHistoryItem{
		PlanID: uuid.NewString(), DatabaseID: uuid.NewString(), Database: "orders",
		PreviousDailyAtUTC: "03:00", DailyAtUTC: "02:00", AppliedAt: time.Now().UTC(),
		ScheduleRevision: uuid.NewString(), RevisionStatus: api.BackupScheduleRevisionActive,
		FirstRunStatus: "verifying", HeadroomGate: api.BackupScheduleHeadroomPending,
		IssueCode: api.BackupScheduleIssueFirstRunOverdue, DeadlineAt: &deadline, ObservedAt: &observed, LimitingEnvironmentID: environmentID,
		Scope: api.BackupScheduleImpactProjectScope,
		Environments: []api.ProjectBackupScheduleHistoryEnvironment{{
			Environment: "production", EnvironmentID: environmentID,
			Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "checkout", AppID: uuid.NewString()}},
		}},
	}
	item.FirstRun = item.FirstRunCheck("shop", "commerce")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/commerce/projects/shop/backup-schedule-issues" ||
			query.Get("limit") != "1" || query.Has("database") {
			t.Errorf("unexpected issues request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		page := api.ProjectBackupScheduleIssuePage{Project: "shop", ProjectID: projectID, CoverageComplete: true}
		switch query.Get("cursor") {
		case "":
			page.Items, page.NextCursor = []api.ProjectBackupScheduleHistoryItem{}, "next-page"
		case "next-page":
			diagnosed := item
			if query.Get("diagnose") == "true" {
				minimumHeadroom, age := int64(1800), int64(300)
				diagnosed.ScheduledAt, diagnosed.MinimumHeadroomSeconds, diagnosed.VerificationRunID = &deadline, &minimumHeadroom, uuid.NewString()
				diagnosed.PendingDiagnostics = &api.BackupSchedulePendingDiagnostics{
					ReasonCode: api.BackupSchedulePendingVerificationChecking, ObservedAt: observed, PhaseSince: &deadline,
					PhaseAgeSeconds: &age, LastProgressAt: &deadline, LastProgressCode: "verification_admitted",
				}
				diagnosed.PendingDiagnostics.FollowUp = diagnosed.IssueDiagnosticRun("shop").PendingDiagnosticFollowUp("commerce")
			}
			page.Items = []api.ProjectBackupScheduleHistoryItem{diagnosed}
		case "recovery":
			if query.Get("diagnose") != "true" {
				t.Error("expected diagnosed recovery page")
			}
			recovered := item
			recovered.FirstRunStatus, recovered.HeadroomGate, recovered.ErrorCode = "delivery_failed", api.BackupScheduleHeadroomFailed, "export_unavailable"
			recovered.IssueCode, recovered.LimitingEnvironmentID = "", ""
			recovered.ObservedAt, recovered.DeadlineAt = nil, nil
			minimum := int64(1800)
			recovered.ScheduledAt, recovered.MinimumHeadroomSeconds = &deadline, &minimum
			run := recovered.IssueDiagnosticRun("shop")
			recovered.FollowUp = run.RecoveryFollowUp("commerce", false)
			recovered.Recovery = &api.BackupScheduleRecoveryReceipt{
				Status: api.BackupScheduleRecoveryVerified, RefreshState: "passed", OperationID: uuid.NewString(),
				StartedAt: &deadline, FinishedAt: &observed, ArchiveID: uuid.NewString(), VerificationRunID: uuid.NewString(),
			}
			check := run.RecoveryScope("commerce").RecoveryStatusCheck("commerce")
			recovered.RecoveryStatus = &check
			recovered.RecoveryNextStep = run.NextRecoveryStep("commerce", recovered.Recovery, false)
			page.Items = []api.ProjectBackupScheduleHistoryItem{recovered}
		default:
			t.Errorf("unexpected issues cursor: %s", query.Get("cursor"))
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(page)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	stdout, _, restoreIO := main.SwapIO(t)
	defer restoreIO()
	args := []string{"--org", "commerce", "postgres", "backup-schedule-issues", "--project", "shop", "--limit", "1"}
	if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), "--cursor next-page") {
		t.Fatalf("empty issues page lost continuation: exit=%d output=%s", exit, stdout)
	}
	stdout.Reset()
	continued := append(args, "--cursor", "next-page", "--diagnose")
	if exit := main.Run(continued); exit != 0 || !strings.Contains(stdout.String(), "overdue (verifying)") ||
		!strings.Contains(stdout.String(), deadline.Format(time.RFC3339)+" (production)") ||
		!strings.Contains(stdout.String(), "Overdue by\t5m0s") ||
		!strings.Contains(stdout.String(), "running SQL checks") || !strings.Contains(stdout.String(), "Time in phase\t300s") ||
		!strings.Contains(stdout.String(), "backup status "+item.DatabaseID+" --run-id ") ||
		!strings.Contains(stdout.String(), strings.Join(item.FirstRun.CommandArgs, " ")) {
		t.Fatalf("overdue issues text exit=%d output=%s", exit, stdout)
	}
	stdout.Reset()
	if exit := main.Run(append(continued, "--json")); exit != 0 {
		t.Fatalf("issues JSON exit=%d output=%s", exit, stdout)
	}
	var page api.ProjectBackupScheduleIssuePage
	if err := json.Unmarshal(stdout.Bytes(), &page); err != nil || page.NextCursor != "" ||
		len(page.Items) != 1 || page.Items[0].HeadroomGate != api.BackupScheduleHeadroomPending ||
		page.Items[0].IssueCode != api.BackupScheduleIssueFirstRunOverdue ||
		page.Items[0].FirstRun.APIPath != item.FirstRun.APIPath || page.Items[0].PendingDiagnostics == nil ||
		page.Items[0].PendingDiagnostics.FollowUp.Code != "inspect_backup_verification" {
		t.Fatalf("issues JSON lost exact failure evidence: %s (%v)", stdout, err)
	}
	if exit := main.Run(append(args, "--require-headroom")); exit == 0 || calls.Load() != 3 {
		t.Fatalf("issues accepted an exact-plan gate flag: exit=%d requests=%d", exit, calls.Load())
	}
	stdout.Reset()
	recovery := append(append([]string{}, args...), "--cursor", "recovery", "--diagnose")
	command := "gregale --org commerce postgres backup-schedule-recovery " + item.DatabaseID +
		" --project shop --plan-id " + item.PlanID + " --status --check-promotion --json"
	if exit := main.Run(recovery); exit != 0 || !strings.Contains(stdout.String(), "Next step\t"+command) ||
		strings.Contains(stdout.String(), "Inspect recovery\t") {
		t.Fatalf("verified recovery did not prefer the exact next step: exit=%d output=%s", exit, stdout)
	}
	stdout.Reset()
	if exit := main.Run(append(recovery, "--json")); exit != 0 || !strings.Contains(stdout.String(), api.BackupScheduleRecoveryRecheckStep) ||
		!strings.Contains(stdout.String(), `"check_promotion":true`) && !strings.Contains(stdout.String(), `"check_promotion": true`) {
		t.Fatalf("diagnosed recovery JSON lost the promotion recheck: exit=%d output=%s", exit, stdout)
	}

}

func TestPostgresBackupSchedulePendingDiagnosticsCLI(t *testing.T) {
	observed := time.Now().UTC().Truncate(time.Second)
	admitted := observed.Add(-2 * time.Minute)
	age := int64(120)
	result := api.ProjectBackupScheduleFirstRun{
		PlanID: uuid.NewString(), Project: "shop", ProjectID: uuid.NewString(),
		Database: "orders", DatabaseID: uuid.NewString(), Status: "verifying",
		HeadroomGate: api.BackupScheduleHeadroomPending, Scope: api.BackupScheduleImpactProjectScope,
		ScheduleRevision: uuid.NewString(), ScheduledAt: &admitted, VerificationRunID: uuid.NewString(),
		Environments: []api.ProjectBackupScheduleFirstRunEnvironment{{
			Environment: "production", EnvironmentID: uuid.NewString(), PolicyRevision: 1,
			Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "checkout", AppID: uuid.NewString()}},
		}},
		PendingDiagnostics: &api.BackupSchedulePendingDiagnostics{
			ReasonCode: api.BackupSchedulePendingVerificationChecking, ObservedAt: observed,
			PhaseSince: &admitted, PhaseAgeSeconds: &age, LastProgressAt: &admitted, LastProgressCode: "verification_admitted",
		},
	}
	result.PendingDiagnostics.FollowUp = result.PendingDiagnosticFollowUp("commerce")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/commerce/projects/shop/backup-schedule-changes/"+result.PlanID+"/first-run" {
			t.Errorf("unexpected pending diagnostics request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(result)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	stdout, _, restoreIO := main.SwapIO(t)
	defer restoreIO()
	args := []string{"--org", "commerce", "postgres", "backup-schedule", "orders", "--project", "shop", "--check-plan", result.PlanID}
	if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), "running SQL checks") ||
		!strings.Contains(stdout.String(), "Time in phase\t120s") ||
		!strings.Contains(stdout.String(), "verification admitted") ||
		!strings.Contains(stdout.String(), "backup status "+result.DatabaseID+" --run-id "+result.VerificationRunID) {
		t.Fatalf("pending diagnostics text exit=%d output=%s", exit, stdout)
	}
	stdout.Reset()
	if exit := main.Run(append(args, "--require-headroom", "--json")); exit != 1 {
		t.Fatalf("pending diagnostics changed CI outcome: exit=%d output=%s", exit, stdout)
	}
	var decoded api.ProjectBackupScheduleFirstRun
	if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil || decoded.HeadroomGate != api.BackupScheduleHeadroomPending ||
		decoded.PendingDiagnostics == nil || decoded.PendingDiagnostics.FollowUp == nil ||
		decoded.PendingDiagnostics.FollowUp.APIPath != result.PendingDiagnostics.FollowUp.APIPath {
		t.Fatalf("pending diagnostics lost the exact JSON read: %s (%v)", stdout, err)
	}
}

func TestPostgresBackupScheduleRecoveryCLI(t *testing.T) {
	hook := api.BackupScheduleFirstRunWebhookRef{App: "ci-hooks", WebhookID: uuid.NewString()}
	run := api.ProjectBackupScheduleFirstRun{
		PlanID: uuid.NewString(), Project: "shop", ProjectID: uuid.NewString(), Database: "orders", DatabaseID: uuid.NewString(),
		Scope: api.BackupScheduleImpactProjectScope, Status: "delivery_failed", ScheduleRevision: uuid.NewString(), ErrorCode: "export_unavailable",
		Environments: []api.ProjectBackupScheduleFirstRunEnvironment{{
			Environment: "production", EnvironmentID: uuid.NewString(),
			Workloads: []api.ProjectEnvironmentBackupWorkload{{WorkloadSlug: "checkout", AppID: uuid.NewString()}},
		}},
	}
	at := time.Now().UTC()
	preview := run.RecoveryPreview("commerce", at)
	refresh := api.ManagedPostgresBackupRefreshPlan{
		DatabaseID: run.DatabaseID, BucketID: uuid.NewString(), BucketAppID: uuid.NewString(),
		DailyAtUTC: "02:00", NextRunAt: at.Add(time.Hour), PlanDigest: strings.Repeat("a", 64),
	}
	approval := preview.LinkedApproval("commerce", uuid.NewString(), refresh.PlanDigest)
	preview.Status, preview.ReasonCode = api.BackupScheduleRecoveryReady, api.BackupScheduleRecoveryRefreshReady
	preview.RefreshPlan, preview.Approval = &refresh, &approval
	var requests, statusReads, recheckReads, approvals atomic.Int32
	status := api.ProjectBackupScheduleRecoveryStatus{
		ProjectBackupScheduleRecoveryScope: preview.ProjectBackupScheduleRecoveryScope,
		PromotionChecks:                    preview.RecoveryPromotionChecks("commerce"),
		Recovery: api.BackupScheduleRecoveryReceipt{Status: api.BackupScheduleRecoveryInProgress,
			OperationID: approval.OperationID, RefreshState: "delivering", StartedAt: &at},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := "/v1/orgs/commerce/projects/shop/backup-schedule-changes/" + run.PlanID
		if r.Method == http.MethodGet && r.URL.Path == prefix+"/recovery-status" && r.URL.Query().Get("database") == "orders" {
			statusReads.Add(1)
			result := status
			if r.URL.Query().Get("check_promotion") == "true" {
				environment := run.Environments[0]
				bound := false
				row := api.BackupSchedulePromotionEnvironmentCheck{
					Environment: environment.Environment, EnvironmentID: environment.EnvironmentID,
					Status: "not_applicable", ReasonCode: "environment_backup_check_no_bindings", ReviewedDatabaseBound: &bound,
					BackupCheck: &api.ProjectEnvironmentBackupCheckResponse{
						ProjectSlug: run.Project, ProjectID: run.ProjectID, Environment: environment.Environment, EnvironmentID: environment.EnvironmentID,
						EvaluatedAt: at, InventoryComplete: true, Status: "not_applicable", Code: "environment_backup_check_no_bindings",
						MaxAgeSeconds: 86400, MaxAgeSource: "policy", Policy: &api.ProjectPromotionBackupPolicy{Revision: 1, MaxAgeSeconds: 86400},
						Workloads: environment.Workloads, Databases: []api.ProjectEnvironmentBackupDatabase{},
					},
				}
				if recheckReads.Add(1) == 2 {
					row.Status, row.ReasonCode = api.BackupSchedulePromotionIncomplete, api.BackupSchedulePromotionPolicyDisabled
					row.ReviewedDatabaseBound, row.BackupCheck = nil, nil
				}
				recheck := api.BackupSchedulePromotionRecheck{Environments: []api.BackupSchedulePromotionEnvironmentCheck{row}}
				recheck.Status = recheck.Verdict()
				result.PromotionRecheck = &recheck
			}
			_ = json.NewEncoder(w).Encode(result)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == prefix+"/recovery/"+approval.OperationID && r.URL.Query().Get("database") == "orders" {
			var submitted api.StartProjectBackupScheduleRecoveryRequest
			if err := json.NewDecoder(r.Body).Decode(&submitted); err != nil || submitted.StartManagedPostgresBackupRefreshRequest != approval.Request ||
				submitted.RecoveryWebhook == nil || *submitted.RecoveryWebhook != hook {
				t.Errorf("approval lost the reviewed digest: %+v (%v)", submitted, err)
			}
			result := status
			result.Recovery.WebhookDelivery = &api.BackupScheduleFirstRunWebhookDelivery{
				AppID: uuid.NewString(), WebhookID: hook.WebhookID, Status: api.BackupScheduleWebhookWaiting,
			}
			approvals.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(result)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/commerce/projects/shop/backup-schedule-changes/"+run.PlanID+"/recovery-preview" ||
			r.URL.Query().Get("database") != "orders" {
			t.Errorf("unexpected recovery preview request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		response := preview
		switch requests.Add(1) {
		case 3:
			response.Status, response.ReasonCode = api.BackupScheduleRecoveryBlocked, api.BackupScheduleRecoveryScheduleBusy
			response.RefreshPlan, response.Approval = nil, nil
		case 4:
			badApproval := approval
			badApproval.APIPath = strings.Replace(badApproval.APIPath, "commerce", "elsewhere", 1)
			response.Approval = &badApproval
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)
	main.SetupConnectionProfiles(t)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	args := []string{"--profile", "staging", "--org", "commerce", "postgres", "backup-schedule-recovery", "orders", "--project", "shop", "--plan-id", run.PlanID}
	withProfile := func(args []string) []string {
		return append([]string{"gregale", "--profile", "staging"}, args[1:]...)
	}
	if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), strings.Join(withProfile(approval.CommandArgs), " ")) {
		t.Fatalf("recovery preview omitted the exact approval command: exit=%d output=%s", exit, &stdout)
	}
	jsonArgs := append(append([]string{}, args...), "--json")
	stdout.Reset()
	var result api.ProjectBackupScheduleRecoveryPreview
	if exit := main.Run(jsonArgs); exit != 0 {
		t.Fatalf("recovery preview failed: exit=%d output=%s", exit, &stdout)
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.Approval == nil ||
		result.Approval.Request.PlanDigest != refresh.PlanDigest || result.PlanID != run.PlanID ||
		!slices.Equal(result.Approval.CommandArgs, withProfile(approval.CommandArgs)) ||
		!slices.Equal(result.FirstRun.CommandArgs, withProfile(preview.FirstRun.CommandArgs)) {
		t.Fatalf("JSON recovery preview lost the approval handoff: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), "schedule_busy") ||
		strings.Contains(stdout.String(), "--plan-digest") ||
		!strings.Contains(stdout.String(), strings.Join(withProfile(preview.FirstRun.CommandArgs), " ")) {
		t.Fatalf("blocked preview exposed approval: exit=%d output=%s", exit, &stdout)
	}
	stdout.Reset()
	if exit := main.Run(jsonArgs); exit == 0 || strings.Contains(stdout.String(), "elsewhere") || requests.Load() != 4 {
		t.Fatalf("preview accepted approval for another organization: exit=%d output=%s calls=%d", exit, &stdout, requests.Load())
	}
	stdout.Reset()
	if exit := main.Run(append(jsonArgs, "--status")); exit != 0 || !strings.Contains(stdout.String(), approval.OperationID) ||
		statusReads.Load() != 1 || approvals.Load() != 0 {
		t.Fatalf("status did not read just the linked operation: exit=%d output=%s", exit, &stdout)
	}
	var linked api.ProjectBackupScheduleRecoveryStatus
	if err := json.Unmarshal(stdout.Bytes(), &linked); err != nil || len(linked.PromotionChecks) != 1 ||
		!slices.Equal(linked.PromotionChecks[0].CommandArgs, withProfile(status.PromotionChecks[0].CommandArgs)) {
		t.Fatalf("JSON promotion check lost the selected profile: %s (%v)", &stdout, err)
	}
	stdout.Reset()
	recheckArgs := append(append([]string{}, jsonArgs...), "--status", "--check-promotion")
	if exit := main.Run(recheckArgs); exit != 0 || !strings.Contains(stdout.String(), `"promotion_recheck"`) ||
		!strings.Contains(stdout.String(), `"not_applicable"`) || recheckReads.Load() != 1 || approvals.Load() != 0 {
		t.Fatalf("promotion recheck did not report the current gate: exit=%d output=%s", exit, &stdout)
	}
	stdout.Reset()
	if exit := main.Run(recheckArgs); exit != 1 || !strings.Contains(stdout.String(), api.BackupSchedulePromotionPolicyDisabled) ||
		recheckReads.Load() != 2 || approvals.Load() != 0 {
		t.Fatalf("incomplete promotion gate did not return a CI failure with evidence: exit=%d output=%s", exit, &stdout)
	}
	if exit := main.Run(append(jsonArgs, "--check-promotion")); exit != 1 || statusReads.Load() != 3 || requests.Load() != 4 {
		t.Fatalf("recheck without status should fail before making a request: exit=%d", exit)
	}

	stdout.Reset()
	if exit := main.Run(append(jsonArgs, "--yes", "--operation-id", approval.OperationID, "--plan-digest", refresh.PlanDigest,
		"--recovery-webhook", hook.App+"/"+hook.WebhookID)); exit != 0 ||
		!strings.Contains(stdout.String(), approval.OperationID) || !strings.Contains(stdout.String(), hook.WebhookID) || approvals.Load() != 1 {
		t.Fatalf("approval did not submit the linked operation: exit=%d output=%s", exit, &stdout)
	}
	stdout.Reset()
	if exit := main.Run(append(args, "--status")); exit != 0 ||
		!strings.Contains(stdout.String(), strings.Join(withProfile(status.PromotionChecks[0].CommandArgs), " ")) {
		t.Fatalf("terminal promotion check lost the selected profile: exit=%d output=%s", exit, &stdout)
	}
}
