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

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresRecoveryStatusCLI(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/commerce/postgres/recovery" ||
			r.URL.Query().Get("max_age") != "24h0m0s" {
			t.Errorf("unexpected recovery request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(api.ManagedPostgresRecoveryReport{
			EvaluatedAt: time.Now().UTC(), MaxAgeSeconds: 86400, NeedsAttentionCount: 1,
			Items: []api.ManagedPostgresRecoveryItem{{DatabaseID: "51942b2f-7d08-4d07-ac6e-b973fe20dfae",
				Name: "orders", DatabaseState: "ready", NeedsAttention: true, Status: "missing",
				Code: "restore_drill_evidence_missing", NextAction: "plan_restore_drill"}},
		})
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	args := []string{"--org", "commerce", "postgres", "recovery", "status", "--max-age", "24h", "--json"}
	if exit := main.Run(args); exit != 0 {
		t.Fatalf("report exit=%d output=%s", exit, &stdout)
	}
	var report api.ManagedPostgresRecoveryReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || report.NeedsAttentionCount != 1 ||
		len(report.Items) != 1 || report.Items[0].NextAction != "plan_restore_drill" {
		t.Fatalf("report lost its actionable verdict: %s (%v)", &stdout, err)
	}
	args[6] = "0s"
	if exit := main.Run(args); exit == 0 || calls.Load() != 1 {
		t.Fatalf("invalid freshness flag reached the API: exit=%d calls=%d", exit, calls.Load())
	}
}

func TestPostgresRecoveryBriefCLI(t *testing.T) {
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const runID = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const base = "/v1/orgs/commerce/postgres/databases"
	at := time.Now().UTC()
	args := []string{"gregale", "--org", "commerce", "postgres", "restore-drill-status", databaseID, runID, "--json"}
	checked := at.Add(-time.Hour)
	backup := &api.ManagedPostgresRecoveryBackup{
		State: "delivered_unverified", LastDeliveredAt: &at, LatestArchiveID: "today", VerifyAfterDelivery: true, VerificationPending: true,
		LastPassed: &api.ManagedPostgresBackupVerification{DatabaseID: databaseID, RunID: "yesterday-run",
			ArchiveID: "yesterday", State: "passed", CheckedAt: &checked},
	}
	backup.Action = backup.ReadOnlyAction(databaseID, "commerce")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected recovery write: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case base:
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabaseList{
				Items: []api.ManagedPostgresDatabase{{ID: databaseID, Name: "orders"}},
			})
		case base + "/" + databaseID + "/restore-drill-runs/recovery-status":
			if r.URL.Query().Get("max_age") != "24h0m0s" {
				t.Errorf("brief age query: %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresRecoveryBrief{
				EvaluatedAt: at, MaxAgeSeconds: 86400,
				Database: api.ManagedPostgresRecoveryItem{
					DatabaseID: databaseID, Name: "orders", DatabaseState: "ready", NeedsAttention: true,
					Status: "failed", Code: "restore_drill_failed", NextAction: "inspect_restore_drill_run",
					Evidence: &api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: databaseID, EvaluatedAt: at,
						MaxAgeSeconds: 86400, Status: "failed",
						LatestAttempt: &api.ManagedPostgresRestoreDrillRun{SourceDatabaseID: databaseID, RunID: runID, Status: "failed"}},
					PortableBackup: backup,
					Alerts:         []api.ManagedPostgresRecoveryAlert{{RunID: runID, Condition: "failed", EmailStatus: "sent"}},
				},
				Action: &api.ManagedPostgresRecoveryAction{Code: "inspect_restore_drill_run", DatabaseID: databaseID, RunID: runID, CommandArgs: args},
			})
		default:
			t.Errorf("unexpected recovery brief path: %s", r.URL)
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
	if exit := main.Run([]string{"--org", "commerce", "postgres", "recovery", "status", "orders", "--max-age", "24h", "--json"}); exit != 0 {
		t.Fatalf("brief exit=%d output=%s", exit, &stdout)
	}
	var brief api.ManagedPostgresRecoveryBrief
	if err := json.Unmarshal(stdout.Bytes(), &brief); err != nil || brief.Action == nil || brief.Action.RunID != runID ||
		!slices.Equal(brief.Action.CommandArgs, args) || len(brief.Database.Alerts) != 1 ||
		brief.Database.Alerts[0].EmailStatus != "sent" || calls.Load() != 2 {
		t.Fatalf("brief lost its exact follow-up or alert: %s (%v)", &stdout, err)
	}
	if got := brief.Database.PortableBackup; got == nil || got.State != "delivered_unverified" ||
		got.VerifiedLatest || !got.VerificationPending || got.LastPassed.ArchiveID != "yesterday" || got.LatestArchiveID != "today" {
		t.Fatalf("JSON omitted backup history: %s", &stdout)
	}
	stdout.Reset()
	if exit := main.Run([]string{"--org", "commerce", "postgres", "recovery", "status", databaseID, "--max-age", "24h"}); exit != 0 {
		t.Fatalf("backup brief rendering failed: %d %s", exit, &stdout)
	}
	for _, want := range []string{"delivered_unverified", "Automatic verification  queued", checked.Format(time.RFC3339), "yesterday-run",
		"gregale --org commerce postgres backup status " + databaseID + " --json"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("recovery output omitted %q: %s", want, &stdout)
		}
	}

}

