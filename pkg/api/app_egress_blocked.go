package api

import (
	"fmt"
	"time"
)

// ErrAppBlockedEgressWindow is returned when since asks for more history
// than the blocked-connection view keeps; limit and observed are hours.
func ErrAppBlockedEgressWindow(observedHours int64) *Problem {
	return ErrValidation(fmt.Sprintf("since may look back at most %dd (%d hours); got %d hours.",
		AppBlockedEgressWindowMaxDays, AppBlockedEgressWindowMaxDays*24, observedHours)).
		WithLimit(AppBlockedEgressWindowMaxDays*24, observedHours).
		WithDocs(docsBase + "/networking#see-what-was-blocked")
}

// ErrAppBlockedEgressLimit is returned when limit exceeds the most
// destinations one response returns.
func ErrAppBlockedEgressLimit(observed int64) *Problem {
	return ErrValidation(fmt.Sprintf("limit must be between 1 and %d; got %d.", AppBlockedEgressDestinationsMax, observed)).
		WithLimit(AppBlockedEgressDestinationsMax, observed).
		WithDocs(docsBase + "/networking#see-what-was-blocked")
}

// EgressExtraPortsUpgradeHelps reports whether some plan allows more extra
// egress ports than p, so "upgrade the plan" is advice that can be followed.
func (p Plan) EgressExtraPortsUpgradeHelps() bool {
	for _, other := range []Plan{PlanFree, PlanHobby, PlanPro, PlanScale} {
		if other.EgressExtraPortsMax() > p.EgressExtraPortsMax() {
			return true
		}
	}
	return false
}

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
	// Total is the number of blocked destinations in the window;
	// Truncated is true when it is more than Destinations holds (raise
	// limit to see the rest).
	Total     int  `json:"total"`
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
