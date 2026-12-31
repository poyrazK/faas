package manifest

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// AgentEgressGateway describes the agent egress gateway
// (ADR-20261117185346): a WireGuard listener with its own tunnel and public
// addresses, apart from the tenant gateway's, that carries every agent VM's
// egress. It may share the tenant gateway's host.
type AgentEgressGateway struct {
	// Endpoint is the gateway's agent WireGuard listener, host:port. On a
	// host shared with the tenant gateway it is a different port.
	Endpoint string `yaml:"endpoint"`
	// PublicKey is the gateway's agent WireGuard public key (base64, 32
	// bytes), its own, never the tenant tunnel's.
	PublicKey string `yaml:"public_key"`
	// TunnelCIDR is the private IPv4 agent tunnel network. It is cut into
	// node slices of NodePrefix: slice 0 is the gateway's, and a compute
	// node named <prefix>-<N> takes slice N (AgentNodeSlice).
	TunnelCIDR string `yaml:"tunnel_cidr"`
	// NodePrefix is the length of each node's slice. A node holds the
	// slice's first host address and gives each agent VM another one, so
	// a /22 serves 1,021 agent VMs at once. Zero is AgentNodePrefixDefault.
	NodePrefix int `yaml:"node_prefix,omitempty"`
	// Addresses are the gateway's public IPv4 addresses agent traffic
	// leaves from. They carry only agent traffic, never the tenant
	// gateway's; the operator assigns them to the gateway host.
	Addresses []string `yaml:"addresses"`
	// SSHHost is the address Ansible uses to converge the gateway. Empty
	// means the endpoint host.
	SSHHost string `yaml:"ssh_host,omitempty"`
	// Proxy puts agentproxyd, the politeness proxy, in the path of agent
	// TCP 80 and 443 (ADR-20261117185346 §4), and has every node's vmmd
	// register its agent VMs with it. Off, the gateway forwards agent
	// traffic directly. The gateway needs a release with agentproxyd
	// installed before this is turned on.
	Proxy bool `yaml:"proxy,omitempty"`
	// Node places the gateway on this compute host itself, in a network
	// namespace reached over a local WireGuard underlay
	// (ADR-20261117185346 amendment 2026-12-06), in place of Endpoint,
	// PublicKey, SSHHost and Addresses: its keys are minted on the node and
	// its traffic leaves from the node's own address. Only this host is an
	// agent egress client. Replacing it with those fields later moves the
	// gateway to a dedicated host with no other change.
	Node string `yaml:"node,omitempty"`
	// PerNode places a gateway like Node on every compute host, each in its
	// own namespace, serving its own slice and leaving from its own address
	// (ADR-20261117185346 amendment 2026-12-06, N5): apps and sandbox
	// sessions share compute nodes, so every node is a pool node. It and
	// Node exclude each other.
	PerNode bool `yaml:"per_node,omitempty"`
	// IPv6 carries agent VMs' IPv6 egress through a node-placed gateway
	// (ADR-20261213134629 amendment 2026-12-18): the tunnel's mapped IPv6
	// addresses, the namespace's IPv6 uplink, the gateway's IPv6 rules,
	// agentproxyd's IPv6 listeners and vmmd FAAS_AGENT_EGRESS_IPV6. It
	// needs egress.tenant_ipv6 and Node or PerNode: a gateway host has no
	// IPv6 addresses to leave from.
	IPv6 bool `yaml:"ipv6,omitempty"`
	// Sessions sends sandbox sessions with egress through the gateway:
	// vmmd FAAS_AGENT_EGRESS_GATEWAY on every client node
	// (ADR-20261117185346 §3). It takes precedence over
	// egress.sandbox_node_egress. Off, the gateway and its tunnel come up but
	// no session uses them, which is how a node is rolled out by hand first
	// (docs/runbooks/agent-egress-production-rollout.md step 5).
	Sessions bool `yaml:"sessions,omitempty"`
}

var (
	// AgentTunnelIPv6Prefix holds the agent tunnel's IPv6 addresses: each
	// IPv4 tunnel address in its last 32 bits. It equals
	// agentproxy.TunnelIPv6Prefix; that package's test pins both.
	AgentTunnelIPv6Prefix = netip.MustParsePrefix("fd64:fa01::/96")
	// AgentUplinkIPv6Prefix holds a node-placed gateway's IPv6 uplink, the
	// IPv4 uplink addresses mapped (agentproxy.UplinkIPv6Prefix).
	AgentUplinkIPv6Prefix = netip.MustParsePrefix("fd64:fa02::/96")
)

