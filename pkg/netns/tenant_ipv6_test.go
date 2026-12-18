package netns

// adr: 20261213134629 §2–§4 — an IPv6 namespace gets the fixed inner link,
// a per-VM veth address mapped from its IPv4 host address, NAT66 out the
// veth, an IPv6 source check, and tap-guard rules that pass the guest's
// address and neighbour discovery while dropping its RS/MLD chatter
// uncounted; an IPv4-only namespace renders none of it.

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestTenantIPv6Addr(t *testing.T) {
	// cmd/gregalectl renders this prefix into masquerade_cidr_v6 as a
	// literal (tenantIPv6Prefix); its test pins the same string.
	if TenantIPv6Prefix.String() != "fd64:fa00::/96" {
		t.Fatalf("TenantIPv6Prefix %s", TenantIPv6Prefix)
	}
	for in, want := range map[string]string{
		"10.100.0.1":   "fd64:fa00::a64:1",
		"10.100.1.2":   "fd64:fa00::a64:102",
		"10.100.255.9": "fd64:fa00::a64:ff09",
	} {
		got := TenantIPv6Addr(netip.MustParseAddr(in))
		if got.String() != want || !TenantIPv6Prefix.Contains(got) {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
	if TenantIPv6Addr(netip.MustParseAddr("2001:db8::1")).IsValid() {
		t.Error("an IPv6 input mapped to an address")
	}
}

func ipv6TestConfig(ipv6 bool) Config {
	c := NewConfig("i-1", "fc-i-1", "vh1", "vp1", netip.MustParseAddr("10.100.1.2"))
	c.IPv6 = ipv6
	c.GuestMAC = SandboxGuestMAC
	return c
}

func joined(cmds [][]string) []string {
	out := make([]string, len(cmds))
	for i, c := range cmds {
		out[i] = strings.Join(c, " ")
	}
	return out
}

func containsLine(lines []string, sub string) int {
	return slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, sub) })
}

func TestIPv6SetupCommands(t *testing.T) {
	lines := joined(ipv6TestConfig(true).SetupCommands())
	for _, want := range []string{
		"ip neigh flush to fd64:fa00::a64:102/128 dev br-tenants",
		"ip netns exec fc-i-1 sysctl -w net.ipv6.conf.all.forwarding=1 net.ipv6.conf.vp1.accept_dad=0 net.ipv6.conf.tap0.accept_dad=0",
		"ip netns exec fc-i-1 ip addr add fd64:fa00::a64:102/96 dev vp1 nodad",
		"ip netns exec fc-i-1 ip addr add fd00:fa::1/126 dev tap0 nodad",
		"ip netns exec fc-i-1 ip route add ::/0 via fd64:fa00::a64:1 dev vp1",
	} {
		if containsLine(lines, want) < 0 {
			t.Errorf("setup lacks %q", want)
		}
	}
	// The tap exists before its IPv6 address is added.
	if tap, addr := containsLine(lines, "ip tuntap add tap0"), containsLine(lines, "fd00:fa::1/126"); tap < 0 || addr < tap {
		t.Errorf("tap at %d, its IPv6 address at %d", tap, addr)
	}
	// tap0 takes the fixed MAC before it comes up, so a guest restored from
	// a snapshot still reaches its IPv6 gateway (TapIPv6MAC).
	mac, up := containsLine(lines, "ip netns exec fc-i-1 ip link set dev tap0 address 06:00:0a:00:00:01"), containsLine(lines, "ip netns exec fc-i-1 ip link set tap0 up")
	if tap := containsLine(lines, "ip tuntap add tap0"); mac < 0 || mac < tap || up < mac {
		t.Errorf("tap created at %d, MAC set at %d, up at %d", tap, mac, up)
	}
	// vmmd runs a namespace's ip commands through `ip -batch`, where a line
	// takes no global option: the family comes from the addresses.
	for _, l := range lines {
		if strings.HasPrefix(l, "ip -6") || strings.Contains(l, " ip -6 ") {
			t.Errorf("setup line uses -6, which ip -batch rejects: %q", l)
		}
	}
	for _, l := range joined(ipv6TestConfig(false).SetupCommands()) {
		if strings.Contains(l, "fd00:fa") || strings.Contains(l, "fd64:fa00") || strings.Contains(l, "ipv6") || strings.Contains(l, TapIPv6MAC) {
			t.Errorf("IPv4-only setup has %q", l)
		}
	}
}

func TestIPv6NftCommands(t *testing.T) {
	lines := joined(ipv6TestConfig(true).NftCommands())
	src := containsLine(lines, "add rule ip6 faas guest_source iifname tap0 ip6 saddr != { fd00:fa::2 , fe80::/10 , :: } drop")
	nat := containsLine(lines, "add rule ip6 faas postrouting oifname vp1 ip6 saddr fd00:fa::2 masquerade")
	table := containsLine(lines, "add table ip6 faas")
	if src < 0 || nat < 0 || src < table {
		t.Fatalf("table %d, source rule %d, NAT %d:\n%s", table, src, nat, strings.Join(lines, "\n"))
	}
	guardV6 := containsLine(lines, "ether type ip6 ip6 saddr fd00:fa::2 accept")
	quiet := containsLine(lines, "nd-router-solicit , mld-listener-report , mld2-listener-report , mld-listener-done } drop")
	nd := containsLine(lines, "icmpv6 type { nd-neighbor-solicit , nd-neighbor-advert } ip6 hoplimit 255 accept")
	counted := len(lines) - 1
	if !strings.Contains(lines[counted], "ingress counter name faas_guest_spoof drop") {
		t.Fatalf("last rule is %q, want the guard's counted drop", lines[counted])
	}
	if guardV6 < 0 || quiet < 0 || nd < 0 || guardV6 > counted || quiet > counted || nd > counted {
		t.Fatalf("guard v6 %d, nd %d, quiet %d, counted drop %d", guardV6, nd, quiet, counted)
	}
	for _, l := range joined(ipv6TestConfig(false).NftCommands()) {
		if strings.Contains(l, "fd00:fa::") || strings.Contains(l, "ip6 faas postrouting") {
			t.Errorf("IPv4-only namespace has %q", l)
		}
	}
}
