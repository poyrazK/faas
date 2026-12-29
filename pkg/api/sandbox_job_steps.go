package api

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	SandboxJobSaveWorkspace     = "save_workspace"
	SandboxJobStepPending       = "pending"
	SandboxJobStepSkipped       = "skipped"
	SandboxJobIfSuccess         = "success"
	SandboxJobIfFailure         = "failure"
	SandboxJobIfAlways          = "always"
	SandboxJobFailureTimeBudget = "sandbox_job_time_budget_exhausted"
	SandboxJobRetryFixed        = "fixed"
	SandboxJobRetryExponential  = "exponential"
)

// SandboxJobStep runs a fresh process in the job's shared source directory.
type SandboxJobStep struct {
	Name                   string   `json:"name" jsonschema:"Unique step name using letters, digits, dots, underscores or hyphens"`
	Command                []string `json:"command" jsonschema:"Program and arguments for this step"`
	If                     string   `json:"if,omitempty" jsonschema:"Run on success (default), failure or always"`
	Retries                int      `json:"retries,omitempty" jsonschema:"Additional attempts after an observed nonzero exit. Default zero."`
	RetryOnExitCodes       []int    `json:"retry_on_exit_codes,omitempty" jsonschema:"Only retry these unique exit codes from 1 to 255. Omit to retry any confirmed nonzero exit."`
	RetryBackoffSeconds    int      `json:"retry_backoff_seconds,omitempty" jsonschema:"Minimum seconds before the first retry, charged to the shared job timeout."`
	RetryBackoff           string   `json:"retry_backoff,omitempty" jsonschema:"fixed (default) or exponential to double the delay on each retry"`
	RetryMinRuntimeSeconds int      `json:"retry_min_runtime_seconds,omitempty" jsonschema:"Skip a retry unless it can run for at least this many seconds after backoff, reserve and step timeout."`
	RetryReserveSeconds    int      `json:"retry_reserve_seconds,omitempty" jsonschema:"Seconds of the shared job budget to leave for later steps when dispatching a retry."`
	TimeoutSeconds         int      `json:"timeout_seconds,omitempty" jsonschema:"Additional cap on this step within the job budget"`
}

// SandboxJobStepResult contains only execution metadata. The logs endpoint
// serves retained output under the same access rules as single-command jobs.
type SandboxJobStepResult struct {
	Name           string                  `json:"name"`
	State          string                  `json:"state"`
	Attempts       int                     `json:"attempts,omitempty"`
	AttemptHistory []SandboxJobStepAttempt `json:"attempt_history,omitempty"`
	TimeoutSeconds int                     `json:"timeout_seconds,omitempty"`
	StartedAt      *time.Time              `json:"started_at,omitempty"`
	FinishedAt     *time.Time              `json:"finished_at,omitempty"`
	DurationMS     int64                   `json:"duration_ms,omitempty"`
	ExitCode       *int                    `json:"exit_code,omitempty"`
	Signal         int                     `json:"signal,omitempty"`
	TimedOut       bool                    `json:"timed_out,omitempty"`
	LogsTruncated  bool                    `json:"logs_truncated,omitempty"`
	StdoutBytes    int                     `json:"stdout_bytes"`
	StderrBytes    int                     `json:"stderr_bytes"`
}

