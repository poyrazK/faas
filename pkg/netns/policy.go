// Package netns — host-side firewall rules for tenant egress.
//
// Source of truth for /etc/nftables.conf on the host. The Go render in this
// file is what `make egress-render` writes into the checked-in artifact at
// `deploy/ansible/roles/nftables/files/policy_nftables.conf`; ansible copies
// that artifact onto the host at `make bootstrap` time.
//
// Why Go rather than an ansible `content:` blob: the rendered text is the
// security contract (spec §11 + CLAUDE.md ship-blocker). It needs a regression
// net — `go test ./pkg/netns` runs on every dev box, CI runner, and Lima
// metal guest — and Go-side rendering lets us assert against the literal
// `ip daddr 10.0.0.0/8 drop` lines, not eyeball a YAML string.
//
// Spec §11 says: "Tenant egress: deny 25/465/587, deny RFC1918 + link-local +
// metadata ranges." This file owns the deny-lists; the explicit Hobby SMTP
// exception is limited to destination CIDRs and ports 465/587. Forward chains
// see traffic
// from the per-instance netns bridged via `BridgeName`; input chains see
// public traffic to the host. Both honor spec §11.
//
// The bridge-name constant MUST match `TenantBridge` in config.go. The
// TestTenantBridgeMatches test in config_test.go fails CI if anyone drifts.
package netns

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/onebox-faas/faas/pkg/api"
)

// StaticEgressRoutingMark is set only on bridged traffic from live pinned
// sources. A host policy-routing rule uses it to bypass the shared gateway.
const StaticEgressRoutingMark = uint32(0x40000000)

// AgentEgressRoutingMark is set on bridged traffic from live agent VMs
// (ADR-20261117185346). vmmd routes it to the agent tunnel's table and drops
// it when that table has no route, so agent traffic never takes the tenant
// gateway or the node's own address.
const AgentEgressRoutingMark = uint32(0x20000000)

// HostPolicy is the parameter set for rendering the host nftables ruleset.
// Fields map 1:1 to spec §11 + §7 concepts. The export is on this type (not a
// package-level constructor) so tests can vary individual fields and assert
// the substitution behavior.
//
// Per-host rendering (ADR-055). The fields `PublicIface` and
// `MasqueradeCIDR` are the per-host substitution points. Default values
// live on `DefaultHostPolicy` (the EX44 default-local node shape: `eth0`
// + `10.100.0.0/16`). A Hetzner compute node on a different NIC name
// (e.g. `ens5`) overrides via `host_vars[<compute_node>].public_iface`
// in `deploy/ansible/roles/nftables/`. The Jinja2 template at
// `policy_nftables.conf.j2` mirrors these substitutions site-for-site;
// the Go render is the source of truth, and `make egress-render-cross-check`
// byte-compares the two for the default values. The two single-field
// tests in policy_test.go (TestHostPolicyRenderSubstitutesPublicIface
// and TestHostPolicyRenderSubstitutesMasqueradeCIDR) pin each
// substitution individually so the per-host rendering can't regress
// to a hard-coded default.
type HostPolicy struct {
	// A revoked operator grant cannot implicitly unpin a production app.
	// Block its outbound originals until provisioning or customer intent recovers.
	StaticEgressBlockedSources []netip.Addr
	// PublicForwarding retains the native-recovery socket generation guard
	// across host-policy reloads. Legacy nodes keep their original ruleset.
	PublicForwarding bool
	// BridgeName is the root-ns bridge that all per-instance veth host-sides
	// enslave to (set up by pkg/fcvm/manager.go via the TenantBridge constant
	// in this package). MUST equal `TenantBridge`.
	BridgeName string

	// PublicIface is the host's outward-facing NIC. Spec §7 deployment uses
	// eth0 on the EX44; on the Lima guest it's the NAT'd default route.
	PublicIface string

	// TenantEgressIface (ADR-372) routes tenant egress through a dedicated
	// gateway instead of the node's public address. When set, bridged
	// tenant traffic from MasqueradeCIDR may leave only through this
	// interface (a WireGuard tunnel to the egress gateway), masqueraded to
	// the node's tunnel address, with TCP MSS clamped to the tunnel MTU.
	// Tenant IPv6 has no path through the IPv4 gateway and is dropped.
	// Static-egress-IP VMs use a marked exception to keep PublicIface. Empty keeps the direct path.
	TenantEgressIface string

	// DenySet is the typed egress denylist (spec §11 + ADR-023 + ADR-034).
	// All three renderers (host / per-netns / oci) consume the same
	// NewDefaultDenySet() value so the firewall rules and the user-space
	// check can't drift. See pkg/netns/denylist.go.
	DenySet DenySet

	// InputAllowTCPPorts is the inbound TCP allowlist (spec §11 input chain):
	// 22 (sshd ops), 80 (CertMagic HTTP-01 for Pro), 443 (HTTPS). Everything
	// else on the public IFace is dropped by the input chain's `policy drop`.
	InputAllowTCPPorts []int

	// PrivateInputAllowRules are deployment-owned source CIDR and TCP port
	// pairs for control-plane traffic into a compute host. They are empty on
	// single-box installs. Runtime renders must retain these rules or the first
	// VM cache mutation will cut new schedd/gateway connections off from vmmd.
	PrivateInputAllowRules []PrivateInputAllowRule
	// PrivateNetworkBridges permits L2 forwarding only within each dedicated
	// Gregale bridge when br_netfilter invokes the host forward hook. Routed
	// peering stays in its account namespace; no cross-bridge allow is emitted.
	PrivateNetworkBridges []string

	// PublicInputSourceCIDRs, when set, admits 80 and 443 only from these
	// sources (Cloudflare's published ranges) instead of from anywhere, and
	// leaves 22 to the provider firewall. It mirrors the nftables role's
	// faas_cloudflare_origin_only branch, so a runtime rebuild keeps a
	// compute edge that Cloudflare reaches directly Cloudflare-only
	// (ADR-20261102081618 §2).
	PublicInputSourceCIDRs []netip.Prefix

	// PublicEntryAddrs, when set, are a compute edge's public entry
	// addresses with no proxy in front (ADR-20261103163954 §2): 443 is
	// admitted from anywhere to them only, everything else sent to them is
	// dropped, and sshd stays on the node's other addresses behind the
	// provider firewall, never on an address that public DNS names. It
	// replaces the open web ports and takes precedence over
	// PublicInputSourceCIDRs, which the vmmd drop-in sends beside it so that
	// a vmmd without this field stays Cloudflare-only rather than open.
	PublicEntryAddrs []netip.Addr

	// PublicEntryNoHTTP closes port 80 on PublicEntryAddrs, for a node whose
	// edge runs no redirect listener (faas_edge_http_redirect off). The zero
	// value keeps 80 open for the redirect to HTTPS (ADR-20261127170000).
	PublicEntryNoHTTP bool

	// PeerEntryAddrs are the other compute edges' IPv4 entry addresses
	// (ADR-20261123100000). A guest's call to one on 443 is DNATed to this
	// node's own IPv4 entry address, so app-to-app calls over a public
	// gregale.app URL stay on the node: the edge serves every app, it sees
	// the guest's own bridge address (per-tenant client limits instead of
	// one masqueraded node address shared by every tenant), and the call
	// does not depend on the provider delivering replies between the
	// servers' primary addresses. Rendered only when PublicEntryAddrs has an
	// IPv4 address.
	PeerEntryAddrs []netip.Addr

	// MasqueradeCIDR is the source-address set the postrouting nat chain
	// MASQUERADEs to the host's public IP on its way out PublicIface. Must be
	// the NETWORK form of HostBridgeCIDR (e.g. "10.100.0.0/16", not the host
	// IP ".1" form) — every bridged tenant VM's source falls in this range
	// because pkg/fcvm/alloc.go hands out 10.100.0.2+, never .1 (the
	// allocator reserves slot 0 for the bridge itself). Without this rule
	// the per-netns SNAT translates the guest source to 10.100.x.y, but no
	// root-ns rule rewrites that to the public IP — the public internet
	// has no route back to 10.100.x.y, so every bidirectional flow (TCP /
	// HTTPS / DNS replies) dies at the first SYN-ACK or A-record.
	// Tier-1 of the network roadmap.
	MasqueradeCIDR string

	// MasqueradeCIDR6 is the IPv6 counterpart of MasqueradeCIDR. Defaults
	// to "" so v4-only deployments ship an unchanged ruleset; v6 dual-stack
	// nodes override via host_vars. The renderer emits an
	// `ip6 saddr <CIDR6> oifname <iface> masquerade` sibling on the next
	// line of the postrouting chain so v6 tenant traffic reaches the
	// public internet under the host identity (same threat model as the
	// v4 rule). Byte-for-byte locked with deploy/ansible/roles/nftables/
	// files/policy_nftables.conf.j2; `make egress-check` is the gate.
	MasqueradeCIDR6 string

	// OverlayCIDRs (Mega-PR-B Commit 2) lists the per-host overlay
	// subnets the multi-host mesh uses — e.g. a public-range
	// WireGuard mesh (the operator's `AllowedIPs` from `wg0.conf`)
	// or a public-range VPC CIDR. Two renderer effects:
	//
	//   1. Postrouting chain — for each OverlayCIDRs entry, emit a
	//      MASQUERADE sibling: `ip saddr <overlay> oifname <iface>
	//      masquerade`. Compute-node-originated traffic that travels
	//      out the public IFace still gets the host's public IP.
	//   2. Forward chain — for each OverlayCIDRs entry, emit an
	//      `ip saddr <overlay> accept` rule BETWEEN the per-CIDR
	//      deny block and the broad `iifname BridgeName oifname
	//      PublicIface accept` allow. Compute-to-compute mesh
	//      traffic that arrives bridged from br-tenants would
	//      otherwise hit the §11 RFC1918 deny when the overlay
	//      CIDR lives inside 10/8 — a Tier-1 BLOCKING trap.
	//
	// SAFETY: Render() PANICS if any OverlayCIDRs entry is a
	// subset of any DenySet.Entries.Prefix — an overlay CIDR
	// inside a denied range (RFC1918, link-local, CGNAT, ULA, or
	// any of the §11 catalogue) would silently disable the
	// lateral-movement contract for that overlay. Tailscale
	// (`100.64.0.0/10`) and any WireGuard mesh sitting inside
	// RFC1918 are rejected by this gate; operators must use a
	// public-range overlay (e.g. operator-owned IPs routed over
	// the mesh, or a public-cloud VPC). See Render panic gate.
	OverlayCIDRs []string

	// OperatorExceptions (PR scale-out tier-1 residual Gap #4) is
	// the explicit accept-before-deny list. Each entry is a
	// netip.Prefix the renderer emits as
	// `ip saddr <ex> accept` BETWEEN the established/related
	// accept rule and the per-CIDR deny block on the forward
	// chain — i.e. BEFORE the deny, AFTER the conntrack shortcut.
	// Operators using an RFC1918 overlay (e.g. 10.42.0.0/24)
	// declare the exception here AND enable the
	// manifest-level `danger_accept_rfc1918_lateral_movement`
	// flag (the flag's name itself enforces the safety in code
	// review). Empty by default — single-host dev keeps the
	// legacy "deny wins on RFC1918" posture byte-identical.
	OperatorExceptions []netip.Prefix

	// StaticEgressRules (ADR-119 redesign) is the per-VM SNAT
	// tuple list the host renderer emits in `chain postrouting`
	// BEFORE the MasqueradeCIDR MASQUERADE rule. Each entry is a
	// (per-VM host IP, customer IP) tuple belonging to one live
	// VM of a static-egress-pinned app. The Renderer emits:
	//
	//   ip saddr <PerVMHostIP> oifname <PublicIface> snat to <CustomerIP>
	//
	// ORDERING: emitted BEFORE the broad MASQUERADE because
	// nftables NAT is first-match + terminal — once the broad
	// MASQUERADE rewrites the source, the specific SNAT never
	// fires. This is the BLOCKING bug the PR-997 per-netns design
	// had (the per-netns SNAT was placed AFTER the per-netns
	// MASQUERADE and was dead code).
	//
	// OWNERSHIP: vmmd's manager populates this slice on every
	// cache mutation (Wake, Teardown, drift, SIGHUP-reload of
	// the operator bundle). The renderer is a pure function of
	// the struct. Empty slice = zero SNAT rules emitted, which
	// is the byte-identical pre-ADR-119 output for hosts that
	// have no static-egress-pinned apps.
	StaticEgressRules []StaticEgressRule

	// AgentEgressIface is the agent tunnel's interface (wg-agent,
	// ADR-20261117185346); empty keeps agent VMs on the tenant path.
	// AgentEgressRules are its live agent VMs: each one's bridged traffic
	// is marked, accepted only out of AgentEgressIface, dropped anywhere
	// else, and source-NATed to the VM's own agent tunnel address.
	AgentEgressIface string
	AgentEgressRules []AgentEgressRule

	// AgentGatewayUplink is a node-placed agent gateway's uplink
	// (ADR-20261117185346 amendment 2026-12-06): the host end of the veth
	// out of the gateway's namespace and the link's prefix. Its traffic is
	// forwarded to PublicIface after every deny and masqueraded to the
	// node's address, the path agentproxyd dials out on. Nil renders none.
	AgentGatewayUplink *LocalUplink
	// AgentGatewayDedicated are the dedicated sandbox egress addresses
	// routed into the node-placed gateway's namespace (ADR-20261220090000
	// §5). Their traffic is forwarded from the uplink to PublicIface after
	// every deny, and leaves unmasqueraded, from its own address. Rendered
	// only with AgentGatewayUplink.
	AgentGatewayDedicated []netip.Addr

	// SMTPAllowlistRules is the host-layer exception list for outbound
	// submission traffic. Each rule is scoped to one VM host-side source
	// address and an explicit destination CIDR set. Rules are rendered
	// after the internal/private deny entries and before the universal
	// SMTP drop, so deny precedence is never bypassed. Only ports 465 and
	// 587 are accepted; port 25 remains blocked for every tenant.
	SMTPAllowlistRules []SMTPAllowlistRule

	// ServiceTCP renders the host half of private TCP service addressing
	// (ADR-576). Nil renders nothing, keeping the pre-ADR-576 ruleset.
	ServiceTCP *ServiceTCPHostPolicy

	// DatabaseRoute renders the host half of the managed-database route
	// (ADR-1027). Nil renders nothing.
	DatabaseRoute *DatabaseRouteHostPolicy
}

