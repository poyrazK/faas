package api

// Port and address-range rules in a web-mode session's egress policy
// (ADR-20261211105334 §1). A rule is still a string in network.allow and
// network.deny; these helpers parse it.

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// SandboxEgressRule is one parsed rule of a web-mode egress policy: a
// domain rule (Domain set) or an address range (Prefix valid). Port is one
// TCP port; zero means the web ports, 80 and 443. UDP makes it one UDP port
// of one address instead (ADR-20261226104500).
type SandboxEgressRule struct {
	Domain string
	Prefix netip.Prefix
	Port   uint16
	UDP    bool
}

// sandboxEgressUDPSuffix ends a UDP rule: 203.0.113.7:3478/udp.
const sandboxEgressUDPSuffix = "/udp"

// sandboxEgressWebPorts are the ports a rule without a port opens.
var sandboxEgressWebPorts = []uint16{80, 443}

// Extended reports whether the rule needs ADR-20261211105334: it names a
// port or an address range.
func (r SandboxEgressRule) Extended() bool { return r.Port != 0 || r.Prefix.IsValid() }

// Ports returns the ports the rule opens.
func (r SandboxEgressRule) Ports() []uint16 {
	if r.Port != 0 {
		return []uint16{r.Port}
	}
	return sandboxEgressWebPorts
}

// String returns the rule's canonical form, the one apid stores.
func (r SandboxEgressRule) String() string {
	host := r.Domain
	if r.Prefix.IsValid() {
		host = r.Prefix.String()
		if r.Port != 0 && r.Prefix.Addr().Is6() {
			host = "[" + host + "]"
		}
	}
	if r.Port == 0 {
		return host
	}
	s := host + ":" + strconv.Itoa(int(r.Port))
	if r.UDP {
		s += sandboxEgressUDPSuffix
	}
	return s
}

// ParseSandboxEgressRule parses a rule in any form ADR-20261211105334 §1
// takes and returns it with a canonical String: a bare address becomes a
// /32 or /128, an IPv6 range is lowercase and compressed. It checks the
// syntax, the port and the minimum prefix length; whether a range is public
// is the caller's check against the platform's deny set.
func ParseSandboxEgressRule(s string) (SandboxEgressRule, error) {
	s, udp := strings.CutSuffix(s, sandboxEgressUDPSuffix)
	host, port, err := splitSandboxEgressRule(s)
	if err != nil {
		return SandboxEgressRule{}, err
	}
	r := SandboxEgressRule{Port: port, UDP: udp}
	if p, ok := parseSandboxEgressRange(host); ok {
		if p != p.Masked() {
			return r, fmt.Errorf("%q has bits set below its prefix length; write %s", host, p.Masked())
		}
		minBits := SandboxEgressRangeMinPrefixV4
		if p.Addr().Is6() {
			minBits = SandboxEgressRangeMinPrefixV6
		}
		if p.Bits() < minBits {
			return r, fmt.Errorf("%q is wider than /%d, the widest range a rule may name", host, minBits)
		}
		if udp && (port == 0 || !p.IsSingleIP()) {
			return r, errSandboxEgressUDPRule
		}
		r.Prefix = p
		return r, nil
	}
	if strings.ContainsAny(host, "[]/") || !ValidSandboxEgressRule(host) {
		return r, errors.New("must be a lowercase public domain name such as example.com, or a public address range such as 203.0.113.0/24")
	}
	if udp {
		return r, errSandboxEgressUDPRule
	}
	r.Domain = host
	return r, nil
}

var errSandboxEgressUDPRule = errors.New("opens UDP, which takes one public address and one port, such as 203.0.113.7:3478/udp; " +
	"names and ranges open TCP only")

// splitSandboxEgressRule splits off an optional ":port". An IPv6 address or
// range with a port is bracketed.
func splitSandboxEgressRule(s string) (string, uint16, error) {
	if s == "" || strings.TrimSpace(s) != s {
		return "", 0, errors.New("must not be empty or padded with spaces")
	}
	host, portText := s, ""
	if strings.HasPrefix(s, "[") {
		end := strings.Index(s, "]")
		if end < 0 || end+1 == len(s) || s[end+1] != ':' {
			return "", 0, errors.New("a bracketed IPv6 address or range must be followed by :port")
		}
		host, portText = s[1:end], s[end+2:]
		if !strings.Contains(host, ":") {
			return "", 0, errors.New("only IPv6 addresses take brackets")
		}
	} else if strings.Count(s, ":") == 1 {
		host, portText, _ = strings.Cut(s, ":")
	}
	if portText == "" && host != s {
		return "", 0, errors.New("the port after ':' is missing")
	}
	if portText == "" {
		return host, 0, nil
	}
	n, err := strconv.Atoi(portText)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != portText {
		return "", 0, fmt.Errorf("port %q must be a number from 1 to 65535", portText)
	}
	if reason, forbidden := SandboxEgressForbiddenPort(n); forbidden {
		return "", 0, fmt.Errorf("port %d cannot be opened: %s", n, reason)
	}
	return host, uint16(n), nil
}

// SandboxEgressForbiddenPort reports whether a sandbox rule may never name
// port (ADR-20261211105334 §1). Unlike an app's extra ports (ADR-361), a
// rule names its own hosts, so SSH and the rest stay open; mail stays
// blocked on every plan, and DNS is pinned to the bridge resolver, so a
// rule for it could never be used.
func SandboxEgressForbiddenPort(port int) (reason string, forbidden bool) {
	reason, forbidden = TenantEgressForbiddenPort(port)
	if !forbidden || (reason != "SMTP" && port != 53 && port != 853) {
		return "", false
	}
	return reason, true
}

