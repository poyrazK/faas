package agentproxy

// IPv6 through a node-placed agent gateway (ADR-20261213134629 amendment
// 2026-12-18, G2–G3). The agent tunnel keeps its IPv4 plan: every IPv4 tunnel
// address maps into TunnelIPv6Prefix with the IPv4 address in the last 32
// bits, so a node's IPv6 slice, an agent VM's IPv6 tunnel address and the
// gateway's all follow from the IPv4 ones. The proxy maps an IPv6 source
// back to the IPv4 address it embeds, so one registration covers both
// families. The namespace's uplink maps the same way into UplinkIPv6Prefix.

import (
	"net/netip"
)

var (
	// TunnelIPv6Prefix holds the agent tunnel's IPv6 addresses.
	TunnelIPv6Prefix = netip.MustParsePrefix("fd64:fa01::/96")
	// UplinkIPv6Prefix holds a node-placed gateway's IPv6 uplink link.
	UplinkIPv6Prefix = netip.MustParsePrefix("fd64:fa02::/96")
)

// mappedBits is the length of the two mapped prefixes: the last 32 bits
// carry the IPv4 address.
const mappedBits = 96

// MapIPv4 maps an IPv4 address into prefix (TunnelIPv6Prefix or
// UplinkIPv6Prefix): 10.78.4.2 becomes fd64:fa01::a4e:402. It is the zero
// Addr for a non-IPv4 input or a prefix other than a /96.
func MapIPv4(prefix netip.Prefix, v4 netip.Addr) netip.Addr {
	if !v4.Is4() || prefix.Bits() != mappedBits || !prefix.Addr().Is6() {
		return netip.Addr{}
	}
	b := prefix.Masked().Addr().As16()
	four := v4.As4()
	copy(b[12:], four[:])
	return netip.AddrFrom16(b)
}

// MapIPv4Prefix maps an IPv4 network into prefix: 10.78.4.0/22 becomes
// fd64:fa01::a4e:400/118.
func MapIPv4Prefix(prefix netip.Prefix, v4 netip.Prefix) netip.Prefix {
	a := MapIPv4(prefix, v4.Masked().Addr())
	if !a.IsValid() {
		return netip.Prefix{}
	}
	return netip.PrefixFrom(a, mappedBits+v4.Bits())
}

// TunnelIPv4 is the IPv4 tunnel address an agent source stands for: itself
// when it is IPv4, the address it embeds when it is in TunnelIPv6Prefix,
// and the zero Addr otherwise.
func TunnelIPv4(src netip.Addr) netip.Addr {
	src = src.Unmap()
	if src.Is4() {
		return src
	}
	if !TunnelIPv6Prefix.Contains(src) {
		return netip.Addr{}
	}
	b := src.As16()
	return netip.AddrFrom4([4]byte(b[12:]))
}

// publicV6 is a public unicast IPv6 address: in 2000::/3, and in none of
// the ranges the tenant IPv6 deny set holds there (ADR-023, ADR-034,
// ADR-20261018194214: 6to4, Teredo, NAT64) nor the documentation range.
// The proxy dials from the gateway itself, so the gateway's forward deny
// does not cover it.
func publicV6(a netip.Addr) bool {
	if !a.Is6() || a.Is4In6() || !globalUnicastV6.Contains(a) {
		return false
	}
	for _, p := range deniedV6 {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var globalUnicastV6 = netip.MustParsePrefix("2000::/3")

var deniedV6 = []netip.Prefix{
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2001:db8::/32"),
}

// publicDestination is an address the proxy dials for an agent: public
// IPv4, or public IPv6 when the gateway has IPv6 egress.
func (p *Proxy) publicDestination(a netip.Addr) bool {
	if a.Is4() {
		return publicV4(a)
	}
	return len(p.Addresses6) > 0 && publicV6(a)
}

// egressFor is the address vm leaves from toward dst: an agent address of
// dst's family, the same one for the VM's life.
func (p *Proxy) egressFor(vm netip.Addr, dst netip.Addr) netip.Addr {
	if dst.Is6() && len(p.Addresses6) > 0 {
		return AddressFor(p.Addresses6, vm)
	}
	return p.addressFor(vm)
}

// egress4For is the IPv4 address reg's VM leaves from: its dedicated one, or
// its shared one. A forward's service is reached over IPv4 whatever family
// the sandbox used (upstreamAddr).
func (p *Proxy) egress4For(reg Registration) netip.Addr {
	if reg.Egress.IsValid() {
		return reg.Egress
	}
	return p.addressFor(reg.Addr)
}
