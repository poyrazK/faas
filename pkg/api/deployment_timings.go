package api

// DeploymentTimings reports elapsed wall time from persisted timestamps.
// Intervals can overlap. A nil measurement is unavailable, zero is measured.
type DeploymentTimings struct {
	BuildQueueMS          *int64 `json:"build_queue_ms,omitempty"`
	BuildExecutionMS      *int64 `json:"build_execution_ms,omitempty"`
	PostBuildImageMS      *int64 `json:"post_build_image_ms,omitempty"`
	HostingVerificationMS *int64 `json:"hosting_verification_ms,omitempty"`
	TimeToReadyMS         *int64 `json:"time_to_ready_ms,omitempty"`
}
