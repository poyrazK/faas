package api

import (
	"time"

	"github.com/google/uuid"
)

const (
	RestoreSwitchCurrentTargetMatched     = "matched"
	RestoreSwitchCurrentTargetChanged     = "changed"
	RestoreSwitchCurrentTargetUnavailable = "unavailable"
	RestoreSwitchCurrentTargetNotChecked  = "not_checked"
)

// PostgresRestoreSwitchCheck is a freshness verdict for the latest attempt.
// The enclosing status retains the latest attempt and last passing receipt.
type PostgresRestoreSwitchCheck struct {
	Passed             bool      `json:"passed"`
	Status             string    `json:"status"`
	Code               string    `json:"code"`
	Detail             string    `json:"detail"`
	NextAction         string    `json:"next_action"`
	EvaluatedAt        time.Time `json:"evaluated_at"`
	MaxAgeSeconds      float64   `json:"max_age_seconds"`
	EvidenceAttemptID  string    `json:"evidence_attempt_id,omitempty"`
	EvidenceAgeSeconds *float64  `json:"evidence_age_seconds,omitempty"`
	RequireCurrent     bool      `json:"require_current,omitempty"`
	CurrentTarget      string    `json:"current_target,omitempty"`
}

// EvaluateVerification checks recorded evidence for this switch. It uses the
// probe completion time and ignores older passes when deciding the gate.
func (s PostgresRestoreSwitchStatus) EvaluateVerification(at time.Time, maxAge time.Duration) PostgresRestoreSwitchCheck {
	out := PostgresRestoreSwitchCheck{EvaluatedAt: at.UTC(), MaxAgeSeconds: maxAge.Seconds()}
	result := func(status, code, detail, next string) PostgresRestoreSwitchCheck {
		out.Passed, out.Status, out.Code, out.Detail, out.NextAction = status == "passed", status, code, detail, next
		return out
	}
	switch s.Switch.Phase {
	case "restoring", "staging", "verifying", "fencing", "settling", "draining", "switching", "resuming":
		return result("pending", "restore_switch_pending", "The restored database switch is still in progress.", "wait_for_switch")
	case "completed":
	default:
		return result("failed", "restore_switch_incomplete", "The restored database switch did not complete.", "inspect_switch")
	}
	latest := s.LatestAttempt
	if latest == nil {
		return result("missing", "restore_switch_verification_missing", "No application verification has been recorded.", "verify_switch")
	}
	probe := latest.Verification
	var age time.Duration
	clockKnown := probe.CheckedAt != nil && !probe.CheckedAt.IsZero() && !probe.CheckedAt.After(at)
	if clockKnown {
		age = at.Sub(*probe.CheckedAt)
		seconds := age.Seconds()
		out.EvidenceAgeSeconds = &seconds
	}
	switch probe.Status {
	case RestoreSwitchVerificationFailed:
		return result("failed", "restore_switch_verification_failed", probe.Detail, "inspect_probe")
	case RestoreSwitchVerificationStale:
		return result("stale", "restore_switch_verification_stale", probe.Detail, "inspect_switch_target")
	case RestoreSwitchVerificationUnavailable:
		return result("unavailable", "restore_switch_verification_unavailable", probe.Detail, probe.NextAction)
	case RestoreSwitchVerificationPending:
		return result("missing", "restore_switch_verification_missing", "The switch completed after the last verification attempt.", "verify_switch")
	case RestoreSwitchVerificationPassed:
	default:
		return result("unavailable", "restore_switch_verification_unavailable", "The latest verification status is unavailable.", "verify_switch")
	}
	if !sameRestoreSwitchID(latest.DeploymentID, s.Switch.TargetDeploymentID) ||
		!sameRestoreSwitchID(latest.TargetDatabaseID, s.Switch.TargetDatabaseID) {
		return result("stale", "restore_switch_verification_target_changed", "The receipt identifies a different deployment or restored database.", "inspect_switch_target")
	}
	if !clockKnown || latest.AttemptedAt == nil || probe.CheckedAt.Before(*latest.AttemptedAt) {
		return result("unavailable", "restore_switch_verification_time_unverified", "Gregale could not verify when the application probe finished.", "verify_switch")
	}
	if age > maxAge {
		return result("stale", "restore_switch_verification_expired", "The latest passing probe exceeds the requested maximum age.", "verify_switch")
	}
	out.EvidenceAttemptID = latest.AttemptID
	return result("passed", "restore_switch_verification_passed", "The latest probe passed within the requested age for this switch.", "none")
}

func sameRestoreSwitchID(a, b string) bool {
	left, leftErr := uuid.Parse(a)
	right, rightErr := uuid.Parse(b)
	return leftErr == nil && rightErr == nil && left != uuid.Nil && left == right
}

func (s PostgresRestoreSwitchStatus) validateVerificationCheck(maxAge time.Duration, requireCurrent bool) error {
	d := s.Check
	if d == nil || d.Code == "" || d.Detail == "" || d.NextAction == "" || d.EvaluatedAt.IsZero() || d.MaxAgeSeconds != maxAge.Seconds() ||
		d.Passed != (d.Status == "passed") {
		return ErrValidation("the verification check did not match the requested age limit")
	}
	switch d.Status {
	case "passed", "missing", "pending", "failed", "stale", "unavailable":
	default:
		return ErrValidation("unknown restore switch check status")
	}
	if d.RequireCurrent != requireCurrent || !d.validCurrentTarget() {
		return ErrValidation("the verification check did not evaluate the requested current target")
	}
	if !d.Passed {
		if d.EvidenceAttemptID != "" {
			return ErrValidation("a blocked verification check returned qualifying evidence")
		}
		return nil
	}
	expected := s.EvaluateVerification(d.EvaluatedAt, maxAge)
	if !expected.Passed || d.EvidenceAttemptID != expected.EvidenceAttemptID ||
		d.EvidenceAgeSeconds == nil || *d.EvidenceAgeSeconds != *expected.EvidenceAgeSeconds {
		return ErrValidation("the verification check passed without a fresh receipt for this switch")
	}
	return nil
}

func (d PostgresRestoreSwitchCheck) validCurrentTarget() bool {
	if !d.RequireCurrent {
		return d.CurrentTarget == ""
	}
	switch d.CurrentTarget {
	case RestoreSwitchCurrentTargetMatched:
		return d.Passed
	case RestoreSwitchCurrentTargetChanged:
		return d.Status == "stale"
	case RestoreSwitchCurrentTargetUnavailable:
		return d.Status == "unavailable"
	case RestoreSwitchCurrentTargetNotChecked:
		return !d.Passed
	default:
		return false
	}
}
