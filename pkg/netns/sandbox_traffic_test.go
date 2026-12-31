// adr: 20261228185458 §3 — a web session's accepted traffic on other ports is
// counted by a chain after the policy one, which never drops.
package netns

import (
	"net/netip"
	"reflect"
	"strings"
	"testing"
)

func TestSandboxTrafficChain(t *testing.T) {
	lines := renderedLines(sandboxRuleTestConfig())
	for _, family := range []string{"ip", "ip6"} {
		chain := lineIndex(t, lines, "add chain "+family+" faas sandbox_traffic { type filter hook forward priority 10 ; policy accept ; }")
		web := lineIndex(t, lines, "add rule "+family+" faas sandbox_traffic iifname tap0 tcp dport { 80,443 } return")
		back := lineIndex(t, lines, "add rule "+family+" faas sandbox_traffic oifname tap0 tcp sport { 80,443 } return")
		for _, want := range []string{
			"add rule " + family + " faas sandbox_traffic iifname tap0 meta l4proto { tcp,udp } ct state new ct status & confirmed == 0 update @sandbox_traffic_new { " + family + " daddr . meta l4proto . th dport counter }",
			"add rule " + family + " faas sandbox_traffic iifname tap0 meta l4proto { tcp,udp } ct direction original update @sandbox_traffic_up { " + family + " daddr . meta l4proto . th dport counter }",
			"add rule " + family + " faas sandbox_traffic oifname tap0 meta l4proto { tcp,udp } ct direction reply update @sandbox_traffic_down { " + family + " saddr . meta l4proto . th sport counter }",
		} {
			if rule := lineIndex(t, lines, want); rule <= chain || rule <= web || rule <= back {
				t.Errorf("%s: rule %d before its chain %d or the gateway's ports %d, %d", family, rule, chain, web, back)
			}
		}
	}
	for _, l := range lines {
		if strings.Contains(l, "faas sandbox_traffic ") && (strings.Contains(l, " drop") || strings.Contains(l, "goto")) {
			t.Errorf("the counting chain drops: %s", l)
		}
	}
	plain := egressTestConfig()
	plain.DNSGated = true
	if strings.Contains(strings.Join(renderedLines(plain), "\n"), "sandbox_traffic") {
		t.Error("a VM that is not a web session got the counting chain")
	}
}

func TestSandboxTrafficSets(t *testing.T) {
	set := func(elems string) []countedFlow {
		t.Helper()
		got, err := parseCountedSet([]byte(`{"nftables":[{"metainfo":{}},{"set":{"name":"s","elem":[` + elems + `]}}]}`))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	db := `{"elem":{"val":{"concat":["203.0.113.7","tcp",5432]},"timeout":600,"expires":590,"counter":{"packets":%P,"bytes":%B}}}`
	at := func(p, b string) string { return strings.NewReplacer("%P", p, "%B", b).Replace(db) }
	got := joinSandboxTraffic(set(at("2", "120")+`,{"elem":{"val":{"concat":["bad","tcp",1]}}},{"concat":["203.0.113.8","tcp",1]}`),
		set(at("9", "900")), set(at("8", "8000")+`,{"elem":{"val":{"concat":["2001:db8::7",17,3478]},"counter":{"packets":1,"bytes":60}}}`))
	want := []SandboxTrafficFlow{
		{EgressFlow: EgressFlow{Addr: netip.MustParseAddr("203.0.113.7"), Protocol: "tcp", Port: 5432}, Connections: 2, BytesUp: 900, BytesDown: 8000},
		{EgressFlow: EgressFlow{Addr: netip.MustParseAddr("2001:db8::7"), Protocol: "udp", Port: 3478}, BytesDown: 60}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("traffic = %+v", got)
	}
	if _, err := parseCountedSet([]byte("nope")); err == nil {
		t.Fatal("malformed output must be an error")
	}
}