// DatabaseRouteHostPolicy is the host side of the managed-database route
// (ADR-1027). Guest TCP to Address on DatabaseRoutePort reaches the bridge
// already masqueraded to the instance's host IP; the nat prerouting chain
// sends it to the forwarder on the bridge, which relays it to pgproxyd. The
// forward chain drops anything else addressed to Address so it never leaves
// the host.
type DatabaseRouteHostPolicy struct {
	Address netip.Addr
	// BridgeIP is the tenant-bridge address the forwarder binds.
	BridgeIP netip.Addr
	// ProxyPort is the forwarder's reserved bridge port.
	ProxyPort int
}

// NewDatabaseRouteHostPolicy returns the host policy for one tenant bridge.
func NewDatabaseRouteHostPolicy(address, bridgeIP netip.Addr, proxyPort int) *DatabaseRouteHostPolicy {
	return &DatabaseRouteHostPolicy{Address: address, BridgeIP: bridgeIP, ProxyPort: proxyPort}
}

// validate panics on a policy that would capture or leak traffic.
func (p *DatabaseRouteHostPolicy) validate(masquerade netip.Prefix, overlays []string, service *ServiceTCPHostPolicy) {
	if !p.Address.Is4() || masquerade.Contains(p.Address) {
		panic(fmt.Sprintf("netns: HostPolicy.Render: DatabaseRoute.Address %s must be IPv4 outside MasqueradeCIDR %s", p.Address, masquerade))
	}
	if !p.BridgeIP.Is4() || !masquerade.Contains(p.BridgeIP) {
		panic(fmt.Sprintf("netns: HostPolicy.Render: DatabaseRoute.BridgeIP %s is not inside MasqueradeCIDR %s", p.BridgeIP, masquerade))
	}
	for _, raw := range overlays {
		if overlay, err := netip.ParsePrefix(strings.TrimSpace(raw)); err == nil && overlay.Contains(p.Address) {
			panic(fmt.Sprintf("netns: HostPolicy.Render: DatabaseRoute.Address %s is inside overlay %s", p.Address, overlay))
		}
	}
	if service != nil && service.AddressCIDR.Contains(p.Address) {
		panic(fmt.Sprintf("netns: HostPolicy.Render: DatabaseRoute.Address %s is inside the service block %s", p.Address, service.AddressCIDR))
	}
	if p.ProxyPort < 1 || p.ProxyPort > 65535 || p.ProxyPort == DatabaseRoutePort {
		panic(fmt.Sprintf("netns: HostPolicy.Render: DatabaseRoute has invalid proxy port %d", p.ProxyPort))
	}
	if service != nil && (p.ProxyPort == service.ProxyPort || slices.Contains(service.HTTPPorts, p.ProxyPort)) {
		panic(fmt.Sprintf("netns: HostPolicy.Render: DatabaseRoute.ProxyPort %d collides with a service listener", p.ProxyPort))
	}
}

// ServiceTCPHostPolicy is the host side of private TCP service addressing
// (ADR-576). Guest connections to AddressCIDR reach the bridge already
// masqueraded to the instance's host IP. The nat prerouting chain sends the
// HTTP service ports to the bridge HTTP service proxy (the Host header still
// names the service) and every other TCP port to the service TCP proxy,
// which recovers the original destination with SO_ORIGINAL_DST. The forward
// chain drops anything else addressed to the block so it never leaves the
// host.
type ServiceTCPHostPolicy struct {
	AddressCIDR netip.Prefix
	// BridgeIP is the tenant-bridge address the service listeners bind.
	BridgeIP netip.Addr
	// HTTPPorts stay on the HTTP service mesh. 443 belongs here only on a
	// node whose private HTTPS listener is configured; otherwise a guest
	// could reach whatever else binds the host's :443.
	HTTPPorts []int
	// ProxyPort is the service TCP proxy's reserved bridge port.
	ProxyPort int
}

// NewServiceTCPHostPolicy returns the host policy for one tenant bridge.
// httpsEnabled mirrors whether the private HTTPS service listener is staged.
func NewServiceTCPHostPolicy(addressCIDR netip.Prefix, bridgeIP netip.Addr, proxyPort int, httpsEnabled bool) *ServiceTCPHostPolicy {
	ports := []int{LegacyServiceProxyPort, ServiceProxyPort}
	if httpsEnabled {
		ports = append([]int{ServiceProxyHTTPSPort}, ports...)
	}
	return &ServiceTCPHostPolicy{AddressCIDR: addressCIDR.Masked(), BridgeIP: bridgeIP, HTTPPorts: ports, ProxyPort: proxyPort}
}

