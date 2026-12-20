package api

import (
	"testing"
	"time"
)

func TestPostgresRestoreSwitchGate(t *testing.T) {
	const (
		deploymentID = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		databaseID   = "bc055def-22ce-4fd0-9a7c-e76073d81aa5"
		passID       = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
	)
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	checkedAt, startedAt := now.Add(-time.Minute), now.Add(-2*time.Minute)
	pass := PostgresRestoreSwitchVerification{
		AttemptID: passID, AttemptedAt: &startedAt, DeploymentID: deploymentID, TargetDatabaseID: databaseID,
		Verification: PostgresRestoreSwitchProbe{Status: RestoreSwitchVerificationPassed, CheckedAt: &checkedAt},
	}
	for _, tc := range []struct {
		name   string
		change func(*PostgresRestoreSwitchStatus)
		maxAge time.Duration
		code   string
		passed bool
	}{
		{"fresh at the inclusive age limit", nil, time.Minute, "restore_switch_verification_passed", true},
		{"too old", nil, time.Minute - time.Nanosecond, "restore_switch_verification_expired", false},
		{"pending switch", func(s *PostgresRestoreSwitchStatus) { s.Switch.Phase = "draining" }, time.Hour, "restore_switch_pending", false},
		{"incomplete switch", func(s *PostgresRestoreSwitchStatus) { s.Switch.Phase = "failed" }, time.Hour, "restore_switch_incomplete", false},
		{"empty history", func(s *PostgresRestoreSwitchStatus) { s.LatestAttempt, s.LastPass = nil, nil }, time.Hour, "restore_switch_verification_missing", false},
		{"newer failure", func(s *PostgresRestoreSwitchStatus) {
			s.LatestAttempt.Verification.Status = RestoreSwitchVerificationFailed
			s.LatestAttempt.Verification.Detail = "The rehearsed response did not match."
		}, time.Hour, "restore_switch_verification_failed", false},
		{"stale observation", func(s *PostgresRestoreSwitchStatus) {
			s.LatestAttempt.Verification.Status = RestoreSwitchVerificationStale
		}, time.Hour, "restore_switch_verification_stale", false},
		{"changed target", func(s *PostgresRestoreSwitchStatus) { s.Switch.TargetDatabaseID = passID }, time.Hour, "restore_switch_verification_target_changed", false},
		{"future probe timestamp", func(s *PostgresRestoreSwitchStatus) {
			checked := now.Add(time.Nanosecond)
			s.LatestAttempt.Verification.CheckedAt = &checked
		}, time.Hour, "restore_switch_verification_time_unverified", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			latest := pass
			status := PostgresRestoreSwitchStatus{
				Switch:        DatabaseSwitch{Phase: "completed", TargetDeploymentID: deploymentID, TargetDatabaseID: databaseID},
				LatestAttempt: &latest, LastPass: &pass,
			}
			if tc.change != nil {
				tc.change(&status)
			}
			got := status.EvaluateVerification(now, tc.maxAge)
			if got.Code != tc.code || got.Passed != tc.passed || !got.EvaluatedAt.Equal(now) ||
				(got.EvidenceAttemptID == passID) != tc.passed {
				t.Fatalf("gate = %+v, want %s (passed=%t)", got, tc.code, tc.passed)
			}
			if tc.passed && (got.EvidenceAgeSeconds == nil || *got.EvidenceAgeSeconds != 60) {
				t.Fatalf("gate did not age the completed probe: %+v", got)
			}
		})
	}
}

func TestPostgresRestoreSwitchCheckRequiresCurrentVerdict(t *testing.T) {
	const (
		attemptID    = "d12e4cb2-31ef-4532-9794-ca06f46b7e4a"
		deploymentID = "132f079c-6114-457c-8d5a-7f771ac4d6ae"
		databaseID   = "bc055def-22ce-4fd0-9a7c-e76073d81aa5"
	)
	at := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	checked := at.Add(-time.Minute)
	status := PostgresRestoreSwitchStatus{
		Switch: DatabaseSwitch{Phase: "completed", TargetDeploymentID: deploymentID, TargetDatabaseID: databaseID},
		LatestAttempt: &PostgresRestoreSwitchVerification{
			AttemptID: attemptID, AttemptedAt: &checked, DeploymentID: deploymentID, TargetDatabaseID: databaseID,
			Verification: PostgresRestoreSwitchProbe{Status: RestoreSwitchVerificationPassed, CheckedAt: &checked},
		},
	}
	check := status.EvaluateVerification(at, time.Hour)
	status.Check = &check
	if status.validateVerificationCheck(time.Hour, true) == nil {
		t.Fatal("accepted a freshness-only pass for a current-target request")
	}
	check.RequireCurrent = true
	check.CurrentTarget = RestoreSwitchCurrentTargetNotChecked
	if status.validateVerificationCheck(time.Hour, true) == nil {
		t.Fatal("accepted a pass without observing the target")
	}
	check.CurrentTarget = RestoreSwitchCurrentTargetMatched
	if err := status.validateVerificationCheck(time.Hour, true); err != nil {
		t.Fatalf("rejected a fresh matched target: %v", err)
	}
	check.CurrentTarget = RestoreSwitchCurrentTargetChanged
	check.Passed, check.Status, check.EvidenceAttemptID = false, "stale", ""
	if err := status.validateVerificationCheck(time.Hour, true); err != nil {
		t.Fatalf("rejected a blocked target: %v", err)
	}
}
