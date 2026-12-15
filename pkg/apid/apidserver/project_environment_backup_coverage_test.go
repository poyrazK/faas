package apidserver

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectEnvironmentBackupCoverageDeadline(t *testing.T) {
	now := time.Now().UTC()
	due, expiry := now.Add(time.Minute), now.Add(10*time.Second)
	record := state.ProjectEnvironmentBackupCoverageRecord{
		Environment: state.ProjectEnvironment{
			PromotionBackupMaxAgeSeconds: 86400, PromotionBackupPolicyRevision: 1, PromotionBackupWarnBeforeSeconds: 3600,
		},
		EvaluatedOrgID: "org", EvaluatedRevision: 1, EvaluatedWarnBefore: 3600, EvaluationStatus: "warning",
		LastAttemptedAt: &now, LastSuccessfulCheckAt: &now, FreshUntil: &expiry, NextCheckAt: &due,
	}
	for _, check := range []struct {
		after time.Duration
		want  api.ProjectEnvironmentBackupCoverageStatus
	}{
		{5 * time.Second, api.BackupCoverageWarning},
		{10 * time.Second, api.BackupCoverageWarning},
		{11 * time.Second, api.BackupCoverageExpired},
		{time.Minute, api.BackupCoverageOverdue},
	} {
		if item := projectEnvironmentBackupCoverage(record, "org", now.Add(check.after)); item.Status != check.want {
			t.Errorf("after %s got %s/%s, want %s", check.after, item.Status, item.Reason, check.want)
		}
	}
	due = now.Add(2 * time.Minute)
	if item := projectEnvironmentBackupCoverage(record, "org", now); item.Status != api.BackupCoverageUnknown {
		t.Fatalf("a schedule without matching evaluation evidence returned %s", item.Status)
	}
}
