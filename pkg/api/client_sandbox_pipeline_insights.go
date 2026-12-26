package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"time"
)

// Limits apply to a single run, including manual resumes. A zero field
// leaves that dimension to the normal job and account limits.
type SandboxPipelineBudget struct {
	MaxRAMMB            int   `json:"max_ram_mb,omitempty" yaml:"max_ram_mb,omitempty" toml:"max_ram_mb,omitempty"`
	MaxComputeMBSeconds int64 `json:"max_compute_mb_seconds,omitempty" yaml:"max_compute_mb_seconds,omitempty" toml:"max_compute_mb_seconds,omitempty"`
	MaxDurationSeconds  int64 `json:"max_duration_seconds,omitempty" yaml:"max_duration_seconds,omitempty" toml:"max_duration_seconds,omitempty"`
	MaxArtifactMB       int64 `json:"max_artifact_mb,omitempty" yaml:"max_artifact_mb,omitempty" toml:"max_artifact_mb,omitempty"`
}

func (b *SandboxPipelineBudget) UnmarshalJSON(data []byte) error {
	type plain SandboxPipelineBudget
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode((*plain)(b))
}

func (b SandboxPipelineBudget) validate() error {
	if b == (SandboxPipelineBudget{}) || b.MaxRAMMB < 0 || b.MaxComputeMBSeconds < 0 || b.MaxDurationSeconds < 0 || b.MaxArtifactMB < 0 {
		return fmt.Errorf("workflow: budget requires at least one positive limit and no negative limits")
	}
	if b.MaxComputeMBSeconds > math.MaxInt64/1000 || b.MaxDurationSeconds > math.MaxInt64/1000 || b.MaxArtifactMB > math.MaxInt64>>20 {
		return fmt.Errorf("workflow: sandbox budget exceeds the supported range")
	}
	return nil
}

// Remaining includes reservations for admitted work. Nil means uncapped.
// RAM is a per-stage ceiling, so it has no declining balance.
type SandboxPipelineBalance struct {
	ComputeMBMillis *int64 `json:"compute_mb_ms,omitempty"`
	DurationMS      *int64 `json:"duration_ms,omitempty"`
	ArtifactBytes   *int64 `json:"artifact_bytes,omitempty"`
}

type SandboxPipelineUsage struct {
	Attempts         int                    `json:"attempts"`
	Pending          int                    `json:"pending"`
	MissingTimelines int                    `json:"missing_timelines"`
	Retries          int                    `json:"retries"`
	ProvisioningMS   int64                  `json:"provisioning_ms"`
	CommandMS        int64                  `json:"command_ms"`
	ComputeMBMillis  int64                  `json:"compute_mb_ms"`
	ArtifactBytes    int64                  `json:"artifact_bytes"`
	Cache            SandboxJobCacheInsight `json:"cache"`
}

type SandboxPipelineStageInsight struct {
	InfrastructureRetries []SandboxPipelineRetry     `json:"infrastructure_retries,omitempty"`
	Receipts              []SandboxPipelineReceipt   `json:"receipts,omitempty"`
	Name                  string                     `json:"name"`
	Status                string                     `json:"status"`
	Decision              SandboxPipelineDecision    `json:"decision"`
	LatestJobID           string                     `json:"latest_job_id,omitempty"`
	Usage                 SandboxPipelineUsage       `json:"usage"`
	CommandMS             SandboxJobMetric           `json:"command_ms"`
	Recommendations       *SandboxJobRecommendations `json:"recommendations,omitempty"`
}

type SandboxPipelineRetry struct {
	JobID   string    `json:"job_id"`
	Attempt int       `json:"attempt"`
	Reason  string    `json:"reason"`
	RetryAt time.Time `json:"retry_at"`
}

// Capacity is account-wide and advisory. The wait estimate is omitted
// when the account has too little history for a meaningful estimate.
type SandboxPipelineCapacity struct {
	Live                 int    `json:"live"`
	ConcurrentLimit      int    `json:"concurrent_limit"`
	Queued               int    `json:"queued"`
	QueueLimit           int    `json:"queue_limit"`
	MemoryMB             int    `json:"memory_mb,omitempty"`
	MemoryLimitMB        int    `json:"memory_limit_mb,omitempty"`
	WaitingStages        int    `json:"waiting_stages"`
	Pressure             string `json:"pressure"`
	EstimatedWaitSeconds *int64 `json:"estimated_wait_seconds,omitempty"`
}

type SandboxPipelineCapacityWait struct {
	Stage       string    `json:"stage"`
	Reason      string    `json:"reason"`
	Since       time.Time `json:"since"`
	Rechecks    int       `json:"rechecks"`
	NextCheckAt time.Time `json:"next_check_at"`
}

type SandboxPipelineInsights struct {
	DailyUsage                 *SandboxPipelineDailyUsage    `json:"daily_usage,omitempty"`
	GateResult                 *SandboxPipelineGateResult    `json:"gate_result,omitempty"`
	Capacity                   *SandboxPipelineCapacity      `json:"capacity,omitempty"`
	CapacityWait               *SandboxPipelineCapacityWait  `json:"capacity_wait,omitempty"`
	SupersededBy               string                        `json:"superseded_by,omitempty"`
	DebounceUntil              *time.Time                    `json:"debounce_until,omitempty"`
	SupersededStages           int                           `json:"superseded_stages"`
	ReusedStages               int                           `json:"reused_stages"`
	JoinedStages               int                           `json:"joined_stages"`
	RunID                      string                        `json:"run_id"`
	WorkflowName               string                        `json:"workflow_name"`
	Status                     string                        `json:"status"`
	Estimate                   SandboxPipelineCheck          `json:"estimate"`
	Remaining                  *SandboxPipelineBalance       `json:"remaining,omitempty"`
	Usage                      SandboxPipelineUsage          `json:"usage"`
	SkippedStages              int                           `json:"skipped_stages"`
	AvoidedMaxComputeMBSeconds int64                         `json:"avoided_max_compute_mb_seconds"`
	SlowestStage               string                        `json:"slowest_stage,omitempty"`
	ComparableRuns             int                           `json:"comparable_runs"`
	CommandMS                  SandboxJobMetric              `json:"command_ms"`
	Stages                     []SandboxPipelineStageInsight `json:"stages"`
}

func (c *Client) GetSandboxPipelineInsights(ctx context.Context, runID string) (SandboxPipelineInsights, error) {
	var out SandboxPipelineInsights
	return out, c.do(ctx, http.MethodGet, "/v1/sandbox-pipelines/"+url.PathEscape(runID)+"/insights", nil, &out)
}
