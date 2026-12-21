package api

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestProjectEnvironmentBackupAlertForecastScope(t *testing.T) {
	now := time.Now().UTC()
	deadline, start, completion := now.Add(20*time.Minute), now.Add(10*time.Minute), now.Add(25*time.Minute)
	const org = "north-team"
	item := ProjectEnvironmentBackupAlertItem{
		Project: "shop", ProjectID: uuid.NewString(), Environment: "production", EnvironmentID: uuid.NewString(),
		Status: "warning", EvaluatedAt: now, FreshUntil: deadline,
		Workloads: []ProjectEnvironmentBackupWorkload{{AppID: uuid.NewString(), WorkloadSlug: "checkout"}},
	}
	item.FollowUp = item.CheckFollowUp(org)
	database := ProjectEnvironmentBackupDatabase{
		BackupCheck: ManagedPostgresBackupCheck{DatabaseID: uuid.NewString()},
		Bindings:    []ProjectPromotionRecoveryBinding{{WorkloadSlug: "checkout"}},
	}
	report := ProjectEnvironmentBackupCheckResponse{ProjectSlug: item.Project, Environment: item.Environment}
	forecast := ProjectEnvironmentBackupAlertForecast{
		DatabaseID: database.BackupCheck.DatabaseID, DatabaseName: "orders", FreshUntil: deadline, NextRunAt: start, VerifyAfterDelivery: true,
		Forecast: ProjectEnvironmentBackupCompletionForecast{
			Status: "estimated", Reason: BackupCompletionAfterExpiry, SampleCount: 3,
			EarliestCompletionAt: &completion, LatestCompletionAt: &completion, FollowUp: report.planBackupRefresh(database, org),
		},
	}
	item.CompletionForecasts = []ProjectEnvironmentBackupAlertForecast{forecast}
	if !item.validFor(org) {
		t.Fatal("matching forecast was rejected")
	}
	for _, field := range []string{"database", "app", "project", "environment"} {
		t.Run(field, func(t *testing.T) {
			preview := report.planBackupRefresh(database, org)
			preview.MCPArgs[field] = "outside-scope"
			forecast.Forecast.FollowUp = preview
			item.CompletionForecasts[0] = forecast
			if item.validFor(org) {
				t.Fatalf("forecast followed a preview with an unrelated %s", field)
			}
		})
	}
	forecast.Forecast.FollowUp = report.planBackupRefresh(database, org)
	item.CompletionForecasts = []ProjectEnvironmentBackupAlertForecast{forecast, forecast}
	if item.validFor(org) {
		t.Fatal("duplicate forecasts for one database were accepted")
	}
}
