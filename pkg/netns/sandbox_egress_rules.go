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
//   - egress_rule_udp (addr . port): the addresses and UDP ports the session
//     lists (ADR-20261226104500). Packets to them count against one packet
//     rate, and new flows are kept in egress_udp_flows for the flow log.
//
// Both TCP accepts run after the lateral-movement deny, the limits and the
// non-TCP drop, and before the DNS gate.

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	EgressRuleDenySet   = "egress_rule_deny"
	EgressRuleRangesSet = "egress_rule_ranges"
	EgressRulePairsSet  = "egress_rule_pairs"
	EgressRuleUDPSet    = "egress_rule_udp"
	// EgressUDPFlowSet records accepted UDP flows as egress_flows records TCP
	// ones; its key holds the protocol, as egress_blocked's does.
	EgressUDPFlowSet = "egress_udp_flows"
	// EgressUDPRateCounter counts packets dropped over the UDP packet rate.
	EgressUDPRateCounter = "egress_rule_udp_rate_drop"
	// EgressRuleDenyCounter counts new flows a session's deny range drops.
	EgressRuleDenyCounter = "egress_rule_deny_drop"
)

// SandboxEgressRangeRefusal says why a sandbox rule may not name range p
// (ADR-20261211105334 §1), or returns "": apid's check
// (api.SandboxEgressRangeRefusal), then this node's deny set (empty is the
// default), which may hold more than the platform's.
func SandboxEgressRangeRefusal(p netip.Prefix, deny DenySet) string {
	if why := api.SandboxEgressRangeRefusal(p); why != "" {
		return why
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
// it into egress_rule_ranges, or, with UDP, one address and UDP port in
// egress_rule_udp.
type SandboxEgressRuleRange struct {
	Prefix netip.Prefix
	Port   uint16
	UDP    bool
}

// SandboxRulesOpenUDP reports whether any range opens UDP.
func SandboxRulesOpenUDP(ranges []SandboxEgressRuleRange) bool {
	return slices.ContainsFunc(ranges, func(r SandboxEgressRuleRange) bool { return r.UDP })
}

// sandboxRuleSetsCommands declares the sets for family, empty. They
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
		nft("add", "counter", family, "faas", EgressUDPRateCounter, "{}"),
		nft("add", "set", family, "faas", EgressRuleUDPSet, "{", "type", addrType, ".", "inet_service", ";", "}"),
		nft("add", "set", family, "faas", EgressUDPFlowSet, "{", "type", addrType, ".", "inet_proto", ".", "inet_service", ";", "flags", "dynamic,timeout", ";",
			"timeout", EgressFlowTimeout, ";", "size", strconv.Itoa(egressUDPFlowSetSize), ";", "}"),
	}
	if d := ruleDenyElements(c.SandboxRuleDeny, family); len(d) > 0 {
		cmds = append(cmds, nft("add", "element", family, "faas", EgressRuleDenySet, "{", strings.Join(d, ", "), "}"))
	}
	if a := ruleRangeElements(c.SandboxRuleRanges, family); len(a) > 0 {
		cmds = append(cmds, nft("add", "element", family, "faas", EgressRuleRangesSet, "{", strings.Join(a, ", "), "}"))
	}
	if u := ruleUDPElements(c.SandboxRuleRanges, family); len(u) > 0 {
		cmds = append(cmds, nft("add", "element", family, "faas", EgressRuleUDPSet, "{", strings.Join(u, ", "), "}"))
	}
	return cmds
}

// egressUDPFlowSetSize bounds egress_udp_flows: a policy lists at most
// api.SandboxEgressUDPRulesMax addresses, and changes over a session's life.
const egressUDPFlowSetSize = 1024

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
		if r.Port != 0 && !r.UDP {
			out = append(out, r.Prefix.String()+" . "+strconv.Itoa(int(r.Port)))
		}
	}
	return out
}

