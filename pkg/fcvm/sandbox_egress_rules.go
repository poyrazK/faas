package fcvm

// Port and address-range rules of a web-mode sandbox session
// (ADR-20261211105334 §3). Ranges are rendered into the VM's
// egress_rule_ranges and egress_rule_deny sets when its namespace is built;
// a name that matches a domain rule with a port has its answered addresses
// added to egress_rule_pairs with that port, timed like egress_resolved.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// ValidSandboxEgressRules checks a web-mode policy as vmmd takes it, in
// apid's canonical form, and returns why it is refused, or "". The
// vmmdgrpc start and network frames call it; sandboxRuleSets checks the
// same again.
func ValidSandboxEgressRules(allow, deny []string) string {
	if len(allow) > api.SandboxEgressRulesMax || len(deny) > 2*api.SandboxEgressRulesMax {
		return "the egress policy holds too many rules"
	}
	if _, _, err := sandboxRuleSets(allow, deny, netns.DenySet{}); err != nil {
		return err.Error()
	}
	return ""
}

// sandboxRuleSets parses a web-mode session's policy into its allowed
// ranges (each with its port, or 80 and 443) and its denied ranges. Every
// rule must be in canonical form, a deny rule takes no port, and a range
// must clear deny (the node's platform deny set; empty is the default).
func sandboxRuleSets(allow, deny []string, denySet netns.DenySet) ([]netns.SandboxEgressRuleRange, []netip.Prefix, error) {
	var ranges []netns.SandboxEgressRuleRange
	var denied []netip.Prefix
	check := func(s string, isDeny bool) (api.SandboxEgressRule, error) {
		r, err := api.ParseSandboxEgressRule(s)
		switch {
		case err != nil:
			return r, fmt.Errorf("egress policy rule %s: %w", strconv.Quote(s), err)
		case r.String() != s:
			return r, fmt.Errorf("egress policy rule %s is not in canonical form %s", strconv.Quote(s), strconv.Quote(r.String()))
		case isDeny && r.Port != 0:
			return r, fmt.Errorf("egress policy deny rule %s names a port", strconv.Quote(s))
		}
		if r.Prefix.IsValid() {
			if why := netns.SandboxEgressRangeRefusal(r.Prefix, denySet); why != "" {
				return r, fmt.Errorf("egress policy rule %s cannot be opened: %s", strconv.Quote(s), why)
			}
		}
		return r, nil
	}
	for _, s := range allow {
		r, err := check(s, false)
		if err != nil {
			return nil, nil, err
		}
		if !r.Prefix.IsValid() {
			continue
		}
		for _, p := range r.Ports() {
			ranges = append(ranges, netns.SandboxEgressRuleRange{Prefix: r.Prefix, Port: p})
		}
	}
	for _, s := range deny {
		r, err := check(s, true)
		if err != nil {
			return nil, nil, err
		}
		if r.Prefix.IsValid() {
			denied = append(denied, r.Prefix)
		}
	}
	return ranges, denied, nil
}

// applySandboxRuleSets puts a web-mode session's ranges on its namespace
// config before the namespace is built, so the guest never runs without
// them.
func applySandboxRuleSets(nc *netns.Config, allow, deny []string) error {
	ranges, denied, err := sandboxRuleSets(allow, deny, nc.DenySet)
	if err != nil {
		return err
	}
	nc.SandboxRuleRanges, nc.SandboxRuleDeny = ranges, denied
	return nil
}

// sandboxRulePairsMax bounds a session's resolved port pairs per family,
// as its egress_rule_pairs sets do.
const sandboxRulePairsMax = 4096

