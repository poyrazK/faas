// Package egressblocked builds an app's own view of the outbound connections
// the egress policy blocked: each destination its instances tried, how often,
// and why it was blocked with the setting that would allow it, when one
// exists. It reads blocked rows of the egress flow log (ADR-371 addendum
// 2026-11-28); the rows keep the destination, protocol and port but not the
// rule that dropped the attempt, so the reason is inferred from those and the
// app's current egress settings.
package egressblocked

import (
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Settings are the app egress settings a reason is inferred from.
type Settings struct {
	Slug      string
	Allowlist []netip.Prefix
	Ports     []int
	// ExtraPortsMax is how many extra ports the app's plan may open, and
	// UpgradeRaisesPorts whether a higher plan allows more.
	ExtraPortsMax      int
	UpgradeRaisesPorts bool
}

// Group is one blocked destination as the store summarises it.
type Group struct {
	IP                  netip.Addr
	Port                int
	Protocol            string
	Attempts            int
	FirstSeen, LastSeen time.Time
}

// Input is one report.
type Input struct {
	Settings     Settings
	Groups       []Group
	Since, Until time.Time
	// Total is the number of blocked destinations in the window before
	// the limit; more than len(Groups) marks the report truncated.
	Total int
}

var (
	metadataPrefixes = []netip.Prefix{netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("fd00:ec2::254/128")}
	denyPrefixes     = mustPrefixes(api.TenantEgressDenyCIDRs)
)

func mustPrefixes(cidrs []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}

// Build explains each blocked destination, keeping the store's order (most
// recently blocked first).
func Build(in Input) api.AppBlockedEgressResponse {
	out := api.AppBlockedEgressResponse{App: in.Settings.Slug, Since: in.Since, Until: in.Until,
		Destinations: make([]api.AppBlockedEgressDestination, 0, len(in.Groups)),
		Total:        max(in.Total, len(in.Groups)),
		Truncated:    in.Total > len(in.Groups)}
	for _, g := range in.Groups {
		proto := g.Protocol
		if proto == "" {
			proto = "tcp"
		}
		d := api.AppBlockedEgressDestination{RemoteIP: g.IP.String(), RemotePort: g.Port, Protocol: proto,
			Attempts: g.Attempts, FirstSeen: g.FirstSeen, LastSeen: g.LastSeen}
		Explain(in.Settings, g.IP, proto, g.Port, &d)
		out.Destinations = append(out.Destinations, d)
	}
	return out
}

func inAny(prefixes []netip.Prefix, ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Explain sets the reason, detail and fix for one blocked destination. The
// policy drops, in order: internal ranges, non-TCP, then accepts allowlisted
// destinations, then drops addresses the app never resolved, mail ports, ports
// outside the app's set and, with an allowlist, everything else. The resolver
// set is not logged, so a non-allowlisted attempt on a closed port may have
// been dropped by either check; that fix names both. Reasons are ordered by
// which fix is needed first, not by which rule fired.
func Explain(s Settings, ip netip.Addr, proto string, port int, d *api.AppBlockedEgressDestination) {
	app := s.Slug
	allowlisted := inAny(s.Allowlist, ip)
	host := hostPrefix(ip)
	switch {
	case inAny(metadataPrefixes, ip):
		d.Reason = api.EgressBlockedReasonMetadata
		d.Detail = "Link-local and cloud metadata addresses are never reachable from an app."
		d.Fix = "Read configuration from environment variables or secrets instead of a metadata service."
	case inAny(denyPrefixes, ip):
		d.Reason = api.EgressBlockedReasonInternal
		d.Detail = "Private, carrier-grade NAT and other internal address ranges are blocked."
		d.Fix = "Use the destination's public address or hostname. A private network is reachable only through a private network attachment."
	case proto != "tcp":
		d.Reason = api.EgressBlockedReasonNonTCP
		d.Detail = "Only TCP connections may leave an app; " + protoName(proto) + " is blocked. DNS goes through the platform resolver automatically."
		d.Fix = "Use a TCP endpoint for this service. HTTP/3 (QUIC, UDP 443) clients fall back to HTTP/2 over TCP."
		if proto == "udp" && port == 53 {
			d.Fix = "Use the resolver from /etc/resolv.conf instead of a hard-coded DNS server."
		}
	case port == 25:
		d.Reason = api.EgressBlockedReasonMailPort
		d.Detail = "Port 25 (SMTP) is closed on every plan."
		d.Fix = "Send mail through your provider's submission port 465 or 587 and allowlist the provider, or use its HTTP API." + allowlistNote(s)
		d.FixCommand = "gregale app " + app + " egress-allowlist add <provider-cidr>"
	case (port == 465 || port == 587) && !allowlisted:
		d.Reason = api.EgressBlockedReasonMailPort
		d.Detail = "Mail submission port " + strconv.Itoa(port) + " is open only to destinations in the app's egress allowlist."
		d.Fix = "Allowlist your mail provider's addresses, or use its HTTP API over port 443." + allowlistNote(s)
		d.FixCommand = "gregale app " + app + " egress-allowlist add " + host
	case forbidden(port) && port != 465 && port != 587:
		reason, _ := api.TenantEgressForbiddenPort(port)
		d.Reason = api.EgressBlockedReasonForbiddenPort
		d.Detail = fmt.Sprintf("Port %d (%s) is closed on every plan and cannot be opened.", port, reason)
		d.Fix = "Reach this service over HTTPS or another port the provider offers."
	case len(s.Allowlist) > 0 && !allowlisted:
		d.Reason = api.EgressBlockedReasonOutsideAllowlist
		d.Detail = "The app has an egress allowlist and this address is not in it."
		d.Fix = "Add the destination to the allowlist; allowlisted addresses are reachable on any open TCP port."
		d.FixCommand = "gregale app " + app + " egress-allowlist add " + host
	case !allowlisted && !slices.Contains(openPorts(s), port):
		d.Reason = api.EgressBlockedReasonPortNotOpen
		d.Detail = "Apps may connect to ports 80 and 443 and to the extra ports they open; port " + strconv.Itoa(port) + " is not open."
		switch {
		case len(s.Ports) < s.ExtraPortsMax:
			d.Fix = "Open the port for this app."
			d.FixCommand = "gregale app " + app + " egress-ports add " + strconv.Itoa(port)
		case s.ExtraPortsMax == 0 && s.UpgradeRaisesPorts:
			d.Fix = "Your plan does not include extra egress ports. Upgrade the plan, or reach the service over port 443."
		case s.UpgradeRaisesPorts:
			d.Fix = fmt.Sprintf("Your plan allows %d extra egress ports and the app uses %d. Free one or upgrade the plan.", s.ExtraPortsMax, len(s.Ports))
		default:
			d.Fix = fmt.Sprintf("The app uses all %d extra egress ports its plan allows. Free one, or reach the service over port 443.", s.ExtraPortsMax)
		}
		// The resolver check runs before the port policy, so an address the
		// app never looked up was refused there whatever the port; opening
		// the port alone would not let it through.
		d.Fix += " The app must also connect by hostname: an address it never looked up through the platform resolver is refused on every port."
	case !allowlisted:
		d.Reason = api.EgressBlockedReasonUnresolved
		d.Detail = "Apps may connect only to addresses they looked up through the platform resolver; this address was never resolved, or its lookup expired."
		d.Fix = "Connect by hostname instead of a hard-coded IP address, or allowlist the address." + allowlistNote(s)
		d.FixCommand = "gregale app " + app + " egress-allowlist add " + host
	default:
		d.Reason = api.EgressBlockedReasonOther
		d.Detail = "The destination is allowed by the app's current settings; it was blocked under earlier settings or by a short-lived rule."
		d.Fix = "Retry the connection. If it is still blocked, contact support with this destination."
	}
}

// allowlistNote warns, for an app without an allowlist, that its first entry
// refuses every destination not on it.
func allowlistNote(s Settings) string {
	if len(s.Allowlist) > 0 {
		return ""
	}
	return " An allowlist also refuses every destination not on it, hostnames included, so list everything the app calls."
}

func hostPrefix(ip netip.Addr) string {
	ip = ip.Unmap()
	return netip.PrefixFrom(ip, ip.BitLen()).String()
}

func forbidden(port int) bool {
	_, ok := api.TenantEgressForbiddenPort(port)
	return ok
}

func openPorts(s Settings) []int {
	out := slices.Clone(s.Ports)
	for _, p := range api.TenantEgressBasePorts() {
		out = append(out, int(p))
	}
	return out
}

// Window is a parsed request window and destination limit.
type Window struct {
	Since, Until time.Time
	Limit        int
}

// ParseQuery reads since (a duration such as 90m, 24h or 7d, default 24h,
// at most api.AppBlockedEgressWindowMaxDays) and limit.
func ParseQuery(q url.Values, now time.Time) (Window, *api.Problem) {
	w := Window{Until: now, Limit: api.AppBlockedEgressDestinationsDefault}
	maxWindow := time.Duration(api.AppBlockedEgressWindowMaxDays) * 24 * time.Hour
	window := 24 * time.Hour
	if raw := strings.TrimSpace(q.Get("since")); raw != "" {
		var err error
		if days, ok := strings.CutSuffix(raw, "d"); ok {
			var n int
			n, err = strconv.Atoi(days)
			window = time.Duration(n) * 24 * time.Hour
		} else {
			window, err = time.ParseDuration(raw)
		}
		if err != nil || window <= 0 {
			return w, api.ErrValidation("since must be a positive duration such as 1h, 24h or 7d")
		}
		if window > maxWindow {
			return w, api.ErrAppBlockedEgressWindow(int64((window + time.Hour - 1) / time.Hour))
		}
	}
	w.Since = now.Add(-window)
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return w, api.ErrValidation(fmt.Sprintf("limit must be a whole number between 1 and %d", api.AppBlockedEgressDestinationsMax))
		}
		if n > api.AppBlockedEgressDestinationsMax {
			return w, api.ErrAppBlockedEgressLimit(int64(n))
		}
		w.Limit = n
	}
	return w, nil
}

func protoName(proto string) string {
	switch proto {
	case "udp":
		return "UDP"
	case "":
		return "this protocol"
	}
	return proto
}
