package api

// SandboxServiceHealthCheck periodically checks the service's readiness
// target. A nil check disables monitoring. An empty object selects defaults.
type SandboxServiceHealthCheck struct {
	IntervalMillis   int64 `json:"interval_ms,omitempty" jsonschema:"Delay between checks in milliseconds (5000 to 300000, default 30000)"`
	TimeoutMillis    int64 `json:"timeout_ms,omitempty" jsonschema:"Single probe deadline in milliseconds (100 to 10000, at most interval_ms, default 3000)"`
	FailureThreshold int   `json:"failure_threshold,omitempty" jsonschema:"Consecutive failures before unhealthy (1 to 10, default 3)"`
}

// NormalizeSandboxServicePolicies checks the dependencies between startup,
// monitoring and recovery and makes equivalent PUTs compare equal.
func NormalizeSandboxServicePolicies(ready *SandboxCommandReadyRequest, health *SandboxServiceHealthCheck, restart *SandboxServiceRestartPolicy, editPaths ...string) (*SandboxServiceHealthCheck, *SandboxServiceRestartPolicy, *Problem) {
	if len(editPaths) > 0 && restart == nil {
		restart = &SandboxServiceRestartPolicy{Mode: "on_edit"}
	}
	p, prob := restart.Normalize()
	if prob != nil {
		return nil, nil, prob
	}
	if prob := validateEditRestartPolicy(editPaths, p); prob != nil {
		return nil, nil, prob
	}
	if health == nil {
		if p != nil && p.RestartOnUnhealthy {
			return nil, nil, ErrValidation("restart_on_unhealthy requires health_check")
		}
		return nil, p, nil
	}
	if ready == nil {
		return nil, nil, ErrValidation("health_check requires a readiness target")
	}
	h, prob := health.normalized()
	if prob != nil {
		return nil, nil, prob
	}
	return &h, p, nil
}

func (h SandboxServiceHealthCheck) normalized() (SandboxServiceHealthCheck, *Problem) {
	if h.IntervalMillis == 0 {
		h.IntervalMillis = 30000
	}
	if h.TimeoutMillis == 0 {
		h.TimeoutMillis = 3000
	}
	if h.FailureThreshold == 0 {
		h.FailureThreshold = 3
	}
	switch {
	case h.IntervalMillis < 5000 || h.IntervalMillis > 300000:
		return h, ErrValidation("health_check.interval_ms must be between 5000 and 300000")
	case h.TimeoutMillis < 100 || h.TimeoutMillis > 10000 || h.TimeoutMillis > h.IntervalMillis:
		return h, ErrValidation("health_check.timeout_ms must be between 100 and 10000 and at most interval_ms")
	case h.FailureThreshold < 1 || h.FailureThreshold > 10:
		return h, ErrValidation("health_check.failure_threshold must be between 1 and 10")
	}
	return h, nil
}

const SandboxServiceHealthHistoryLimit = 8

// SandboxServiceHealth keeps the latest periodic result for this run and
// a short transition history across runs. No HTTP content is retained.
type SandboxServiceHealth struct {
	State                 string                       `json:"state"`
	CheckedAtUnix         int64                        `json:"last_checked_at_unix_ms,omitempty"`
	LatencyMillis         int64                        `json:"latency_ms"`
	ConsecutiveFailures   int                          `json:"consecutive_failures"`
	LastStatus            int                          `json:"last_status,omitempty"`
	LastError             string                       `json:"last_error,omitempty"`
	RecoveryBlockedReason string                       `json:"recovery_blocked_reason,omitempty"`
	History               []SandboxServiceHealthChange `json:"history,omitempty"`
}

type SandboxServiceHealthChange struct {
	Handle string `json:"handle"`
	State  string `json:"state"`
	AtUnix int64  `json:"at_unix_ms"`
}

func (s SandboxService) validHealthStatus() bool {
	h := s.Health
	recover := s.RestartPolicy != nil && s.RestartPolicy.RestartOnUnhealthy
	if s.HealthCheck == nil || h == nil {
		return s.HealthCheck == nil && h == nil && !recover
	}
	check, prob := s.HealthCheck.normalized()
	if prob != nil || h.LatencyMillis < 0 || h.ConsecutiveFailures < 0 || h.CheckedAtUnix < 0 || len(h.History) > SandboxServiceHealthHistoryLimit {
		return false
	}
	for _, change := range h.History {
		if !ValidSandboxCommandHandle(change.Handle) || change.AtUnix <= 0 || (change.State != "healthy" && change.State != "unhealthy") {
			return false
		}
	}
	if h.RecoveryBlockedReason != "" {
		if !recover || h.State != "unhealthy" {
			return false
		}
		switch h.RecoveryBlockedReason {
		case "budget_exhausted", "timeout", "stop_failed":
		default:
			return false
		}
	}
	if h.CheckedAtUnix == 0 {
		return h.State == "unknown" && h.ConsecutiveFailures == 0 && h.LastError == "" && h.LastStatus == 0 && h.LatencyMillis == 0
	}
	if (h.LastError == "") != (h.ConsecutiveFailures == 0) {
		return false
	}
	httpStatus := h.LastStatus >= 200 && h.LastStatus <= 599
	switch h.LastError {
	case "":
		return h.State == "healthy" && (h.LastStatus == 0 || httpStatus)
	case "unexpected_status":
		if !httpStatus {
			return false
		}
	case "connection_failed", "probe_timeout", "http_error":
		if h.LastStatus != 0 {
			return false
		}
	default:
		return false
	}
	if h.ConsecutiveFailures >= check.FailureThreshold {
		return h.State == "unhealthy"
	}
	return h.State == "unknown" || h.State == "healthy"
}