// validate panics on a policy that would capture or leak traffic: the same
// fail-at-the-site posture as the other Render gates.
func (p *ServiceTCPHostPolicy) validate(masquerade netip.Prefix, overlays []string) {
	if !p.AddressCIDR.IsValid() || !p.AddressCIDR.Addr().Is4() {
		panic(fmt.Sprintf("netns: HostPolicy.Render: ServiceTCP.AddressCIDR %s is not an IPv4 prefix", p.AddressCIDR))
	}
	if !p.BridgeIP.Is4() || !masquerade.Contains(p.BridgeIP) {
		panic(fmt.Sprintf("netns: HostPolicy.Render: ServiceTCP.BridgeIP %s is not inside MasqueradeCIDR %s", p.BridgeIP, masquerade))
	}
	if p.AddressCIDR.Overlaps(masquerade) {
		panic(fmt.Sprintf("netns: HostPolicy.Render: ServiceTCP.AddressCIDR %s overlaps MasqueradeCIDR %s", p.AddressCIDR, masquerade))
	}
	for _, raw := range overlays {
		if overlay, err := netip.ParsePrefix(strings.TrimSpace(raw)); err == nil && p.AddressCIDR.Overlaps(overlay) {
			panic(fmt.Sprintf("netns: HostPolicy.Render: ServiceTCP.AddressCIDR %s overlaps overlay %s", p.AddressCIDR, overlay))
		}
	}
	if len(p.HTTPPorts) == 0 {
		panic("netns: HostPolicy.Render: ServiceTCP.HTTPPorts is empty; HTTP service calls by address would reach the TCP proxy")
	}
	for _, port := range append([]int{p.ProxyPort}, p.HTTPPorts...) {
		if port < 1 || port > 65535 {
			panic(fmt.Sprintf("netns: HostPolicy.Render: ServiceTCP has invalid TCP port %d", port))
		}
	}
	if slices.Contains(p.HTTPPorts, p.ProxyPort) {
		panic(fmt.Sprintf("netns: HostPolicy.Render: ServiceTCP.ProxyPort %d is also an HTTP port", p.ProxyPort))
	}
}

// StaticEgressRule (ADR-119 redesign) is one (per-VM host IP →
// customer IP) SNAT tuple the host renderer emits in
// `chain postrouting` BEFORE the broad MASQUERADE rule.
//
// PerVMHostIP is the live instance's namespace veth address: the source
// produced by its guest MASQUERADE. CustomerIP is the operator-provisioned
// public address. Concurrent instances have separate sources and share the
// app's CustomerIP. Specific SNAT matches precede the subnet MASQUERADE.
//
// AccountID and AppID are metadata written to the rule's
// trailing comment so `nft list ruleset` is self-documenting
// for operators and the future nagios/metric panels. The
// renderer does not branch on them.
// AgentEgressRule is one live agent VM on the agent tunnel: its host-side
// lease address and its own address in this node's slice.
// LocalUplink is a local network namespace's way out: its host-side
// interface and the link's prefix.
type LocalUplink struct {
	Iface  string
	Prefix netip.Prefix
	// Prefix6 is the link's IPv6 prefix when the gateway carries IPv6
	// (ADR-20261213134629 amendment 2026-12-18); invalid renders none.
	Prefix6 netip.Prefix
}

type AgentEgressRule struct {
	PerVMHostIP netip.Addr
	AgentIP     netip.Addr
	// PerVMHostIP6 and AgentIP6 are the VM's per-VM IPv6 host address and
	// its IPv6 tunnel address, when it has IPv6 through the gateway
	// (ADR-20261213134629 amendment 2026-12-18). Both or neither.
	PerVMHostIP6 netip.Addr
	AgentIP6     netip.Addr
	AccountID    string
	SandboxID    string
}

type StaticEgressRule struct {
	PerVMHostIP netip.Addr
	CustomerIP  netip.Addr
	AccountID   string
	AppID       string
}

// SMTPAllowlistRule permits authenticated SMTP submission from one live
// tenant VM to explicitly allowlisted IPv4 destinations. SourceIP is the
// VM's host-side lease address, which scopes the exception to that app's
// instance at the host firewall layer.
type SMTPAllowlistRule struct {
	SourceIP     netip.Addr
	Destinations []netip.Prefix
	AccountID    string
	AppID        string
}

// PrivateInputAllowRule permits a bounded set of TCP services from one
// trusted fleet CIDR. It represents the same provider-neutral contract as
// faas_control_plane_allowed_cidrs/ports in the Ansible nftables template.
type PrivateInputAllowRule struct {
	Source netip.Prefix
	Ports  []int
}

// tenantHairpinTCPPorts are the public-edge ports a guest may open on any
// host address, so an app can call a platform app through a public hostname
// that resolves to this node (ADR-20261020123000).
var tenantHairpinTCPPorts = []int{80, 443}

// tenantBridgeDNSPorts are the resolvers on the bridge address, and
// tenantBridgeTCPPorts the proxies there: every port some VM's own firewall
// admits to that address, and the ones the nat rules below send calls to.
// 443, the private HTTPS proxy, is a hairpin port already. The Ansible
// template lists the same ports (ADR-20261224101500).
var (
	tenantBridgeDNSPorts = []int{
		ServiceDiscoveryDNSPort, RehearsalServiceDiscoveryDNSPort, SandboxRegistriesDNSPort, SandboxWebDNSPort,
	}
	tenantBridgeTCPPorts = append(slices.Clone(tenantBridgeDNSPorts),
		LegacyServiceProxyPort, ServiceProxyPort, api.ServiceTCPProxyPort, api.DatabaseRouteProxyPort,
		rehearsalObjectProxyPort, api.EnvironmentBranchObjectRelayPort)
)

// hostNDTypes are the neighbor discovery messages the host accepts on its
// public interface: its own IPv6 needs them, and neighbor advertisements are
// not conntrack-tracked. Router advertisements stay dropped (hosts configure
// IPv6 statically) and ICMPv6 errors for real flows already pass as
// ct related, so neither is listed. Echo requests stay dropped like IPv4's.
const hostNDTypes = "nd-neighbor-solicit, nd-neighbor-advert"

// DefaultHostPolicy is the platform-wide host nftables policy. Source of
// truth for the deny-lists per spec §11. Do not inline these values
// anywhere — every consumer of the host ruleset goes through HostPolicy and
// this var.
var DefaultHostPolicy = HostPolicy{
	BridgeName:  TenantBridge, // br-tenants (config.go) — single source of truth.
	PublicIface: "eth0",
	DenySet:     NewDefaultDenySet(),

	InputAllowTCPPorts: []int{22, 80, 443},

	// Tenant source CIDR the postrouting nat chain MASQUERADEs. Network
	// form of HostBridgeCIDR — every bridged tenant VM's host-side IP
	// (10.100.x.y, x.y ≥ 0.2) falls in this range; the bridge IP (.1) is
	// ruled out by the allocator in pkg/fcvm/alloc.go, so this CIDR
	// exactly matches "tenant-originated, not the host" once routed out
	// PublicIface. See HostPolicy.MasqueradeCIDR doc for why this exists.
	MasqueradeCIDR: "10.100.0.0/16",
}

// ActiveHostPolicy is the runtime host nftables policy — the mutable
// that vmmd's egress watcher (cmd/vmmd/egress_watcher.go) reads on
// every SIGHUP-driven reload AND on every cache mutation (Wake /
// Teardown / drift). Render() is called against this var, not the
// package-level DefaultHostPolicy, so a live update to the static-
// egress rule list (e.g. an app's per-VM host IP being added on
// Wake) ships without an operator restart.
//
// Initial value is the same as DefaultHostPolicy; the watcher
// uses ActiveHostPolicy.Render() to drive the staged-reload
// pipeline. Pre-ADR-119 watchpaths hard-coded DefaultHostPolicy.
// Render() directly — that path was always read-only and never
// reflected per-VM live state. The redesign now reads the
// mutable, which the vmmd Manager mutates on every cache event
// the same way it mutates the bridge alias set.
//
// Concurrency: the value is replaced-by-swap (the watcher takes
// a snapshot of the pointer before calling Render — see
// liveHostPolicy in cmd/vmmd/egress_watcher.go). The Render
// method itself is a pure function of the struct value, so a
// snapshot guarantees a consistent ruleset for one reload.
// Replace-by-swap is preferred over fine-grained locking on
// individual fields because the watcher reloads are infrequent
// (one per cache event) and the swap is a single pointer copy.
//
// Initial pointer holds a copy of DefaultHostPolicy; subsequent
// updates use SwapActiveHostPolicy (read by the watcher via
// ActiveHostPolicyForRender).
var ActiveHostPolicy = &DefaultHostPolicy

// SwapActiveHostPolicy atomically replaces the active host
// policy with next. The watcher reads the new pointer on the
// next Render cycle. The next argument is taken by value so
// the caller can compose a fresh struct without aliasing an
// in-flight read.
func SwapActiveHostPolicy(next HostPolicy) {
	activeHostPolicyPtr.Store(&next)
}

// ActiveHostPolicyForRender returns the current pointer to the
// active host policy. The watcher reads this BEFORE calling
// Render, so the renderer sees a consistent snapshot for the
// lifetime of one reload. Callers MUST NOT mutate the returned
// pointer's value — use SwapActiveHostPolicy to install a new
// value.
func ActiveHostPolicyForRender() *HostPolicy {
	return activeHostPolicyPtr.Load()
}

// activeHostPolicyPtr is the canonical atomic backing store
// for ActiveHostPolicy. The package-level `ActiveHostPolicy`
// var above is the initial-value alias (not the live source);
// production reads MUST go through ActiveHostPolicyForRender.
var activeHostPolicyPtr atomic.Pointer[HostPolicy]

// init makes the atomic pointer match the package-level initial
// value. Called once at package init.
func init() {
	activeHostPolicyPtr.Store(&DefaultHostPolicy)
}

