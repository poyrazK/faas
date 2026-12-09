package api

import (
	"math"
	"slices"
	"time"
)

const (
	BackupCompletionBeforeExpiry = "completion_before_expiry"
	BackupCompletionMayMiss      = "completion_may_miss_expiry"
	BackupCompletionAfterExpiry  = "completion_at_or_after_expiry"
	BackupCompletionInsufficient = "insufficient_history"
	BackupCompletionUnavailable  = "history_unavailable"
	BackupCompletionManual       = "manual_verification"
	BackupCompletionStartUnknown = "scheduled_start_uncertain"
)

type ProjectEnvironmentBackupCompletionForecast struct {
	Status               string                            `json:"status"`
	Reason               string                            `json:"reason"`
	SampleCount          int                               `json:"sample_count"`
	EarliestCompletionAt *time.Time                        `json:"earliest_completion_at,omitempty"`
	LatestCompletionAt   *time.Time                        `json:"latest_completion_at,omitempty"`
	FollowUp             *ProjectEnvironmentBackupFollowUp `json:"follow_up,omitempty"`
}

// ForecastCompletion uses measured time from the scheduled due time through
// successful verification and cleanup. The range describes the samples.
func (timing ProjectEnvironmentBackupScheduleTiming) ForecastCompletion(seconds []float64) *ProjectEnvironmentBackupCompletionForecast {
	if timing.NextRunAt == nil || timing.FreshUntil == nil {
		return nil
	}
	estimate := &ProjectEnvironmentBackupCompletionForecast{Status: "unknown", Reason: BackupCompletionInsufficient, SampleCount: len(seconds)}
	if len(seconds) < 3 {
		return estimate
	}
	if len(seconds) > 7 || slices.ContainsFunc(seconds, func(value float64) bool {
		return math.IsNaN(value) || value < time.Nanosecond.Seconds() || value >= (24*time.Hour).Seconds()
	}) {
		return &ProjectEnvironmentBackupCompletionForecast{Status: "unknown", Reason: BackupCompletionUnavailable}
	}
	earliest := timing.NextRunAt.Add(time.Duration(slices.Min(seconds) * float64(time.Second))).UTC()
	latest := timing.NextRunAt.Add(time.Duration(slices.Max(seconds) * float64(time.Second))).UTC()
	estimate.Status = "estimated"
	estimate.Reason = backupCompletionRisk(earliest, latest, *timing.FreshUntil)
	estimate.EarliestCompletionAt, estimate.LatestCompletionAt = &earliest, &latest
	return estimate
}

func backupCompletionRisk(earliest, latest, expiry time.Time) string {
	switch {
	case !earliest.Before(expiry):
		return BackupCompletionAfterExpiry
	case !latest.Before(expiry):
		return BackupCompletionMayMiss
	default:
		return BackupCompletionBeforeExpiry
	}
}

// BackupCompletionFollowUp offers a single-database preview when a schedule
// starts before expiry and its estimated completion reaches the deadline.
func (r ProjectEnvironmentBackupCheckResponse) BackupCompletionFollowUp(row ProjectEnvironmentBackupDatabase, org string, canPlan bool) *ProjectEnvironmentBackupFollowUp {
	timing := row.ScheduleTiming
	if !canPlan || !r.validBackupFollowUpTarget(row, org) || row.DeliveryErrorCode != "" || timing.Code != BackupScheduleStartsBeforeExpiry {
		return nil
	}
	if f := timing.CompletionForecast; f != nil && f.Status == "estimated" &&
		(f.Reason == BackupCompletionMayMiss || f.Reason == BackupCompletionAfterExpiry) {
		return r.planBackupRefresh(row, org)
	}
	return nil
}

func (timing ProjectEnvironmentBackupScheduleTiming) validCompletionForecast(evaluatedAt time.Time) bool {
	f := timing.CompletionForecast
	if f == nil {
		return true
	}
	if timing.FreshUntil == nil || timing.NextRunAt == nil || timing.VerifyAfterDelivery == nil || f.SampleCount < 0 || f.SampleCount > 7 {
		return false
	}
	knownStart := timing.NextRunAt.After(evaluatedAt) && timing.ActiveRefreshID == ""
	if f.Status == "unknown" && f.EarliestCompletionAt == nil && f.LatestCompletionAt == nil && f.FollowUp == nil {
		switch f.Reason {
		case BackupCompletionManual:
			return !*timing.VerifyAfterDelivery && f.SampleCount == 0
		case BackupCompletionStartUnknown:
			return *timing.VerifyAfterDelivery && f.SampleCount == 0
		case BackupCompletionUnavailable:
			return *timing.VerifyAfterDelivery && knownStart && f.SampleCount == 0
		case BackupCompletionInsufficient:
			return *timing.VerifyAfterDelivery && knownStart && f.SampleCount < 3
		}
	}
	return f.Status == "estimated" && knownStart && *timing.VerifyAfterDelivery && f.SampleCount >= 3 &&
		f.EarliestCompletionAt != nil && f.LatestCompletionAt != nil && f.EarliestCompletionAt.After(*timing.NextRunAt) &&
		!f.LatestCompletionAt.Before(*f.EarliestCompletionAt) && f.LatestCompletionAt.Sub(*timing.NextRunAt) < 24*time.Hour &&
		f.Reason == backupCompletionRisk(*f.EarliestCompletionAt, *f.LatestCompletionAt, *timing.FreshUntil)
}
