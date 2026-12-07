package api

import "time"

const (
	BackupScheduleRefreshInProgress  = "refresh_in_progress"
	BackupScheduleMissing            = "schedule_missing"
	BackupScheduleStartsAfterExpiry  = "schedule_after_expiry"
	BackupScheduleStartsAtExpiry     = "schedule_at_expiry"
	BackupScheduleManualVerification = "manual_verification"
	BackupScheduleStartsBeforeExpiry = "schedule_before_expiry"
)

// ProjectEnvironmentBackupScheduleTiming compares the scheduled start with
// the current archive's saved-policy deadline. A start has no guarantee of
// delivery or verification by the deadline.
type ProjectEnvironmentBackupScheduleTiming struct {
	Code                string                                      `json:"code"`
	FreshUntil          *time.Time                                  `json:"fresh_until,omitempty"`
	NextRunAt           *time.Time                                  `json:"next_run_at,omitempty"`
	SecondsBeforeExpiry *float64                                    `json:"seconds_before_expiry,omitempty"`
	VerifyAfterDelivery *bool                                       `json:"verify_after_delivery,omitempty"`
	ActiveRefreshID     string                                      `json:"active_refresh_id,omitempty"`
	CompletionForecast  *ProjectEnvironmentBackupCompletionForecast `json:"completion_forecast,omitempty"`
	FollowUp            *ProjectEnvironmentBackupFollowUp           `json:"follow_up,omitempty"`
}

// CanPlanAtRiskRefresh reports whether the schedule warning offers a preview
// for the passing archive.
func (d ProjectEnvironmentBackupDatabase) CanPlanAtRiskRefresh() bool {
	timing := d.ScheduleTiming
	return timing != nil && timing.FollowUp != nil && timing.FollowUp.Code == "plan_backup_refresh"
}

// BackupScheduleFollowUp addresses the active refresh or offers to preview an
// early refresh if the schedule is idle and the caller can plan it.
func (r ProjectEnvironmentBackupCheckResponse) BackupScheduleFollowUp(row ProjectEnvironmentBackupDatabase, org string, canPlan bool) *ProjectEnvironmentBackupFollowUp {
	timing := row.ScheduleTiming
	databaseID := row.BackupCheck.DatabaseID
	if !r.validBackupFollowUpTarget(row, org) {
		return nil
	}
	switch timing.Code {
	case BackupScheduleRefreshInProgress:
		if validEnvironmentBackupUUID(timing.ActiveRefreshID) {
			return r.followBackupRefresh(databaseID, timing.ActiveRefreshID, org)
		}
	case BackupScheduleStartsAtExpiry, BackupScheduleStartsAfterExpiry:
		if canPlan && row.DeliveryErrorCode == "" {
			return r.planBackupRefresh(row, org)
		}
	}
	return nil
}

func (r ProjectEnvironmentBackupCheckResponse) validBackupFollowUpTarget(row ProjectEnvironmentBackupDatabase, org string) bool {
	return row.ScheduleTiming != nil && validEnvironmentBackupUUID(row.BackupCheck.DatabaseID) &&
		ValidProjectSlug(r.ProjectSlug) && ValidProjectEnvironmentSlug(r.Environment) &&
		(org == "" || ValidateOrgSlug(org) == "")
}

// BackupScheduleTiming reports timing for a passing archive in the warning
// window. A missing schedule can also explain why there is no current delivery.
func (d ProjectEnvironmentBackupDatabase) BackupScheduleTiming(maxAge, warnBefore time.Duration, nextRun *time.Time, verifyAfterDelivery bool, activeRefreshID string) *ProjectEnvironmentBackupScheduleTiming {
	check := d.BackupCheck
	var deadline *time.Time
	if check.Passed && check.CapturedAt != nil && warnBefore > 0 && warnBefore < maxAge {
		at := check.CapturedAt.Add(maxAge).UTC()
		if remaining := at.Sub(check.EvaluatedAt); remaining >= 0 && remaining <= warnBefore {
			deadline = &at
		}
	}
	if deadline == nil && (nextRun != nil || check.Status != "missing") {
		return nil
	}
	timing := &ProjectEnvironmentBackupScheduleTiming{FreshUntil: deadline, ActiveRefreshID: activeRefreshID}
	if nextRun != nil {
		start := nextRun.UTC()
		seconds := deadline.Sub(start).Seconds()
		timing.NextRunAt = &start
		timing.SecondsBeforeExpiry = &seconds
		timing.VerifyAfterDelivery = &verifyAfterDelivery
	}
	switch {
	case activeRefreshID != "":
		timing.Code = BackupScheduleRefreshInProgress
	case nextRun == nil:
		timing.Code = BackupScheduleMissing
	case *timing.SecondsBeforeExpiry < 0:
		timing.Code = BackupScheduleStartsAfterExpiry
	case *timing.SecondsBeforeExpiry == 0:
		timing.Code = BackupScheduleStartsAtExpiry
	case !verifyAfterDelivery:
		timing.Code = BackupScheduleManualVerification
	default:
		timing.Code = BackupScheduleStartsBeforeExpiry
	}
	return timing
}

func (d ProjectEnvironmentBackupDatabase) validBackupScheduleTiming(maxAge, warnBefore time.Duration, follow *ProjectEnvironmentBackupRefreshRef) bool {
	timing := d.ScheduleTiming
	if timing == nil {
		return true
	}
	if (timing.NextRunAt == nil) != (timing.VerifyAfterDelivery == nil) ||
		timing.NextRunAt != nil && timing.NextRunAt.IsZero() ||
		timing.ActiveRefreshID != "" && !validEnvironmentBackupUUID(timing.ActiveRefreshID) {
		return false
	}
	if d.Refresh != nil && !d.Refresh.Done() {
		if timing.ActiveRefreshID != d.Refresh.OperationID {
			return false
		}
	} else if timing.ActiveRefreshID != "" && (follow == nil || d.Refresh == nil || timing.ActiveRefreshID == d.Refresh.OperationID) {
		return false
	}
	autoVerify := timing.VerifyAfterDelivery != nil && *timing.VerifyAfterDelivery
	expected := d.BackupScheduleTiming(maxAge, warnBefore, timing.NextRunAt, autoVerify, timing.ActiveRefreshID)
	return expected != nil && timing.Code == expected.Code &&
		timing.validCompletionForecast(d.BackupCheck.EvaluatedAt) &&
		sameBackupScheduleDeadline(timing.FreshUntil, expected.FreshUntil) &&
		(timing.SecondsBeforeExpiry == nil && expected.SecondsBeforeExpiry == nil ||
			timing.SecondsBeforeExpiry != nil && expected.SecondsBeforeExpiry != nil && *timing.SecondsBeforeExpiry == *expected.SecondsBeforeExpiry)
}

func sameBackupScheduleDeadline(a, b *time.Time) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}
