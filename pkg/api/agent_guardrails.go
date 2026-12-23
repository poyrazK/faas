package api

// Agent connection guardrails (ADR-20261213183141): open sandboxes per
// connection and per keyless run, the write rate and the failure breaker.

// AgentLimitValue is one of a connection's caps.
type AgentLimitValue struct {
	// Value is the cap in force.
	Value int `json:"value"`
	// Default is the plan's default.
	Default int `json:"default"`
	// Max is the most a person may set on this plan.
	Max int `json:"max"`
	// Own is the connection's own setting; absent when it uses the default.
	Own *int `json:"own,omitempty"`
}

// AgentConnectionPauseView is a connection the failure breaker paused.
type AgentConnectionPauseView struct {
	PausedAt    string `json:"paused_at"`
	PausedUntil string `json:"paused_until"`
	Failures    int    `json:"failures"`
	LastMethod  string `json:"last_method"`
	LastPath    string `json:"last_path"`
	LastStatus  int    `json:"last_status"`
}

// AgentConnectionLimitsResponse is GET /v1/agent-connections/{id}/limits.
type AgentConnectionLimitsResponse struct {
	KeyID           string          `json:"key_id"`
	Sandboxes       AgentLimitValue `json:"sandboxes"`
	RunSandboxes    AgentLimitValue `json:"run_sandboxes"`
	WritesPerMinute AgentLimitValue `json:"writes_per_minute"`
	// FailureThreshold failed writes in a row pause the connection for
	// PauseSeconds.
	FailureThreshold int `json:"failure_threshold"`
	PauseSeconds     int `json:"pause_seconds"`
	// Pause is set while the connection is paused.
	Pause *AgentConnectionPauseView `json:"pause,omitempty"`
}

// AgentConnectionLimitsRequest is PUT /v1/agent-connections/{id}/limits. A
// field left out keeps its setting; null returns it to the plan default.
// Default returns every cap to the plan default; Resume ends a pause.
type AgentConnectionLimitsRequest struct {
	Sandboxes       *int `json:"sandboxes,omitempty"`
	RunSandboxes    *int `json:"run_sandboxes,omitempty"`
	WritesPerMinute *int `json:"writes_per_minute,omitempty"`
	Default         bool `json:"default,omitempty"`
	Resume          bool `json:"resume,omitempty"`
}
