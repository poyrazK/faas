package api

import "time"

type PostgresPromotionCaptureHistoryItem struct {
	Status                 string                              `json:"status"`
	Code                   string                              `json:"code"`
	ComparisonOutcome      string                              `json:"comparison_outcome,omitempty"`
	DatabaseID             string                              `json:"database_id,omitempty"`
	DecidedAt              *time.Time                          `json:"decided_at,omitempty"`
	RetryAt                *time.Time                          `json:"retry_at,omitempty"`
	CapturedAt             *time.Time                          `json:"captured_at,omitempty"`
	ExpiresAt              *time.Time                          `json:"expires_at,omitempty"`
	RegressionNotification *PostgresPromotionQueryNotification `json:"regression_notification,omitempty"`
	FollowUp               *PostgresPromotionQueryIncidentCall `json:"follow_up,omitempty"`
	SavedTimeline          *PostgresPromotionCaptureTimeline   `json:"saved_timeline,omitempty"`
}

type PostgresPromotionCaptureTimeline struct {
	Snapshot PostgresPromotionTimelineSnapshot `json:"snapshot"`
	FollowUp *PostgresPromotionTimelineCall    `json:"follow_up,omitempty"`
}

func PostgresPromotionCaptureHistoryNotRecorded() PostgresPromotionCaptureHistoryItem {
	return PostgresPromotionCaptureHistoryItem{Status: "not_recorded", Code: "capture_decision_not_recorded"}
}
