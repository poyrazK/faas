package api

import (
	"context"
	"fmt"
	"net/http"
)

// Supply the complete replacement retry policy for a single named step.
type SandboxJobRetrySimulationRequest struct {
	Step                   string `json:"step" jsonschema:"Name of the step whose retry policy to simulate"`
	Retries                *int   `json:"retries" jsonschema:"Proposed additional attempts from 0 to 2. Zero disables retries."`
	RetryOnExitCodes       []int  `json:"retry_on_exit_codes,omitempty" jsonschema:"Unique retryable exit codes from 1 to 255. Omit for any confirmed nonzero exit."`
	RetryBackoffSeconds    int    `json:"retry_backoff_seconds,omitempty" jsonschema:"Minimum delay before the first retry in seconds"`
	RetryBackoff           string `json:"retry_backoff,omitempty" jsonschema:"fixed (default) or exponential"`
	RetryMinRuntimeSeconds int    `json:"retry_min_runtime_seconds,omitempty" jsonschema:"Minimum execution time required to start a retry, in seconds"`
	RetryReserveSeconds    int    `json:"retry_reserve_seconds,omitempty" jsonschema:"Seconds to leave in the shared job budget for later steps"`
	Revision               int    `json:"revision,omitempty" jsonschema:"Saved revision. Omit for the latest."`
	Window                 *int   `json:"window,omitempty" jsonschema:"Completed jobs to examine (1 to 20, default 20)"`
}

func (r SandboxJobRetrySimulationRequest) Policy(name string) (SandboxJobStep, int, *Problem) {
	var policy SandboxJobStep
	if prob := ValidateSandboxJobDefinitionRef(name, r.Revision); prob != nil {
		return policy, 0, prob
	}
	if !ValidSandboxJobFieldName(r.Step) || r.Retries == nil {
		return policy, 0, ErrValidation("provide a valid step name and an explicit retries count")
	}
	policy = SandboxJobStep{Name: r.Step, Retries: *r.Retries, RetryOnExitCodes: r.RetryOnExitCodes,
		RetryBackoffSeconds: r.RetryBackoffSeconds, RetryBackoff: r.RetryBackoff,
		RetryMinRuntimeSeconds: r.RetryMinRuntimeSeconds, RetryReserveSeconds: r.RetryReserveSeconds}
	if prob := policy.validateRetries(""); prob != nil {
		return policy, 0, prob
	}
	if prob := policy.ValidateRetryBudget(0); prob != nil {
		return policy, 0, prob
	}
	window := SandboxJobHistoryWindow
	if r.Window != nil {
		window = *r.Window
	}
	if window < 1 || window > SandboxJobHistoryWindow {
		return policy, 0, ErrValidation(fmt.Sprintf("window must be between 1 and %d", SandboxJobHistoryWindow))
	}
	return policy, window, nil
}

type SandboxJobRetrySimulation struct {
	Definition            SandboxJobDefinitionRef        `json:"definition"`
	Step                  string                         `json:"step"`
	Window                int                            `json:"window"`
	Evaluated             int                            `json:"evaluated"`
	Unchanged             int                            `json:"unchanged"`
	Inconclusive          int                            `json:"inconclusive"`
	NotRun                int                            `json:"not_run"`
	AvoidedRetries        int                            `json:"avoided_retries"`
	SavedComputeMBSeconds float64                        `json:"saved_compute_mb_seconds"`
	SavedBackoffMS        int64                          `json:"saved_backoff_ms"`
	LostRecoveries        int                            `json:"lost_recoveries"`
	CappedRetries         int                            `json:"capped_retries"`
	Jobs                  []SandboxJobRetrySimulationJob `json:"jobs"`
}

type SandboxJobRetrySimulationJob struct {
	JobID                 string  `json:"job_id"`
	JobPath               string  `json:"job_path"`
	StepState             string  `json:"step_state,omitempty"`
	Attempts              int     `json:"attempts"`
	Outcome               string  `json:"outcome"`
	Reason                string  `json:"reason,omitempty"`
	DecisionAttempt       int     `json:"decision_attempt,omitempty"`
	CappedRetries         int     `json:"capped_retries,omitempty"`
	SkippedAtDispatch     bool    `json:"skipped_at_dispatch,omitempty"`
	ExitCode              *int    `json:"exit_code,omitempty"`
	AvoidedRetries        int     `json:"avoided_retries"`
	SavedComputeMBSeconds float64 `json:"saved_compute_mb_seconds"`
	SavedBackoffMS        int64   `json:"saved_backoff_ms"`
}

func (c *Client) SimulateSandboxJobRetries(ctx context.Context, name string, req SandboxJobRetrySimulationRequest) (SandboxJobRetrySimulation, error) {
	var out SandboxJobRetrySimulation
	if _, _, prob := req.Policy(name); prob != nil {
		return out, prob
	}
	err := c.doWithoutIdempotencyKey(ctx, http.MethodPost, jobDefinitionPath(name)+"/simulate-retries", req, &out)
	return out, err
}
