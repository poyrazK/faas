package api

import (
	"testing"
	"time"
)

func TestProjectBackupScheduleFirstRunHeadroom(t *testing.T) {
	at := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
	early, late := at.Add(30*time.Minute), at.Add(time.Hour)
	run := ProjectBackupScheduleFirstRun{
		CompletedAt: &at, MinimumHeadroomSeconds: 1800,
		Environments: []ProjectBackupScheduleFirstRunEnvironment{
			{EnvironmentID: "looser", FreshUntil: &late},
			{EnvironmentID: "limiting", FreshUntil: &early},
		},
	}
	run.CompareVerifiedHeadroom()
	if run.Status != "met_headroom" || run.LimitingEnvironmentID != "limiting" || *run.MinimumActualHeadroomSeconds != 1800 {
		t.Fatalf("exact requested margin: %+v", run)
	}
	run.MinimumHeadroomSeconds = 1801
	run.CompareVerifiedHeadroom()
	if run.Status != "missed_headroom" || *run.MinimumActualHeadroomSeconds != 1800 {
		t.Fatalf("smallest margin must meet the review: %+v", run)
	}
	run.CompletedAt, run.MinimumHeadroomSeconds = &early, 0
	run.CompareVerifiedHeadroom()
	if run.Status != "missed_headroom" || *run.MinimumActualHeadroomSeconds != 0 {
		t.Fatalf("completion at expiry is a deadline miss: %+v", run)
	}
	run.Environments[0].FreshUntil = nil
	run.CompareVerifiedHeadroom()
	if run.Status != "tracking_unavailable" || run.MinimumActualHeadroomSeconds != nil ||
		run.Environments[1].ActualHeadroomSeconds != nil {
		t.Fatalf("missing policy evidence yielded a verdict: %+v", run)
	}
}

func TestProjectBackupScheduleFirstRunGateOutcome(t *testing.T) {
	for gate, statuses := range map[BackupScheduleHeadroomGate][]string{
		BackupScheduleHeadroomPassed:      {"met_headroom"},
		BackupScheduleHeadroomPending:     {"scheduled", "delivering", "awaiting_verification", "verifying"},
		BackupScheduleHeadroomFailed:      {"missed_headroom", "delivery_failed", "verification_failed"},
		BackupScheduleHeadroomUnavailable: {"not_applied", "superseded", "tracking_unavailable", "verification_unavailable", "unknown"},
	} {
		for _, status := range statuses {
			r := ProjectBackupScheduleFirstRun{Status: status}
			if got := r.GateOutcome(); got != gate || r.Done() != (gate != BackupScheduleHeadroomPending) {
				t.Errorf("%s: gate=%s done=%t, expected gate=%s", status, got, r.Done(), gate)
			}
		}
	}
}
