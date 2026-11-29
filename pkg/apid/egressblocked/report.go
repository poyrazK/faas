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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Settings are the app egress settings a reason is inferred from.
type Settings struct {
	Slug      string
	Allowlist []netip.Prefix
	Ports     []int
	// ExtraPortsMax is how many extra ports the app's plan may open.
	ExtraPortsMax int
}

// Input is one report.
type Input struct {
	Settings     Settings
	Rows         []state.EgressFlowRecord
	Since, Until time.Time
	// RowLimit is the row cap the rows were read with; a full read marks
	// the report truncated.
	RowLimit int
	// Limit caps the destinations returned.
	Limit int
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

type key struct {
	ip    netip.Addr
	port  uint16
	proto string
}

// Build groups blocked rows by destination, most recently blocked first, and
// explains each.
func Build(in Input) api.AppBlockedEgressResponse {
	groups := map[key]*api.AppBlockedEgressDestination{}
	for _, r := range in.Rows {
		if !r.Blocked {
			continue
		}
		proto := r.Protocol
		if proto == "" {
			proto = "tcp"
		}
		k := key{r.RemoteIP, r.RemotePort, proto}
		g := groups[k]
		if g == nil {
			g = &api.AppBlockedEgressDestination{RemoteIP: r.RemoteIP.String(), RemotePort: int(r.RemotePort), Protocol: proto,
				FirstSeen: r.ObservedAt, LastSeen: r.ObservedAt}
			Explain(in.Settings, r.RemoteIP, proto, int(r.RemotePort), g)
			groups[k] = g
		}
		g.Attempts++
		if r.ObservedAt.Before(g.FirstSeen) {
			g.FirstSeen = r.ObservedAt
		}
		if r.ObservedAt.After(g.LastSeen) {
			g.LastSeen = r.ObservedAt
		}
	}
	out := api.AppBlockedEgressResponse{App: in.Settings.Slug, Since: in.Since, Until: in.Until,
		Destinations: make([]api.AppBlockedEgressDestination, 0, len(groups)),
		Truncated:    in.RowLimit > 0 && len(in.Rows) >= in.RowLimit}
	for _, g := range groups {
		out.Destinations = append(out.Destinations, *g)
	}
	sort.Slice(out.Destinations, func(i, j int) bool {
		a, b := out.Destinations[i], out.Destinations[j]
		if !a.LastSeen.Equal(b.LastSeen) {
			return a.LastSeen.After(b.LastSeen)
		}
		if a.RemoteIP != b.RemoteIP {
			return a.RemoteIP < b.RemoteIP
		}
		return a.RemotePort < b.RemotePort
	})
	if in.Limit > 0 && len(out.Destinations) > in.Limit {
		out.Destinations, out.Truncated = out.Destinations[:in.Limit], true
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
// checks follow the policy's order where it is known: address ranges, then
// protocol, closed ports, the allowlist (which refuses every other
// destination on any port), ports outside the app's set, and last the check
// that the app looked the address up through the platform resolver.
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
		if len(s.Ports) >= s.ExtraPortsMax {
			d.Fix = fmt.Sprintf("Your plan allows %d extra egress ports and the app uses %d. Free one or upgrade the plan.", s.ExtraPortsMax, len(s.Ports))
			if s.ExtraPortsMax == 0 {
				d.Fix = "Your plan does not include extra egress ports. Upgrade the plan, or reach the service over port 443."
			}
			break
		}
		d.Fix = "Open the port for this app."
		d.FixCommand = "gregale app " + app + " egress-ports add " + strconv.Itoa(port)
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
		if err != nil || window <= 0 || window > maxWindow {
			return w, api.ErrValidation(fmt.Sprintf("since must be a positive duration of at most %dd, such as 1h, 24h or 7d", api.AppBlockedEgressWindowMaxDays))
		}
	}
	w.Since = now.Add(-window)
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.AppBlockedEgressDestinationsMax {
			return w, api.ErrValidation(fmt.Sprintf("limit must be between 1 and %d", api.AppBlockedEgressDestinationsMax))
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
