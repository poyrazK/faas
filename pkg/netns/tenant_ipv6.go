package netns

// IPv6 egress for tenant VMs (ADR-20261213134629). Every IPv6 guest holds the
// same inner link, fd00:fa::2/126 behind tap0's fd00:fa::1, as every guest
// holds 10.0.0.2/30 (ADR-009), so one snapshot still restores as N
// instances. The namespace masquerades the guest out its veth to a per-VM
// address in TenantIPv6Prefix, derived from the VM's IPv4 host address, and
// the host masquerades that prefix out the uplink to the node's address.

import (
	"net/netip"
)

const (
	// GuestIPv6 is every IPv6 guest's eth0 address.
	GuestIPv6 = "fd00:fa::2"
	// GuestGatewayIPv6 is tap0's address inside the namespace.
	GuestGatewayIPv6 = "fd00:fa::1"
	// TapPrefixV6 is tap0's side of the guest's /126.
	TapPrefixV6 = "fd00:fa::1/126"
	// TapIPv6MAC is tap0's MAC in every namespace with IPv6, as identical
	// across VMs as TapPrefixV6. A guest restored from a snapshot keeps the
	// neighbour entry for fd00:fa::1 it learned before the capture, marked
	// reachable; a fresh random tap MAC would drop its IPv6 frames until
	// neighbour unreachability detection gave up (~30 s). IPv4 recovers on
	// its own because the readiness probe's ARP request refreshes the
	// guest's entry; nothing sends the guest an IPv6 neighbour message.
	TapIPv6MAC = "06:00:0a:00:00:01"
	// tenantIPv6Bits is the length of TenantIPv6Prefix: the last 32 bits
	// carry the VM's IPv4 host address.
	tenantIPv6Bits = 96
)

// TenantIPv6Prefix holds the per-VM host-side IPv6 addresses and the bridge's
// (ADR-20261213134629 §3). The host masquerades it out the uplink.
var TenantIPv6Prefix = netip.MustParsePrefix("fd64:fa00::/96")

// TenantIPv6Addr maps an IPv4 host or bridge address into TenantIPv6Prefix:
// 10.100.1.2 becomes fd64:fa00::a64:102. It is the zero Addr for a non-IPv4
// input.
func TenantIPv6Addr(v4 netip.Addr) netip.Addr {
	if !v4.Is4() {
		return netip.Addr{}
	}
	b := TenantIPv6Prefix.Addr().As16()
	four := v4.As4()
	copy(b[12:], four[:])
	return netip.AddrFrom16(b)
}

// hostIPv6 is the namespace's veth address with its prefix length.
func (c Config) hostIPv6CIDR() string {
	return netip.PrefixFrom(TenantIPv6Addr(c.HostIP), tenantIPv6Bits).String()
}

// ipv6SetupCommands gives the namespace its IPv6 side: the veth's per-VM
// address, tap0's half of the guest link, forwarding, and a default route
// via the bridge. Addresses skip duplicate detection, as the link has one
// peer whose address is fixed. Nothing is added when IPv6 is off. The ip
// commands carry no -6: vmmd runs them through `ip -batch`, whose lines take
// no global options, and every address here names its family.
func (c Config) ipv6SetupCommands() [][]string {
	if !c.IPv6 {
		return nil
	}
	inNetns := func(parts ...string) []string {
		return append([]string{"ip", "netns", "exec", c.Netns}, parts...)
	}
	return [][]string{
		// A reused lease's stale neighbour entry would blackhole replies, as
		// for IPv4 (SetupCommands).
		{"ip", "neigh", "flush", "to", TenantIPv6Addr(c.HostIP).String() + "/128", "dev", TenantBridge},
		inNetns("sysctl", "-w", "net.ipv6.conf.all.forwarding=1",
			"net.ipv6.conf."+c.VethPeer+".accept_dad=0", "net.ipv6.conf."+c.Tap+".accept_dad=0"),
		inNetns("ip", "addr", "add", c.hostIPv6CIDR(), "dev", c.VethPeer, "nodad"),
		inNetns("ip", "addr", "add", TapPrefixV6, "dev", c.Tap, "nodad"),
		inNetns("ip", "route", "add", "::/0", "via", TenantIPv6Addr(c.HostBridgeIP).String(), "dev", c.VethPeer),
	}
}

// ipv6SourceRules drop guest IPv6 packets from any source but the guest's
// address, its link-local address and the unspecified one (neighbour
// discovery), before conntrack and NAT, as the IPv4 guest_source chain does.
func (c Config) ipv6SourceRules(nft func(...string) []string) [][]string {
	if !c.IPv6 {
		return nil
	}
	return [][]string{
		nft("add", "chain", "ip6", "faas", "guest_source", "{", "type", "filter", "hook", "prerouting", "priority", "raw", ";", "policy", "accept", ";", "}"),
		nft("add", "rule", "ip6", "faas", "guest_source", "iifname", c.Tap, "ip6", "saddr", "!=", "{", GuestIPv6, ",", "fe80::/10", ",", "::", "}", "drop"),
	}
}

// ipv6NATRules masquerade the guest's IPv6 traffic out the veth to the
// per-VM address (ADR-20261213134629 §3).
func (c Config) ipv6NATRules(nft func(...string) []string) [][]string {
	if !c.IPv6 {
		return nil
	}
	return [][]string{
		nft("add", "chain", "ip6", "faas", "postrouting", "{", "type", "nat", "hook", "postrouting", "priority", "srcnat", ";", "}"),
		nft("add", "rule", "ip6", "faas", "postrouting", "oifname", c.VethPeer, "ip6", "saddr", GuestIPv6, "masquerade"),
	}
}

// ipv6GuardRules let the guest's IPv6 frames through the tap guard: its own
// address, and neighbour discovery from its link-local or the unspecified
// address. Router solicitations and multicast listener reports the guest
// kernel sends on its own are dropped without counting as spoofing; any
// other IPv6 frame falls to the guard's counted drop.
func (c Config) ipv6GuardRules(nft func(...string) []string) [][]string {
	if !c.IPv6 {
		return nil
	}
	return [][]string{
		nft("add", "rule", "netdev", GuestGuardTable, "ingress", "ether", "type", "ip6", "ip6", "saddr", GuestIPv6, "accept"),
		nft("add", "rule", "netdev", GuestGuardTable, "ingress", "ether", "type", "ip6", "ip6", "saddr", "{", "fe80::/10", ",", "::", "}",
			"icmpv6", "type", "{", "nd-neighbor-solicit", ",", "nd-neighbor-advert", "}", "ip6", "hoplimit", "255", "accept"),
		nft("add", "rule", "netdev", GuestGuardTable, "ingress", "ether", "type", "ip6", "icmpv6", "type",
			"{", "nd-router-solicit", ",", "mld-listener-report", ",", "mld2-listener-report", ",", "mld-listener-done", "}", "drop"),
	}
}
