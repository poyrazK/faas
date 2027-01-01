package api

// The history of sandbox sessions' private calls (ADR-20270101075000): with
// apps, other sessions and connectors, by minute, and each one refused.

import "time"

// Directions of a private call, as its reader sees it: out is a call the
// session or app made, in is one made to it.
const (
	SandboxPrivateOut = "out"
	SandboxPrivateIn  = "in"
)

// What a session's private call was with.
const (
	SandboxPrivateKindApp       = "app"
	SandboxPrivateKindSandbox   = "sandbox"
	SandboxPrivateKindConnector = "connector"
)

// Reasons a private call was refused.
const (
	// SandboxPrivateNotGranted: the session was not given access to the name.
	SandboxPrivateNotGranted = "not_granted"
	// SandboxPrivateAppRefuses: the app does not accept calls from sandboxes
	// in the environment.
	SandboxPrivateAppRefuses = "app_refuses"
	// SandboxPrivateNotRunning: the called session is paused or has ended.
	SandboxPrivateNotRunning = "not_running"
	// SandboxPrivateNotConnected: no connector serving the service is
	// connected.
	SandboxPrivateNotConnected = "not_connected"
	// SandboxPrivatePort: the port is not open to private calls.
	SandboxPrivatePort = "port"
	// SandboxPrivateRateLimit: too many requests a second.
	SandboxPrivateRateLimit = "rate_limit"
	// SandboxPrivateConnectionLimit: too many open connections.
	SandboxPrivateConnectionLimit = "connection_limit"
	// SandboxPrivateUnavailable: the target cannot take calls now, or access
	// could not be checked.
	SandboxPrivateUnavailable = "unavailable"
)

// SandboxPrivateCallTotals are what the calls of one minute, peer, port and
// result add up to.
type SandboxPrivateCallTotals struct {
	// Result is allowed, failed for a connection that did not reach its
	// target, or refused for refusals that are not listed one by one.
	Result string `json:"result"`
	// Calls counts HTTP requests to an app, and connections otherwise, in the
	// minute they began. It is 0 in a minute that only carried bytes of an
	// earlier one.
	Calls int64 `json:"calls"`
	// The responses are those of HTTP requests, by status.
	Responses2xx int64 `json:"responses_2xx"`
	Responses3xx int64 `json:"responses_3xx"`
	Responses4xx int64 `json:"responses_4xx"`
	Responses5xx int64 `json:"responses_5xx"`
	// BytesUp is what the reader's side sent, BytesDown what it received.
	BytesUp   int64 `json:"bytes_up"`
	BytesDown int64 `json:"bytes_down"`
}

// SandboxPrivatePeer is the other side of a session's private call.
type SandboxPrivatePeer struct {
	Direction string `json:"direction"`
	Kind      string `json:"kind"`
	// Peer is an app's slug, a session's name in its group, or
	// service.connector. It is empty for a session that is no
	// longer in the group, and for refusals of names the session was not
	// given that are counted together.
	Peer string `json:"peer"`
	// PeerID is the app's or the other session's id, when it has one.
	PeerID string `json:"peer_id,omitempty"`
	// Environment is the app's.
	Environment string `json:"environment,omitempty"`
	// Port is the one called. It is 0 for calls counted without it.
	Port int `json:"port"`
}

// SandboxPrivateCall is a session's private calls of one minute with one peer,
// port and result.
type SandboxPrivateCall struct {
	Minute time.Time `json:"minute"`
	SandboxPrivatePeer
	SandboxPrivateCallTotals
}

// SandboxPrivateCalls is a page of GET /v1/sandboxes/{id}/private-calls,
// newest minute first.
type SandboxPrivateCalls struct {
	SandboxID     string               `json:"sandbox_id"`
	RetentionDays int                  `json:"retention_days"`
	Calls         []SandboxPrivateCall `json:"calls"`
	NextCursor    string               `json:"next_cursor,omitempty"`
}

// SandboxPrivateRefusal is a private call that was refused. Attempts counts
// equal ones within a few seconds of At.
type SandboxPrivateRefusal struct {
	At time.Time `json:"at"`
	SandboxPrivatePeer
	Reason   string `json:"reason"`
	Attempts int64  `json:"attempts"`
}

// SandboxPrivateRefusals is a page of GET
// /v1/sandboxes/{id}/private-calls/refusals, newest first.
type SandboxPrivateRefusals struct {
	SandboxID     string                  `json:"sandbox_id"`
	RetentionDays int                     `json:"retention_days"`
	Refusals      []SandboxPrivateRefusal `json:"refusals"`
	NextCursor    string                  `json:"next_cursor,omitempty"`
}

// AppSandboxPeer is the session and the app's environment of a call between an
// app and a session. An app's call is out, a session's is in.
type AppSandboxPeer struct {
	Direction   string `json:"direction"`
	SandboxID   string `json:"sandbox_id"`
	Environment string `json:"environment"`
	Port        int    `json:"port"`
}

// AppSandboxCall is the calls of one minute between an app and one session.
type AppSandboxCall struct {
	Minute time.Time `json:"minute"`
	AppSandboxPeer
	SandboxPrivateCallTotals
}

// AppSandboxCalls is a page of GET /v1/apps/{slug}/sandbox-calls, newest
// minute first. Each session's history is kept as long as its own plan says.
type AppSandboxCalls struct {
	App        string           `json:"app"`
	Calls      []AppSandboxCall `json:"calls"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

// AppSandboxRefusal is a refused call between an app and a session.
type AppSandboxRefusal struct {
	At time.Time `json:"at"`
	AppSandboxPeer
	Reason   string `json:"reason"`
	Attempts int64  `json:"attempts"`
}

// AppSandboxRefusals is a page of GET /v1/apps/{slug}/sandbox-calls/refusals,
// newest first.
type AppSandboxRefusals struct {
	App        string              `json:"app"`
	Refusals   []AppSandboxRefusal `json:"refusals"`
	NextCursor string              `json:"next_cursor,omitempty"`
}
