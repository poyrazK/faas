package api

import "time"

const (
	ReleasePerformanceCaptureManual              = "manual"
	ReleasePerformanceCaptureAutomatic           = "automatic_handoff"
	ReleasePerformanceCaptureRolloutStage        = "automatic_rollout_stage"
	ReleasePerformanceCapturePromotion           = "automatic_promotion"
	ReleasePerformanceEvidenceAvailable          = "available"
	ReleasePerformanceEvidenceInsufficient       = "insufficient_evidence"
	ReleasePerformanceEvidenceNoCompleteMinutes  = "no_complete_minutes"
	ReleasePerformanceCaptureInProgress          = "in_progress"
	ReleasePerformanceCaptureWaiting             = "waiting_for_telemetry"
	ReleasePerformanceCapturePending             = "pending_capture"
	ReleasePerformanceCaptureExpired             = "telemetry_expired"
	ReleasePerformanceCaptureUnavailable         = "unavailable"
	ReleasePerformanceCaptureSaved               = "captured"
	ReleasePerformanceCaptureBaselineUnavailable = "baseline_unavailable"
	ReleasePerformanceCaptureInterrupted         = "promotion_interrupted"
)

type SaveReleasePerformanceSnapshotRequest struct {
	Comparison       DebugCompareResponse   `json:"comparison"`
	TraceComparisons []DebugCompareResponse `json:"trace_comparisons,omitempty"`
}

type ReleasePerformanceSnapshotSummary struct {
	ID                   string    `json:"id"`
	BaselineDeploymentID string    `json:"baseline_deployment_id"`
	TargetDeploymentID   string    `json:"target_deployment_id"`
	ObservedAt           time.Time `json:"observed_at"`
	SavedAt              time.Time `json:"saved_at"`
	CaptureSource        string    `json:"capture_source,omitempty"`
	EvidenceStatus       string    `json:"evidence_status,omitempty"`
	RolloutStageID       string    `json:"rollout_stage_id,omitempty"`
	PromotionID          string    `json:"promotion_id,omitempty"`
}

type ReleasePerformanceSnapshotEvidence struct {
	Comparison      DebugCompareResponse         `json:"comparison"`
	TraceBreakdowns []DebugCompareTraceBreakdown `json:"trace_breakdowns"`
	MinimumRequests int64                        `json:"minimum_requests,omitempty"`
}

type ReleasePerformanceSnapshot struct {
	ReleasePerformanceSnapshotSummary
	ReleasePerformanceSnapshotEvidence
	BaselineEvidenceExpiresAt *time.Time `json:"baseline_evidence_expires_at,omitempty"`
	TargetEvidenceExpiresAt   *time.Time `json:"target_evidence_expires_at,omitempty"`
}

type ReleasePerformanceSnapshotList struct {
	Snapshots        []ReleasePerformanceSnapshotSummary      `json:"snapshots"`
	NextBefore       string                                   `json:"next_before,omitempty"`
	AutomaticCapture *ReleasePerformanceCaptureStatus         `json:"automatic_capture,omitempty"`
	RolloutStages    *[]ReleasePerformanceRolloutStageCapture `json:"rollout_stages,omitempty"`
	Promotions       []ReleasePerformancePromotionCapture     `json:"promotions,omitempty"`
	NextAfter        string                                   `json:"next_after,omitempty"`
}

type ReleasePerformancePromotion struct {
	ID                    string     `json:"id"`
	Scope                 string     `json:"scope"`
	LastStageID           string     `json:"last_stage_id"`
	BaselineDeploymentID  string     `json:"baseline_deployment_id"`
	TargetDeploymentID    string     `json:"target_deployment_id"`
	PromotedAt            time.Time  `json:"promoted_at"`
	FullTrafficEndedAt    *time.Time `json:"full_traffic_ended_at,omitempty"`
	RolloutStartedAt      *time.Time `json:"rollout_started_at,omitempty"`
	BaselineFullStartedAt *time.Time `json:"baseline_full_started_at,omitempty"`
}

type ReleasePerformancePromotionCapture struct {
	Promotion      ReleasePerformancePromotion `json:"promotion"`
	Status         string                      `json:"status"`
	ReadyAt        *time.Time                  `json:"ready_at,omitempty"`
	SnapshotID     string                      `json:"snapshot_id,omitempty"`
	EvidenceStatus string                      `json:"evidence_status,omitempty"`
}

type ReleasePerformanceRolloutStageCapture struct {
	Stage                DebugCompareRolloutStage `json:"stage"`
	BaselineDeploymentID string                   `json:"baseline_deployment_id"`
	Status               string                   `json:"status"`
	ReadyAt              *time.Time               `json:"ready_at,omitempty"`
	SnapshotID           string                   `json:"snapshot_id,omitempty"`
	EvidenceStatus       string                   `json:"evidence_status,omitempty"`
}

type ReleasePerformanceCaptureStatus struct {
	Status         string     `json:"status"`
	HandoffAt      *time.Time `json:"handoff_at,omitempty"`
	ReadyAt        *time.Time `json:"ready_at,omitempty"`
	SnapshotID     string     `json:"snapshot_id,omitempty"`
	EvidenceStatus string     `json:"evidence_status,omitempty"`
}