func TestPostgresRecoveryAppBriefCLI(t *testing.T) {
	const (
		appID         = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		projectID     = "91bac70e-390d-4835-a7f2-660ff6ef4cec"
		environmentID = "40b650fc-c6df-4d96-b029-bb5fb9ca09da"
		replacementID = "ba083677-fc71-4040-abd7-189546a54828"
		databaseID    = "3f1c2a9e-8b7d-4c6e-9a1b-0d2e4f6a8c10"
		runID         = "bbf30ee2-c460-4971-a4c8-ecb375cdfe9a"
	)
	now := time.Now().UTC()
	finished := now.Add(-time.Hour)
	matched := true
	var replacement atomic.Bool
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write: %s %s", r.Method, r.URL)
			http.Error(w, "read-only fixture", http.StatusMethodNotAllowed)
			return
		}
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/v1/apps/checkout":
			write(api.AppResponse{ID: appID, Slug: "checkout", ProjectID: projectID})
		case "/v1/apps/checkout/release-review":
			if r.URL.Query().Get("environment") != "staging" {
				t.Errorf("release review used the wrong environment: %s", r.URL)
			}
			write(api.AppReleaseReview{AppID: appID, ProjectID: projectID, EnvironmentID: environmentID, Scope: "staging"})
		case "/v1/postgres/databases/" + databaseID + "/bindings":
			write(api.ManagedPostgresBindingList{Items: []api.ManagedPostgresBinding{
				{AppID: appID, DatabaseID: databaseID, Scope: "staging", State: "ready"},
			}})
		case "/v1/postgres/databases/" + databaseID + "/restore-drill-runs/recovery-status":
			if r.URL.Query().Get("max_age") != (48 * time.Hour).String() {
				t.Errorf("brief used the wrong drill age: %s", r.URL)
			}
			write(api.ManagedPostgresRecoveryBrief{EvaluatedAt: now, MaxAgeSeconds: (48 * time.Hour).Seconds(),
				Database: api.ManagedPostgresRecoveryItem{DatabaseID: databaseID, Name: "orders", Status: "passed",
					Code: "restore_drill_evidence_passed", NextAction: "none",
					Evidence: &api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: databaseID,
						EvaluatedAt: now, MaxAgeSeconds: (48 * time.Hour).Seconds(), Status: "passed"}}})
		case "/v1/apps/checkout/postgres/app-recovery-rehearsals/check":
			query := r.URL.Query()
			if query.Get("scope") != "staging" || query.Get("database_id") != databaseID || query.Get("max_age") != (24*time.Hour).String() {
				t.Errorf("check used the wrong scope or rehearsal age: %s", r.URL)
			}
			envID := environmentID
			if replacement.Load() {
				envID = replacementID
			}
			run := &api.PostgresAppRehearsal{ID: runID, App: "checkout", Scope: "staging", ProjectID: projectID,
				EnvironmentID: envID, SourceDatabaseID: databaseID, Status: "passed", HTTPStatus: http.StatusOK,
				BodyMatched: &matched, Cleanup: "complete", FinishedAt: &finished}
			write(api.PostgresAppRehearsalCheck{App: "checkout", AppID: appID, SourceDatabaseID: databaseID,
				Scope: "staging", ProjectID: projectID, EnvironmentID: envID, Status: "stale", Code: "rehearsal_release_changed",
				Detail: "The serving release changed.", NextAction: "plan_rehearsal", EvaluatedAt: now,
				MaxAgeSeconds: (24 * time.Hour).Seconds(), LatestAttempt: run, LastSuccess: run})
		default:
			t.Errorf("unexpected recovery endpoint: %s", r.URL)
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

	args := []string{"postgres", "recovery", "status", databaseID, "--app", "checkout", "--env", "staging",
		"--max-age", "2d", "--rehearsal-max-age", "24h"}
	jsonArgs := append(slices.Clone(args), "--json")
	if exit := main.Run(jsonArgs); exit != 0 {
		t.Fatalf("app brief exit=%d output=%s", exit, &stdout)
	}
	var brief struct {
		api.ManagedPostgresRecoveryBrief
		AppRehearsal        api.PostgresAppRehearsalCheck      `json:"app_rehearsal"`
		RehearsalAction     *api.ManagedPostgresRecoveryAction `json:"rehearsal_action"`
		RehearsalPlanAction *api.ManagedPostgresRecoveryAction `json:"rehearsal_plan_action"`
	}
	followUp := []string{"gregale", "postgres", "rehearsal", "status", runID, "--app", "checkout", "--json"}
	replan := []string{"gregale", "postgres", "rehearsal", "plan", databaseID, "--app", "checkout",
		"--env", "staging", "--point-in-time", "latest", "--probe-from", runID, "--json"}
	if err := json.Unmarshal(stdout.Bytes(), &brief); err != nil || brief.Database.Status != "passed" ||
		brief.AppRehearsal.Status != "stale" || brief.AppRehearsal.Passed || brief.AppRehearsal.EvidenceRunID != "" ||
		brief.AppRehearsal.LastSuccess == nil || brief.AppRehearsal.LastSuccess.ID != runID ||
		brief.RehearsalAction == nil || !slices.Equal(brief.RehearsalAction.CommandArgs, followUp) ||
		brief.RehearsalPlanAction == nil || !slices.Equal(brief.RehearsalPlanAction.CommandArgs, replan) {
		t.Fatalf("app brief lost a verdict or exact follow-up: %s (%v)", &stdout, err)
	}

	stdout.Reset()
	if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), "orders  passed") ||
		!strings.Contains(stdout.String(), "stale (rehearsal_release_changed)") ||
		!strings.Contains(stdout.String(), strings.Join(followUp, " ")) {
		t.Fatalf("app brief text exit=%d output=%s", exit, &stdout)
	}

	stdout.Reset()
	replacement.Store(true)
	if exit := main.Run(jsonArgs); exit == 0 {
		t.Fatalf("brief accepted evidence from a replaced environment: %s", &stdout)
	}
	before := requests.Load()
	if exit := main.Run([]string{"postgres", "recovery", "status", databaseID, "--env", "staging"}); exit == 0 || requests.Load() != before {
		t.Fatalf("an environment without an app reached the API: exit=%d requests=%d", exit, requests.Load())
	}
}

