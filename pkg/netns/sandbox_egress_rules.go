package netns

// Port and address-range rules of a web-mode sandbox session
// (ADR-20261211105334 §3): three sets per family in the VM's forward chain.
//
//   - egress_rule_deny (addr, interval): new flows to a denied range drop on
//     every port.
//   - egress_rule_ranges (addr . port, interval): the session's allowed
//     ranges, each with its port, or 80 and 443.
//   - egress_rule_pairs (addr . port, timeout): addresses the bridge
//     resolver answered for a domain rule with a port, each with that port,
//     added and refreshed like egress_resolved.
//
// Both accepts run after the lateral-movement deny, the limits and the
// non-TCP drop, and before the DNS gate.

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

const (
	EgressRuleDenySet   = "egress_rule_deny"
	EgressRuleRangesSet = "egress_rule_ranges"
	EgressRulePairsSet  = "egress_rule_pairs"
	// EgressRuleDenyCounter counts new flows a session's deny range drops.
	EgressRuleDenyCounter = "egress_rule_deny_drop"
)

// sandboxSpecialRangesV4 are IPv4 ranges outside the platform deny set that
// are still not public unicast: "this network", loopback, the IETF and
// documentation-free special blocks a host cannot reach, multicast and the
// reserved and broadcast space.
var sandboxSpecialRangesV4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("224.0.0.0/3"),
}

// globalUnicastV6 holds every IPv6 address a rule may name.
var globalUnicastV6 = netip.MustParsePrefix("2000::/3")

// SandboxEgressRangeRefusal says why a sandbox rule may not name range p
// (ADR-20261211105334 §1), or returns "" when p lies wholly in public
// unicast space and overlaps no entry of deny.
func SandboxEgressRangeRefusal(p netip.Prefix, deny DenySet) string {
	if !p.IsValid() || p != p.Masked() {
		return "it is not a valid range"
	}
	if p.Addr().Is6() && !(globalUnicastV6.Bits() <= p.Bits() && globalUnicastV6.Contains(p.Addr())) {
		return "it is outside global unicast IPv6 space (2000::/3)"
	}
	if p.Addr().Is4() {
		for _, s := range sandboxSpecialRangesV4 {
			if p.Overlaps(s) {
				return fmt.Sprintf("it overlaps %s, which is not public unicast space", s)
			}
		}
	}
	if len(deny.Entries) == 0 {
		deny = NewDefaultDenySet()
	}
	for _, e := range deny.Entries {
		if e.Prefix.Addr().Is4() == p.Addr().Is4() && p.Overlaps(e.Prefix) {
			return fmt.Sprintf("it overlaps %s (%s), which sandboxes never reach", e.Prefix, e.Comment)
		}
	}
	return ""
}

// SandboxEgressRuleRange is one allowed range with its port, as vmmd renders
// it into egress_rule_ranges.
type SandboxEgressRuleRange struct {
	Prefix netip.Prefix
	Port   uint16
}

// sandboxRuleSetsCommands declares the three sets for family, empty. They
// exist on every sandbox VM in web mode, so a live update can fill them.
func (c Config) sandboxRuleSetsCommands(nft func(...string) []string, family string) [][]string {
	if !c.SandboxWeb {
		return nil
	}
	addrType := "ipv4_addr"
	if family == "ip6" {
		addrType = "ipv6_addr"
	}
	cmds := [][]string{
		nft("add", "counter", family, "faas", EgressRuleDenyCounter, "{}"),
		nft("add", "set", family, "faas", EgressRuleDenySet, "{", "type", addrType, ";", "flags", "interval", ";", "}"),
		nft("add", "set", family, "faas", EgressRuleRangesSet, "{", "type", addrType, ".", "inet_service", ";", "flags", "interval", ";", "}"),
		nft("add", "set", family, "faas", EgressRulePairsSet, "{", "type", addrType, ".", "inet_service", ";", "flags", "timeout", ";",
			"size", strconv.Itoa(egressRulePairsSetSize), ";", "}"),
	}
	if d := ruleDenyElements(c.SandboxRuleDeny, family); len(d) > 0 {
		cmds = append(cmds, nft("add", "element", family, "faas", EgressRuleDenySet, "{", strings.Join(d, ", "), "}"))
	}
	if a := ruleRangeElements(c.SandboxRuleRanges, family); len(a) > 0 {
		cmds = append(cmds, nft("add", "element", family, "faas", EgressRuleRangesSet, "{", strings.Join(a, ", "), "}"))
	}
	return cmds
}

// egressRulePairsSetSize bounds a session's resolved port pairs per family:
// the resolved addresses times a few ports each.
const egressRulePairsSetSize = 4096

// ruleDenyElements and ruleRangeElements render one family's elements. An
// interval set refuses overlapping elements, and two CIDR ranges either nest
// or are disjoint, so a range inside another (on the same port) is dropped.
func ruleDenyElements(deny []netip.Prefix, family string) []string {
	ranges := make([]SandboxEgressRuleRange, 0, len(deny))
	for _, p := range deny {
		ranges = append(ranges, SandboxEgressRuleRange{Prefix: p})
	}
	var out []string
	for _, r := range outermostRanges(ranges, family) {
		out = append(out, r.Prefix.String())
	}
	return out
}

func ruleRangeElements(ranges []SandboxEgressRuleRange, family string) []string {
	var out []string
	for _, r := range outermostRanges(ranges, family) {
		if r.Port != 0 {
			out = append(out, r.Prefix.String()+" . "+strconv.Itoa(int(r.Port)))
		}
	}
	return out
}

