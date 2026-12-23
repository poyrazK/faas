package api

// SandboxCommandDiagnostics is one final reading of a command's cgroup.
// Each counter covers the entire process tree. A missing value means the
// kernel did not supply a reading. Zero means it reported zero.
type SandboxCommandDiagnostics struct {
	PeakMemoryMB        *uint64 `json:"peak_memory_mb,omitempty"` // MiB, rounded up
	OOMKills            *uint64 `json:"oom_kills,omitempty"`
	CPUThrottledPeriods *uint64 `json:"cpu_throttled_periods,omitempty"`
	CPUThrottledMillis  *uint64 `json:"cpu_throttled_ms,omitempty"`
	PIDsLimitHits       *uint64 `json:"pids_limit_hits,omitempty"`
}

// SandboxCommandTermination is omitted for running commands and older guests.
// ExitCode and Signal still describe the leader's actual wait status.
type SandboxCommandTermination struct {
	TerminationReason string                     `json:"termination_reason,omitempty"`
	Diagnostics       *SandboxCommandDiagnostics `json:"diagnostics,omitempty"`
}

func (t SandboxCommandTermination) validTermination(running bool, signal int, timedOut bool) bool {
	if t.TerminationReason == "" {
		return t.Diagnostics == nil
	}
	if running || (t.Diagnostics != nil && *t.Diagnostics == (SandboxCommandDiagnostics{})) {
		return false
	}
	if timedOut {
		return t.TerminationReason == "timeout"
	}
	switch t.TerminationReason {
	case "exited":
		return signal == 0
	case "signal", "canceled":
		return signal > 0
	case "oom_killed":
		return signal == 9 && t.Diagnostics != nil && t.Diagnostics.OOMKills != nil && *t.Diagnostics.OOMKills > 0
	}
	return false
}
