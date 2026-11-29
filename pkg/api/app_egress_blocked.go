package api

import "time"

// Reasons an app's outbound connection was blocked, as GET
// /v1/apps/{slug}/egress/blocked reports them. The platform records the
// destination, protocol and port of a blocked attempt, not the rule that
// dropped it; the reason is inferred from them and the app's current egress
// settings.
const (
	EgressBlockedReasonMetadata         = "metadata_address"
	EgressBlockedReasonInternal         = "internal_address"
	EgressBlockedReasonNonTCP           = "non_tcp"
	EgressBlockedReasonMailPort         = "mail_port"
	EgressBlockedReasonForbiddenPort    = "forbidden_port"
	EgressBlockedReasonPortNotOpen      = "port_not_open"
	EgressBlockedReasonOutsideAllowlist = "outside_allowlist"
	EgressBlockedReasonUnresolved       = "unresolved_address"
	EgressBlockedReasonOther            = "other"
)

// AppBlockedEgressResponse lists the destinations an app's instances tried
// to reach and the egress policy blocked, in [since, until), most recently
// blocked first.
type AppBlockedEgressResponse struct {
	App          string                        `json:"app"`
	Since        time.Time                     `json:"since"`
	Until        time.Time                     `json:"until"`
	Destinations []AppBlockedEgressDestination `json:"destinations"`
	// Truncated is true when the window held more blocked attempts than
	// one response summarises; narrow the window to see older ones.
	Truncated bool `json:"truncated"`
}

// AppBlockedEgressDestination is one blocked destination. Attempts counts
// logged attempts: repeats from one instance within 10 minutes are logged
// once.
type AppBlockedEgressDestination struct {
	RemoteIP   string    `json:"remote_ip"`
	RemotePort int       `json:"remote_port"`
	Protocol   string    `json:"protocol"`
	Attempts   int       `json:"attempts"`
	FirstSeen  time.Time `json:"first_seen"`
	LastSeen   time.Time `json:"last_seen"`
	Reason     string    `json:"reason"`
	Detail     string    `json:"detail"`
	Fix        string    `json:"fix"`
	FixCommand string    `json:"fix_command,omitempty"`
}
