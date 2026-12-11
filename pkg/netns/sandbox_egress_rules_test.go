// adr: 20261211105334 §3 — a web-mode session's deny ranges drop, and its
// allowed ranges and resolved port pairs accept, after the lateral-movement
// deny, the limits and the non-TCP drop and before the DNS gate.
package netns

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

func sandboxRuleTestConfig() Config {
	c := egressTestConfig()
	c.SandboxWeb, c.DNSGated = true, true
	c.SandboxRuleRanges = []SandboxEgressRuleRange{
		{Prefix: netip.MustParsePrefix("203.0.113.0/24"), Port: 22},
		{Prefix: netip.MustParsePrefix("203.0.113.7/32"), Port: 22}, // inside the /24: dropped
		{Prefix: netip.MustParsePrefix("203.0.113.7/32"), Port: 5432},
		{Prefix: netip.MustParsePrefix("2001:db8::/48"), Port: 443},
	}
	c.SandboxRuleDeny = []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("198.51.100.0/25")}
	return c
}

func TestSandboxRuleSetsRenderedInOrder(t *testing.T) {
	lines := renderedLines(sandboxRuleTestConfig())
	for _, family := range []string{"ip", "ip6"} {
		set := lineIndex(t, lines, "add set "+family+" faas egress_rule_ranges", "flags interval")
		lineIndex(t, lines, "add set "+family+" faas egress_rule_pairs", "flags timeout")
		lineIndex(t, lines, "add set "+family+" faas egress_rule_deny", "flags interval")
		forward := lineIndex(t, lines, "add chain "+family+" faas forward")
		lateral := lineIndex(t, lines, "add rule "+family+" faas forward", "counter name drop_v", "goto egress_drop")
		nonTCP := lineIndex(t, lines, "add rule "+family+" faas forward", "meta l4proto != tcp")
		deny := lineIndex(t, lines, "add rule "+family+" faas forward", "daddr @egress_rule_deny", "goto egress_drop")
		ranges := lineIndex(t, lines, "add rule "+family+" faas forward", "daddr . tcp dport @egress_rule_ranges accept")
		pairs := lineIndex(t, lines, "add rule "+family+" faas forward", "daddr . tcp dport @egress_rule_pairs accept")
		gate := lineIndex(t, lines, "add rule "+family+" faas forward", "@egress_resolved")
		smtp := -1
		if family == "ip" {
			smtp = lineIndex(t, lines, "add rule ip faas forward", "tcp dport { 25")
		}
		if !(set < forward && lateral < nonTCP && nonTCP < deny && deny < ranges && ranges < pairs && pairs < gate) {
			t.Fatalf("%s order: set %d forward %d lateral %d nonTCP %d deny %d ranges %d pairs %d gate %d",
				family, set, forward, lateral, nonTCP, deny, ranges, pairs, gate)
		}
		if smtp >= 0 && smtp < ranges {
			t.Fatalf("the SMTP drop (%d) comes after the rule accepts (%d); rules never name a mail port", smtp, ranges)
		}
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"add element ip faas egress_rule_ranges { 203.0.113.0/24 . 22, 203.0.113.7/32 . 5432 }",
		"add element ip6 faas egress_rule_ranges { 2001:db8::/48 . 443 }",
		"add element ip faas egress_rule_deny { 198.51.100.0/24 }",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestSandboxRuleSetsOnlyForWebSessions(t *testing.T) {
	c := egressTestConfig()
	c.DNSGated = true
	if strings.Contains(strings.Join(renderedLines(c), "\n"), "egress_rule_") {
		t.Fatal("a VM that is not a web-mode session got rule sets")
	}
}

func TestSandboxRuleSetsReplaceAndPairs(t *testing.T) {
	c := sandboxRuleTestConfig()
	var got []string
	for _, argv := range c.SandboxRuleSetsReplaceCommands([]netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")},
		[]SandboxEgressRuleRange{{Prefix: netip.MustParsePrefix("203.0.113.0/24"), Port: 80}}) {
		got = append(got, strings.Join(argv, " "))
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{
		"nft flush set ip faas egress_rule_deny", "nft flush set ip6 faas egress_rule_ranges",
		"nft add element ip faas egress_rule_deny { 192.0.2.0/24 }",
		"nft add element ip faas egress_rule_ranges { 203.0.113.0/24 . 80 }",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("replace: missing %q in\n%s", want, joined)
		}
	}
	pairs := []SandboxRulePair{{Addr: netip.MustParseAddr("203.0.113.9"), Port: 5432}, {Addr: netip.MustParseAddr("2001:db8::9"), Port: 22}}
	add := c.SandboxRulePairsAddCommands(pairs, 90*time.Second)
	if len(add) != 2 || !strings.Contains(strings.Join(add[0], " "), "add element ip faas egress_rule_pairs { 203.0.113.9 . 5432 timeout 90s }") ||
		!strings.Contains(strings.Join(add[1], " "), "add element ip6 faas egress_rule_pairs { 2001:db8::9 . 22 timeout 90s }") {
		t.Fatalf("add pairs %q", add)
	}
	del := c.SandboxRulePairsDeleteCommands(pairs[:1])
	if len(del) != 2 || strings.Join(del[1], " ") != "ip netns exec fc-i nft delete element ip faas egress_rule_pairs { 203.0.113.9 . 5432 }" {
		t.Fatalf("delete pairs %q", del)
	}
}

func TestSandboxEgressRangeRefusal(t *testing.T) {
	for in, refused := range map[string]bool{
		"203.0.113.0/24": false,
		"8.8.8.0/24":     false,
		"10.0.0.0/16":    true,
		"172.16.5.0/24":  true,
		"100.64.0.0/16":  true,
		"169.254.0.0/16": true,
		"127.0.0.0/16":   true,
		"0.0.0.0/16":     true,
		"224.0.0.0/16":   true,
		"240.0.0.0/16":   true,
		"192.0.0.0/24":   true,
		"2001:db8::/48":  false,
		"fd00::/48":      true,
		"fe80::/64":      true,
		"2002::/32":      true,
		"2001::/32":      true,
		"203.0.113.5/24": true,
	} {
		p := netip.MustParsePrefix(in)
		if got := SandboxEgressRangeRefusal(p, DenySet{}) != ""; got != refused {
			t.Errorf("%s: refused %v, want %v (%q)", in, got, refused, SandboxEgressRangeRefusal(p, DenySet{}))
		}
	}
}
