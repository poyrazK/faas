package api

// SandboxServiceRollback reports file recovery separately from both the
// original startup diagnostics and the service checks after restoration.
type SandboxServiceRollback struct {
	State               string                      `json:"state"`
	Reason              string                      `json:"reason,omitempty"`
	Failures            []SandboxRollbackFailure    `json:"failures,omitempty"`
	ServiceRestarts     []SandboxEditRestartNotice  `json:"service_restarts,omitempty"`
	ServiceVerification *SandboxServiceVerification `json:"service_verification,omitempty"`
}

// Index refers to the ordered apply items. Do not duplicate potentially
// long file paths in the bounded workspace receipt.
type SandboxRollbackFailure struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// StartupFailed distinguishes a failed replacement from a wait deadline,
// a probe that could not run, or a restart the supervisor never admitted.
func (v SandboxServiceVerification) StartupFailed() bool {
	if v.Outcome != "failed" {
		return false
	}
	for _, item := range v.Items {
		if (item.State == "unready" && item.Reason == "timeout") ||
			(item.State == "failed" && (item.Reason == "start_failed" || item.Reason == "exited")) {
			return true
		}
	}
	return false
}

func (out SandboxWorkspaceApplyResult) validServiceRollback() bool {
	r := out.ServiceRollback
	if r == nil {
		return true
	}
	v := out.ServiceVerification
	if out.State != "applied" || v == nil || out.UndoID == "" || !out.validServiceRestarts() {
		return false
	}
	if r.State != "restored" && (len(r.ServiceRestarts) > 0 || r.ServiceVerification != nil) {
		return false
	}
	if len(r.Failures) != 0 && r.State != "rejected" && r.State != "rolled_back" && r.State != "partial" {
		return false
	}
	switch r.State {
	case "not_needed":
		return r.Reason == "" && (v.Outcome == "ready" || v.Outcome == "no_matches")
	case "skipped":
		switch r.Reason {
		case "wait_timeout":
			return v.Outcome == "timeout"
		case "unconfirmed":
			return v.Outcome == "failed" && !v.StartupFailed()
		case "workspace_busy", "baseline_changed", "service_changed", "deadline":
			return v.StartupFailed()
		}
		return false
	}
	if !v.StartupFailed() || r.Reason != "" {
		return false
	}
	switch r.State {
	case "restored":
		restored := SandboxWorkspaceApplyResult{State: "applied", ServiceRestarts: r.ServiceRestarts, ServiceVerification: r.ServiceVerification}
		if r.ServiceVerification == nil || !restored.validServiceRestarts() {
			return false
		}
		// A rollback can only restart the original services that admitted
		// a restart. Each must have its own fresh recovery ID.
		j := 0
		for _, n := range out.ServiceRestarts {
			if n.State == "blocked" {
				continue
			}
			if n.State == "coalesced" || j >= len(r.ServiceRestarts) || n.Name != r.ServiceRestarts[j].Name || r.ServiceRestarts[j].State == "coalesced" {
				return false
			}
			for _, prior := range out.ServiceRestarts {
				if prior.RestartID == r.ServiceRestarts[j].RestartID {
					return false
				}
			}
			j++
		}
		return j == len(r.ServiceRestarts)
	case "rejected", "rolled_back", "partial":
		last := -1
		failed, partial := false, false
		for _, f := range r.Failures {
			if f.Index <= last || f.Index >= len(out.Items) {
				return false
			}
			last = f.Index
			switch f.Reason {
			case "rollback_failed", "rollback_conflict":
				partial = true
			default:
				if !validWorkspaceFailure(f.Reason) {
					return false
				}
				failed = true
			}
		}
		return failed && partial == (r.State == "partial")
	}
	return false
}
