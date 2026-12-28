package api

// A sandbox session's traffic log (ADR-20261228185458 §4): what it
// connected to, by minute, and each connection or lookup it was refused.

import "time"

// Results of a SandboxTrafficEntry.
const (
	SandboxTrafficAllowed = "allowed"
	// SandboxTrafficFailed: allowed, but the destination was not reached.
	SandboxTrafficFailed = "failed"
	// SandboxTrafficRefused counts the refusals of a minute that are not
	// listed one by one, because the session has SandboxTrafficRefusalsMax.
	SandboxTrafficRefused = "refused"
)

// SandboxTrafficEntry is a session's connections of one minute to one host
// and port with one result. Host is empty for connections counted without a
// name: those to hosts past SandboxTrafficHostsPerMinute in the minute, and
// refusals that are not listed.
type SandboxTrafficEntry struct {
	Minute      time.Time `json:"minute"`
	Host        string    `json:"host"`
	Port        int       `json:"port"`
	Protocol    string    `json:"protocol"`
	Result      string    `json:"result"`
	Connections int64     `json:"connections"`
	// BytesUp is what the session sent, BytesDown what it received.
	BytesUp   int64 `json:"bytes_up"`
	BytesDown int64 `json:"bytes_down"`
}

// SandboxTraffic is a page of GET /v1/sandboxes/{id}/traffic, newest minute
// first.
type SandboxTraffic struct {
	SandboxID     string                `json:"sandbox_id"`
	RetentionDays int                   `json:"retention_days"`
	Traffic       []SandboxTrafficEntry `json:"traffic"`
	NextCursor    string                `json:"next_cursor,omitempty"`
}

// SandboxTrafficRefusal is one connection or lookup a session was refused.
type SandboxTrafficRefusal struct {
	At   time.Time `json:"at"`
	Host string    `json:"host"`
	// Port is 0 for a refused lookup.
	Port int `json:"port"`
	// Reason is policy, budget, platform, no_hostname, connection_limit or
	// request_rule.
	Reason string `json:"reason"`
}

// SandboxTrafficRefusals is a page of GET
// /v1/sandboxes/{id}/traffic/refusals, newest first.
type SandboxTrafficRefusals struct {
	SandboxID     string                  `json:"sandbox_id"`
	RetentionDays int                     `json:"retention_days"`
	Refusals      []SandboxTrafficRefusal `json:"refusals"`
	NextCursor    string                  `json:"next_cursor,omitempty"`
}
