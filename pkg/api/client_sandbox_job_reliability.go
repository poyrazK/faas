package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Rates are fractions of non-cancelled terminal jobs, absent without a sample.
type SandboxJobReliability struct {
	Definition                   SandboxJobDefinitionRef       `json:"definition"`
	Window                       int                           `json:"window"`
	Jobs                         int                           `json:"jobs"`
	Cancelled                    int                           `json:"cancelled"`
	FirstPasses                  int                           `json:"first_passes"`
	Successes                    int                           `json:"successes"`
	FirstAttemptSuccessRate      *float64                      `json:"first_attempt_success_rate,omitempty"`
	EventualSuccessRate          *float64                      `json:"eventual_success_rate,omitempty"`
	Failures                     SandboxJobReliabilityFailures `json:"failures"`
	FailureGroups                []SandboxJobFailureGroup      `json:"failure_groups"`
	OmittedFailureGroups         int                           `json:"omitted_failure_groups,omitempty"`
	InfrastructureRetries        int                           `json:"infrastructure_retries"`
	FailedAttemptComputeMBMillis int64                         `json:"failed_attempt_compute_mb_ms"`
	UnmeasuredFailedAttempts     int                           `json:"unmeasured_failed_attempts"`
	Steps                        []SandboxJobStepReliability   `json:"steps"`
	JUnit                        *SandboxJobJUnitReliability   `json:"junit,omitempty"`
}