// SandboxJobStepAttempt indexes the retained step streams, never the guest
// cursors. RetryAt records a decision to schedule, not a second dispatch.
type SandboxJobStepAttempt struct {
	Attempt        int        `json:"attempt"`
	State          string     `json:"state"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	DurationMS     int64      `json:"duration_ms"`
	TimeoutMS      int        `json:"timeout_ms"`
	ExitCode       *int       `json:"exit_code,omitempty"`
	Signal         int        `json:"signal,omitempty"`
	TimedOut       bool       `json:"timed_out,omitempty"`
	RetryReason    string     `json:"retry_reason,omitempty"`
	RetryAt        *time.Time `json:"retry_at,omitempty"`
	RetrySkippedAt *time.Time `json:"retry_skipped_at,omitempty"`
	StdoutOffset   int        `json:"stdout_offset"`
	StderrOffset   int        `json:"stderr_offset"`
	StdoutBytes    int        `json:"stdout_bytes"`
	StderrBytes    int        `json:"stderr_bytes"`
	LogsTruncated  bool       `json:"logs_truncated,omitempty"`
}

type SandboxJobArtifact struct {
	Path    string                          `json:"path"`
	Archive PersistSandboxWorkspaceResponse `json:"archive"`
}

func (r CreateSandboxJobRequest) validateJobSteps() *Problem {
	if r.Steps == nil {
		return validateSandboxJobArgv(r.Command)
	}
	if r.Command != nil || len(r.Steps) == 0 || len(r.Steps) > SandboxJobStepsMax {
		return ErrValidation(fmt.Sprintf("supply either command or 1 to %d steps", SandboxJobStepsMax))
	}
	seen := make(map[string]bool, len(r.Steps))
	runnable := false
	for i, step := range r.Steps {
		switch step.If {
		case "", SandboxJobIfSuccess, SandboxJobIfAlways:
			runnable = true
		case SandboxJobIfFailure:
		default:
			return ErrValidation(fmt.Sprintf("steps[%d].if must be success, failure or always", i))
		}
		if prob := step.validateRetries(fmt.Sprintf("steps[%d].", i)); prob != nil {
			return prob
		}
		if prob := step.ValidateRetryBudget(r.TimeoutSeconds); prob != nil {
			return ErrValidation(fmt.Sprintf("steps[%d]: %s", i, prob.Detail))
		}
		if !ValidSandboxJobFieldName(step.Name) || seen[step.Name] {
			return ErrValidation(fmt.Sprintf("steps[%d].name must be unique and contain 1 to %d ASCII letters, digits, dots, underscores or hyphens", i, SandboxJobStepNameMaxBytes))
		}
		seen[step.Name] = true
		if prob := validateSandboxJobArgv(step.Command); prob != nil {
			return ErrValidation(fmt.Sprintf("steps[%d]: %s", i, prob.Detail))
		}
		if step.TimeoutSeconds < 0 || r.TimeoutSeconds > 0 && step.TimeoutSeconds > r.TimeoutSeconds {
			return ErrValidation(fmt.Sprintf("steps[%d].timeout_seconds must be nonnegative and within the job timeout", i))
		}
	}
	if !runnable {
		return ErrValidation("at least one step must run on success")
	}
	return nil
}

func (s SandboxJobStep) validateRetries(prefix string) *Problem {
	if s.Retries < 0 || s.Retries > SandboxJobStepRetriesMax {
		return ErrValidation(fmt.Sprintf("%sretries must be between 0 and %d", prefix, SandboxJobStepRetriesMax))
	}
	if s.Retries == 0 && (s.RetryOnExitCodes != nil || s.RetryBackoff != "" || s.RetryBackoffSeconds != 0 || s.RetryMinRuntimeSeconds != 0 || s.RetryReserveSeconds != 0) {
		return ErrValidation(prefix + "retries must be greater than zero when setting retry options")
	}
	if s.RetryOnExitCodes != nil {
		if len(s.RetryOnExitCodes) == 0 {
			return ErrValidation(prefix + "retry_on_exit_codes cannot be empty")
		}
		seen := make(map[int]bool, len(s.RetryOnExitCodes))
		for _, code := range s.RetryOnExitCodes {
			if code < 1 || code > 255 || seen[code] {
				return ErrValidation(prefix + "retry_on_exit_codes must contain unique codes from 1 to 255")
			}
			seen[code] = true
		}
	}
	if s.RetryBackoff != "" && s.RetryBackoff != SandboxJobRetryFixed && s.RetryBackoff != SandboxJobRetryExponential {
		return ErrValidation(prefix + "retry_backoff must be fixed or exponential")
	}
	if s.RetryBackoffSeconds < 0 || s.RetryBackoffSeconds > slices.Max(SandboxExecTimeoutMaxSec[:]) || s.RetryBackoff != "" && s.RetryBackoffSeconds == 0 {
		return ErrValidation(prefix + "retry_backoff_seconds must be a positive delay within the sandbox command limit when using backoff")
	}
	return nil
}

// ValidateRetryBudget checks static limits. The worker accounts for elapsed
// time and backoff when a retry actually becomes eligible.
func (s SandboxJobStep) ValidateRetryBudget(jobSeconds int) *Problem {
	if s.RetryMinRuntimeSeconds == 0 && s.RetryReserveSeconds == 0 {
		return nil
	}
	limit := slices.Max(SandboxExecTimeoutMaxSec[:])
	if jobSeconds > 0 {
		limit = min(jobSeconds, limit)
	}
	if s.RetryReserveSeconds < 0 || s.RetryReserveSeconds >= limit {
		return ErrValidation("retry_reserve_seconds must be nonnegative and smaller than the job timeout")
	}
	if s.RetryMinRuntimeSeconds < 0 || s.RetryMinRuntimeSeconds > limit-s.RetryReserveSeconds ||
		s.TimeoutSeconds > 0 && s.RetryMinRuntimeSeconds > s.TimeoutSeconds {
		return ErrValidation("retry_min_runtime_seconds must be nonnegative and fit the step timeout and remaining job budget after the reserve")
	}
	return nil
}

// ValidSandboxJobFieldName checks step names and structured output keys.
func ValidSandboxJobFieldName(name string) bool {
	if len(name) == 0 || len(name) > SandboxJobStepNameMaxBytes {
		return false
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

func (r CreateSandboxJobRequest) validateJobArtifacts() *Problem {
	if r.OnFailure != "" && r.OnFailure != SandboxJobSaveWorkspace {
		return ErrValidation("on_failure must be save_workspace or omitted")
	}
	if r.Artifact != "" && !validJobArtifact(r.Artifact) {
		return ErrValidation("artifact must be a directory relative to the checkout")
	}
	if r.Artifacts != nil && (r.Artifact != "" || len(r.Artifacts) == 0 || len(r.Artifacts) > SandboxJobArtifactsMax) {
		return ErrValidation(fmt.Sprintf("supply artifact or 1 to %d artifacts, or omit both", SandboxJobArtifactsMax))
	}
	for i, dir := range r.Artifacts {
		if !validJobArtifact(dir) {
			return ErrValidation(fmt.Sprintf("artifacts[%d] must be a directory relative to the checkout", i))
		}
		for _, other := range r.Artifacts[:i] {
			if dir == other || strings.HasPrefix(dir, other+"/") || strings.HasPrefix(other, dir+"/") {
				return ErrValidation("artifact directories must not overlap")
			}
		}
	}
	return nil
}