func TestPostgresRecoveryAlertsCLI(t *testing.T) {
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const path = "/v1/orgs/commerce/postgres/databases/" + databaseID + "/restore-drill-runs/alerts"
	grace := 1800
	policy := api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 172800, BlockedAfterSeconds: 600, BackupGraceSeconds: &grace}
	alert := api.ManagedPostgresRecoveryAlert{
		AlertID:   "110d6f54-ef70-4d77-b7de-28c084ab46ce",
		ArchiveID: "94d1a8a5-1792-4ee7-8e72-7c8fa912146a",
		RunID:     "07d7607f-4071-42d7-b629-4d1f31087523",
		Condition: "backup_failed", Code: "backup_verification_failed",
		NextAction: "inspect_backup_verification_run", EmailStatus: "sent", OpenedAt: time.Now(),
	}
	alert.Action = alert.BackupReadAction(databaseID, "commerce")
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			t.Errorf("unexpected recovery alerts path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPut {
			var body api.ManagedPostgresRecoveryAlertPolicy
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.MaxAgeSeconds != policy.MaxAgeSeconds ||
				body.BlockedAfterSeconds != policy.BlockedAfterSeconds || body.BackupGraceSeconds == nil || *body.BackupGraceSeconds != grace {
				t.Errorf("unexpected policy: %+v %v", body, err)
			}
		}
		calls.Add(1)
		view := api.ManagedPostgresRecoveryAlerts{DatabaseID: databaseID, Alerts: []api.ManagedPostgresRecoveryAlert{}}
		if r.Method != http.MethodDelete {
			view.Policy = &policy
			view.Alerts = append(view.Alerts, alert)
		}
		_ = json.NewEncoder(w).Encode(view)
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	for _, tc := range []struct {
		verb    string
		flags   []string
		enabled bool
	}{
		{"set", []string{"--max-age", "2d", "--blocked-for", "10m", "--backup-grace", "30m"}, true},
		{"status", nil, true},
		{"disable", nil, false},
	} {
		stdout.Reset()
		args := append([]string{"--org", "commerce", "--json", "postgres", "recovery", "alerts", tc.verb, databaseID}, tc.flags...)
		if exit := main.Run(args); exit != 0 {
			t.Fatalf("%s alerts exit=%d output=%s", tc.verb, exit, &stdout)
		}
		var view api.ManagedPostgresRecoveryAlerts
		if err := json.Unmarshal(stdout.Bytes(), &view); err != nil || (view.Policy != nil) != tc.enabled {
			t.Fatalf("%s alert response: %s (%v)", tc.verb, &stdout, err)
		}
	}

	stdout.Reset()
	if exit := main.Run([]string{"--org", "commerce", "postgres", "recovery", "alerts", "status", databaseID}); exit != 0 ||
		!strings.Contains(stdout.String(), "Portable backup alerts enabled") || !strings.Contains(stdout.String(), alert.ArchiveID) ||
		!strings.Contains(stdout.String(), strings.Join(alert.Action.CommandArgs, " ")) {
		t.Fatalf("human alert output omitted the policy, archive or command: %d %s", exit, &stdout)
	}
	if calls.Load() != 4 {
		t.Fatalf("unexpected recovery alert request count %d", calls.Load())
	}
}

