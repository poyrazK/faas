package api

import "time"

// SavedInsightAlertRetentionPeriodDrop compares adjacent completed retention cohorts.
const SavedInsightAlertRetentionPeriodDrop = "retention_period_drop"

type RetentionAlertCohort struct {
	From     time.Time `json:"from"`
	Until    time.Time `json:"until"`
	Eligible int64     `json:"eligible"`
	Returned int64     `json:"returned"`
	Rate     float64   `json:"rate"`
}

type RetentionAlertSnapshot struct {
	ID                     string                   `json:"id"`
	OccurredAt             time.Time                `json:"occurred_at"`
	Transition             string                   `json:"transition"`
	ReportName             string                   `json:"report_name"`
	Alert                  SavedInsightAlert        `json:"alert"`
	Unit                   string                   `json:"unit"`
	Period                 string                   `json:"period"`
	Checkpoint             int                      `json:"checkpoint"`
	Current                RetentionAlertCohort     `json:"current"`
	Previous               RetentionAlertCohort     `json:"previous"`
	Drop                   float64                  `json:"drop"`
	Segments               *RetentionAlertSegments  `json:"segments,omitempty"`
	MissedAccountsCaptured bool                     `json:"missed_accounts_captured,omitempty"`
	ReturnStep             *InsightStepRequest      `json:"return_step,omitempty"`
	CanNotifyMissedTarget  bool                     `json:"can_notify_missed_target,omitempty"`
	FollowUps              []RetentionAlertFollowUp `json:"follow_ups,omitempty"`
}

type RetentionAlertFollowUp struct {
	CohortID            string                      `json:"cohort_id"`
	Name                string                      `json:"name"`
	Until               time.Time                   `json:"until"`
	TargetReturnRateBPS *int                        `json:"target_return_rate_bps,omitempty"`
	Result              *RetentionFollowUpProgress  `json:"result,omitempty"`
	EarlierFollowUps    []RetentionFollowUpBaseline `json:"earlier_follow_ups,omitempty"`
	LaterFollowUps      []RetentionFollowUpBaseline `json:"later_follow_ups,omitempty"`
}

type RetentionFollowUpBaseline struct {
	CohortID string                    `json:"cohort_id"`
	Name     string                    `json:"name"`
	Result   RetentionFollowUpProgress `json:"result"`
}

const (
	RetentionFollowUpDefaultDays = 14
	RetentionFollowUpMaxDays     = 30
)

type SaveRetentionFollowUpRequest struct {
	Name                 string `json:"name"`
	FollowUpDays         int    `json:"follow_up_days,omitempty"`
	TargetReturnRateBPS  *int   `json:"target_return_rate_bps,omitempty"`
	NotifyIfTargetMissed bool   `json:"notify_if_target_missed,omitempty"`
}

type RetentionFollowUpTargetVerdict string

const (
	RetentionFollowUpTargetMet         RetentionFollowUpTargetVerdict = "target_met"
	RetentionFollowUpTargetMissed      RetentionFollowUpTargetVerdict = "target_missed"
	RetentionFollowUpTargetUnavailable RetentionFollowUpTargetVerdict = "unavailable"
)

type RetentionFollowUpProgress struct {
	From                time.Time                      `json:"from"`
	Until               time.Time                      `json:"until"`
	ObservedUntil       time.Time                      `json:"observed_until"`
	Status              string                         `json:"status"`
	Accounts            int                            `json:"accounts"`
	Available           *int                           `json:"available,omitempty"`
	Returned            *int                           `json:"returned,omitempty"`
	FinalizedAt         *time.Time                     `json:"finalized_at,omitempty"`
	TargetReturnRateBPS *int                           `json:"target_return_rate_bps,omitempty"`
	TargetVerdict       RetentionFollowUpTargetVerdict `json:"target_verdict,omitempty"`
}

// HasFinalizedReturnRate reports whether this closeout measured the full window.
func (p *RetentionFollowUpProgress) HasFinalizedReturnRate() bool {
	return p != nil && p.FinalizedAt != nil && p.Status == "complete" &&
		p.Returned != nil && p.Accounts > 0 && p.ObservedUntil.Equal(p.Until)
}

// AssessTarget uses the frozen cohort size and return count at closeout.
func (p RetentionFollowUpProgress) AssessTarget() RetentionFollowUpTargetVerdict {
	if p.TargetReturnRateBPS == nil {
		return ""
	}
	if p.Status != "complete" || p.Returned == nil || p.Accounts <= 0 {
		return RetentionFollowUpTargetUnavailable
	}
	if int64(*p.Returned)*10_000 >= int64(p.Accounts)*int64(*p.TargetReturnRateBPS) {
		return RetentionFollowUpTargetMet
	}
	return RetentionFollowUpTargetMissed
}

type RetentionAlertAccount struct {
	CustomerID  string `json:"customer_id"`
	Name        string `json:"name,omitempty"`
	ExternalRef string `json:"external_ref,omitempty"`
}

type RetentionAlertAccountsPage struct {
	From       time.Time               `json:"from"`
	Until      time.Time               `json:"until"`
	Missed     int64                   `json:"missed"`
	Total      int64                   `json:"total"`
	Accounts   []RetentionAlertAccount `json:"accounts"`
	NextCursor string                  `json:"next_cursor,omitempty"`
}

// RetentionAlertSegments captures the breakdown of a breach at the time it fired.
// Positive effects contribute to the overall drop and negative effects offset it.
type RetentionAlertSegments struct {
	Property      string                  `json:"property"`
	WithinSegment float64                 `json:"within_segment"`
	CohortMix     float64                 `json:"cohort_mix"`
	Rows          []RetentionAlertSegment `json:"rows"`
}

type RetentionAlertSegment struct {
	Kind          string                      `json:"kind"`
	Value         *string                     `json:"value,omitempty"`
	Current       RetentionAlertSegmentCounts `json:"current"`
	Previous      RetentionAlertSegmentCounts `json:"previous"`
	Contribution  float64                     `json:"contribution"`
	WithinSegment float64                     `json:"within_segment"`
	CohortMix     float64                     `json:"cohort_mix"`
}

type RetentionAlertSegmentCounts struct {
	Eligible int64    `json:"eligible"`
	Returned int64    `json:"returned"`
	Rate     *float64 `json:"rate,omitempty"`
}