// outermostRanges keeps family's valid ranges that no other range with the
// same port holds, without duplicates, in a stable order.
func outermostRanges(ranges []SandboxEgressRuleRange, family string) []SandboxEgressRuleRange {
	var in []SandboxEgressRuleRange
	for _, r := range ranges {
		if r.Prefix.IsValid() && r.Prefix.Addr().Is4() == (family == "ip") {
			in = append(in, SandboxEgressRuleRange{Prefix: r.Prefix.Masked(), Port: r.Port})
		}
	}
	var out []SandboxEgressRuleRange
	for i, r := range in {
		inside := false
		for j, o := range in {
			if i == j || o.Port != r.Port || !o.Prefix.Contains(r.Prefix.Addr()) || o.Prefix.Bits() > r.Prefix.Bits() {
				continue
			}
			// o holds r; of two equal ranges keep the first.
			if o.Prefix.Bits() < r.Prefix.Bits() || j < i {
				inside = true
				break
			}
		}
		if !inside {
			out = append(out, r)
		}
	}
	return out
}

// sandboxRuleChainRules drops new flows to a denied range and accepts new
// flows to an allowed range or a resolved pair on their port. NftCommands
// places them after the non-TCP drop and the flow record and before the DNS
// gate.
func (c Config) sandboxRuleChainRules(nft func(...string) []string, family string) [][]string {
	if !c.SandboxWeb {
		return nil
	}
	return [][]string{
		nft("add", "rule", family, "faas", "forward", "iifname", c.Tap, "ct", "state", "new",
			family, "daddr", "@"+EgressRuleDenySet, "counter", "name", EgressRuleDenyCounter, "goto", EgressDropChain),
		nft("add", "rule", family, "faas", "forward", "iifname", c.Tap, "ct", "state", "new",
			family, "daddr", ".", "tcp", "dport", "@"+EgressRuleRangesSet, "accept"),
		nft("add", "rule", family, "faas", "forward", "iifname", c.Tap, "ct", "state", "new",
			family, "daddr", ".", "tcp", "dport", "@"+EgressRulePairsSet, "accept"),
	}
}

// SandboxRuleSetsReplaceCommands replaces a session's deny and allowed
// ranges whole. Run the result, with any pair changes, in one atomic nft -f
// transaction (ADR-20261211105334 §3).
func (c Config) SandboxRuleSetsReplaceCommands(deny []netip.Prefix, allow []SandboxEgressRuleRange) [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	var cmds [][]string
	for _, family := range []string{"ip", "ip6"} {
		cmds = append(cmds,
			nft("flush", "set", family, "faas", EgressRuleDenySet),
			nft("flush", "set", family, "faas", EgressRuleRangesSet))
		d, a := ruleDenyElements(deny, family), ruleRangeElements(allow, family)
		if len(d) > 0 {
			cmds = append(cmds, nft("add", "element", family, "faas", EgressRuleDenySet, "{", strings.Join(d, ", "), "}"))
		}
		if len(a) > 0 {
			cmds = append(cmds, nft("add", "element", family, "faas", EgressRuleRangesSet, "{", strings.Join(a, ", "), "}"))
		}
	}
	return cmds
}

// SandboxRulePair is one address the resolver answered with a port a
// domain rule names.
type SandboxRulePair struct {
	Addr netip.Addr
	Port uint16
}

// SandboxRulePairsAddCommands adds fresh pairs to egress_rule_pairs, each
// expiring after ttl. Run them as one nft -f transaction; renew existing
// pairs with SandboxRulePairsRefreshCommands.
func (c Config) SandboxRulePairsAddCommands(pairs []SandboxRulePair, ttl time.Duration) [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	secs := int(max(ttl, time.Second) / time.Second)
	var v4, v6 []string
	for _, p := range pairs {
		elem := fmt.Sprintf("%s . %d timeout %ds", p.Addr.Unmap(), p.Port, secs)
		if p.Addr.Unmap().Is4() {
			v4 = append(v4, elem)
		} else {
			v6 = append(v6, elem)
		}
	}
	var cmds [][]string
	if len(v4) > 0 {
		cmds = append(cmds, nft("add", "element", "ip", "faas", EgressRulePairsSet, "{", strings.Join(v4, ", "), "}"))
	}
	if len(v6) > 0 {
		cmds = append(cmds, nft("add", "element", "ip6", "faas", EgressRulePairsSet, "{", strings.Join(v6, ", "), "}"))
	}
	return cmds
}

// SandboxRulePairsRefreshCommands renews pairs' timeouts atomically.
func (c Config) SandboxRulePairsRefreshCommands(pairs []SandboxRulePair, ttl time.Duration) [][]string {
	return refreshTimedElements(c.SandboxRulePairsAddCommands(pairs, ttl))
}

// SandboxRulePairsDeleteCommands removes pairs at once (a live update took
// their rule away). Each is added first with a short timeout, so the delete
// never fails on a pair that already expired.
func (c Config) SandboxRulePairsDeleteCommands(pairs []SandboxRulePair) [][]string {
	var cmds [][]string
	for _, add := range c.SandboxRulePairsAddCommands(pairs, time.Second) {
		del := append([]string(nil), add...)
		del[5] = "delete"
		keys := strings.Split(del[len(del)-2], ", ")
		for i, key := range keys {
			keys[i], _, _ = strings.Cut(key, " timeout ")
		}
		del[len(del)-2] = strings.Join(keys, ", ")
		cmds = append(cmds, add, del)
	}
	return cmds
}