// ruleUDPElements renders family's listed UDP addresses, without duplicates.
func ruleUDPElements(ranges []SandboxEgressRuleRange, family string) []string {
	var out []string
	for _, r := range outermostRanges(ranges, family) {
		if r.UDP && r.Port != 0 && r.Prefix.IsSingleIP() {
			out = append(out, r.Prefix.Addr().String()+" . "+strconv.Itoa(int(r.Port)))
		}
	}
	return out
}

// outermostRanges keeps family's valid ranges that no other range with the
// same port and protocol holds, without duplicates, in a stable order.
func outermostRanges(ranges []SandboxEgressRuleRange, family string) []SandboxEgressRuleRange {
	var in []SandboxEgressRuleRange
	for _, r := range ranges {
		if r.Prefix.IsValid() && r.Prefix.Addr().Is4() == (family == "ip") {
			in = append(in, SandboxEgressRuleRange{Prefix: r.Prefix.Masked(), Port: r.Port, UDP: r.UDP})
		}
	}
	var out []SandboxEgressRuleRange
	for i, r := range in {
		inside := false
		for j, o := range in {
			if i == j || o.Port != r.Port || o.UDP != r.UDP || !o.Prefix.Contains(r.Prefix.Addr()) || o.Prefix.Bits() > r.Prefix.Bits() {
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

// sandboxUDPRateRule drops guest packets to listed UDP addresses over the
// session's packet rate. It counts every packet, so it runs before the
// established accept.
func (c Config) sandboxUDPRateRule(nft func(...string) []string, family string) [][]string {
	if !c.SandboxWeb {
		return nil
	}
	return [][]string{nft("add", "rule", family, "faas", "forward", "iifname", c.Tap,
		family, "daddr", ".", "udp", "dport", "@"+EgressRuleUDPSet,
		"limit", "rate", "over", fmt.Sprintf("%d/second", api.SandboxEgressUDPPacketsPerSec), "burst", strconv.Itoa(api.SandboxEgressUDPBurstPackets), "packets",
		"counter", "name", EgressUDPRateCounter, "drop")}
}

// sandboxUDPAcceptRules record and accept new flows to a listed UDP address
// no deny range holds. They run after the lateral-movement deny and the flow
// limits, and just before the non-TCP drop. A full egress_udp_flows ends only
// the recording rule.
func (c Config) sandboxUDPAcceptRules(nft func(...string) []string, family string) [][]string {
	if !c.SandboxWeb {
		return nil
	}
	match := func(verdict ...string) []string {
		return nft(append([]string{"add", "rule", family, "faas", "forward", "iifname", c.Tap, "ct", "state", "new",
			family, "daddr", "!=", "@" + EgressRuleDenySet, family, "daddr", ".", "udp", "dport", "@" + EgressRuleUDPSet}, verdict...)...)
	}
	return [][]string{
		match("update", "@"+EgressUDPFlowSet, "{", family, "daddr", ".", "meta", "l4proto", ".", "udp", "dport", "}"),
		match("accept"),
	}
}

// SandboxUDPRulesReplaceCommands replaces a session's listed UDP addresses.
// Only a change that has or had one needs it: a namespace built before
// ADR-20261226104500 has no set to replace.
func (c Config) SandboxUDPRulesReplaceCommands(allow []SandboxEgressRuleRange) [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	var cmds [][]string
	for _, family := range []string{"ip", "ip6"} {
		cmds = append(cmds, nft("flush", "set", family, "faas", EgressRuleUDPSet))
		if u := ruleUDPElements(allow, family); len(u) > 0 {
			cmds = append(cmds, nft("add", "element", family, "faas", EgressRuleUDPSet, "{", strings.Join(u, ", "), "}"))
		}
	}
	return cmds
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

// SandboxRulePairsFlushCommands empties both families' egress_rule_pairs:
// an adopted session's pairs from before a vmmd restart have no names
// (ADR-20261211105334 §3).
func (c Config) SandboxRulePairsFlushCommands() [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	return [][]string{
		append(append([]string{}, nx...), "flush", "set", "ip", "faas", EgressRulePairsSet),
		append(append([]string{}, nx...), "flush", "set", "ip6", "faas", EgressRulePairsSet),
	}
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
