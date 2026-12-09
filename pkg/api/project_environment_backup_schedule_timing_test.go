package api

import (
	"slices"
	"testing"
	"time"
)

func TestProjectEnvironmentBackupScheduleFollowUp(t *testing.T) {
	const databaseID = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	const activeRefresh = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	const organization = "north-team"
	report := ProjectEnvironmentBackupCheckResponse{
		ProjectSlug: "shop", Environment: "production", Policy: &ProjectPromotionBackupPolicy{MaxAgeSeconds: 86400},
	}
	row := ProjectEnvironmentBackupDatabase{
		BackupCheck:    ManagedPostgresBackupCheck{DatabaseID: databaseID},
		Bindings:       []ProjectPromotionRecoveryBinding{{WorkloadSlug: "orders"}},
		ScheduleTiming: &ProjectEnvironmentBackupScheduleTiming{Code: BackupScheduleStartsAfterExpiry},
	}
	if report.BackupScheduleFollowUp(row, organization, false) != nil {
		t.Fatal("offered privileged planning to a caller without access")
	}
	action := report.BackupScheduleFollowUp(row, organization, true)
	if action == nil || !slices.Equal(action.CommandArgs, []string{"gregale", "--org", organization, "postgres", "backup", "refresh", databaseID, "--plan", "--json"}) ||
		action.MCPArgs["database"] != databaseID || action.MCPArgs["app"] != "orders" {
		t.Fatalf("unexpected preview scope: %+v", action)
	}
	row.ScheduleTiming.FollowUp = action
	if !report.validScheduleTimingFollowUp(row, organization) || report.validScheduleTimingFollowUp(row, "other-team") {
		t.Fatal("preview scope was not checked against the requested organization")
	}
	action.MCPArgs["environment"] = "staging"
	if report.validScheduleTimingFollowUp(row, organization) {
		t.Fatal("accepted a preview for a different environment")
	}
	row.DeliveryErrorCode = "destination_unavailable"
	if report.BackupScheduleFollowUp(row, organization, true) != nil {
		t.Fatal("offered a preview despite a recorded delivery failure")
	}
	row.ScheduleTiming.Code = BackupScheduleRefreshInProgress
	row.ScheduleTiming.ActiveRefreshID = activeRefresh
	action = report.BackupScheduleFollowUp(row, organization, false)
	if action == nil || action.Code != "follow_backup_refresh" || action.MCPArgs["refresh_id"] != activeRefresh {
		t.Fatalf("active refresh should be readable without planning access: %+v", action)
	}
}

func TestProjectEnvironmentBackupScheduleTiming(t *testing.T) {
	const refreshID = "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	now := time.Date(2026, time.December, 1, 13, 0, 0, 0, time.UTC)
	deadline := now.Add(time.Hour)
	late, early := deadline.Add(time.Hour), deadline.Add(-30*time.Minute)
	maxAge, warning := 24*time.Hour, 2*time.Hour
	capture := deadline.Add(-maxAge)
	for _, tt := range []struct {
		name, status, active, code string
		start                      *time.Time
		auto                       bool
		window                     time.Duration
		seconds                    float64
	}{
		{name: "late while still passing", status: "passed", start: &late, auto: true, window: warning, code: BackupScheduleStartsAfterExpiry, seconds: -3600},
		{name: "at the deadline", status: "passed", start: &deadline, auto: true, window: warning, code: BackupScheduleStartsAtExpiry},
		{name: "automatic verification", status: "passed", start: &early, auto: true, window: warning, code: BackupScheduleStartsBeforeExpiry, seconds: 1800},
		{name: "manual verification", status: "passed", start: &early, window: warning, code: BackupScheduleManualVerification, seconds: 1800},
		{name: "active refresh", status: "passed", start: &late, active: refreshID, window: warning, code: BackupScheduleRefreshInProgress, seconds: -3600},
		{name: "no schedule and no delivery", status: "missing", code: BackupScheduleMissing},
		{name: "outside window", status: "passed", start: &early, window: 30 * time.Minute},
		{name: "already stale", status: "stale", start: &late, window: warning},
		{name: "new delivery unverified", status: "unverified", start: &early, window: warning},
		{name: "scheduled first delivery", status: "missing", start: &early, window: warning},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := ProjectEnvironmentBackupDatabase{BackupCheck: ManagedPostgresBackupCheck{
				Passed: tt.status == "passed", Status: tt.status, CapturedAt: &capture, EvaluatedAt: now,
			}}
			if tt.active != "" {
				row.Refresh = &ProjectEnvironmentBackupRefreshStatus{OperationID: refreshID, State: "exporting"}
			}
			row.ScheduleTiming = row.BackupScheduleTiming(maxAge, tt.window, tt.start, tt.auto, tt.active)
			timing := row.ScheduleTiming
			if tt.code == "" {
				if timing != nil {
					t.Fatalf("unexpected timing: %+v", timing)
				}
				return
			}
			if timing == nil || timing.Code != tt.code || timing.ActiveRefreshID != tt.active ||
				!row.validBackupScheduleTiming(maxAge, tt.window, nil) {
				t.Fatalf("unexpected timing: %+v", timing)
			}
			if tt.start == nil {
				if timing.FreshUntil != nil || timing.NextRunAt != nil || timing.SecondsBeforeExpiry != nil || timing.VerifyAfterDelivery != nil {
					t.Fatalf("invented schedule evidence: %+v", timing)
				}
				return
			}
			if timing.FreshUntil == nil || !timing.FreshUntil.Equal(deadline) || timing.NextRunAt == nil || !timing.NextRunAt.Equal(*tt.start) ||
				timing.SecondsBeforeExpiry == nil || *timing.SecondsBeforeExpiry != tt.seconds ||
				timing.VerifyAfterDelivery == nil || *timing.VerifyAfterDelivery != tt.auto {
				t.Fatalf("incorrect schedule evidence: %+v", timing)
			}
			*timing.SecondsBeforeExpiry += 60
			if row.validBackupScheduleTiming(maxAge, tt.window, nil) {
				t.Fatal("accepted schedule headroom that disagrees with the timestamps")
			}
		})
	}
}

