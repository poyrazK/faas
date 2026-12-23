package api

// SandboxServiceRestartPolicy controls automatic replacement of a named
// service in its current guest. Zero numeric fields select the defaults.
type SandboxServiceRestartPolicy struct {
	Mode               string `json:"mode" jsonschema:"never, on_edit, on_failure or always"`
	MaxRestarts        int    `json:"max_restarts,omitempty" jsonschema:"Automatic starts per sliding window (1 to 10, default 3)"`
	WindowMillis       int64  `json:"window_ms,omitempty" jsonschema:"Sliding window in milliseconds (10000 to 3600000, default 60000)"`
	BackoffMillis      int64  `json:"backoff_ms,omitempty" jsonschema:"First delay in milliseconds (250 to 60000, default 1000)"`
	MaxBackoffMillis   int64  `json:"max_backoff_ms,omitempty" jsonschema:"Delay ceiling in milliseconds (up to 300000, default 30000 or the first delay if higher)"`
	RestartOnOOM       bool   `json:"restart_on_oom,omitempty" jsonschema:"Allow automatic restarts after a confirmed OOM kill (default false)"`
	RestartOnUnhealthy bool   `json:"restart_on_unhealthy,omitempty" jsonschema:"Replace an unhealthy service within the restart budget. Requires health_check. Default false."`
}

// Normalize validates and canonicalizes equivalent definitions for PUT
// retries. Without edit paths, never is equivalent to omitting the policy.
func (p *SandboxServiceRestartPolicy) Normalize() (*SandboxServiceRestartPolicy, *Problem) {
	if p == nil {
		return nil, nil
	}
	switch p.Mode {
	case "never":
		if *p != (SandboxServiceRestartPolicy{Mode: "never"}) {
			return nil, ErrValidation("restart options require on_edit, on_failure or always")
		}
		return nil, nil
	case "on_edit":
		if p.RestartOnUnhealthy || p.RestartOnOOM {
			return nil, ErrValidation("on_edit does not enable health or exit recovery")
		}
	case "on_failure", "always":
	default:
		return nil, ErrValidation("restart_policy.mode must be never, on_edit, on_failure or always")
	}
	out := *p
	if out.MaxRestarts == 0 {
		out.MaxRestarts = 3
	}
	if out.WindowMillis == 0 {
		out.WindowMillis = 60000
	}
	if out.BackoffMillis == 0 {
		out.BackoffMillis = 1000
	}
	if out.MaxBackoffMillis == 0 {
		out.MaxBackoffMillis = max(30000, out.BackoffMillis)
	}
	switch {
	case out.MaxRestarts < 1 || out.MaxRestarts > 10:
		return nil, ErrValidation("restart_policy.max_restarts must be between 1 and 10")
	case out.WindowMillis < 10000 || out.WindowMillis > 3600000:
		return nil, ErrValidation("restart_policy.window_ms must be between 10000 and 3600000")
	case out.BackoffMillis < 250 || out.BackoffMillis > 60000:
		return nil, ErrValidation("restart_policy.backoff_ms must be between 250 and 60000")
	case out.MaxBackoffMillis < out.BackoffMillis || out.MaxBackoffMillis > 300000:
		return nil, ErrValidation("restart_policy.max_backoff_ms must be at least backoff_ms and at most 300000")
	}
	return &out, nil
}

const SandboxServiceHistoryLimit = 10

// SandboxServiceRun describes a previous run. Automatic reports whether
// the replacement was initiated by the restart policy.
type SandboxServiceRun struct {
	Handle             string `json:"handle"`
	StartedAtUnix      int64  `json:"started_at_unix_ms"`
	ExitCode           int    `json:"exit_code"`
	Signal             int    `json:"signal,omitempty"`
	TerminationReason  string `json:"termination_reason"`
	Automatic          bool   `json:"automatic"`
	RestartedUnhealthy bool   `json:"restarted_unhealthy,omitempty"`
	RestartedOnEdit    bool   `json:"restarted_on_edit,omitempty"`
}

func (s SandboxService) validRestartStatus() bool {
	p, prob := s.RestartPolicy.Normalize()
	if prob != nil || s.RestartCount < 0 || len(s.RestartHistory) > SandboxServiceHistoryLimit {
		return false
	}
	if p == nil && (s.RestartCount != 0 || len(s.RestartHistory) != 0 || s.NextRestartAtUnix != 0 || s.RestartBlockedReason != "") {
		return false
	}
	if s.State == "restarting" {
		if s.NextRestartAtUnix <= 0 || s.RestartBlockedReason != "" || s.ExitCode == nil {
			return false
		}
	} else if s.NextRestartAtUnix != 0 {
		return false
	}
	switch s.RestartBlockedReason {
	case "":
	case "budget_exhausted", "oom_killed", "timeout", "start_failed", "capacity", "previous_group_running":
		if s.ExitCode == nil {
			return false
		}
	default:
		return false
	}
	for _, run := range s.RestartHistory {
		if run.RestartedOnEdit && (!run.Automatic || run.RestartedUnhealthy || len(s.RestartOnEdit) == 0) {
			return false
		}
		if run.RestartedUnhealthy && (!run.Automatic || p == nil || !p.RestartOnUnhealthy) {
			return false
		}
		if !ValidSandboxCommandHandle(run.Handle) || run.Handle == s.Handle || run.StartedAtUnix < 0 || run.Signal < 0 {
			return false
		}
		switch run.TerminationReason {
		case "exited", "signal", "canceled", "timeout", "oom_killed":
		default:
			return false
		}
	}
	return true
}
