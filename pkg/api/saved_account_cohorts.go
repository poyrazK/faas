package api

import "time"

// InsightDropOffCohortSource identifies the exact funnel range and path used for capture.
type InsightDropOffCohortSource struct {
	Funnel     InsightFunnelRequest `json:"funnel"`
	FunnelName string               `json:"funnel_name,omitempty"`
	Step       int                  `json:"step"`
	Event      *string              `json:"event"`
}

type InsightSavedAccountCohortRequest struct {
	Name   string                     `json:"name"`
	Source InsightDropOffCohortSource `json:"source"`
}

type InsightSavedAccountCohortSource struct {
	InsightDropOffCohortSource
	FixValidation     *InsightFixValidationCohortSource     `json:"fix_validation,omitempty"`
	RetentionFollowUp *InsightRetentionFollowUpCohortSource `json:"retention_follow_up,omitempty"`
}

// InsightRetentionFollowUpCohortSource pins the saved alert and the event
// definition used to measure whether these accounts return.
type InsightRetentionFollowUpCohortSource struct {
	ReportKey            string             `json:"report_key"`
	ReportName           string             `json:"report_name"`
	AlertID              string             `json:"alert_id"`
	AlertAt              time.Time          `json:"alert_at"`
	SegmentIndex         int                `json:"segment_index"`
	SegmentProperty      string             `json:"segment_property"`
	SegmentKind          string             `json:"segment_kind"`
	SegmentValue         *string            `json:"segment_value,omitempty"`
	ReturnStep           InsightStepRequest `json:"return_step"`
	FollowUpDays         int                `json:"follow_up_days"`
	TargetReturnRateBPS  *int               `json:"target_return_rate_bps,omitempty"`
	NotifyIfTargetMissed bool               `json:"notify_if_target_missed,omitempty"`
}

func (s InsightRetentionFollowUpCohortSource) WindowEnd() time.Time {
	return s.AlertAt.UTC().AddDate(0, 0, s.FollowUpDays)
}

// InsightFixValidationCohortSource traces a snapshot to its saved comparison.
// The parent funnel range holds the post-fix entry window.
type InsightFixValidationCohortSource struct {
	ReviewID         string                     `json:"review_id"`
	RecoveryID       string                     `json:"recovery_id"`
	ActivationID     string                     `json:"activation_id"`
	ReleaseID        string                     `json:"release_id,omitempty"`
	Segment          InsightFunnelSegmentFilter `json:"segment"`
	ObservationUntil time.Time                  `json:"observation_until"`
}

type InsightSavedAccountCohort struct {
	ID                      string                          `json:"id"`
	Name                    string                          `json:"name"`
	Source                  InsightSavedAccountCohortSource `json:"source"`
	CapturedAt              time.Time                       `json:"captured_at"`
	Accounts                int                             `json:"accounts"`
	RetentionFollowUpResult *RetentionFollowUpProgress      `json:"retention_follow_up_result,omitempty"`
	RetentionAlertAvailable *bool                           `json:"retention_alert_available,omitempty"`
}

type InsightSavedAccountCohortList struct {
	Cohorts []InsightSavedAccountCohort `json:"cohorts"`
}

// InsightRetentionComparisonRequest compares the retention query's cohort
// with a second saved account cohort under the same report settings.
type InsightRetentionComparisonRequest struct {
	Retention        InsightRetentionRequest `json:"retention"`
	BaselineCohortID string                  `json:"baseline_cohort_id"`
}

// InsightRetentionComparison uses one entry range and cutoff for both rows.
type InsightRetentionComparison struct {
	From           time.Time           `json:"from"`
	Until          time.Time           `json:"until"`
	AsOf           time.Time           `json:"as_of"`
	Period         string              `json:"period"`
	Periods        int                 `json:"periods"`
	Primary        InsightRetentionRow `json:"primary"`
	Baseline       InsightRetentionRow `json:"baseline"`
	Truncated      bool                `json:"truncated"`
	PrimaryCohort  *InsightTrendCohort `json:"primary_cohort,omitempty"`
	BaselineCohort *InsightTrendCohort `json:"baseline_cohort,omitempty"`
}
