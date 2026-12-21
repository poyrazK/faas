package api

import (
	"context"
	"net/http"
)

// Insights use retained receipts only. Nil measurements and verdicts mean no
// observation or insufficient comparable history, never zero consumption.
type SandboxJobInsights struct {
	Recommendations *SandboxJobRecommendations `json:"recommendations,omitempty"`
	JobID           string                     `json:"job_id"`
	Definition      SandboxJobDefinitionRef    `json:"definition"`
	Window          int                        `json:"window"`
	ComparableRuns  int                        `json:"comparable_runs"`
	CommandMS       SandboxJobMetric           `json:"command_ms"`
	PeakPrivateMB   SandboxJobMetric           `json:"peak_private_mb"`
	Steps           []SandboxJobStepInsight    `json:"steps,omitempty"`
	Cache           SandboxJobCacheInsight     `json:"cache"`
}

type SandboxJobRecommendations struct {
	RAMMB                 int      `json:"ram_mb,omitempty"`
	TimeoutSeconds        int      `json:"timeout_seconds,omitempty"`
	ReservedMBMillisSaved int64    `json:"estimated_reserved_mb_ms_saved,omitempty"`
	ColdCachePaths        []string `json:"unused_cache_paths,omitempty"`
	MemorySamples         int      `json:"memory_samples"`
	CommandSamples        int      `json:"command_samples"`
}

type SandboxJobMetric struct {
	Current    *int64 `json:"current,omitempty"`
	Samples    int    `json:"samples"`
	Median     *int64 `json:"median,omitempty"`
	Regression *bool  `json:"regression,omitempty"`
}

type SandboxJobStepInsight struct {
	Name           string           `json:"name"`
	DurationMS     SandboxJobMetric `json:"duration_ms"`
	RecoveredRuns  int              `json:"recovered_runs"`
	RetriedThisRun bool             `json:"retried_this_run"`
}

type SandboxJobCacheInsight struct {
	Hits        int `json:"hits"`
	Misses      int `json:"misses"`
	Unavailable int `json:"unavailable"`
}

func (c *Client) GetSandboxJobInsights(ctx context.Context, id string) (SandboxJobInsights, error) {
	var out SandboxJobInsights
	return out, c.do(ctx, http.MethodGet, sandboxJobPath(id)+"/insights", nil, &out)
}
