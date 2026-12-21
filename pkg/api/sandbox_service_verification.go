package api

const SandboxWorkspaceMaxWaitMillis = 60_000

func validateWorkspaceWait(ms int64, dryRun bool) *Problem {
	if ms < 0 || ms > SandboxWorkspaceMaxWaitMillis {
		return ErrValidation("wait_services_ms must be between 0 and 60000")
	}
	if dryRun && ms != 0 {
		return ErrValidation("wait_services_ms requires a workspace write")
	}
	return nil
}

// SandboxServiceVerification describes the requested wait, separately from
// the immutable write receipt. A retry can observe a more recent outcome.
type SandboxServiceVerification struct {
	Outcome string                           `json:"outcome"`
	Items   []SandboxServiceVerificationItem `json:"items"`
}

type SandboxServiceVerificationItem struct {
	Name        string `json:"name"`
	RestartID   string `json:"restart_id"`
	State       string `json:"state"`
	Replacement string `json:"replacement,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

// SettledOutcome returns an empty string until every selected restart
// finishes, so one failure cannot hide the other services' results.
func (v SandboxServiceVerification) SettledOutcome() string {
	if len(v.Items) == 0 {
		return "no_matches"
	}
	outcome := "ready"
	for _, item := range v.Items {
		switch item.State {
		case "scheduled", "stopping", "starting":
			return ""
		case "ready", "running":
		default:
			outcome = "failed"
		}
	}
	return outcome
}

func (v SandboxServiceVerification) valid(notices []SandboxEditRestartNotice) bool {
	if v.Items == nil || len(v.Items) != len(notices) {
		return false
	}
	for i, item := range v.Items {
		n := notices[i]
		if item.Name != n.Name || item.RestartID == "" || item.RestartID != n.RestartID ||
			(item.Replacement != "" && !ValidSandboxCommandHandle(item.Replacement)) {
			return false
		}
		if n.State == "blocked" && (item.State != "blocked" || item.Reason != n.Reason) {
			return false
		}
		if item.State == "unavailable" {
			if item.Replacement != "" || item.Reason != "" {
				return false
			}
			continue
		}
		if item.State == "superseded" {
			if item.Replacement == "" || item.Reason != "" {
				return false
			}
			continue
		}
		if !validEditOutcome(item.State, item.Reason, item.Replacement) {
			return false
		}
	}
	want := v.SettledOutcome()
	if want == "" {
		want = "timeout"
	}
	return v.Outcome == want
}

func validEditOutcome(state, reason, replacement string) bool {
	switch state {
	case "scheduled", "stopping", "canceled":
		return replacement == "" && reason == ""
	case "starting", "running", "ready":
		return replacement != "" && reason == ""
	case "unready":
		return replacement != "" && (reason == "" || reason == "timeout" || reason == "probe_failed")
	case "blocked":
		return replacement == "" && (reason == "timeout" || reason == "budget_exhausted")
	case "failed":
		switch reason {
		case "stop_failed", "start_failed", "capacity", "previous_group_running":
			return replacement == ""
		case "exited":
			return replacement != ""
		}
	}
	return false
}