func TestPostgresRecoveryAlertsScheduledChecksCLI(t *testing.T) {
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const path = "/v1/orgs/commerce/postgres/databases/" + databaseID + "/restore-drill-runs/alerts"
	alert := api.ManagedPostgresRecoveryAlert{
		AlertID: "110d6f54-ef70-4d77-b7de-28c084ab46ce", RunID: "07d7607f-4071-42d7-b629-4d1f31087523",
		Condition: "failed", Code: "restore_drill_row_missing", NextAction: "inspect_restore_drill_run", EmailStatus: "sent",
		OpenedAt: time.Now(), ScheduledChecks: true, ScheduleRevision: "ac13d61e-e9e1-4c78-bb00-a384b6d29dad",
		FailedCheckNames: []string{"orders_marker"},
	}
	alert.ScheduledAction = alert.FollowUpAction(databaseID, "commerce")
	var writes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			t.Errorf("unexpected recovery alerts path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		required := true
		policy := api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 172800, BlockedAfterSeconds: 1800, RequireScheduledChecks: &required}
		if r.Method == http.MethodPut {
			call := writes.Add(1)
			var body api.ManagedPostgresRecoveryAlertPolicy
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.MaxAgeSeconds != policy.MaxAgeSeconds ||
				body.BlockedAfterSeconds != policy.BlockedAfterSeconds || (body.RequireScheduledChecks == nil) != (call == 3) ||
				body.RequireScheduledChecks != nil && *body.RequireScheduledChecks != (call == 1) {
				t.Errorf("unexpected policy on write %d: %+v %v", call, body, err)
			}
			policy.RequireScheduledChecks = body.RequireScheduledChecks
		}
		_ = json.NewEncoder(w).Encode(api.ManagedPostgresRecoveryAlerts{DatabaseID: databaseID,
			Policy: &policy, Alerts: []api.ManagedPostgresRecoveryAlert{alert}})
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	for _, flags := range [][]string{{"--require-scheduled-checks"}, {"--require-scheduled-checks=false"}, nil} {
		stdout.Reset()
		args := append([]string{"--org", "commerce", "--json", "postgres", "recovery", "alerts", "set", databaseID, "--max-age", "2d"}, flags...)
		if exit := main.Run(args); exit != 0 {
			t.Fatalf("set alerts %v exit=%d output=%s", flags, exit, &stdout)
		}
		var view api.ManagedPostgresRecoveryAlerts
		if err := json.Unmarshal(stdout.Bytes(), &view); err != nil || len(view.Alerts) != 1 || view.Alerts[0].ScheduledAction == nil ||
			view.Alerts[0].ScheduleRevision != alert.ScheduleRevision || len(view.Alerts[0].FailedCheckNames) != 1 {
			t.Fatalf("set alert response omitted scheduled evidence: %s (%v)", &stdout, err)
		}
	}
	stdout.Reset()
	if exit := main.Run([]string{"--org", "commerce", "postgres", "recovery", "alerts", "status", databaseID}); exit != 0 ||
		!strings.Contains(stdout.String(), "Passing row checks from the current drill schedule are required.") ||
		!strings.Contains(stdout.String(), alert.ScheduleRevision) || !strings.Contains(stdout.String(), "orders_marker") ||
		!strings.Contains(stdout.String(), strings.Join(alert.ScheduledAction.CommandArgs, " ")) {
		t.Fatalf("human output omitted scheduled proof or command: %d %s", exit, &stdout)
	}
	if writes.Load() != 3 {
		t.Fatalf("unexpected recovery alert write count %d", writes.Load())
	}
}