// OverlayCIDRError is returned by ValidateOverlayCIDRs when an
// overlay entry sits inside a DenySet entry. Both the overlay
// prefix and the deny entry that swallowed it are recorded so the
// operator can pick a non-overlapping CIDR without re-reading the
// spec. Used by HostPolicy.Render (which converts the error into a
// panic — the renderer runs late in boot after SIGHUP-driven policy
// reloads; the panic surfaces immediately at the failure site) AND
// by cmd/vmmd/config.go::LoadConfig (which converts the error into
// a startup-time config error so the operator sees the message
// before any SIGHUP-driven reload, instead of crash-looping
// vmmd on a pg_notify EgressPolicyChanged).
//
// Mega-PR-B review M3: a single validator shared by the config
// loader and the renderer is the only way to keep the two
// checks byte-equivalent — the renderer can't catch what the
// loader already let through, and the loader can't catch what
// the renderer later panics on. The struct + Error() here is
// the load-bearing shared shape.
type OverlayCIDRError struct {
	Index   int          // index into the operator's CIDR slice
	Overlay netip.Prefix // the operator-supplied overlay CIDR
	Deny    netip.Prefix // the DenySet entry the overlay is a subset of
	DenySrc string       // SourceADR of the swallowed deny entry (spec §11, ADR-NNN, RFC-NNN)
}

// Error renders the operator-facing message. Format is stable
// (operators grep on "subset of deny entry"); the panic / startup-
// error sites pass it through verbatim.
func (e *OverlayCIDRError) Error() string {
	return fmt.Sprintf(
		"netns: OverlayCIDRs[%d]=%s is a subset of deny entry %s "+
			"(source: %s) — an accept-before-deny rule would silently "+
			"disable the lateral-movement contract. Pick an overlay CIDR "+
			"that sits outside the §11 deny list.",
		e.Index, e.Overlay, e.Deny, e.DenySrc)
}

// ValidateOverlayCIDRs walks a slice of CIDR strings (the same
// shape HostPolicy.OverlayCIDRs and cmd/vmmd.config.go.
// ComputeNodeConfig.OverlayCIDR share) and rejects any entry that
// is a subset of any deny entry. Returns nil on success or the
// first *OverlayCIDRError found.
//
// Empty input is valid (single-host dev). A malformed CIDR
// returns a plain error (parse failures are operator typos, not
// security events). The same isSubset helper HostPolicy.Render
// uses is the load-bearing check (range-based; survives
// /23-vs-/24 and v4-vs-v6 edges — see the isSubset doc comment).
//
// Mega-PR-B review M3.
//
// PR scale-out tier-1 residual (Gap #4): this function remains the
// canonical "requireNotInDeny" validator for the overlay CIDR path.
// The deny-set exception path is gated behind a separate function
// (ValidateCIDRsAgainstDenySet with requireNotInDeny=false) — the
// two callers (overlay auto-detect + RFC1918 exception) cannot
// silently bypass each other.
func ValidateOverlayCIDRs(cidrs []string, deny DenySet) error {
	return ValidateCIDRsAgainstDenySet(cidrs, deny, true)
}

// ValidateCIDRsAgainstDenySet is the Gap #4 general validator.
//
// When requireNotInDeny is true, behavior matches the original
// ValidateOverlayCIDRs: every entry must NOT be a subset of any
// deny entry. Any subset match returns *OverlayCIDRError.
//
// When requireNotInDeny is false, the caller has explicitly
// authorised the lateral-movement cost (the manifest flag
// `danger_accept_rfc1918_lateral_movement: true` is set). The
// function returns nil for any valid CIDR; the renderer emits
// accept-before-deny rules for each entry. The flag + the deny
// exception are paired at the DB CHECK constraint level so a
// missing-flag path cannot silently widen the surface.
//
// Empty input is valid in both modes (no exception = legacy
// behavior). Malformed CIDRs return a plain error in both modes.
func ValidateCIDRsAgainstDenySet(cidrs []string, deny DenySet, requireNotInDeny bool) error {
	for i, cidrStr := range cidrs {
		prefix, err := netip.ParsePrefix(cidrStr)
		if err != nil {
			return fmt.Errorf("netns: OperatorExceptions[%d] %q: %w", i, cidrStr, err)
		}
		if !requireNotInDeny {
			continue
		}
		for _, e := range deny.Entries {
			if isSubset(prefix, e.Prefix) {
				return &OverlayCIDRError{
					Index:   i,
					Overlay: prefix,
					Deny:    e.Prefix,
					DenySrc: e.SourceADR,
				}
			}
		}
	}
	return nil
}

