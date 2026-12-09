package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresBackupCheckCLI(t *testing.T) {
	const database = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const archive = "1cd99b11-a48e-4ee0-b6e0-bf84b2fb3301"
	const run = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const base = "/v1/orgs/commerce/postgres/databases"
	now := time.Now().UTC().Truncate(time.Microsecond)
	captured, delivered, checked := now.Add(-time.Hour), now.Add(-50*time.Minute), now.Add(-time.Minute)
	var ready, wrongReceipt atomic.Bool
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET " + base:
			_ = json.NewEncoder(w).Encode(api.ManagedPostgresDatabaseList{Items: []api.ManagedPostgresDatabase{{ID: database, Name: "orders"}}})
		case "GET " + base + "/" + database + "/backup-verifications/check":
			reads.Add(1)
			if r.URL.Query().Get("max_age") != "24h0m0s" {
				t.Errorf("unexpected backup age query: %s", r.URL.RawQuery)
			}
			check := api.ManagedPostgresBackupCheck{
				DatabaseID: database, LatestArchiveID: archive, LastDeliveredAt: &delivered,
				Status: "cleanup_pending", Code: "backup_verification_cleanup_pending",
				Detail: "Waiting for cleanup.", EvaluatedAt: now, MaxAgeSeconds: 86400,
				LatestRun: &api.ManagedPostgresBackupVerification{RunID: run, ArchiveID: archive, DatabaseID: database, State: "cleaning_up", DeliveredAt: delivered, CreatedAt: checked},
			}
			if ready.Load() {
				check.Passed, check.Status, check.Code = true, "passed", "backup_archive_fresh"
				check.LatestRun.State, check.LatestRun.CapturedAt, check.LatestRun.CheckedAt, check.LatestRun.FinishedAt = "passed", &captured, &checked, &now
				if wrongReceipt.Load() {
					check.LatestRun.ArchiveID = "94d1a8a5-1792-4ee7-8e72-7c8fa912146a"
				}
				check.LastPassed = check.LatestRun
				seconds := now.Sub(captured).Seconds()
				check.CapturedAt, check.CheckedAt, check.ArchiveAgeSeconds = &captured, &checked, &seconds
			}
			check.Action = check.ReadOnlyAction("commerce")
			_ = json.NewEncoder(w).Encode(check)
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

	args := []string{"--org", "commerce", "postgres", "backup", "check", "orders", "--json"}
	if exit := main.Run(args); exit == 0 || reads.Load() != 0 {
		t.Fatalf("missing maximum age reached the server: exit %d reads %d", exit, reads.Load())
	}
	args = append(args, "--max-age", "1d")
	stdout.Reset()
	if exit := main.Run(args); exit != 1 {
		t.Fatalf("pending verification exit = %d: %s", exit, &stdout)
	}
	var check api.ManagedPostgresBackupCheck
	if err := json.Unmarshal(stdout.Bytes(), &check); err != nil || check.Passed || check.Code != "backup_verification_cleanup_pending" ||
		check.Action == nil || !slices.Equal(check.Action.CommandArgs, []string{"gregale", "--org", "commerce", "postgres", "backup", "status", database, "--run-id", run, "--json"}) {
		t.Fatalf("blocked verdict lost its follow-up: %s (%v)", &stdout, err)
	}

	ready.Store(true)
	stdout.Reset()
	if exit := main.Run(args); exit != 0 {
		t.Fatalf("passing verification exit = %d: %s", exit, &stdout)
	}
	check = api.ManagedPostgresBackupCheck{}
	if err := json.Unmarshal(stdout.Bytes(), &check); err != nil || !check.Passed || check.ArchiveAgeSeconds == nil || *check.ArchiveAgeSeconds != 3600 {
		t.Fatalf("passing verdict lost capture age: %s (%v)", &stdout, err)
	}

	wrongReceipt.Store(true)
	stdout.Reset()
	if exit := main.Run(args); exit == 0 || reads.Load() != 3 {
		t.Fatalf("CLI accepted a passing receipt for another archive: exit %d reads %d", exit, reads.Load())
	}
}
