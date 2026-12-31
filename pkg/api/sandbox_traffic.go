package api

// A sandbox session's traffic log (ADR-20261228185458 §4): what it
// connected to, by minute, and each connection or lookup it was refused.

import (
	"net/netip"
	"slices"
	"strings"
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
	// Addresses are up to SandboxTrafficAddressesMax of the named host's
	// addresses the session reached.
	Addresses []string `json:"addresses,omitempty"`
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
	At time.Time `json:"at"`
	// Host is empty when the connection named none, or none that is plain
	// text.
	Host string `json:"host"`
	// Port is 0, and Protocol empty, for a refused lookup.
	Port     int    `json:"port"`
	Protocol string `json:"protocol,omitempty"`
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
	// Addresses are up to SandboxDestinationAddressesMax of the named host's
	// addresses the session reached.
	Addresses   []string `json:"addresses,omitempty"`
	WouldRefuse bool     `json:"would_refuse,omitempty"`
}

// SandboxTrafficHost is host when a traffic log can keep it, else empty. Code
// in the sandbox chooses the names it sends, so one can hold any bytes.
func SandboxTrafficHost(host string) string {
	if len(host) > 253 || strings.ContainsFunc(host, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("-_.:*", r)
	}) {
		return ""
	}
	return host
}

// SandboxEgressWouldRefuse reports whether a policy refuses host, a name or
// an address, on port and protocol. addresses are those known behind a name.
// What the log cannot tell counts as allowed: an entry without a host, a name
// with no known address on a port that a range rule opens, and an address,
// which several names may share, on a TCP port that a domain rule opens.
func SandboxEgressWouldRefuse(allow, deny []string, host string, port int, protocol string, addresses []string) bool {
	if host == "" || port < 0 || port > 65535 {
		return false
	}
	p, udp := uint16(port), protocol == "udp"
	addr, err := netip.ParseAddr(host)
	isAddr := err == nil
	known := []netip.Addr{addr}
	if !isAddr {
		known = known[:0]
		for _, s := range addresses {
			if a, err := netip.ParseAddr(s); err == nil {
				known = append(known, a)
			}
		}
	}
	for _, r := range parsedEgressRules(deny) {
		if r.Prefix.IsValid() && slices.ContainsFunc(known, r.Prefix.Contains) {
			return true
		}
	}
	if !isAddr {
		if web, _ := SandboxEgressNamePorts(nil, deny, host); !web {
			return true
		}
		if web, ports := SandboxEgressNamePorts(allow, nil, host); !udp && ((web && (p == 80 || p == 443)) || slices.Contains(ports, p)) {
			return false
		}
	}
	var ranges []netip.Prefix
	for _, r := range parsedEgressRules(allow) {
		if r.UDP != udp || !slices.Contains(r.Ports(), p) {
			continue
		}
		if r.Prefix.IsValid() {
			ranges = append(ranges, r.Prefix)
		} else if isAddr {
			return false
		}
	}
	return len(ranges) == 0 || slices.ContainsFunc(known, func(a netip.Addr) bool {
		return !slices.ContainsFunc(ranges, func(r netip.Prefix) bool { return r.Contains(a) })
	})
}

func parsedEgressRules(rules []string) []SandboxEgressRule {
	out := make([]SandboxEgressRule, 0, len(rules))
	for _, s := range rules {
		if r, err := ParseSandboxEgressRule(s); err == nil {
			out = append(out, r)
		}
	}
	return out
}
