// adr: 20261226104500 §2 — a web session's UDP goes only to its listed
// addresses, under one packet rate that also holds for open flows.
package netns

import (
	"net/netip"
	"strings"
	"testing"
)

func TestSandboxUDPRulesRenderedInOrder(t *testing.T) {
	c := sandboxRuleTestConfig()
	c.SandboxRuleRanges = append(c.SandboxRuleRanges,
		SandboxEgressRuleRange{Prefix: netip.MustParsePrefix("203.0.113.7/32"), Port: 22, UDP: true}, // inside the TCP /24:22, and still its own
		SandboxEgressRuleRange{Prefix: netip.MustParsePrefix("203.0.113.0/24"), Port: 9, UDP: true},  // never a range
		SandboxEgressRuleRange{Prefix: netip.MustParsePrefix("2001:db8::7/128"), Port: 3478, UDP: true})
	lines := renderedLines(c)
	for _, family := range []string{"ip", "ip6"} {
		rate := lineIndex(t, lines, "add rule "+family+" faas forward", "daddr . udp dport @egress_rule_udp", "limit rate over 1000/second burst 2000 packets", "drop")
		established := lineIndex(t, lines, "add rule "+family+" faas forward ct state established,related accept")
		lateral := lineIndex(t, lines, "add rule "+family+" faas forward", "counter name drop_v", "goto egress_drop")
		record := lineIndex(t, lines, "add rule "+family+" faas forward", "update @egress_udp_flows")
		accept := lineIndex(t, lines, "add rule "+family+" faas forward", "daddr != @egress_rule_deny", "daddr . udp dport @egress_rule_udp accept")
		nonTCP := lineIndex(t, lines, "add rule "+family+" faas forward", "meta l4proto != tcp")
		if !(rate < established && established < lateral && lateral < record && record < accept && accept < nonTCP) {
			t.Fatalf("%s order: rate %d established %d lateral %d record %d accept %d nonTCP %d", family, rate, established, lateral, record, accept, nonTCP)
		}
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"add element ip faas egress_rule_udp { 203.0.113.7 . 22 }",
		"add element ip6 faas egress_rule_udp { 2001:db8::7 . 3478 }",
		"add element ip faas egress_rule_ranges { 203.0.113.0/24 . 22, 203.0.113.7/32 . 5432 }",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q", want)
		}
	}
	plain := egressTestConfig()
	plain.DNSGated = true
	if strings.Contains(strings.Join(renderedLines(plain), "\n"), "udp_flows") {
		t.Error("a VM that is not a web session got UDP sets")
	}
}

func TestSandboxUDPRulesReplace(t *testing.T) {
	var got []string
	for _, argv := range sandboxRuleTestConfig().SandboxUDPRulesReplaceCommands([]SandboxEgressRuleRange{
		{Prefix: netip.MustParsePrefix("203.0.113.9/32"), Port: 3478, UDP: true}, {Prefix: netip.MustParsePrefix("203.0.113.9/32"), Port: 80}}) {
		got = append(got, strings.Join(argv[4:], " "))
	}
	want := "nft flush set ip faas egress_rule_udp|nft add element ip faas egress_rule_udp { 203.0.113.9 . 3478 }|nft flush set ip6 faas egress_rule_udp"
	if strings.Join(got, "|") != want {
		t.Errorf("replace = %q", got)
	}
}
