package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestProjectEnvironmentBackupAlertsCLI(t *testing.T) {
	start := time.Date(2026, 12, 3, 13, 45, 0, 0, time.UTC)
	deadline, earliest, latest := start.Add(15*time.Minute), start.Add(25*time.Minute), start.Add(40*time.Minute)
	row := api.ProjectEnvironmentBackupAlertItem{
		Project: "shop", ProjectID: uuid.NewString(), Environment: "production", EnvironmentID: uuid.NewString(),
		Status: "warning", EvaluatedAt: start.Add(-time.Minute), FreshUntil: deadline,
		Workloads: []api.ProjectEnvironmentBackupWorkload{{AppID: uuid.NewString(), WorkloadSlug: "checkout"}},
		CompletionForecasts: []api.ProjectEnvironmentBackupAlertForecast{{
			DatabaseID: uuid.NewString(), DatabaseName: "orders", FreshUntil: deadline, NextRunAt: start, VerifyAfterDelivery: true,
			Forecast: api.ProjectEnvironmentBackupCompletionForecast{
				Status: "estimated", Reason: api.BackupCompletionAfterExpiry, SampleCount: 3,
				EarliestCompletionAt: &earliest, LatestCompletionAt: &latest,
			},
		}},
	}
	row.FollowUp = row.CheckFollowUp("north-team")
	database := row.CompletionForecasts[0].DatabaseID
	preview := []string{"gregale", "--org", "north-team", "postgres", "backup", "refresh", database, "--plan", "--json"}
	row.CompletionForecasts[0].Forecast.FollowUp = &api.ProjectEnvironmentBackupFollowUp{Code: "plan_backup_refresh", CommandArgs: preview}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/orgs/north-team/projects/environments/backup-alerts" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		if r.URL.Query().Get("cursor") == "" {
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentBackupAlertPage{Items: []api.ProjectEnvironmentBackupAlertItem{row}, CoverageComplete: true})
			return
		}
		if r.URL.Query().Get("limit") != "1" || r.URL.Query().Get("cursor") != "from-first-page" {
			t.Errorf("unexpected pagination: %s", r.URL)
		}
		_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentBackupAlertPage{
			Items: []api.ProjectEnvironmentBackupAlertItem{}, CoverageComplete: false, NextCursor: "next-page",
		})
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-key")
	var out, errOut bytes.Buffer
	oldOut, oldErr, oldJSON, oldOrg := osStdout, osStderr, jsonOutput, projectOrganization
	osStdout, osStderr, jsonOutput, projectOrganization = &out, &errOut, true, "north-team"
	t.Cleanup(func() { osStdout, osStderr, jsonOutput, projectOrganization = oldOut, oldErr, oldJSON, oldOrg })
	if code := cmdProjectsEnvironments([]string{"backup-alerts", "--limit", "1", "--cursor", "from-first-page"}); code != 1 {
		t.Fatalf("partial coverage exit = %d, stderr = %s", code, &errOut)
	}
	var page api.ProjectEnvironmentBackupAlertPage
	if err := json.Unmarshal(out.Bytes(), &page); err != nil || page.CoverageComplete || page.NextCursor != "next-page" || page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("partial result or cursor lost: %s, %v", &out, err)
	}

	out.Reset()
	if code := cmdProjectsEnvironments([]string{"backup-alerts"}); code != 0 {
		t.Fatalf("forecast JSON exit = %d, stderr = %s", code, &errOut)
	}
	if err := json.Unmarshal(out.Bytes(), &page); err != nil || len(page.Items) != 1 || len(page.Items[0].CompletionForecasts) != 1 ||
		page.Items[0].CompletionForecasts[0].Forecast.Reason != api.BackupCompletionAfterExpiry {
		t.Fatalf("forecast missing from JSON: %s (%v)", &out, err)
	}

	out.Reset()
	jsonOutput = false
	if code := cmdProjectsEnvironments([]string{"backup-alerts"}); code != 0 {
		t.Fatalf("forecast text exit = %d, stderr = %s", code, &errOut)
	}
	for _, want := range []string{"Database orders  expires 2026-12-03T14:00:00Z",
		"Estimated completion 2026-12-03T14:10:00Z to 2026-12-03T14:25:00Z (3 comparable runs)",
		strings.Join(preview, " "), strings.Join(row.FollowUp.CommandArgs, " ")} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("forecast text missing %q: %s", want, &out)
		}
	}
}
