package api

import "time"

// DebugCompareRolloutStageRequest lists recorded stages or selects one stage.
// An empty selection uses the latest recorded stage for the exact pair.
type DebugCompareRolloutStageRequest struct {
	List bool   `json:"list,omitempty"`
	ID   string `json:"id,omitempty"`
	Step int    `json:"step,omitempty"`
}

type DebugCompareRolloutStage struct {
	ID                   string     `json:"id"`
	Step                 int        `json:"step"`
	TargetTrafficPercent int        `json:"target_traffic_percent"`
	StartedAt            time.Time  `json:"started_at"`
	EndedAt              *time.Time `json:"ended_at,omitempty"`
}

type DebugCompareRolloutStageResult struct {
	Status          string                     `json:"status"`
	Stages          []DebugCompareRolloutStage `json:"stages,omitempty"`
	Stage           *DebugCompareRolloutStage  `json:"stage,omitempty"`
	Window          *DebugCompareWindow        `json:"window,omitempty"`
	MinimumRequests int64                      `json:"minimum_requests,omitempty"`
}

const (
	DebugRolloutAvailable           = "available"
	DebugRolloutHistoryUnavailable  = "history_unavailable"
	DebugRolloutStageUnavailable    = "stage_unavailable"
	DebugRolloutSettling            = "settling"
	DebugRolloutNoCompleteMinutes   = "no_complete_minutes"
	DebugRolloutOutsideRetention    = "outside_retention"
	DebugRolloutInsufficientSamples = "insufficient_samples"
)