// A signature contains only structured fields. JUnit identities are
// untrusted report data. Never add command output or failure messages.
type SandboxJobFailureSignature struct {
	Category string `json:"category"`
	Phase    string `json:"phase,omitempty"`
	Code     string `json:"code,omitempty"`
	Step     string `json:"step,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
	Signal   int    `json:"signal,omitempty"`
	Suite    string `json:"suite,omitempty"`
	Class    string `json:"class,omitempty"`
	TestName string `json:"test_name,omitempty"`
}

// Groups can overlap. Failed compute is attributed only to individual
// failed command attempts with a recorded duration and admitted RAM.
type SandboxJobFailureGroup struct {
	SandboxJobFailureSignature
	Fingerprint            string                 `json:"fingerprint"`
	Status                 string                 `json:"status"`
	AffectedJobs           int                    `json:"affected_jobs"`
	ConsecutiveFailures    int                    `json:"consecutive_failures"`
	RetryRecoveries        int                    `json:"retry_recoveries"`
	FailedAttempts         int                    `json:"failed_attempts,omitempty"`
	UnmeasuredAttempts     int                    `json:"unmeasured_attempts,omitempty"`
	FailedComputeMBSeconds *float64               `json:"failed_compute_mb_seconds,omitempty"`
	Jobs                   []SandboxJobFailureJob `json:"jobs"`
}

type SandboxJobFailureJob struct {
	JobID          string `json:"job_id"`
	JobPath        string `json:"job_path"`
	RetryRecovered bool   `json:"retry_recovered,omitempty"`
}

type SandboxJobReliabilityFailures struct {
	Command        int `json:"command"`
	Quality        int `json:"quality"`
	Infrastructure int `json:"infrastructure"`
	Setup          int `json:"setup"`
	Report         int `json:"report"`
	Unknown        int `json:"unknown"`
}

type SandboxJobStepReliability struct {
	Name                  string                     `json:"name"`
	Executions            int                        `json:"executions"`
	RetriedJobs           int                        `json:"retried_jobs"`
	Retries               int                        `json:"retries"`
	Recoveries            int                        `json:"recoveries"`
	Failures              int                        `json:"failures"`
	RecoveryRate          *float64                   `json:"recovery_rate,omitempty"`
	IneffectiveRetries    int                        `json:"ineffective_retries"`
	RetryComputeMBSeconds float64                    `json:"retry_compute_mb_seconds"`
	RetryBackoffMS        int64                      `json:"retry_backoff_ms"`
	RetryWaitMS           int64                      `json:"retry_wait_ms"`
	UnmeasuredRetries     int                        `json:"unmeasured_retries"`
	RetryExitCodes        []SandboxJobRetryExitCode  `json:"retry_exit_codes,omitempty"`
	RecommendedRetries    *int                       `json:"recommended_retries,omitempty"`
	Timeout               SandboxJobStepTimeoutStats `json:"timeout"`
}

// An exit code can trigger several retries in one job. Give that job one
// vote for eventual step recovery, regardless of how often the code recurs.
type SandboxJobRetryExitCode struct {
	ExitCode       int     `json:"exit_code"`
	Retries        int     `json:"retries"`
	RetriedJobs    int     `json:"retried_jobs"`
	Recoveries     int     `json:"recoveries"`
	RecoveryRate   float64 `json:"recovery_rate"`
	Recommendation string  `json:"recommendation,omitempty"`
}

type SandboxJobJUnitReliability struct {
	Quarantine   []SandboxJobQuarantineHealth `json:"quarantine,omitempty"`
	TestGate     *SandboxJobTestGateStats     `json:"test_gate,omitempty"`
	Reports      int                          `json:"reports"`
	Missing      int                          `json:"missing"`
	Invalid      int                          `json:"invalid"`
	Oversized    int                          `json:"oversized"`
	Incomparable int                          `json:"incomparable"`
	OmittedCases int                          `json:"omitted_cases"`
	FlakyTests   []SandboxJobFlakyTest        `json:"flaky_tests"`
	Truncated    bool                         `json:"truncated,omitempty"`
}

// Suppression counts use recorded gate decisions, including exceptions
// that have expired since the job ran.
type SandboxJobQuarantineHealth struct {
	SandboxJobQuarantine
	Status             string `json:"status"`
	Passes             int    `json:"passes"`
	Failures           int    `json:"failures"`
	SuppressedFailures int    `json:"suppressed_failures"`
	SuppressedErrors   int    `json:"suppressed_errors"`
	RecentPasses       int    `json:"recent_passes"`
	LastFailedJobID    string `json:"last_failed_job_id,omitempty"`
	RecommendRemoval   bool   `json:"recommend_removal"`
}

type SandboxJobTestGateStats struct {
	Passed              int `json:"passed"`
	Warnings            int `json:"warnings"`
	Failed              int `json:"failed"`
	NotEvaluated        int `json:"not_evaluated"`
	QuarantinedFailures int `json:"quarantined_failures"`
	QuarantinedErrors   int `json:"quarantined_errors"`
}

type SandboxJobFlakyTest struct {
	Suite           string `json:"suite,omitempty"`
	Class           string `json:"class,omitempty"`
	Name            string `json:"name"`
	Repository      string `json:"repository,omitempty"`
	CommitSHA       string `json:"commit_sha,omitempty"`
	SnapshotSHA256  string `json:"snapshot_sha256,omitempty"`
	Passes          int    `json:"passes"`
	Failures        int    `json:"failures"`
	LastPassedJobID string `json:"last_passed_job_id"`
	LastFailedJobID string `json:"last_failed_job_id"`
}

func (c *Client) GetSandboxJobReliability(ctx context.Context, name string, revision int) (SandboxJobReliability, error) {
	return c.GetSandboxJobReliabilityWithOptions(ctx, name, revision, SandboxJobReliabilityOptions{})
}

type SandboxJobReliabilityOptions struct {
	HeadroomPercent *int `json:"headroom_percent,omitempty" jsonschema:"Extra margin for per-step timeout recommendations from 0 to 100 percent (default 25)"`
}

func (o SandboxJobReliabilityOptions) TimeoutHeadroom() (int, *Problem) {
	if o.HeadroomPercent == nil {
		return SandboxJobRecommendationMarginPercent, nil
	}
	if *o.HeadroomPercent < 0 || *o.HeadroomPercent > 100 {
		return 0, ErrValidation("headroom_percent must be between 0 and 100")
	}
	return *o.HeadroomPercent, nil
}

func (c *Client) GetSandboxJobReliabilityWithOptions(ctx context.Context, name string, revision int, opts SandboxJobReliabilityOptions) (SandboxJobReliability, error) {
	var out SandboxJobReliability
	if prob := ValidateSandboxJobDefinitionRef(name, revision); prob != nil {
		return out, prob
	}
	if _, prob := opts.TimeoutHeadroom(); prob != nil {
		return out, prob
	}
	path := jobDefinitionPath(name) + "/reliability"
	q := url.Values{}
	if revision > 0 {
		q.Set("revision", strconv.Itoa(revision))
	}
	if opts.HeadroomPercent != nil {
		q.Set("headroom_percent", strconv.Itoa(*opts.HeadroomPercent))
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