// MapIPv4 maps an IPv4 address into one of the /96 prefixes above, the
// IPv4 address in the last 32 bits; the zero Addr for anything else.
func MapIPv4(prefix netip.Prefix, v4 netip.Addr) netip.Addr {
	if !v4.Is4() || prefix.Bits() != 96 || !prefix.Addr().Is6() {
		return netip.Addr{}
	}
	b := prefix.Masked().Addr().As16()
	four := v4.As4()
	copy(b[12:], four[:])
	return netip.AddrFrom16(b)
}

// MapIPv4Prefix maps an IPv4 network into one of the /96 prefixes above.
func MapIPv4Prefix(prefix netip.Prefix, v4 netip.Prefix) netip.Prefix {
	a := MapIPv4(prefix, v4.Masked().Addr())
	if !a.IsValid() {
		return netip.Prefix{}
	}
	return netip.PrefixFrom(a, 96+v4.Bits())
}

// validateIPv6 checks the ipv6 switch against the placement and the
// fleet's tenant IPv6.
func (g *AgentEgressGateway) validateIPv6(tenantIPv6 bool, tenant *TenantEgressGateway) Errors {
	if g == nil || !g.IPv6 {
		return nil
	}
	var errs Errors
	if !g.NodePlaced() {
		errs = append(errs, Error{"egress.agent_gateway.ipv6", "needs node or per_node: a gateway host has no IPv6 addresses to leave from"})
	}
	if !tenantIPv6 || tenant != nil {
		errs = append(errs, Error{"egress.agent_gateway.ipv6", "needs egress.tenant_ipv6 on a fleet without a tenant gateway"})
	}
	return errs
}

// AgentNodeGatewayNetwork holds a node-placed gateway's two local links
// (ADR-20261117185346 amendment 2026-12-06): the WireGuard underlay, host
// .1 and namespace .2, and the namespace's uplink, host .5 and namespace .6.
var AgentNodeGatewayNetwork = netip.MustParsePrefix("10.79.255.0/29")

// AgentEdgeSources holds the addresses a node-placed gateway's proxy calls the
// node's own edge from, one per sandbox (ADR-20261230090000). It equals
// agentproxy.EdgeSources; that package's test pins both.
var AgentEdgeSources = netip.MustParsePrefix("10.79.248.0/22")

// AgentNodeGatewayListenPort is a node-placed gateway's WireGuard port on
// its underlay address.
const AgentNodeGatewayListenPort = 51821

// AgentNodeGatewayLinks are a node-placed gateway's link addresses: the
// underlay's host and namespace ends, and the uplink's.
func AgentNodeGatewayLinks() (underlayHost, underlayGateway, uplinkHost, uplinkGateway netip.Addr) {
	a := AgentNodeGatewayNetwork.Addr()
	underlayHost = a.Next()
	underlayGateway = underlayHost.Next()
	uplinkHost = underlayGateway.Next().Next().Next()
	uplinkGateway = uplinkHost.Next()
	return underlayHost, underlayGateway, uplinkHost, uplinkGateway
}

// NodePlaced reports whether the gateway runs on a compute host itself.
func (g *AgentEgressGateway) NodePlaced() bool { return g != nil && (g.Node != "" || g.PerNode) }

// PlacedOn reports whether a node-placed gateway runs on the compute host
// known by any of names: every host with PerNode, the named one with Node.
func (g *AgentEgressGateway) PlacedOn(names ...string) bool {
	if !g.NodePlaced() {
		return false
	}
	if g.PerNode {
		return true
	}
	for _, n := range names {
		if n == g.Node {
			return true
		}
	}
	return false
}

// ClientEndpoint is the WireGuard endpoint the compute hosts dial: the
// manifest's for a gateway host, the namespace's underlay address for a
// node-placed one.
func (g *AgentEgressGateway) ClientEndpoint() string {
	if g.NodePlaced() {
		_, gw, _, _ := AgentNodeGatewayLinks()
		return netip.AddrPortFrom(gw, AgentNodeGatewayListenPort).String()
	}
	return g.Endpoint
}

// AgentProxyRegistrationPort is agentproxyd's registration listener on the
// gateway's tunnel address, which nodes' vmmd calls over wg-agent.
const AgentProxyRegistrationPort = 15081

// AgentProxyURL is the registration API's base URL for the nodes' vmmd.
func AgentProxyURL(tunnelCIDR string) (string, error) {
	gw, err := AgentGatewayAddress(tunnelCIDR)
	if err != nil {
		return "", err
	}
	return "http://" + netip.AddrPortFrom(gw.Addr(), AgentProxyRegistrationPort).String(), nil
}