// grantSandboxRulePairs adds addrs with each of ports to the VM's
// egress_rule_pairs, renewing pairs past half their TTL. The caller holds
// the instance's policy lock, not m.mu.
func (m *Manager) grantSandboxRulePairs(ctx context.Context, inst *Instance, addrs []netip.Addr, ports []uint16, ttl time.Duration) error {
	if len(ports) == 0 || len(addrs) == 0 {
		return nil
	}
	now := time.Now()
	until := now.Add(ttl)
	m.mu.Lock()
	pruneTimedGrants(inst.sandboxRulePairs, now)
	add := map[databaseEgressKey]time.Time{}
	for _, a := range addrs {
		a = a.Unmap()
		if !a.IsValid() {
			continue
		}
		for _, p := range ports {
			k := databaseEgressKey{a, p}
			if cur, ok := inst.sandboxRulePairs[k]; !ok || cur.Sub(now) <= ttl/2 {
				add[k] = until
			}
		}
	}
	if err := timedGrantCapacity(inst.sandboxRulePairs, add, sandboxRulePairsMax, func(k databaseEgressKey) bool { return k.addr.Is4() }); err != nil {
		m.mu.Unlock()
		return err
	}
	nc := inst.Net
	m.mu.Unlock()
	if len(add) == 0 {
		return nil
	}
	if err := m.runAtomicNetworkPolicy(ctx, nc.Netns, nc.SandboxRulePairsRefreshCommands(rulePairList(add), ttl)); err != nil {
		return fmt.Errorf("fcvm: allow sandbox rule ports: %w", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if inst.sandboxRulePairs == nil {
		inst.sandboxRulePairs = make(map[databaseEgressKey]time.Time, len(add))
	}
	for k, u := range add {
		inst.sandboxRulePairs[k] = u
	}
	return nil
}

// rulePairList is pairs in a stable order.
func rulePairList(pairs map[databaseEgressKey]time.Time) []netns.SandboxRulePair {
	out := make([]netns.SandboxRulePair, 0, len(pairs))
	for k := range pairs {
		out = append(out, netns.SandboxRulePair{Addr: k.addr, Port: k.port})
	}
	slices.SortFunc(out, func(a, b netns.SandboxRulePair) int {
		if c := a.Addr.Compare(b.Addr); c != 0 {
			return c
		}
		return int(a.Port) - int(b.Port)
	})
	return out
}

// rangeCut is a range whose open flows a live update cuts: on port, or on
// every port when port is 0.
type rangeCut struct {
	prefix netip.Prefix
	port   uint16
}

// sandboxRangeCuts lists what an update from the old sets to the new ones
// closes: allowed ranges (on their port) no new range with that port holds,
// and every new deny range.
func sandboxRangeCuts(oldRanges, newRanges []netns.SandboxEgressRuleRange, oldDeny, newDeny []netip.Prefix) []rangeCut {
	var cuts []rangeCut
	for _, o := range oldRanges {
		held := false
		for _, n := range newRanges {
			if n.Port == o.Port && n.Prefix.Bits() <= o.Prefix.Bits() && n.Prefix.Contains(o.Prefix.Addr()) {
				held = true
				break
			}
		}
		if !held {
			cuts = append(cuts, rangeCut{o.Prefix, o.Port})
		}
	}
	for _, d := range newDeny {
		if !slices.Contains(oldDeny, d) {
			cuts = append(cuts, rangeCut{d, 0})
		}
	}
	return cuts
}

// cutConntrackRange deletes the VM namespace's conntrack entries to a
// range, on one TCP port or on every port, as cutConntrackFlows does for an
// address.
func (m *Manager) cutConntrackRange(ctx context.Context, namespace string, c rangeCut) error {
	family := "ipv4"
	if c.prefix.Addr().Is6() {
		family = "ipv6"
	}
	mask := netip.PrefixFrom(c.prefix.Addr(), c.prefix.Bits())
	maskAddr, err := prefixMask(mask)
	if err != nil {
		return err
	}
	filter := []string{"-f", family, "-d", c.prefix.Addr().String(), "--mask-dst", maskAddr.String()}
	if c.port != 0 {
		filter = append(filter, "-p", "tcp", "--dport", strconv.Itoa(int(c.port)))
	}
	return m.cutConntrack(ctx, namespace, filter)
}

// cutConntrackPair deletes flows to one address on one TCP port.
func (m *Manager) cutConntrackPair(ctx context.Context, namespace string, p netns.SandboxRulePair) error {
	family := "ipv4"
	if p.Addr.Is6() {
		family = "ipv6"
	}
	return m.cutConntrack(ctx, namespace, []string{"-f", family, "-d", p.Addr.String(), "-p", "tcp", "--dport", strconv.Itoa(int(p.Port))})
}

// prefixMask is a prefix's netmask as an address.
func prefixMask(p netip.Prefix) (netip.Addr, error) {
	n := p.Addr().BitLen() / 8
	b := make([]byte, n)
	for i := 0; i < p.Bits(); i++ {
		b[i/8] |= 0x80 >> (i % 8)
	}
	a, ok := netip.AddrFromSlice(b)
	if !ok {
		return netip.Addr{}, errors.New("fcvm: bad prefix mask")
	}
	return a, nil
}