func TestPostgresRecoveryPolicyStatusCLI(t *testing.T) {
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const failedRun = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const revision = "ac13d61e-e9e1-4c78-bb00-a384b6d29dad"
	at := time.Now().UTC()
	var grace atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/commerce/postgres/databases/"+databaseID+"/restore-drill-runs/recovery-status" {
			t.Errorf("unexpected recovery request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		required := true
		item := api.ManagedPostgresRecoveryItem{DatabaseID: databaseID, Name: "orders", DatabaseState: "ready", NeedsAttention: true,
			Status: "failed", Code: "restore_drill_failed", NextAction: "inspect_restore_drill_run",
			Evidence: &api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: databaseID, EvaluatedAt: at, MaxAgeSeconds: 604800,
				Passed: true, Status: "passed", LatestAttempt: &api.ManagedPostgresRestoreDrillRun{SourceDatabaseID: databaseID, RunID: "manual-pass"}},
			AlertPolicy: &api.ManagedPostgresRecoveryAlertPolicy{MaxAgeSeconds: 172800, BlockedAfterSeconds: 1800, RequireScheduledChecks: &required},
			ScheduledEvidence: &api.ManagedPostgresRestoreDrillCheck{SourceDatabaseID: databaseID, EvaluatedAt: at, MaxAgeSeconds: 172800,
				RequireScheduledChecks: true, ScheduleRevision: revision, Status: "failed",
				LatestAttempt: &api.ManagedPostgresRestoreDrillRun{SourceDatabaseID: databaseID, RunID: failedRun, ScheduleRevision: revision,
					Status: "failed", CheckResults: []api.ManagedPostgresRestoreDrillRowCheckResult{{Name: "orders_marker", Status: "failed"}}}},
		}
		command := []string{"gregale", "--org", "commerce", "postgres", "drill", "status", databaseID, failedRun, "--json"}
		if grace.Load() {
			item.Status, item.Code, item.NextAction = "missing", "restore_drill_evidence_missing", "inspect_restore_drill_schedule"
			item.ScheduledEvidence.Status, item.ScheduledEvidence.LatestAttempt = "missing", nil
			item.ScheduledEvidence.RunNowCommandArgs = item.ScheduledEvidence.ScheduledRunNowArgs("commerce")
			until := at.Add(time.Hour)
			item.ScheduledGraceUntil = &until
			command = []string{"gregale", "--org", "commerce", "postgres", "restore-drill-schedule", "status", databaseID, "--json"}
		}
		_ = json.NewEncoder(w).Encode(api.ManagedPostgresRecoveryBrief{EvaluatedAt: at, MaxAgeSeconds: 604800, Database: item,
			Action: &api.ManagedPostgresRecoveryAction{Code: item.NextAction, DatabaseID: databaseID, CommandArgs: command}})
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	var stdout bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &stdout
	t.Cleanup(func() { *main.OsStdout = previous })
	args := []string{"--org", "commerce", "postgres", "recovery", "status", databaseID}
	if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), revision) ||
		!strings.Contains(stdout.String(), failedRun) || !strings.Contains(stdout.String(), "orders_marker") ||
		strings.Contains(stdout.String(), "manual-pass") {
		t.Fatalf("brief omitted the evidence used for the verdict: %d %s", exit, &stdout)
	}
	grace.Store(true)
	stdout.Reset()
	if exit := main.Run(args); exit != 0 || !strings.Contains(stdout.String(), "Awaiting scheduled verification") ||
		!strings.Contains(stdout.String(), "run-now "+databaseID+" --schedule-revision "+revision) {
		t.Fatalf("brief omitted the grace deadline or pinned command: %d %s", exit, &stdout)
	}
}
