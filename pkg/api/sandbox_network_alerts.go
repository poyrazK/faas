package api

// SandboxNetworkAlerts is GET and PUT /v1/sandbox-network-alerts
// (ADR-20270101090000 §5): a session refused this many connections within
// SandboxRefusalAlertWindowSec publishes sandbox.connections_refused. 0 turns
// it off.
type SandboxNetworkAlerts struct {
	Refusals int `json:"refusals"`
}

// SandboxRefusalAlertReasons are the refusals that say a session tried
// something it may not reach. A connection limit or a budget says only that
// it was busy.
var SandboxRefusalAlertReasons = []string{"policy", "platform", "no_hostname", "request_rule"}
