package api

import (
	"testing"
	"time"
)

func TestProjectBackupScheduleIssueDeadline(t *testing.T) {
	const firstEnvironment = "00000000-0000-4000-8000-000000000001"
	const secondEnvironment = "00000000-0000-4000-8000-000000000002"
	const thirdEnvironment = "00000000-0000-4000-8000-000000000003"
	expiry := time.Date(2026, 12, 4, 14, 0, 0, 0, time.FixedZone("offset", 3*3600))
	later := expiry.Add(time.Hour)
	deadline := expiry.Add(-30 * time.Minute)
	for _, test := range []struct {
		name         string
		observed     time.Time
		margin       int64
		missing      bool
		revision     BackupScheduleRevisionStatus
		phase        string
		wantOverdue  bool
		wantDeadline time.Time
	}{
		{name: "before review deadline", observed: deadline.Add(-time.Second), margin: 1800},
		{name: "at positive margin", observed: deadline, margin: 1800},
		{name: "past positive margin", observed: deadline.Add(time.Second), margin: 1800, wantOverdue: true, wantDeadline: deadline},
		{name: "at expiry with zero margin", observed: expiry, wantOverdue: true, wantDeadline: expiry},
		{name: "absent review deadline", observed: expiry, margin: 1800, missing: true},
		{name: "replaced revision", observed: expiry, margin: 1800, revision: BackupScheduleRevisionReplaced},
		{name: "verified run", observed: expiry, margin: 1800, phase: "met_headroom"},
		{name: "terminal failure", observed: expiry, margin: 1800, phase: "delivery_failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			revision, phase := test.revision, test.phase
			if revision == "" {
				revision = BackupScheduleRevisionActive
			}
			if phase == "" {
				phase = "verifying"
			}
			run := ProjectBackupScheduleFirstRun{
				Status: phase, MinimumHeadroomSeconds: test.margin,
				Environments: []ProjectBackupScheduleFirstRunEnvironment{
					{EnvironmentID: thirdEnvironment, FreshUntil: &later},
					{EnvironmentID: secondEnvironment, FreshUntil: &expiry},
					{EnvironmentID: firstEnvironment, FreshUntil: &expiry},
				},
			}
			if test.missing {
				run.Environments[0].FreshUntil = nil
			}
			gate := run.GateOutcome()
			item := ProjectBackupScheduleHistoryItem{
				RevisionStatus: revision, FirstRunStatus: phase, HeadroomGate: gate,
				Environments: []ProjectBackupScheduleHistoryEnvironment{
					{EnvironmentID: firstEnvironment}, {EnvironmentID: secondEnvironment}, {EnvironmentID: thirdEnvironment},
				},
			}
			item.ObserveFirstRunDeadline(run, test.observed)
			if item.FirstRunStatus != phase || item.HeadroomGate != gate {
				t.Fatalf("deadline observation changed the first-run verdict: %+v", item)
			}
			if !test.wantOverdue {
				if item.IssueCode != "" || item.DeadlineAt != nil || item.ObservedAt != nil || item.LimitingEnvironmentID != "" ||
					item.IsCurrentIssue() != (phase == "delivery_failed") {
					t.Fatalf("unexpected deadline issue: %+v", item)
				}
				return
			}
			if !item.IsCurrentIssue() || item.IssueCode != BackupScheduleIssueFirstRunOverdue ||
				!item.DeadlineAt.Equal(test.wantDeadline) || item.DeadlineAt.Location() != time.UTC ||
				!item.ObservedAt.Equal(test.observed) || item.LimitingEnvironmentID != firstEnvironment {
				t.Fatalf("overdue issue did not capture the limiting deadline: %+v", item)
			}
			item.LimitingEnvironmentID = "00000000-0000-4000-8000-000000000004"
			if item.IsCurrentIssue() {
				t.Fatal("overdue issue named an environment outside its reviewed scope")
			}
		})
	}
}