// Render produces the full /etc/nftables.conf body, including the shebang
// line (so the file is exec'd directly by `nft -f`) and a `flush ruleset`
// to clear any prior rules before loading ours.
//
// The shape is intentionally close to the existing ansible-side ruleset: a
// single `table inet faas` with three chains (input, forward, output). The
// input and forward chains both default-drop; the output chain accept-only
// (the host itself reaches anywhere; egress policy is FOR the tenant VMs, not
// for vmmd's own outbound).
//
// Order matters in `forward`: the §11 denylist MUST come BEFORE the
// `iifname BridgeName oifname PublicIface accept` allow, otherwise bridged
// tenant traffic matches the broad allow on its first rule and never
// reaches the SMTP / RFC1918 / IPv6 drops (nftables is first-match).
// The per-netns chain (`pkg/netns/config.go::NftCommands`) is the primary
// block at the guest-originated layer; this host-side ordering is
// defense-in-depth so a misconfigured or bypassed netns chain still
// fails closed at the host layer. `ct state established,related accept`
// stays first so replies on published connections survive — a reply on
// a published connection's daddr ∈ 10.100.0.0/16 ⊂ 10.0.0.0/8 would
// otherwise hit the new RFC1918 drop. v4 deny must stay directly above
// v6 deny — see ADR-023.
func (h HostPolicy) Render() string {
	if h.BridgeName == "" || h.PublicIface == "" || h.MasqueradeCIDR == "" {
		// Hard fail rather than render a broken ruleset. Concretely, an
		// empty MasqueradeCIDR would emit `ip saddr  oifname "eth0"
		// masquerade` — invalid nft(8) syntax (`saddr` requires an
		// argument) that `nft -f` rejects outright. The ruleset would
		// never load; we'd ship a box that fails open at the egress
		// layer. The forward/input empty-field paths silently drop
		// everything once loaded — equally broken, also panic-worthy.
		panic("netns: HostPolicy.Render: BridgeName, PublicIface, and MasqueradeCIDR are required")
	}

	// Mega-PR-B Commit 2 panic gate (delegated to ValidateOverlayCIDRs
	// so cmd/vmmd/config.go::LoadConfig and HostPolicy.Render share
	// exactly one range-based subset check — see M3 doc at the
	// validator). This remains the load-bearing last-line-of-defense
	// for programmatic misuse (a future caller could mutate
	// HostPolicy.OverlayCIDRs post-LoadConfig and bypass the
	// startup-time check); panic surfaces at the failure site so
	// SIGHUP-driven EgressPolicyChanged reloads can't crash-loop
	// silently.
	if err := ValidateOverlayCIDRs(h.OverlayCIDRs, h.DenySet); err != nil {
		panic(fmt.Sprintf("netns: HostPolicy.Render: %v", err))
	}

	// Static rules match the real per-instance source. They deliberately
	// overlap the broad masquerade prefix and precede that fallback rule.
	masqPrefix, masqErr := netip.ParsePrefix(h.MasqueradeCIDR)
	if masqErr != nil {
		panic(fmt.Sprintf("netns: HostPolicy.Render: MasqueradeCIDR %q unparseable: %v", h.MasqueradeCIDR, masqErr))
	}
	for _, r := range h.StaticEgressRules {
		if !r.PerVMHostIP.Is4() || !r.CustomerIP.Is4() {
			panic(fmt.Sprintf("netns: HostPolicy.Render: StaticEgressRules has invalid PerVMHostIP for app=%s account=%s", r.AppID, r.AccountID))
		}
	}
	if u := h.AgentGatewayUplink; u != nil && (u.Iface == "" || !u.Prefix.IsValid() || (u.Prefix6.IsValid() && !u.Prefix6.Addr().Is6())) {
		panic("netns: HostPolicy.Render: AgentGatewayUplink needs an interface and a prefix")
	}
	if len(h.AgentEgressRules) > 0 && h.AgentEgressIface == "" {
		panic("netns: HostPolicy.Render: AgentEgressRules without AgentEgressIface")
	}
	for _, r := range h.AgentEgressRules {
		if !r.PerVMHostIP.Is4() || !r.AgentIP.Is4() || r.PerVMHostIP6.IsValid() != r.AgentIP6.IsValid() ||
			(r.PerVMHostIP6.IsValid() && (!r.PerVMHostIP6.Is6() || !r.AgentIP6.Is6())) {
			panic(fmt.Sprintf("netns: HostPolicy.Render: AgentEgressRules has an invalid address for sandbox=%s account=%s", r.SandboxID, r.AccountID))
		}
	}
	for _, r := range h.SMTPAllowlistRules {
		if !r.SourceIP.IsValid() || !r.SourceIP.Is4() {
			panic(fmt.Sprintf("netns: HostPolicy.Render: SMTPAllowlistRules has invalid IPv4 SourceIP for app=%s account=%s", r.AppID, r.AccountID))
		}
		for _, p := range r.Destinations {
			if !p.IsValid() || !p.Addr().Is4() || p.Bits() == 0 {
				panic(fmt.Sprintf("netns: HostPolicy.Render: SMTPAllowlistRules has invalid destination %s for app=%s account=%s", p, r.AppID, r.AccountID))
			}
		}
	}
	for _, p := range h.PublicInputSourceCIDRs {
		if !p.IsValid() {
			panic("netns: HostPolicy.Render: PublicInputSourceCIDRs has invalid source prefix")
		}
	}
	for _, a := range h.PublicEntryAddrs {
		if !a.IsValid() || a.Zone() != "" || a.Is4In6() {
			panic("netns: HostPolicy.Render: PublicEntryAddrs has an invalid, zoned or IPv4-mapped address")
		}
	}
	for _, a := range h.PeerEntryAddrs {
		if !a.IsValid() || !a.Is4() || slices.Contains(h.PublicEntryAddrs, a) {
			panic("netns: HostPolicy.Render: PeerEntryAddrs must be IPv4 addresses other than this node's entry addresses")
		}
	}
	for _, r := range h.PrivateInputAllowRules {
		if !r.Source.IsValid() {
			panic("netns: HostPolicy.Render: PrivateInputAllowRules has invalid source prefix")
		}
		if len(r.Ports) == 0 {
			panic(fmt.Sprintf("netns: HostPolicy.Render: PrivateInputAllowRules[%s] has no ports", r.Source))
		}
		for _, port := range r.Ports {
			if port < 1 || port > 65535 {
				panic(fmt.Sprintf("netns: HostPolicy.Render: PrivateInputAllowRules[%s] has invalid TCP port %d", r.Source, port))
			}
		}
	}

	if h.ServiceTCP != nil {
		h.ServiceTCP.validate(masqPrefix, h.OverlayCIDRs)
	}
	if h.DatabaseRoute != nil {
		h.DatabaseRoute.validate(masqPrefix, h.OverlayCIDRs, h.ServiceTCP)
	}

	denyPorts := h.DenySet.SMTPPortsCommaSet()
	allowPorts := joinInts(h.InputAllowTCPPorts, ",")

	var b strings.Builder
	b.WriteString("#!/usr/sbin/nft -f\n")
	b.WriteString("# onebox-faas nftables.conf (spec §7, §11)\n")
	b.WriteString("# Managed by Gregale Ansible; do not edit on the host.\n")
	b.WriteString("# Tenant egress denylist — SMTP, RFC1918, link-local, metadata.\n")
	b.WriteString("# Tap proxy NAT — used by gatewayd-internal for outbound guest traffic.\n")
	b.WriteString("\n")
	b.WriteString("flush ruleset\n")
	b.WriteString("\n")
	b.WriteString("table inet faas {\n")
	// PR-E: pre-declare every per-CIDR drop counter at table scope so
	// the forward-chain rules below can reference them by name. The
	// table is `inet faas` (combined v4 + v6 family), so a single
	// pre-declaration suffices. Same rationale as the per-netns
	// counter declarations in Config.NftCommands (config.go); without
	// the pre-declaration, nft v1.0.x rejects the rule's `counter name`
	// reference and v1.1.x silently ignores the counter. The vmmd
	// scrape adapter reads these names via `nft list counters` and
	// surfaces per-CIDR drops on <daemon>_egress_deny_total{cidr,family}.
	for _, e := range h.DenySet.Entries {
		fmt.Fprintf(&b, "  counter %s {}\n", e.CounterName)
	}
	for _, family := range publicEntryFamilies(h.PublicEntryAddrs) {
		writePublicEntrySets(&b, family, publicEntryProxies(h.PublicInputSourceCIDRs, family))
	}
	if h.TenantEgressIface != "" && len(h.StaticEgressRules) > 0 {
		b.WriteString("  chain static_egress_route {\n")
		b.WriteString("    type filter hook prerouting priority mangle; policy accept;\n")
		for _, r := range h.StaticEgressRules {
			fmt.Fprintf(&b, "    iifname %q ip saddr %s meta mark set meta mark | %#x\n", h.BridgeName, r.PerVMHostIP, StaticEgressRoutingMark)
		}
		b.WriteString("  }\n")
	}
	if len(h.AgentEgressRules) > 0 {
		b.WriteString("  chain agent_egress_route {\n")
		b.WriteString("    type filter hook prerouting priority mangle; policy accept;\n")
		for _, r := range h.AgentEgressRules {
			fmt.Fprintf(&b, "    iifname %q ip saddr %s meta mark set meta mark | %#x\n", h.BridgeName, r.PerVMHostIP, AgentEgressRoutingMark)
			if r.PerVMHostIP6.IsValid() {
				fmt.Fprintf(&b, "    iifname %q ip6 saddr %s meta mark set meta mark | %#x\n", h.BridgeName, r.PerVMHostIP6, AgentEgressRoutingMark)
			}
		}
		b.WriteString("  }\n")
	}
	if len(h.PrivateNetworkBridges) > 0 {
		// br_netfilter can pass bridged IPv4 through the root conntrack
		// domain. Keep overlapping account tuples out of that shared domain;
		// per-VM and account-router namespaces enforce their own policies.
		b.WriteString("  chain private_fabric_raw {\n")
		b.WriteString("    type filter hook prerouting priority raw; policy accept;\n")
		for _, bridge := range h.PrivateNetworkBridges {
			fmt.Fprintf(&b, "    iifname %q notrack\n", bridge)
		}
		b.WriteString("  }\n")
	}
	b.WriteString("  chain input {\n")
	b.WriteString("    type filter hook input priority 0; policy drop;\n")
	// A blocked source is cut off on the entry addresses before the
	// established accept, so its open connections stop too.
	for _, a := range h.PublicEntryAddrs {
		family := addrFamily(a)
		fmt.Fprintf(&b, "    %s daddr %s %s saddr @public_block_%s counter drop comment %q\n",
			family, a, family, publicEntrySetSuffix(family), "public entry block list")
	}
	b.WriteString("    ct state established,related accept\n")
	b.WriteString("    iif lo accept\n")
	// A guest reaches the host only where platform services listen: the
	// proxies and resolvers on the bridge IP, the public edge for hairpin
	// calls, and ICMP. The per-netns chain narrows the bridge ports to the
	// ones that guest may use; this list holds if that chain fails. The drop
	// keeps bridge traffic from the public and source-CIDR rules below
	// (spec §11, ADR-20261020123000, ADR-20261224101500).
	fmt.Fprintf(&b, "    iifname %q ip daddr %s tcp dport { %s } accept\n", h.BridgeName, h.MasqueradeCIDR, joinInts(tenantBridgeTCPPorts, ","))
	fmt.Fprintf(&b, "    iifname %q ip daddr %s udp dport { %s } accept\n", h.BridgeName, h.MasqueradeCIDR, joinInts(tenantBridgeDNSPorts, ","))
	if len(h.AgentEgressRules) > 0 {
		// An agent VM's web calls reach the edge through agentproxyd only,
		// which enforces its rules (agentEdgeDetour). Any other address of
		// this host would be a way round them.
		fmt.Fprintf(&b, "    iifname %q meta mark & %#x == %#x tcp dport { %s } drop comment %q\n", h.BridgeName,
			AgentEgressRoutingMark, AgentEgressRoutingMark, joinInts(tenantHairpinTCPPorts, ","), "faas agent egress only via the agent tunnel")
	}
	fmt.Fprintf(&b, "    iifname %q tcp dport { %s } accept\n", h.BridgeName, joinInts(tenantHairpinTCPPorts, ","))
	fmt.Fprintf(&b, "    iifname %q meta l4proto { icmp, ipv6-icmp } accept\n", h.BridgeName)
	fmt.Fprintf(&b, "    iifname %q drop\n", h.BridgeName)
	// The host's own IPv6 needs neighbor discovery on its public interface:
	// without it the gateway's advertisements drop under policy drop and IPv6
	// egress dies once the neighbor cache is flushed (2026-12-03: every Neon
	// connect waited ~9 s for v6 to time out). Only the public interface, so
	// tenant bridges (br-tenants, private networks) never reach the host's
	// neighbor cache; hop limit 255 proves on-link origin (RFC 4861), and MLD
	// queries from the link keep solicited-node membership alive on snooping
	// switches.
	fmt.Fprintf(&b, "    iifname %q icmpv6 type { %s } ip6 hoplimit 255 accept comment %q\n", h.PublicIface, hostNDTypes, "host IPv6 neighbor discovery")
	fmt.Fprintf(&b, "    iifname %q icmpv6 type mld-listener-query ip6 saddr fe80::/10 accept comment %q\n", h.PublicIface, "host IPv6 multicast listener queries")
	// A node-placed agent gateway's IPv6 uplink needs neighbor discovery on
	// its host end too: without it the gateway namespace never resolves the
	// host's address, so the gateway proxy reaches nothing over IPv6 and a
	// sandbox browser, which prefers IPv6, fails (2026-12-21, bhs-2 and
	// bhs-3: ERR_CONNECTION_CLOSED). IPv4 is unaffected: ARP is not filtered
	// here. Only that veth, and only on-link messages (hop limit 255).
	if u := h.AgentGatewayUplink; u != nil && u.Prefix6.IsValid() {
		fmt.Fprintf(&b, "    iifname %q icmpv6 type { %s } ip6 hoplimit 255 accept comment %q\n", u.Iface, hostNDTypes, "faas agent gateway uplink neighbor discovery")
	}
	detour := h.agentEdgeDetour()
	if detour != nil && h.AgentGatewayUplink != nil {
		// agentproxyd's calls to this node's edge. Like the bridge's they
		// skip the public entry's rules, and the edge's own per-address
		// limits apply: the proxy gives each agent VM its own source
		// (agentproxy.EdgeSources).
		fmt.Fprintf(&b, "    iifname %q ip daddr { %s } tcp dport { %s } accept comment %q\n", h.AgentGatewayUplink.Iface,
			joinAddrs(detour.own), joinInts(tenantHairpinTCPPorts, ","), "faas agent gateway to the local edge")
	}
	switch {
	case len(h.PublicEntryAddrs) > 0:
		// The drops come before sshd's accept, so the entry addresses carry
		// 443, and 80 for the redirect to HTTPS, and nothing else.
		for _, a := range h.PublicEntryAddrs {
			writePublicEntryAccept(&b, a, len(publicEntryProxies(h.PublicInputSourceCIDRs, addrFamily(a))) > 0, !h.PublicEntryNoHTTP)
		}
		carries := "public entry carries 80 and 443 only"
		if h.PublicEntryNoHTTP {
			carries = "public entry carries 443 only"
		}
		for _, a := range h.PublicEntryAddrs {
			fmt.Fprintf(&b, "    %s daddr %s drop comment %q\n", addrFamily(a), a, carries)
		}
		b.WriteString("    tcp dport 22 accept                # sshd; provider firewall/IAP applies the source boundary\n")
	case len(h.PublicInputSourceCIDRs) > 0:
		b.WriteString("    tcp dport 22 accept                # sshd; provider firewall/IAP applies the source boundary\n")
		for _, p := range h.PublicInputSourceCIDRs {
			family := "ip"
			if p.Addr().Is6() {
				family = "ip6"
			}
			fmt.Fprintf(&b, "    %s saddr %s tcp dport { 80,443 } accept comment %q\n", family, p, "gateway via Cloudflare")
		}
	default:
		fmt.Fprintf(&b, "    tcp dport { %s } accept     # sshd + gatewayd-public public listener\n", allowPorts)
	}
	for _, r := range h.PrivateInputAllowRules {
		family := "ip"
		if r.Source.Addr().Is6() {
			family = "ip6"
		}
		fmt.Fprintf(&b, "    %s saddr %s tcp dport { %s } accept comment %q\n",
			family, r.Source, joinInts(r.Ports, ", "), "faas private control services")
	}
	b.WriteString("  }\n")
	b.WriteString("\n")
	b.WriteString("  chain forward {\n")
	b.WriteString("    type filter hook forward priority 0; policy drop;\n")
	for _, source := range h.StaticEgressBlockedSources {
		if !source.Is4() {
			panic("netns: invalid blocked static-egress source")
		}
		fmt.Fprintf(&b, "    iifname %q ip saddr %s ct direction original drop comment %q\n", h.BridgeName, source, "faas static egress unprovisioned")
	}
	b.WriteString("    ct state established,related accept\n")
	for _, bridge := range h.PrivateNetworkBridges {
		fmt.Fprintf(&b, "    iifname %q oifname %q accept comment %q\n", bridge, bridge, "faas private fabric L2")
	}
	b.WriteString("\n")
	// PR scale-out tier-1 residual (Gap #4): per-exception accept
	// rules emitted BEFORE the per-CIDR deny block — nftables is
	// first-match, so an exception in 10/8 (e.g. operator's overlay
	// subnet 10.42.0.0/24) MUST take precedence over the matching
	// `ip daddr 10.0.0.0/8 drop`. The deny-set entries stay
	// byte-identical; only the new rules are additive. Gated by
	// the manifest flag `danger_accept_rfc1918_lateral_movement`
	// — operators must explicitly authorize the lateral-movement
	// consequence. Empty OperatorExceptions (single-host dev)
	// emits zero rules; rendered bytes are byte-identical to the
	// pre-Gap-4 output. The `established,related accept` above is
	// placed first so replies on existing flows keep flowing
	// regardless of any exception.
	for _, ex := range h.OperatorExceptions {
		family := familyKeywordV4
		if ex.Addr().Is6() && !ex.Addr().Is4In6() {
			family = familyKeywordV6
		}
		fmt.Fprintf(&b, "    %s saddr %s accept     # operator exception (RFC1918 lateral movement, gated by manifest flag)\n",
			family, ex.String())
	}
	b.WriteString("    # spec §11 denylist — evaluated BEFORE the bridged-tenant broad allow\n")
	b.WriteString("    # so tenant traffic to RFC1918 / SMTP / link-local is actually dropped at\n")
	b.WriteString("    # the host layer; the per-netns chain is the primary block, this is defense\n")
	b.WriteString("    # in depth. PR-E renders ONE RULE per DenySet entry so each CIDR's drop\n")
	b.WriteString("    # count is observable via `nft list counters` (the vmmd scrape adapter\n")
	b.WriteString("    # exposes them as <daemon>_egress_deny_total{cidr,family}). The previous\n")
	b.WriteString("    # aggregate `ip daddr { … } drop` shape produced one anonymous bucket\n")
	b.WriteString("    # for the entire list — useless for the per-tenant / per-CIDR observability\n")
	b.WriteString("    # question.\n")
	for _, e := range h.DenySet.Entries {
		family := familyKeywordV4
		if e.Family == FamilyV6 {
			family = familyKeywordV6
		}
		fmt.Fprintf(&b, "    %s daddr %s counter name %q drop\n",
			family, e.Prefix.String(), e.CounterName)
	}
	if h.ServiceTCP != nil {
		fmt.Fprintf(&b, "    ip daddr %s drop     # ADR-576: service addresses never leave the host\n", h.ServiceTCP.AddressCIDR)
	}
	if h.DatabaseRoute != nil {
		fmt.Fprintf(&b, "    ip daddr %s drop     # ADR-1027: the database route never leaves the host\n", h.DatabaseRoute.Address)
	}
	// Hobby+ SMTP exception: explicit per-app destination CIDRs may use
	// authenticated submission ports. These rules intentionally follow
	// the internal/private deny block and precede the universal SMTP drop.
	// Port 25 is not included and therefore remains blocked everywhere.
	for _, r := range h.SMTPAllowlistRules {
		var v4 []string
		for _, p := range r.Destinations {
			if p.IsValid() && p.Addr().Is4() {
				v4 = append(v4, p.String())
			}
		}
		if len(v4) == 0 {
			continue
		}
		comment := ""
		if r.AccountID != "" || r.AppID != "" {
			comment = fmt.Sprintf("     # account=%s app=%s", r.AccountID, r.AppID)
		}
		fmt.Fprintf(&b, "    iifname %q ip saddr %s ip daddr { %s } tcp dport { 465,587 } accept%s\n",
			h.BridgeName, r.SourceIP.String(), strings.Join(v4, ","), comment)
	}
	fmt.Fprintf(&b, "    tcp dport { %s } drop\n", denyPorts)
	// ADR-20261117185346: an agent VM leaves only through the agent tunnel.
	// After the deny block, so every deny still applies to it, and before
	// the overlay and tenant accepts, so none of them can carry it.
	if len(h.AgentEgressRules) > 0 {
		fmt.Fprintf(&b, "    iifname %q oifname %q tcp flags syn tcp option maxseg size set rt mtu\n", h.BridgeName, h.AgentEgressIface)
	}
	for _, r := range h.AgentEgressRules {
		fmt.Fprintf(&b, "    iifname %q ip saddr %s oifname %q accept\n", h.BridgeName, r.PerVMHostIP, h.AgentEgressIface)
		fmt.Fprintf(&b, "    iifname %q ip saddr %s drop comment %q\n", h.BridgeName, r.PerVMHostIP, "faas agent egress only via the agent tunnel")
		if r.PerVMHostIP6.IsValid() {
			fmt.Fprintf(&b, "    iifname %q ip6 saddr %s oifname %q accept\n", h.BridgeName, r.PerVMHostIP6, h.AgentEgressIface)
			fmt.Fprintf(&b, "    iifname %q ip6 saddr %s drop comment %q\n", h.BridgeName, r.PerVMHostIP6, "faas agent egress only via the agent tunnel")
		}
	}
	// A node-placed agent gateway leaves from the node's address, after the
	// deny block so it reaches no private range either.
	if u := h.AgentGatewayUplink; u != nil {
		fmt.Fprintf(&b, "    iifname %q ip saddr %s oifname %q accept comment %q\n", u.Iface, u.Prefix.Masked(), h.PublicIface, "faas agent gateway uplink")
		if u.Prefix6.IsValid() {
			fmt.Fprintf(&b, "    iifname %q ip6 saddr %s oifname %q accept comment %q\n", u.Iface, u.Prefix6.Masked(), h.PublicIface, "faas agent gateway uplink")
		}
		for _, a := range h.AgentGatewayDedicated {
			if a.Is4() {
				fmt.Fprintf(&b, "    iifname %q ip saddr %s oifname %q accept comment %q\n", u.Iface, a, h.PublicIface, "faas sandbox dedicated egress")
			}
		}
	}
	// Mega-PR-B Commit 2: per-overlay accept rules emitted AFTER the
	// per-CIDR deny block and BEFORE the broad bridged-tenant allow.
	// The deny-set stays identical (lateral-movement contract intact);
	// the overlay-accept rules unblock bridge-to-overlay traffic that
	// would otherwise hit the §11 RFC1918 deny (Tier-1 BLOCKING trap
	// when the overlay CIDR lives inside 10/8). The panic gate above
	// ensures no overlay CIDR is a subset of a deny entry, so the
	// accept rules are *additive* — they cannot silently disable a
	// deny. Empty OverlayCIDRs (single-host dev) emits zero rules;
	// the rendered bytes are byte-identical to the pre-Commit-2 output.
	for _, overlayStr := range h.OverlayCIDRs {
		fmt.Fprintf(&b, "    ip saddr %s accept\n", overlayStr)
	}
	if h.TenantEgressIface != "" {
		for _, r := range h.StaticEgressRules {
			fmt.Fprintf(&b, "    iifname %q ip saddr %s oifname %q accept\n", h.BridgeName, r.PerVMHostIP, h.PublicIface)
		}
		fmt.Fprintf(&b, "    iifname %q oifname %q tcp flags syn tcp option maxseg size set rt mtu\n", h.BridgeName, h.TenantEgressIface)
		fmt.Fprintf(&b, "    iifname %q ip saddr %s oifname %q accept\n", h.BridgeName, h.MasqueradeCIDR, h.TenantEgressIface)
		fmt.Fprintf(&b, "    iifname %q ip saddr != %s oifname %q accept\n", h.BridgeName, h.MasqueradeCIDR, h.PublicIface)
	} else {
		fmt.Fprintf(&b, "    iifname %q oifname %q accept\n", h.BridgeName, h.PublicIface)
	}
	b.WriteString("  }\n")
	b.WriteString("\n")
	b.WriteString("  chain output {\n")
	b.WriteString("    type filter hook output priority 0; policy accept;\n")
	b.WriteString("  }\n")
	b.WriteString("\n")
	peerEntry, hairpinTo := h.peerEntryHairpin()
	if h.ServiceTCP != nil || h.DatabaseRoute != nil || len(peerEntry) > 0 || detour != nil {
		b.WriteString("  chain prerouting {\n")
		b.WriteString("    type nat hook prerouting priority dstnat; policy accept;\n")
		if p := h.ServiceTCP; p != nil {
			ports := slices.Clone(p.HTTPPorts)
			slices.Sort(ports)
			fmt.Fprintf(&b, "    iifname %q ip daddr %s tcp dport { %s } dnat ip to %s\n",
				h.BridgeName, p.AddressCIDR, joinInts(ports, ", "), p.BridgeIP)
			fmt.Fprintf(&b, "    iifname %q ip daddr %s meta l4proto tcp dnat ip to %s:%d\n",
				h.BridgeName, p.AddressCIDR, p.BridgeIP, p.ProxyPort)
		}
		if p := h.DatabaseRoute; p != nil {
			fmt.Fprintf(&b, "    iifname %q ip daddr %s tcp dport %d dnat ip to %s:%d\n",
				h.BridgeName, p.Address, DatabaseRoutePort, p.BridgeIP, p.ProxyPort)
		}
		if detour != nil {
			detour.write(&b, h)
		}
		if len(peerEntry) > 0 {
			fmt.Fprintf(&b, "    iifname %q ip daddr { %s } tcp dport 443 dnat ip to %s\n",
				h.BridgeName, joinAddrs(peerEntry), hairpinTo)
		}
		b.WriteString("  }\n")
		b.WriteString("\n")
	}
	b.WriteString("  chain postrouting {\n")
	b.WriteString("    type nat hook postrouting priority srcnat; policy accept;\n")
	// ADR-119 redesign: per-VM static-egress SNAT rules. Each
	// StaticEgressRules entry is a (per-VM host IP, customer IP)
	// tuple belonging to one live VM of a static-egress-pinned
	// app. The renderer emits ONE rule per tuple, ordered BEFORE
	// the broad MasqueradeCIDR MASQUERADE below because nftables
	// NAT is first-match + terminal — once the broad MASQUERADE
	// rewrites the source, the specific SNAT never sees the
	// rewritten packet. The comment at the end of each rule
	// includes the account_id and app_id so `nft list ruleset`
	// is self-documenting for operators.
	//
	// Match the same lease source that the per-netns MASQUERADE produces.
	for _, r := range h.StaticEgressRules {
		comment := ""
		if r.AccountID != "" || r.AppID != "" {
			comment = fmt.Sprintf("     # account=%s app=%s", r.AccountID, r.AppID)
		}
		fmt.Fprintf(&b, "    ip saddr %s oifname %q snat to %s%s\n",
			r.PerVMHostIP.String(), h.PublicIface, r.CustomerIP.String(), comment)
	}
	// Each agent VM keeps its own agent tunnel address, so the agent gateway
	// can tell VMs apart (ADR-20261117185346 §2).
	for _, r := range h.AgentEgressRules {
		fmt.Fprintf(&b, "    ip saddr %s oifname %q snat to %s     # account=%s sandbox=%s\n",
			r.PerVMHostIP, h.AgentEgressIface, r.AgentIP, r.AccountID, r.SandboxID)
		if r.PerVMHostIP6.IsValid() {
			fmt.Fprintf(&b, "    ip6 saddr %s oifname %q snat ip6 to %s     # account=%s sandbox=%s\n",
				r.PerVMHostIP6, h.AgentEgressIface, r.AgentIP6, r.AccountID, r.SandboxID)
		}
	}
	if u := h.AgentGatewayUplink; u != nil {
		fmt.Fprintf(&b, "    ip saddr %s oifname %q masquerade\n", u.Prefix.Masked(), h.PublicIface)
		if u.Prefix6.IsValid() {
			fmt.Fprintf(&b, "    ip6 saddr %s oifname %q masquerade\n", u.Prefix6.Masked(), h.PublicIface)
		}
	}
	tenantOut := h.PublicIface
	if h.TenantEgressIface != "" {
		tenantOut = h.TenantEgressIface
	}
	fmt.Fprintf(&b, "    ip saddr %s oifname %q masquerade\n", h.MasqueradeCIDR, tenantOut)
	// Mega-PR-B Commit 2: per-overlay MASQUERADE siblings. Each
	// OverlayCIDRs entry produces one MASQUERADE sibling after the
	// bridge CIDR rule, so compute-node-originated overlay traffic
	// that leaves via PublicIface still exits under the host's
	// public IP. Empty OverlayCIDRs emits zero siblings; the
	// rendered bytes are byte-identical to the pre-Commit-2 output.
	for _, overlayStr := range h.OverlayCIDRs {
		fmt.Fprintf(&b, "    ip saddr %s oifname %q masquerade\n", overlayStr, h.PublicIface)
	}
	// IPv6 sibling — emitted only when MasqueradeCIDR6 is non-empty so
	// v4-only deployments ship an unchanged ruleset. The sibling mirrors
	// the v4 rule exactly (same oifname, same nat chain); without it,
	// v6 tenant traffic falls through `policy accept` and reaches the
	// public internet under the tenant's link-local source — a return-
	// routability black hole analogous to the v4 omission.
	if h.MasqueradeCIDR6 != "" && h.TenantEgressIface == "" {
		fmt.Fprintf(&b, "    ip6 saddr %s oifname %q masquerade\n", h.MasqueradeCIDR6, h.PublicIface)
	}
	b.WriteString("  }\n")
	b.WriteString("}\n")
	if h.PublicForwarding {
		b.WriteString(publicForwardPolicyRender())
	}
	return b.String()
}

