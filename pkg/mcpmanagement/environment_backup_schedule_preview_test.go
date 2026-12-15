package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvironmentBackupSchedulePreviewConsent(t *testing.T) {
	at := time.Date(2026, 12, 3, 23, 0, 0, 0, time.UTC)
	proposed := at.Add(3 * time.Hour)
	expiry := proposed.Add(time.Hour)
	headroom := expiry.Sub(proposed).Seconds()
	appID := uuid.NewString()
	preview := api.ProjectEnvironmentBackupSchedulePreview{
		Project: "shop", ProjectID: uuid.NewString(), Environment: "production", EnvironmentID: uuid.NewString(),
		DatabaseID: uuid.NewString(), DatabaseName: "orders", PolicyRevision: 1,
		Workloads:   []api.ProjectEnvironmentBackupWorkload{{AppID: appID, WorkloadSlug: "alpha"}},
		EvaluatedAt: at, BackupStatus: "passed", DailyAtUTC: "02:00", VerifyAfterDelivery: true,
		CurrentNextRunAt: proposed.Add(time.Hour), ProposedNextRunAt: proposed, FreshUntil: &expiry,
		ForecastBasis: api.BackupForecastCurrentScheduleHistory, StartSecondsBeforeExpiry: &headroom,
		CompletionForecast: &api.ProjectEnvironmentBackupCompletionForecast{Status: "unknown", Reason: api.BackupCompletionInsufficient, SampleCount: 2},
	}
	var partial atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("schedule preview attempted a write: %s %s", r.Method, r.URL)
			http.Error(w, "unexpected write", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/v1/projects/shop":
			_ = json.NewEncoder(w).Encode(api.ProjectResponse{
				ProjectSummaryResponse: api.ProjectSummaryResponse{ID: preview.ProjectID, Slug: preview.Project},
			})
		case "/v1/projects/shop/environments/production":
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentResponse{ID: preview.EnvironmentID, ProjectID: preview.ProjectID, Slug: preview.Environment})
		case "/v1/projects/shop/environments/production/backup-schedule-preview":
			if r.URL.Query().Get("database") != preview.DatabaseID || r.URL.Query().Get("daily_at_utc") != preview.DailyAtUTC {
				t.Errorf("unexpected preview query: %s", r.URL)
			}
			response := preview
			if partial.Load() {
				response.Workloads = []api.ProjectEnvironmentBackupWorkload{{AppID: uuid.NewString(), WorkloadSlug: "other-app"}}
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
		"shop/production": {Project: preview.Project, ProjectID: preview.ProjectID, Environment: preview.Environment,
			EnvironmentID: preview.EnvironmentID, Apps: map[string]string{"alpha": appID}},
	}
	session, ctx := connectConfiguredTestServer(t, server, opts, "2026-07-28")
	args := map[string]any{"project": preview.Project, "environment": preview.Environment, "database": preview.DatabaseID, "daily_at_utc": preview.DailyAtUTC}
	result := callTool(t, ctx, session, environmentBackupSchedulePreviewTool, args, false)
	var forecast api.ProjectEnvironmentBackupCompletionForecast
	if string(result["forecast_basis"]) != `"current_schedule_history"` || string(result["database_id"]) != `"`+preview.DatabaseID+`"` ||
		json.Unmarshal(result["completion_forecast"], &forecast) != nil || forecast.Reason != api.BackupCompletionInsufficient || forecast.SampleCount != 2 {
		t.Fatalf("missing scoped preview: %v", result)
	}
	partial.Store(true)
	denied := callTool(t, ctx, session, environmentBackupSchedulePreviewTool, args, true)
	if string(denied["code"]) != `"app_access_denied"` {
		t.Fatalf("partial consent exposed schedule evidence: %v", denied)
	}
}
