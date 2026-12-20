package managedpostgres

import (
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func recoveryAlertConditions(policy *recoveryAlertPolicy, evidence restoreDrillSummaryEvidence, schedule *restoreDrillSchedule, now time.Time) []recoveryAlertChange {
	var changes []recoveryAlertChange
	if attempt := evidence.attempt; attempt != nil {
		switch attempt.Status {
		case "failed":
			code := attempt.Code
			if code == "" {
				code = "restore_drill_failed"
			}
			change := recoveryAlertChange{condition: "failed", code: code, nextAction: "inspect_restore_drill_run", runID: attempt.RunID}
			if policy.requiresScheduledChecks() {
				for _, verdict := range attempt.CheckResults {
					if verdict.Status == "failed" || verdict.Status == "error" {
						change.failedCheckNames = append(change.failedCheckNames, verdict.Name)
					}
				}
			}
			changes = append(changes, change)
		case "passed":
			if _, ok := restoreDrillCheckAge(*attempt, now); ok {
				changes = append(changes, recoveryAlertChange{condition: "failed", resolution: "verified"})
			}
		}
	}
	changes = append(changes, staleRecoveryAlert(*policy, evidence.success, now))
	changes = append(changes, blockedRecoveryAlert(policy, schedule, now))
	return changes
}

func staleRecoveryAlert(policy recoveryAlertPolicy, success *api.ManagedPostgresRestoreDrillRun, now time.Time) recoveryAlertChange {
	maxAge := time.Duration(policy.MaxAgeSeconds) * time.Second
	if success != nil {
		if age, ok := restoreDrillCheckAge(*success, now); ok {
			if age <= maxAge {
				return recoveryAlertChange{condition: "stale", resolution: "verified"}
			}
			return recoveryAlertChange{condition: "stale", code: "restore_drill_evidence_stale", nextAction: "plan_restore_drill", runID: success.RunID}
		}
		return recoveryAlertChange{condition: "stale"}
	}
	if now.Sub(policy.enabledAt) > maxAge {
		return recoveryAlertChange{condition: "stale", code: "restore_drill_evidence_missing", nextAction: "plan_restore_drill"}
	}
	return recoveryAlertChange{condition: "stale", resolution: "condition_cleared"}
}

func blockedRecoveryAlert(policy *recoveryAlertPolicy, schedule *restoreDrillSchedule, now time.Time) recoveryAlertChange {
	const condition = "blocked"
	if schedule == nil || schedule.code == "" {
		policy.blockedScheduleID, policy.blockedSince, policy.blockedDue = "", time.Time{}, time.Time{}
		return recoveryAlertChange{condition: condition, resolution: "condition_cleared"}
	}
	if policy.blockedScheduleID != schedule.id || !policy.blockedDue.Equal(schedule.nextDue) || policy.blockedSince.IsZero() {
		policy.blockedScheduleID, policy.blockedSince, policy.blockedDue = schedule.id, now, schedule.nextDue
		return recoveryAlertChange{condition: condition, resolution: "condition_cleared"}
	}
	if now.Sub(policy.blockedSince) >= time.Duration(policy.BlockedAfterSeconds)*time.Second {
		return recoveryAlertChange{condition: condition, code: schedule.code, nextAction: schedule.nextAction}
	}
	return recoveryAlertChange{condition: condition}
}