// joinInts renders a port slice as comma-joined digits: "25,465,587". The
// nftables tcp-dport set syntax is `{ 25,465,587 } drop`.
// addrFamily is the nftables address family keyword for a.
// publicEntryFamilies lists the address families of addrs, IPv4 first, each
// once.
func publicEntryFamilies(addrs []netip.Addr) []string {
	var has4, has6 bool
	for _, a := range addrs {
		has4 = has4 || a.Is4()
		has6 = has6 || a.Is6()
	}
	var out []string
	if has4 {
		out = append(out, "ip")
	}
	if has6 {
		out = append(out, "ip6")
	}
	return out
}

// peerEntryHairpin returns the peer entry addresses a guest's 443 calls are
// DNATed from and this node's IPv4 entry address they go to, or nothing
// when the node has no IPv4 entry address (ADR-20261123100000).
func (h HostPolicy) peerEntryHairpin() ([]netip.Addr, netip.Addr) {
	if len(h.PeerEntryAddrs) == 0 {
		return nil, netip.Addr{}
	}
	for _, a := range h.PublicEntryAddrs {
		if a.Is4() {
			return h.PeerEntryAddrs, a
		}
	}
	return nil, netip.Addr{}
}

// agentEdgeStandIn stands for this node's entry address on a node with no
// peers. It is in 192.88.99.0/24, the retired 6to4 relay range (RFC 7526),
// which nothing on the internet may use; the uplink rule turns it back before
// it could leave the host.
var agentEdgeStandIn = netip.MustParseAddr("192.88.99.1")