// parseSandboxEgressRange parses an address (a /32 or /128) or a range.
func parseSandboxEgressRange(host string) (netip.Prefix, bool) {
	if strings.Contains(host, "/") {
		p, err := netip.ParsePrefix(host)
		if err != nil || p.Addr().Zone() != "" || p.Addr().Is4In6() {
			return netip.Prefix{}, false
		}
		return p, true
	}
	a, err := netip.ParseAddr(host)
	if err != nil || a.Zone() != "" || a.Is4In6() {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a, a.BitLen()), true
}

// SandboxEgressRulesExtended reports whether any rule needs
// ADR-20261211105334; unparseable rules count as extended.
func SandboxEgressRulesExtended(rules []string) bool {
	for _, s := range rules {
		if r, err := ParseSandboxEgressRule(s); err != nil || r.Extended() {
			return true
		}
	}
	return false
}

// SandboxEgressUDPRules counts the rules that open UDP.
func SandboxEgressUDPRules(rules []string) int {
	n := 0
	for _, s := range rules {
		if r, err := ParseSandboxEgressRule(s); err == nil && r.UDP {
			n++
		}
	}
	return n
}

// SandboxEgressNamePorts returns the ports a policy opens to name, which
// the bridge resolver answered (ADR-20261211105334 §3): web says a domain
// rule without a port matched (or the allow list is empty), ports lists the
// ports of matching domain rules with a port. A deny rule that matches the
// name closes it on every port.
func SandboxEgressNamePorts(allow, deny []string, name string) (web bool, ports []uint16) {
	for _, s := range deny {
		if r, err := ParseSandboxEgressRule(s); err == nil && r.Domain != "" && SandboxEgressRuleMatches(r.Domain, name) {
			return false, nil
		}
	}
	if len(allow) == 0 {
		return true, nil
	}
	for _, s := range allow {
		r, err := ParseSandboxEgressRule(s)
		if err != nil || r.Domain == "" || !SandboxEgressRuleMatches(r.Domain, name) {
			continue
		}
		if r.Port == 0 {
			web = true
		} else if !containsPort(ports, r.Port) {
			ports = append(ports, r.Port)
		}
	}
	return web, ports
}

func containsPort(ports []uint16, p uint16) bool {
	for _, q := range ports {
		if q == p {
			return true
		}
	}
	return false
}

// sandboxEgressRuleCoveredBy reports whether rule falls under account rule
// a (ADR-20261211105334 §2): the same port, and a's name or range covers
// rule's.
func sandboxEgressRuleCoveredBy(rule, a SandboxEgressRule) bool {
	if rule.Port != a.Port || rule.UDP != a.UDP {
		return false
	}
	if rule.Domain != "" {
		return a.Domain != "" && SandboxEgressRuleMatches(a.Domain, rule.Domain)
	}
	return a.Prefix.IsValid() && a.Prefix.Addr().Is4() == rule.Prefix.Addr().Is4() &&
		a.Prefix.Bits() <= rule.Prefix.Bits() && a.Prefix.Contains(rule.Prefix.Addr())
}

// SandboxEgressRuleDenied reports whether a deny rule closes all of allow
// rule s: a deny name matches its name, or a deny range holds its range.
// Deny rules take no port, so they close every port.
func SandboxEgressRuleDenied(s string, deny []string) bool {
	r, err := ParseSandboxEgressRule(s)
	if err != nil {
		return false
	}
	r.Port, r.UDP = 0, false
	for _, d := range deny {
		if dr, err := ParseSandboxEgressRule(d); err == nil && sandboxEgressRuleCoveredBy(r, dr) {
			return true
		}
	}
	return false
}

// sandboxSpecialRangesV4 are IPv4 ranges outside TenantEgressDenyCIDRs that
// are still not public unicast: "this network", loopback, the IETF protocol
// block, benchmarking, and multicast with the reserved and broadcast space.
var sandboxSpecialRangesV4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("224.0.0.0/3"),
}

// sandboxGlobalUnicastV6 holds every IPv6 address a rule may name.
var sandboxGlobalUnicastV6 = netip.MustParsePrefix("2000::/3")

// SandboxEgressRangeRefusal says why a sandbox rule may not name range p
// (ADR-20261211105334 §1), or returns "" when p lies wholly in public
// unicast space and overlaps none of TenantEgressDenyCIDRs. vmmd checks the
// node's own deny set again (netns.SandboxEgressRangeRefusal).
func SandboxEgressRangeRefusal(p netip.Prefix) string {
	if !p.IsValid() || p != p.Masked() {
		return "it is not a valid range"
	}
	if p.Addr().Is6() && (sandboxGlobalUnicastV6.Bits() > p.Bits() || !sandboxGlobalUnicastV6.Contains(p.Addr())) {
		return "it is outside global unicast IPv6 space (2000::/3)"
	}
	if p.Addr().Is4() {
		for _, s := range sandboxSpecialRangesV4 {
			if p.Overlaps(s) {
				return fmt.Sprintf("it overlaps %s, which is not public unicast space", s)
			}
		}
	}
	for _, c := range TenantEgressDenyCIDRs {
		d := netip.MustParsePrefix(c)
		if d.Addr().Is4() == p.Addr().Is4() && p.Overlaps(d) {
			return fmt.Sprintf("it overlaps %s, which sandboxes never reach", d)
		}
	}
	return ""
}
