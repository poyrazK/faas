package netns

import (
	"net/netip"
	"strings"
	"testing"
)

func TestResolvedEgressDeleteCommands(t *testing.T) {
	c := Config{Netns: "ns1"}
	cmds := c.ResolvedEgressDeleteCommands([]netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")})
	if len(cmds) != 4 {
		t.Fatalf("got %d commands, want add+delete per family: %v", len(cmds), cmds)
	}
	got := make([]string, len(cmds))
	for i, c := range cmds {
		got[i] = strings.Join(c, " ")
	}
	want := []string{
		"ip netns exec ns1 nft add element ip faas egress_resolved { 192.0.2.1 timeout 1s }",
		"ip netns exec ns1 nft delete element ip faas egress_resolved { 192.0.2.1 }",
		"ip netns exec ns1 nft add element ip6 faas egress_resolved { 2001:db8::1 timeout 1s }",
		"ip netns exec ns1 nft delete element ip6 faas egress_resolved { 2001:db8::1 }",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("command %d = %q, want %q", i, got[i], want[i])
		}
	}
	if len(c.ResolvedEgressDeleteCommands(nil)) != 0 {
		t.Fatal("no addresses made commands")
	}
}