// agentEdge is how agent VMs' calls to the edges' entry addresses take the
// agent tunnel (ADR-20261230090000).
type agentEdge struct {
	own     []netip.Addr // this node's IPv4 entry addresses
	peers   []netip.Addr // the other edges'
	standIn netip.Addr   // what the tunnel carries in place of own
}

// agentEdgeDetour is nil without a live agent VM or an IPv4 entry address.
func (h HostPolicy) agentEdgeDetour() *agentEdge {
	if len(h.AgentEgressRules) == 0 {
		return nil
	}
	e := &agentEdge{peers: h.PeerEntryAddrs}
	for _, a := range h.PublicEntryAddrs {
		if a.Is4() {
			e.own = append(e.own, a)
		}
	}
	switch {
	case len(e.own) == 0:
		return nil
	case len(e.peers) > 0:
		// Every edge serves every app, so a peer's address means the same.
		e.standIn = e.peers[0]
	case h.AgentGatewayUplink != nil:
		e.standIn = agentEdgeStandIn
	}
	return e
}

// AgentEdgeAddrs are the edges' IPv4 addresses as a node-placed gateway's
// proxy sees them: this node's entry addresses, its peers' and the stand-in.
// Empty without an entry address, or with the gateway on another host.
func (h HostPolicy) AgentEdgeAddrs() []netip.Addr {
	if h.AgentGatewayUplink == nil {
		return nil
	}
	h.AgentEgressRules = []AgentEgressRule{{}} // the answer holds for any live agent VM
	e := h.agentEdgeDetour()
	if e == nil {
		return nil
	}
	out := slices.Concat(e.own, e.peers)
	if !slices.Contains(out, e.standIn) {
		out = append(out, e.standIn)
	}
	return out
}