// AgentNodePrefixDefault is a node slice's length when the manifest names
// none.
const AgentNodePrefixDefault = 22

// agentGatewayAddressesMax bounds the agent public addresses.
const agentGatewayAddressesMax = 32

// AnsibleHost is the inventory address of the gateway.
func (g *AgentEgressGateway) AnsibleHost() string {
	if g.SSHHost != "" {
		return g.SSHHost
	}
	host, _, _ := net.SplitHostPort(g.Endpoint)
	return host
}

// ListenPort is the gateway's agent WireGuard UDP port from Endpoint.
func (g *AgentEgressGateway) ListenPort() int {
	_, port, _ := net.SplitHostPort(g.Endpoint)
	n, _ := strconv.Atoi(port)
	return n
}

// Prefix is the node slice length in effect.
func (g *AgentEgressGateway) Prefix() int {
	if g.NodePrefix == 0 {
		return AgentNodePrefixDefault
	}
	return g.NodePrefix
}

// AgentGatewayAddress is the gateway's agent tunnel address: the first host
// address of the tunnel, inside slice 0.
func AgentGatewayAddress(tunnelCIDR string) (netip.Prefix, error) {
	tunnel, err := netip.ParsePrefix(tunnelCIDR)
	if err != nil || !tunnel.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("agent tunnel CIDR %q is not IPv4", tunnelCIDR)
	}
	return netip.PrefixFrom(tunnel.Masked().Addr().Next(), tunnel.Bits()), nil
}

// AgentNodeSlice is the compute node nodeName's slice of the agent tunnel
// and its own address in it, the slice's first host address
// (ADR-20261117185346 §2): slice N for a name ending in -N.
func AgentNodeSlice(tunnelCIDR string, nodePrefix int, nodeName string) (slice netip.Prefix, node netip.Addr, err error) {
	tunnel, err := netip.ParsePrefix(tunnelCIDR)
	if err != nil || !tunnel.Addr().Is4() {
		return netip.Prefix{}, netip.Addr{}, fmt.Errorf("agent tunnel CIDR %q is not IPv4", tunnelCIDR)
	}
	if nodePrefix <= tunnel.Bits() || nodePrefix > 28 {
		return netip.Prefix{}, netip.Addr{}, fmt.Errorf("agent node prefix /%d does not fit in tunnel %s", nodePrefix, tunnelCIDR)
	}
	label, _, _ := strings.Cut(nodeName, ".")
	m := nodeNameIndex.FindStringSubmatch(label)
	if m == nil {
		return netip.Prefix{}, netip.Addr{}, fmt.Errorf("node name %q does not end in -<number>", nodeName)
	}
	slices := uint64(1) << (nodePrefix - tunnel.Bits())
	n, err := strconv.ParseUint(m[1], 10, 32)
	if err != nil || n < 1 || n >= slices {
		return netip.Prefix{}, netip.Addr{}, fmt.Errorf("node %q does not fit in agent tunnel %s at /%d", nodeName, tunnelCIDR, nodePrefix)
	}
	base := tunnel.Masked().Addr().As4()
	v := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
	v += uint32(n) << (32 - nodePrefix) // n < slices, checked above
	start := netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
	slice = netip.PrefixFrom(start, nodePrefix)
	return slice, start.Next(), nil
}

func (g *AgentEgressGateway) validate(overlayCIDR string, tenant *TenantEgressGateway) Errors {
	if g == nil {
		return nil
	}
	if g.NodePlaced() {
		return append(g.validateNode(overlayCIDR, tenant), g.validateTunnel(overlayCIDR, tenant)...)
	}
	var errs Errors
	add := func(field, msg string) { errs = append(errs, Error{"egress.agent_gateway." + field, msg}) }
	host, port, err := net.SplitHostPort(g.Endpoint)
	if n, perr := strconv.Atoi(port); err != nil || host == "" || perr != nil || n < 1 || n > 65535 {
		add("endpoint", fmt.Sprintf("%q must be host:port", g.Endpoint))
	} else if tenant != nil && g.Endpoint == tenant.Endpoint {
		add("endpoint", "must not be the tenant gateway's listener; give the agent tunnel its own port")
	}
	if g.SSHHost != "" && strings.ContainsAny(g.SSHHost, " \t\n/") {
		add("ssh_host", fmt.Sprintf("%q must be a host name or address", g.SSHHost))
	}
	if key, err := base64.StdEncoding.DecodeString(g.PublicKey); err != nil || len(key) != 32 {
		add("public_key", "must be a base64 WireGuard public key (32 bytes)")
	} else if tenant != nil && g.PublicKey == tenant.PublicKey {
		add("public_key", "must be the agent tunnel's own key, not the tenant gateway's")
	}
	errs = append(errs, g.validateTunnel(overlayCIDR, tenant)...)
	if len(g.Addresses) == 0 || len(g.Addresses) > agentGatewayAddressesMax {
		add("addresses", fmt.Sprintf("must list 1-%d public IPv4 addresses", agentGatewayAddressesMax))
	}
	seen := map[netip.Addr]bool{}
	for i, raw := range g.Addresses {
		a, err := netip.ParseAddr(raw)
		switch {
		case err != nil || !a.Is4():
			add(fmt.Sprintf("addresses[%d]", i), fmt.Sprintf("%q must be an IPv4 address", raw))
		case !a.IsGlobalUnicast() || a.IsPrivate():
			add(fmt.Sprintf("addresses[%d]", i), fmt.Sprintf("%q must be a public address", raw))
		case seen[a]:
			add(fmt.Sprintf("addresses[%d]", i), fmt.Sprintf("%q is listed twice", raw))
		}
		seen[a] = true
	}
	return errs
}

