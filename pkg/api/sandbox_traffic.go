package api

// A sandbox session's traffic log (ADR-20261228185458 §4): what it
// connected to, by minute, and each connection or lookup it was refused.

import (
	"net/netip"
	"slices"
	"time"
)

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
	// WouldRefuse: the rules the session only reports would have refused it.
	WouldRefuse bool `json:"would_refuse,omitempty"`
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

// SandboxEgressSuggestion is GET /v1/sandboxes/{id}/egress/suggestion: an
// allow list that covers what the session reached. The hosts are the names
// the session's own code gave, so it is a draft to read, never applied.
type SandboxEgressSuggestion struct {
	SandboxID string `json:"sandbox_id"`
	// Allow has at most SandboxEgressRulesMax rules.
	Allow []string `json:"allow"`
	// Widened: names were joined under their registrable domain to fit.
	// Incomplete: some destinations are still not covered.
	Widened    bool `json:"widened"`
	Incomplete bool `json:"incomplete"`
	// Destinations are what the session reached, busiest first.
	Destinations []SandboxDestination `json:"destinations"`
}

// SandboxDestination is a host and port a session reached, with its totals
// over the kept log.
type SandboxDestination struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Protocol    string `json:"protocol"`
	Connections int64  `json:"connections"`
	BytesUp     int64  `json:"bytes_up"`
	BytesDown   int64  `json:"bytes_down"`
	WouldRefuse bool   `json:"would_refuse,omitempty"`
}

// SandboxEgressWouldRefuse reports whether a policy refuses host, a name or
// an address, on port and protocol. A name reached on a port that a range
// rule opens counts as allowed, because its address is not known here, and
// so does an entry without a host.
func SandboxEgressWouldRefuse(allow, deny []string, host string, port int, protocol string) bool {
	if host == "" || port < 0 || port > 65535 {
		return false
	}
	p, udp := uint16(port), protocol == "udp"
	addr, err := netip.ParseAddr(host)
	isAddr := err == nil
	for _, s := range deny {
		if r, err := ParseSandboxEgressRule(s); err == nil && isAddr && r.Prefix.IsValid() && r.Prefix.Contains(addr) {
			return true
		}
	}
	if !isAddr {
		web, ports := SandboxEgressNamePorts(nil, deny, host)
		if !web {
			return true
		}
		if web, ports = SandboxEgressNamePorts(allow, nil, host); !udp && ((web && (p == 80 || p == 443)) || slices.Contains(ports, p)) {
			return false
		}
	}
	for _, s := range allow {
		r, err := ParseSandboxEgressRule(s)
		if err == nil && r.Prefix.IsValid() && r.UDP == udp && slices.Contains(r.Ports(), p) && (!isAddr || r.Prefix.Contains(addr)) {
			return false
		}
	}
	return true
}