func TestProjectEnvironmentBackupCompletionForecast(t *testing.T) {
	now := time.Date(2026, time.December, 3, 13, 0, 0, 0, time.UTC)
	start, expiry := now.Add(45*time.Minute), now.Add(time.Hour)
	auto := true
	row := ProjectEnvironmentBackupDatabase{
		BackupCheck: ManagedPostgresBackupCheck{DatabaseID: "51942b2f-7d08-4d07-ac6e-b973fe20dfae"},
		Bindings:    []ProjectPromotionRecoveryBinding{{WorkloadSlug: "web"}},
		ScheduleTiming: &ProjectEnvironmentBackupScheduleTiming{
			Code: BackupScheduleStartsBeforeExpiry, FreshUntil: &expiry, NextRunAt: &start, VerifyAfterDelivery: &auto,
		},
	}
	report := ProjectEnvironmentBackupCheckResponse{ProjectSlug: "shop", Environment: "production"}
	for _, tc := range []struct {
		samples []float64
		reason  string
		preview bool
	}{
		{[]float64{400, 600}, BackupCompletionInsufficient, false},
		{[]float64{300, 600, 800}, BackupCompletionBeforeExpiry, false},
		{[]float64{300, 600, 900}, BackupCompletionMayMiss, true},
		{[]float64{900, 1200, 1500}, BackupCompletionAfterExpiry, true},
	} {
		timing := row.ScheduleTiming
		f := timing.ForecastCompletion(tc.samples)
		timing.CompletionForecast = f
		if f.Reason != tc.reason || f.SampleCount != len(tc.samples) || !timing.validCompletionForecast(now) {
			t.Fatalf("invalid forecast for %v: %+v", tc.samples, f)
		}
		f.FollowUp = report.BackupCompletionFollowUp(row, "north-team", true)
		if (f.FollowUp != nil) != tc.preview || row.CanPlanAtRiskRefresh() ||
			report.BackupScheduleFollowUp(row, "north-team", true) != nil ||
			report.BackupCompletionFollowUp(row, "north-team", false) != nil {
			t.Fatalf("unexpected planning availability: %+v", timing)
		}
		if tc.preview {
			expected := []string{"gregale", "--org", "north-team", "postgres", "backup", "refresh", row.BackupCheck.DatabaseID, "--plan", "--json"}
			if !slices.Equal(f.FollowUp.CommandArgs, expected) || f.FollowUp.MCPTool != "gregale_plan_postgres_backup_refresh" {
				t.Fatalf("incorrect single database preview: %+v", f.FollowUp)
			}
		}
	}
	row.ScheduleTiming.CompletionForecast.Reason = BackupCompletionBeforeExpiry
	if row.ScheduleTiming.validCompletionForecast(now) {
		t.Fatal("accepted a reason that disagrees with the completion range")
	}
}
