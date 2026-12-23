package api

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// Each side uses its own bounded history. Deltas are current minus baseline.
type SandboxJobRevisionComparison struct {
	Current               SandboxJobRevisionSummary         `json:"current"`
	Baseline              SandboxJobRevisionSummary         `json:"baseline"`
	Delta                 SandboxJobRevisionMetrics         `json:"delta"`
	Window                int                               `json:"window"`
	Confidence            string                            `json:"confidence"`
	Reasons               []string                          `json:"reasons,omitempty"`
	ComparablePairs       int                               `json:"comparable_pairs"`
	ChangedFields         []string                          `json:"changed_fields"`
	Steps                 []SandboxJobRevisionStepChange    `json:"steps"`
	FailureChanges        []SandboxJobRevisionFailureChange `json:"failure_changes"`
	OmittedFailureChanges int                               `json:"omitted_failure_changes,omitempty"`
}

type SandboxJobRevisionSummary struct {
	Definition     SandboxJobDefinitionRef `json:"definition"`
	RAMMB          int                     `json:"ram_mb"`
	TimeoutSeconds int                     `json:"timeout_seconds"`
	Docker         bool                    `json:"docker"`
	Jobs           int                     `json:"jobs"`
	Cancelled      int                     `json:"cancelled"`
	Successes      int                     `json:"successes"`
	RetriedJobs    int                     `json:"retried_jobs"`
	TimedJobs      int                     `json:"timed_jobs"`
	ComputeJobs    int                     `json:"compute_jobs"`
	SandboxJobRevisionMetrics
}

// Rates are fractions. Missing measurements and deltas are omitted.
type SandboxJobRevisionMetrics struct {
	SuccessRate          *float64 `json:"success_rate,omitempty"`
	RetryRate            *float64 `json:"retry_rate,omitempty"`
	MedianCommandMS      *float64 `json:"median_command_ms,omitempty"`
	MeanComputeMBSeconds *float64 `json:"mean_compute_mb_seconds,omitempty"`
}

type SandboxJobRevisionStepChange struct {
	Name          string                        `json:"name"`
	Change        string                        `json:"change"`
	ChangedFields []string                      `json:"changed_fields,omitempty"`
	Current       *SandboxJobRevisionStepPolicy `json:"current,omitempty"`
	Baseline      *SandboxJobRevisionStepPolicy `json:"baseline,omitempty"`
}

// Expose policy values and position, keeping command arguments out of reports.
type SandboxJobRevisionStepPolicy struct {
	Position               int    `json:"position"`
	If                     string `json:"if,omitempty"`
	TimeoutSeconds         int    `json:"timeout_seconds"`
	Retries                int    `json:"retries"`
	RetryOnExitCodes       []int  `json:"retry_on_exit_codes,omitempty"`
	RetryBackoffSeconds    int    `json:"retry_backoff_seconds"`
	RetryBackoff           string `json:"retry_backoff,omitempty"`
	RetryMinRuntimeSeconds int    `json:"retry_min_runtime_seconds"`
	RetryReserveSeconds    int    `json:"retry_reserve_seconds"`
}

type SandboxJobRevisionFailureChange struct {
	SandboxJobFailureSignature
	Fingerprint  string `json:"fingerprint"`
	Change       string `json:"change"`
	AffectedJobs int    `json:"affected_jobs"`
}

// CompareSandboxJobRevisions defaults to the latest saved revision and its
// immediately preceding revision. Set either selector to zero to omit it.
func (c *Client) CompareSandboxJobRevisions(ctx context.Context, name string, revision, baseline int) (SandboxJobRevisionComparison, error) {
	var out SandboxJobRevisionComparison
	q := url.Values{}
	for key, n := range map[string]int{"revision": revision, "baseline": baseline} {
		if prob := ValidateSandboxJobDefinitionRef(name, n); prob != nil {
			return out, prob
		}
		if n != 0 {
			q.Set(key, strconv.Itoa(n))
		}
	}
	if revision > 0 && revision == baseline {
		return out, ErrValidation("revision and baseline must be different")
	}
	path := jobDefinitionPath(name) + "/compare"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}
