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
