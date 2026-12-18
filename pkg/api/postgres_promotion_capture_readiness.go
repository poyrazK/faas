package api

import "time"

type PostgresPromotionCaptureReadiness struct {
	Status    string                                    `json:"status"`
	CheckedAt time.Time                                 `json:"checked_at"`
	Checks    []PostgresPromotionCaptureReadinessCheck  `json:"checks"`
	Samples   *PostgresPromotionCaptureSamples          `json:"samples,omitempty"`
	Delivery  *PostgresPromotionCaptureDeliveryEvidence `json:"delivery_evidence,omitempty"`
	RetryAt   *time.Time                                `json:"retry_at,omitempty"`
}

type PostgresPromotionCaptureReadinessCheck struct {
	Name       string                              `json:"name"`
	Status     string                              `json:"status"`
	Code       string                              `json:"code"`
	NextAction *PostgresPromotionCaptureNextAction `json:"next_action,omitempty"`
}

type PostgresPromotionCaptureNextAction struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type PostgresPromotionCaptureSamples struct {
	From            time.Time  `json:"from"`
	Until           time.Time  `json:"until"`
	LastSampleAt    *time.Time `json:"last_sample_at,omitempty"`
	ObservedThrough *time.Time `json:"observed_through,omitempty"`
	ObservedSeconds int64      `json:"observed_seconds"`
	ObservedBoots   int64      `json:"observed_boots"`
	CoveragePercent float64    `json:"coverage_percent"`
}

type PostgresPromotionCaptureDeliveryEvidence struct {
	Status      string     `json:"status"`
	PromotionID string     `json:"promotion_id,omitempty"`
	DeliveryID  string     `json:"delivery_id,omitempty"`
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
}