// validateNode checks a node-placed gateway: none of a gateway host's
// fields, a node name that takes a slice of the tunnel, and local links that
// overlap neither the tunnels nor the overlay.
func (g *AgentEgressGateway) validateNode(overlayCIDR string, tenant *TenantEgressGateway) Errors {
	var errs Errors
	add := func(field, msg string) { errs = append(errs, Error{"egress.agent_gateway." + field, msg}) }
	for _, f := range []struct {
		name string
		set  bool
	}{{"endpoint", g.Endpoint != ""}, {"public_key", g.PublicKey != ""}, {"ssh_host", g.SSHHost != ""}, {"addresses", len(g.Addresses) > 0}} {
		if f.set {
			add(f.name, "must be empty when node places the gateway on a compute host; its keys are minted there and its traffic leaves from the node's address")
		}
	}
	if g.Node != "" && g.PerNode {
		add("per_node", "node and per_node exclude each other: name one host, or place a gateway on every compute host")
	}
	// With per_node every compute host's slice is checked as its vars are
	// rendered.
	if g.Node != "" {
		if _, _, err := AgentNodeSlice(g.TunnelCIDR, g.Prefix(), g.Node); err != nil {
			add("node", err.Error())
		}
	}
	others := []string{g.TunnelCIDR, overlayCIDR, tenantBridgeCIDR.String()}
	if tenant != nil {
		others = append(others, tenant.TunnelCIDR)
	}
	for _, raw := range others {
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			continue
		}
		for _, local := range []netip.Prefix{AgentNodeGatewayNetwork, AgentEdgeSources} {
			if p.Overlaps(local) {
				add("node", fmt.Sprintf("the gateway's local links %s overlap %s", local, p))
			}
		}
	}
	return errs
}

func (g *AgentEgressGateway) validateTunnel(overlayCIDR string, tenant *TenantEgressGateway) Errors {
	var errs Errors
	add := func(field, msg string) { errs = append(errs, Error{"egress.agent_gateway." + field, msg}) }
	tunnel, err := netip.ParsePrefix(g.TunnelCIDR)
	switch {
	case err != nil || !tunnel.Addr().Is4():
		add("tunnel_cidr", fmt.Sprintf("%q must be an IPv4 CIDR", g.TunnelCIDR))
		return errs
	case !tunnel.Addr().IsPrivate() || tunnel.Bits() < 12 || tunnel.Bits() > 24:
		add("tunnel_cidr", fmt.Sprintf("%q must be a private IPv4 network between /12 and /24", g.TunnelCIDR))
		return errs
	case tunnel.Overlaps(tenantBridgeCIDR):
		add("tunnel_cidr", fmt.Sprintf("%q overlaps the tenant bridge %s", g.TunnelCIDR, tenantBridgeCIDR))
	}
	if overlay, oerr := netip.ParsePrefix(overlayCIDR); oerr == nil && tunnel.Overlaps(overlay) {
		add("tunnel_cidr", fmt.Sprintf("%q overlaps the overlay %s", g.TunnelCIDR, overlay))
	}
	if tenant != nil {
		if t, terr := netip.ParsePrefix(tenant.TunnelCIDR); terr == nil && tunnel.Overlaps(t) {
			add("tunnel_cidr", fmt.Sprintf("%q overlaps the tenant tunnel %s", g.TunnelCIDR, t))
		}
	}
	if p := g.Prefix(); p <= tunnel.Bits() || p > 28 {
		add("node_prefix", fmt.Sprintf("/%d must leave at least two slices in %s and be at most /28", p, g.TunnelCIDR))
	}
	return errs
}
