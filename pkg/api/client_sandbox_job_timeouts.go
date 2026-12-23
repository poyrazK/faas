package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
)

// Durations are wall time per attempt. Utilization is relative to the actual
// dispatch budget and may exceed one when the worker observes an exit late.
type SandboxJobStepTimeoutStats struct {
	ConfiguredSeconds         int      `json:"configured_seconds"`
	HeadroomPercent           int      `json:"headroom_percent"`
	MeasuredJobs              int      `json:"measured_jobs"`
	SuccessfulJobs            int      `json:"successful_jobs"`
	UnmeasuredJobs            int      `json:"unmeasured_jobs"`
	Attempts                  int      `json:"attempts"`
	MedianMS                  *int64   `json:"median_ms,omitempty"`
	P95MS                     *int64   `json:"p95_ms,omitempty"`
	MaxMS                     *int64   `json:"max_ms,omitempty"`
	PeakUtilization           *float64 `json:"peak_utilization,omitempty"`
	NearLimitAttempts         int      `json:"near_limit_attempts"`
	NearLimitRate             *float64 `json:"near_limit_rate,omitempty"`
	Confidence                string   `json:"confidence"`
	Reason                    string   `json:"reason,omitempty"`
	RecommendedTimeoutSeconds *int     `json:"recommended_timeout_seconds,omitempty"`
}

// An explicit zero removes the step cap. The shared job budget still applies.
type SandboxJobTimeoutSimulationRequest struct {
	Step           string `json:"step" jsonschema:"Name of the step to evaluate"`
	TimeoutSeconds *int   `json:"timeout_seconds" jsonschema:"Proposed per-attempt timeout in whole seconds. Zero inherits the remaining job budget."`
	Revision       int    `json:"revision,omitempty" jsonschema:"Saved revision. Omit for the latest."`
	Window         *int   `json:"window,omitempty" jsonschema:"Completed jobs to examine (1 to 20, default 20)"`
}

func (r SandboxJobTimeoutSimulationRequest) Validate(name string) (int, *Problem) {
	if prob := ValidateSandboxJobDefinitionRef(name, r.Revision); prob != nil {
		return 0, prob
	}
	if !ValidSandboxJobFieldName(r.Step) {
		return 0, ErrValidation("step must be a valid step name")
	}
	if r.TimeoutSeconds == nil || *r.TimeoutSeconds < 0 || *r.TimeoutSeconds > slices.Max(SandboxExecTimeoutMaxSec[:]) {
		return 0, ErrValidation("provide timeout_seconds within the sandbox command limit, or zero to inherit the job budget")
	}
	window := SandboxJobHistoryWindow
	if r.Window != nil {
		window = *r.Window
	}
	if window < 1 || window > SandboxJobHistoryWindow {
		return 0, ErrValidation(fmt.Sprintf("window must be between 1 and %d", SandboxJobHistoryWindow))
	}
	return window, nil
}

type SandboxJobTimeoutSimulation struct {
	Definition            SandboxJobDefinitionRef          `json:"definition"`
	Step                  string                           `json:"step"`
	CurrentTimeoutSeconds int                              `json:"current_timeout_seconds"`
	TimeoutSeconds        int                              `json:"timeout_seconds"`
	Window                int                              `json:"window"`
	Evaluated             int                              `json:"evaluated"`
	Unchanged             int                              `json:"unchanged"`
	AtRisk                int                              `json:"at_risk"`
	SuccessesAtRisk       int                              `json:"successes_at_risk"`
	RecoveriesAtRisk      int                              `json:"recoveries_at_risk"`
	Inconclusive          int                              `json:"inconclusive"`
	NotRun                int                              `json:"not_run"`
	Jobs                  []SandboxJobTimeoutSimulationJob `json:"jobs"`
}

type SandboxJobTimeoutSimulationJob struct {
	JobID             string `json:"job_id"`
	JobPath           string `json:"job_path"`
	StepState         string `json:"step_state,omitempty"`
	Outcome           string `json:"outcome"`
	Reason            string `json:"reason,omitempty"`
	Attempt           int    `json:"attempt,omitempty"`
	DurationMS        int64  `json:"duration_ms,omitempty"`
	RecordedTimeoutMS int    `json:"recorded_timeout_ms,omitempty"`
	ProposedTimeoutMS int    `json:"proposed_timeout_ms,omitempty"`
	RecoveryAtRisk    bool   `json:"recovery_at_risk,omitempty"`
}

func (c *Client) SimulateSandboxJobTimeouts(ctx context.Context, name string, req SandboxJobTimeoutSimulationRequest) (SandboxJobTimeoutSimulation, error) {
	var out SandboxJobTimeoutSimulation
	if _, prob := req.Validate(name); prob != nil {
		return out, prob
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, jobDefinitionPath(name)+"/simulate-timeouts", req, &out)
	return out, err
}