// write renders the detour's nat rules. The kernel delivers a packet for one
// of the host's own addresses locally before any routing rule, the agent
// tunnel's included, so an agent VM's call to this node's entry address goes
// out under the stand-in, and comes back to the entry address when
// agentproxyd dials it over the uplink.
func (e *agentEdge) write(b *strings.Builder, h HostPolicy) {
	ports := joinInts(tenantHairpinTCPPorts, ",")
	marked := fmt.Sprintf("    iifname %q meta mark & %#x == %#x ip daddr", h.BridgeName, AgentEgressRoutingMark, AgentEgressRoutingMark)
	if e.standIn.IsValid() {
		fmt.Fprintf(b, "%s { %s } tcp dport { %s } dnat ip to %s\n", marked, joinAddrs(e.own), ports, e.standIn)
	}
	back := []netip.Addr{agentEdgeStandIn}
	if len(e.peers) > 0 {
		// Before the guests' hairpin rule, which would deliver it here.
		fmt.Fprintf(b, "%s { %s } tcp dport { %s } accept\n", marked, joinAddrs(e.peers), ports)
		back = e.peers
	}
	if u := h.AgentGatewayUplink; u != nil {
		fmt.Fprintf(b, "    iifname %q ip daddr { %s } tcp dport { %s } dnat ip to %s\n", u.Iface, joinAddrs(back), ports, e.own[0])
	}
}

func joinAddrs(addrs []netip.Addr) string {
	out := make([]string, len(addrs))
	for i, a := range addrs {
		out[i] = a.String()
	}
	return strings.Join(out, ", ")
}

// publicEntrySetSuffix names a family's public-entry sets.
func publicEntrySetSuffix(family string) string {
	if family == "ip" {
		return "v4"
	}
	return "v6"
}

// publicEntryProxies is the part of the Cloudflare source list in family.
func publicEntryProxies(sources []netip.Prefix, family string) []netip.Prefix {
	var out []netip.Prefix
	for _, p := range sources {
		if (family == "ip") == p.Addr().Is4() {
			out = append(out, p)
		}
	}
	return out
}

// writePublicEntrySets declares the sources the firewall counts on the
// public entry addresses of one family (ADR-20261103163954 §4): their new
// connections per second, and their open connections. proxies, Cloudflare's
// ranges when the node keeps them, are exempt: a host moved back behind
// Cloudflare reaches the edge from a few of its addresses, each carrying many
// clients, and the edge limits those clients by CF-Connecting-IP instead.
func writePublicEntrySets(b *strings.Builder, family string, proxies []netip.Prefix) {
	suffix, keyType := publicEntrySetSuffix(family), "ipv4_addr"
	if family == "ip6" {
		keyType = "ipv6_addr"
	}
	fmt.Fprintf(b, "  set public_entry_rate_%s {\n    type %s\n    size %d\n    flags dynamic,timeout\n    timeout 1m\n  }\n",
		suffix, keyType, api.PublicEntryTrackedSourcesMax)
	fmt.Fprintf(b, "  set public_entry_conns_%s {\n    type %s\n    size %d\n    flags dynamic\n  }\n",
		suffix, keyType, api.PublicEntryTrackedSourcesMax)
	// The operator's block list: vmmd adds the elements, each with its own
	// timeout, after every reload (public_block.go).
	fmt.Fprintf(b, "  set public_block_%s {\n    type %s\n    flags interval,timeout\n  }\n", suffix, keyType)
	if len(proxies) == 0 {
		return
	}
	elements := make([]string, len(proxies))
	for i, p := range proxies {
		elements[i] = p.String()
	}
	fmt.Fprintf(b, "  set public_entry_proxy_%s {\n    type %s\n    flags interval\n    auto-merge\n    elements = { %s }\n  }\n",
		suffix, keyType, strings.Join(elements, ", "))
}

// writePublicEntryAccept admits 443, and with http 80 for gatewayd-public's
// redirect to HTTPS (ADR-20261127170000), on a public entry address, after dropping
// a source's new connections past the kernel backstop: the edge's own
// per-address limits act only on connections the kernel already accepted.
// With exempt, Cloudflare's ranges get a higher backstop rather than none:
// those ranges also carry every other Cloudflare customer's zone, so an
// address in them is not proof of a proxy we trust (ADR-20261104221012).
func writePublicEntryAccept(b *strings.Builder, a netip.Addr, exempt, http bool) {
	family := addrFamily(a)
	suffix := publicEntrySetSuffix(family)
	source := publicEntrySourceKey(family)
	ports := "443"
	if http {
		ports = "{ 80, 443 }"
	}
	match := fmt.Sprintf("%s daddr %s tcp dport %s", family, a, ports)
	if exempt {
		proxy := match + fmt.Sprintf(" %s saddr @public_entry_proxy_%s", family, suffix)
		fmt.Fprintf(b, "    %s ct state new add @public_entry_rate_%s { %s limit rate over %d/second burst %d packets } counter drop comment %q\n",
			proxy, suffix, source, api.PublicEntryProxyNewConnsPerSecondPerSource, api.PublicEntryProxyNewConnsBurstPerSource, "public entry new connections per proxy source")
		fmt.Fprintf(b, "    %s ct state new add @public_entry_conns_%s { %s ct count over %d } counter drop comment %q\n",
			proxy, suffix, source, api.PublicEntryProxyConnsPerSourceMax, "public entry connections per proxy source")
		match += fmt.Sprintf(" %s saddr != @public_entry_proxy_%s", family, suffix)
	}
	fmt.Fprintf(b, "    %s ct state new add @public_entry_rate_%s { %s limit rate over %d/second burst %d packets } counter drop comment %q\n",
		match, suffix, source, api.PublicEntryNewConnsPerSecondPerSource, api.PublicEntryNewConnsBurstPerSource, "public entry new connections per source")
	fmt.Fprintf(b, "    %s ct state new add @public_entry_conns_%s { %s ct count over %d } counter drop comment %q\n",
		match, suffix, source, api.PublicEntryConnsPerSourceMax, "public entry connections per source")
	fmt.Fprintf(b, "    %s daddr %s tcp dport %s accept comment %q\n", family, a, ports, "public entry")
}

// publicEntrySourceKey is what the entry sets count a source by: an IPv4
// address, or the /64 an IPv6 address sits in, as the edge's own limits do
// (clientlimit.Key). Counted per IPv6 address, one client holding a /64
// would never meet the backstop and would fill the sets, past which no new
// source is limited by the kernel (ADR-20261107180000).
func publicEntrySourceKey(family string) string {
	if family == "ip6" {
		return "ip6 saddr and ffff:ffff:ffff:ffff::"
	}
	return "ip saddr"
}

func addrFamily(a netip.Addr) string {
	if a.Is4() {
		return "ip"
	}
	return "ip6"
}

func joinInts(in []int, sep string) string {
	parts := make([]string, len(in))
	for i, n := range in {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, sep)
}

// isSubset reports whether every address in inner is also in outer
// (Mega-PR-B Commit 2 panic gate). Equal prefixes are considered
// subsets so the gate rejects both the overlap and the exact-match
// case (e.g. an overlay == part of a deny entry). Different address
// families (v4 vs v6) never compare as subsets.
//
// The check is range-based: the BROADCAST address of `inner` must
// fall at or below the broadcast address of `outer` (after masking).
// Naive byte comparison of network addresses misses the case where
// the inner prefix has a higher Bits() than outer but its network
// address is still inside outer's range — e.g. 10.42.0.0/24 has
// network 10.42.0.0 with Bits=24; 10.0.0.0/8 has broadcast 10.255.255.255.
// 10.42.0.255 (the highest address in /24) IS in 10.0.0.0/8 — so the
// /24 IS a subset of the /8.
func isSubset(inner, outer netip.Prefix) bool {
	if inner == outer {
		return true
	}
	if inner.Bits() < outer.Bits() {
		return false
	}
	if inner.Addr().BitLen() != outer.Addr().BitLen() {
		return false
	}
	// The broadcast of inner (highest address) must be <= broadcast of outer.
	// For prefixes, network+bits uniquely identifies the range; we walk the
	// top-of-inner vs top-of-outer.
	innerTop := prefixTopAddr(inner)
	outerTop := prefixTopAddr(outer)
	if compareAddr(innerTop, outerTop) > 0 {
		return false
	}
	// And the bottom of inner (its network address) must be >= bottom of outer.
	innerBot := inner.Masked().Addr()
	outerBot := outer.Masked().Addr()
	return compareAddr(innerBot, outerBot) >= 0
}

// prefixTopAddr returns the highest address in a prefix's range
// (network address | host bits all set). For 10.0.0.0/8 → 10.255.255.255;
// for 10.42.0.0/24 → 10.42.0.255. Renamed from lastAddr to avoid
// colliding with netip.Prefix.lastAddr (Go 1.22+ method of the same
// name).
func prefixTopAddr(p netip.Prefix) netip.Addr {
	addr := p.Addr()
	bits := p.Bits()
	addrLen := addr.BitLen()
	if bits == addrLen {
		return addr
	}
	// For a v4 prefix with Bits=8, the host bits span 24 positions.
	// We set them by OR-ing with a host-bits mask.
	bytes := addr.AsSlice()
	hostBits := uint(addrLen - bits)
	// Walk from the rightmost byte, set all host bits to 1.
	for i := len(bytes) - 1; i >= 0 && hostBits > 0; i-- {
		setInThis := hostBits
		if setInThis > 8 {
			setInThis = 8
		}
		mask := byte((1 << setInThis) - 1)
		bytes[i] |= mask
		hostBits -= setInThis
	}
	a, _ := netip.AddrFromSlice(bytes)
	return a
}

// compareAddr returns -1, 0, or +1 according to whether a < b, ==, or >.
// v4 < v6 ordering is preserved: all v4 addresses sort below all v6.
func compareAddr(a, b netip.Addr) int {
	if a == b {
		return 0
	}
	aLen, bLen := a.BitLen(), b.BitLen()
	if aLen != bLen {
		if aLen < bLen {
			return -1
		}
		return 1
	}
	ab, bb := a.AsSlice(), b.AsSlice()
	for i := range ab {
		if ab[i] < bb[i] {
			return -1
		}
		if ab[i] > bb[i] {
			return 1
		}
	}
	return 0
}
