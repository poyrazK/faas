package api

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Omitted thresholds are disabled. A zero maximum rejects the first
// unquarantined occurrence of that outcome.
type SandboxJobTestGate struct {
	Mode          string                 `json:"mode" jsonschema:"warn records violations and fail blocks workflow progress"`
	MaxFailures   *int                   `json:"max_failures,omitempty" jsonschema:"Maximum unquarantined test failures"`
	MaxErrors     *int                   `json:"max_errors,omitempty" jsonschema:"Maximum unquarantined test errors"`
	MinTests      *int                   `json:"min_tests,omitempty" jsonschema:"Minimum number of executed tests excluding skipped cases"`
	RequireReport bool                   `json:"require_report,omitempty" jsonschema:"Treat a missing or unreadable report as a violation"`
	Quarantine    []SandboxJobQuarantine `json:"quarantine,omitempty" jsonschema:"Temporary exceptions for exact suite, class and test names"`
}

type SandboxJobQuarantine struct {
	Suite     string    `json:"suite,omitempty"`
	Class     string    `json:"class,omitempty"`
	Name      string    `json:"name"`
	Reason    string    `json:"reason"`
	ExpiresAt time.Time `json:"expires_at" jsonschema:"RFC 3339 timestamp when this exception stops applying"`
}

type SandboxJobQuarantinedTest struct {
	SandboxJobQuarantine
	Outcome string `json:"outcome"`
}

// The raw counts include quarantined cases. No report text is retained.
type SandboxJobTestGateResult struct {
	Mode              string                      `json:"mode"`
	Outcome           string                      `json:"outcome"`
	ReportStatus      string                      `json:"report_status"`
	EvaluatedAt       time.Time                   `json:"evaluated_at"`
	Executed          int                         `json:"executed"`
	Skipped           int                         `json:"skipped"`
	Failures          int                         `json:"failures"`
	Errors            int                         `json:"errors"`
	EffectiveFailures int                         `json:"effective_failures"`
	EffectiveErrors   int                         `json:"effective_errors"`
	Quarantined       []SandboxJobQuarantinedTest `json:"quarantined,omitempty"`
	Violations        []string                    `json:"violations,omitempty"`
}

func (g SandboxJobTestGate) validate() *Problem {
	if g.Mode != "warn" && g.Mode != "fail" {
		return ErrValidation("test_gate.mode must be warn or fail")
	}
	if g.MaxFailures == nil && g.MaxErrors == nil && g.MinTests == nil && !g.RequireReport {
		return ErrValidation("test_gate requires at least one threshold or require_report")
	}
	for _, maxCount := range []*int{g.MaxFailures, g.MaxErrors} {
		if maxCount != nil && (*maxCount < 0 || *maxCount > CIJUnitMaxCases) {
			return ErrValidation(fmt.Sprintf("test_gate maxima must be between 0 and %d", CIJUnitMaxCases))
		}
	}
	if g.MinTests != nil && (*g.MinTests < 1 || *g.MinTests > CIJUnitMaxCases) {
		return ErrValidation(fmt.Sprintf("test_gate.min_tests must be between 1 and %d", CIJUnitMaxCases))
	}
	if len(g.Quarantine) > SandboxJobQuarantineMax {
		return ErrValidation(fmt.Sprintf("test_gate supports at most %d quarantine entries", SandboxJobQuarantineMax))
	}
	seen := make(map[[3]string]bool)
	for _, q := range g.Quarantine {
		id := [3]string{q.Suite, q.Class, q.Name}
		for _, part := range id {
			if len(part) > CIJUnitNameMaxBytes || !utf8.ValidString(part) || strings.ContainsFunc(part, unicode.IsControl) {
				return ErrValidation("invalid test_gate quarantine identity")
			}
		}
		if strings.TrimSpace(q.Name) == "" || seen[id] {
			return ErrValidation("quarantine requires unique suite, class and name combinations with a nonempty name")
		}
		seen[id] = true
		if strings.TrimSpace(q.Reason) == "" || len(q.Reason) > SandboxJobQuarantineReasonMaxBytes || !utf8.ValidString(q.Reason) || strings.ContainsFunc(q.Reason, unicode.IsControl) || q.ExpiresAt.IsZero() {
			return ErrValidation("quarantine requires a short reason and an expires_at timestamp")
		}
	}
	return nil
}

// A worker running an older version may have written assertions without
// evaluating the test gate. Such a receipt cannot satisfy a gated workflow.
func (r CreateSandboxJobRequest) MissingQuality(q *SandboxJobQuality) bool {
	return len(r.Assertions) > 0 && q == nil || r.TestGate != nil && (q == nil || q.TestGate == nil)
}
