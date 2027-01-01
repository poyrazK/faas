package netns

import (
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Inner-world constants (ADR-009, spec §7). Every guest sees the IDENTICAL
// network: guest 10.0.0.2/30 behind tap0, gateway 10.0.0.1. That sameness is
// exactly what lets one snapshot restore as N concurrent instances — the
// per-instance uniqueness lives entirely on the host side (veth + host IP),
// never inside the guest. Do not make these per-VM.
const (
	GuestIP      = "10.0.0.2"
	GuestGateway = "10.0.0.1"
	GuestPrefix  = "10.0.0.2/30"
	TapPrefix    = "10.0.0.1/30" // host (tap0) side of the /30 inside the netns
	// SandboxGuestMAC is every sandbox session guest's MAC, as identical
	// across VMs as GuestIP (ADR-009): locally administered, unicast.
	SandboxGuestMAC = "06:00:0a:00:00:02"
	// GuestGuardTable is the netdev table holding the tap ingress guard.
	GuestGuardTable = "faas_guard"
	// GuestSpoofCounter counts the frames the guard dropped.
	GuestSpoofCounter = "faas_guest_spoof"
	// TapARPRetransMs is the tap's ARP retry interval inside the netns. The
	// readiness probe dials the guest before its network exists; with the
	// kernel default (1000 ms) the first unanswered ARP left the host blind
	// until the next retry, so a cold boot could not report ready before
	// ~1 s however early the guest came up. The /30 has exactly one
	// neighbour, so a short interval costs a handful of tiny frames.
	TapARPRetransMs         = 50
	AppPort                 = 8080  // the :8080 contract (spec §2)
	ServiceProxyPort        = 10081 // Fetch-compatible service proxy on HostBridgeIP (ADR-384)
	LegacyServiceProxyPort  = 10080 // compatibility for persisted bindings (ADR-169)
	ServiceProxyHTTPSPort   = 443   // opt-in private HTTPS service proxy on HostBridgeIP
	ServiceDiscoveryDNSPort = 53    // guest service-name resolver on HostBridgeIP (ADR-170)
	// SandboxRegistriesDNSPort is the bridge resolver that answers only
	// package-registry and git-host names, for sandbox sessions in
	// registries mode (ADR-20261027090013 §6).
	SandboxRegistriesDNSPort = 5356
	// SandboxWebDNSPort is the bridge resolver that answers public names
	// only, for sandbox sessions in web mode (ADR-20261112121456 §2).
	SandboxWebDNSPort = 5357
	DatabaseRoutePort = 5432         // managed-database route port on DatabaseRouteAddress (ADR-1027); mirrors api.DatabaseRoutePort
	TenantBridge      = "br-tenants" // root-ns bridge the veth host-side enslaves to
	// nft chain-policy words (ADR-031). Forwarded as the `policy`
	// value in the per-netns forward-chain argv, so goconst demands
	// the literals live in named constants.
	nftPolicyAccept = "accept"
	nftPolicyDrop   = "drop"
)

// DefaultHostBridgeIP is the per-host bridge IP (the .1 of the /16
// the per-instance veth host-side addresses live in). Single-host dev
// keeps the legacy 10.100.0.1; multi-host deployments override via
// pkg/api.DefaultHostBridgeCIDR or — for direct callers — by setting
// Config.HostBridgeIP at construction time. The bridge IP must NOT be
// inside any host deny CIDR (see pkg/netns/policy.go::Render panic gate).
//
// PR scale-out tier-1 residual (Gap #3 wiring): the var stays
// for legacy direct callers that don't go through
// SetDefaultHostBridgeIP, but cmd/vmmd/main.go boot MUST call the
// setter exactly once after loading cfg.ComputeNode.HostBridgeCIDR,
// before any per-instance NewConfig/NewConfigWithBridge call — so
// every per-VM default-route points at the right bridge IP on this
// host (the .1 of the operator-supplied /16).
var DefaultHostBridgeIP = netip.MustParseAddr("10.100.0.1")

// DefaultServiceProxyHTTPS is seeded by vmmd before any network is prepared.
// The port is never admitted when guest trust material has not been configured.
var DefaultServiceProxyHTTPS bool

func SetDefaultServiceProxyHTTPS(enabled bool) { DefaultServiceProxyHTTPS = enabled }

// DefaultServiceAddressCIDR is seeded by vmmd before any network is prepared
// (ADR-576). The zero prefix keeps private TCP service addressing off: no
// netns admits the block, and the host renders no service NAT.
var DefaultServiceAddressCIDR netip.Prefix

// SetDefaultServiceAddressCIDR is vmmd's boot-time setter for
// DefaultServiceAddressCIDR. Pass the zero prefix to disable.
func SetDefaultServiceAddressCIDR(prefix netip.Prefix) { DefaultServiceAddressCIDR = prefix }

// DefaultDatabaseRouteAddress is seeded by vmmd before any network is
// prepared (ADR-1027). The zero address keeps the database route off: no
// netns admits it, and the host renders no database NAT.
var DefaultDatabaseRouteAddress netip.Addr

// SetDefaultDatabaseRouteAddress is vmmd's boot-time setter for
// DefaultDatabaseRouteAddress. Pass the zero address to disable.
func SetDefaultDatabaseRouteAddress(addr netip.Addr) { DefaultDatabaseRouteAddress = addr }

// SetDefaultHostBridgeIP is the boot-time setter for the per-host
// bridge IP. Mirrors the pattern of pkg/fcvm.SetHostIPBase: callers
// MUST invoke this exactly once at boot, before any NewConfig /
// NewConfigWithBridge call, so every per-VM netns default-route
// points at the right bridge. Idempotent under repeated calls with
// the same value — that property lets vmmd's "config reload on
// pg_notify EgressPolicyChanged" path call it again safely without
// asserting a single-call contract at runtime.
func SetDefaultHostBridgeIP(addr netip.Addr) {
	DefaultHostBridgeIP = addr
}

// Config is the per-instance network plan. All uniqueness (Netns name, veth
// names, HostIP) comes from the fcvm allocator; this package only turns it into
// the exact command sequence to realise and tear down the topology:
//
//	root ns:  br-tenants ── vethHost ─┐
//	                                  │  (veth pair)
//	netns fc-<instance>:  vethPeer(10.100.x.y/16) ── [route/DNAT] ── tap0(10.0.0.1) ── guest(10.0.0.2)
type Config struct {
	RehearsalRunID string // immutable, retained run-scoped outbound containment (ADR-20261017201005)
	// EnvironmentBranchContained installs the contained branch profile
	// (ADR-20261031193635 section 7): its own drop-policy forward hook.
	EnvironmentBranchContained bool
	// PublicForwarding installs the generation-owned host route used by
	// native-recovery bridge sockets pinned to the original veth ifindex.
	PublicForwarding bool
	// EgressBudgetBytes bounds this network generation before any peer is up.
	EgressBudgetBytes int64
	EgressBudgetUntil time.Time
	Instance          string     // instance id
	Netns             string     // fc-<instance>
	Tap               string     // tap0 (identical in every netns)
	VethHost          string     // root-ns end, enslaved to br-tenants
	VethPeer          string     // netns end, holds HostIP
	HostIP            netip.Addr // routable identity, 10.100.x.y
	// IPv6 gives the namespace and its guest IPv6 egress
	// (ADR-20261213134629): the fixed inner link, a per-VM veth address
	// derived from HostIP, and NAT66 out the veth.
	IPv6 bool
	// PrivateVethHost/PrivateVethPeer are an additive side-link for a
	// Gregale-owned network. The public veth above remains attached to
	// br-tenants; this pair is attached to the account-scoped gpn-* bridge.
	PrivateVethHost              string
	PrivateVethPeer              string
	PrivateNetworkBridge         string
	PrivateNetworkAddress        netip.Addr
	PrivateNetworkServiceAddress netip.Addr
	PrivateNetworkID             string
	PrivateNetworkAppID          string
	PrivateNetworkAccountID      string
	// GuestAppPort is the port the customer process binds inside the guest.
	// The host-facing identity remains fixed at :8080; prerouting translates
	// that stable port to this deployment-specific target. Zero or an invalid
	// value preserves the legacy :8080 -> :8080 contract.
	GuestAppPort int
	// TapUID is the jailer UID that will open the persistent tap device.
	// When set, SetupCommands assigns tap ownership to that UID so the
	// unprivileged Firecracker process can attach to the existing device.
	// Zero preserves the command shape used by legacy direct callers/tests.
	TapUID            int
	HostBridgeIP      netip.Addr // root-ns bridge IP the netns default-routes through (HostBridgeCIDR/.1). Defaults to DefaultHostBridgeIP (10.100.0.1); multi-host deployments override per-host.
	ServiceProxyHTTPS bool       // admit :443 only when vmmd stages the private service CA
	// QualificationOnly gives an isolated GitOps candidate access only to the
	// canonical node-local service proxy (plus opt-in HTTPS) and pinned DNS.
	// Tenant egress policy, operator exceptions, private service addresses, and
	// the legacy proxy do not apply to candidate code.
	QualificationOnly bool
	// SandboxRegistries marks a sandbox session VM in registries mode
	// (ADR-20261027090013 §6): its DNS goes to the registries-only resolver,
	// it reaches none of the bridge's service ports, and the DNS gate with
	// port 443 alone leaves it only the addresses that resolver answered.
	SandboxRegistries bool
	// SandboxWeb marks a sandbox session VM in web mode
	// (ADR-20261112121456 §2): isolated from the platform like
	// SandboxRegistries, but its DNS goes to the public-names resolver and
	// the DNS gate admits whatever that resolver answered.
	SandboxWeb bool
	// SandboxUpload counts what a web-mode session sends to the internet and
	// limits it (ADR-20270101090000). nil counts nothing.
	SandboxUpload *SandboxUpload
	// SandboxRuleRanges and SandboxRuleDeny are a web-mode session's allowed
	// ranges (each with its port) and denied ranges (ADR-20261211105334 §3),
	// rendered into egress_rule_ranges and egress_rule_deny when the
	// namespace is built. A live update replaces both.
	SandboxRuleRanges []SandboxEgressRuleRange
	SandboxRuleDeny   []netip.Prefix
	// GuestMAC, when set, is the only MAC the guest may send from: with it,
	// an ingress guard on the tap accepts only IPv4 from GuestIP and ARP for
	// GuestIP, both from GuestMAC, and drops every other frame
	// (ADR-20261027090013 §10). Sandbox sessions set it to SandboxGuestMAC,
	// because their tenant is root in the guest.
	GuestMAC   string
	HostBits   int // prefix length for HostIP (16)
	EgressMbit int // per-plan egress cap via tc on VethHost; 0 = no cap (legacy / disabled)
	// DenySet is the typed egress denylist applied at the per-netns
	// forward chain. Defaults to NewDefaultDenySet() when zero
	// (pkg/fcvm/manager.go::Wake does not set it; the renderer falls
	// back so existing call paths are unchanged). Tests that vary
	// the deny set assert against this field directly. Single source
	// of truth shared with the host renderer (pkg/netns/policy.go)
	// and the OCI puller (pkg/oci/egress.go) — see
	// pkg/netns/denylist.go.
	DenySet DenySet
	// ConntrackCap caps the per-instance conntrack table size at
	// `forward` time (spec §7 line 344 of docs/faas_implementation_spec.md,
	// ADR-018 deferral resolved). 0 = no cap rule emitted, so existing
	// callers that haven't been wired yet stay silent. Production sets
	// it to api.DefaultConntrackCap at every Wake (pkg/fcvm/manager.go).
	// Rule shape: `nft add rule ip faas forward ct count over N
	// counter name "faas_cap" drop`. The named counter is `nft list
	// counters`-readable so PR-C can surface cap-hit telemetry without
	// a netlink dependency.
	ConntrackCap int64
	// EgressAllowlist (ADR-031 + ADR-032, tier-2 of the network
	// roadmap): per-app outbound IP allowlist. Empty slice = no
	// allowlist rule emitted (current behaviour preserved —
	// chain-policy accept stays effective). Non-empty → NftCommands
	// emits one or two rules in the per-netns forward chain(s),
	// partitioned by `prefix.Addr().Is4()`:
	//   * the v4 half lands on `ip faas forward` as
	//     `iifname "tap0" ip daddr { … } tcp dport != { blocked ports } accept`
	//   * the v6 half lands on `ip6 faas forward` as
	//     `iifname "tap0" ip6 daddr { … } tcp dport != { blocked ports } accept`
	// (nft rejects mixing `ip` and `ip6` matches in one table —
	// ADR-023; the renderer partitions internally so the wire shape
	// stays a single repeated string at proto AppSpec field 7).
	// The v4 rule is placed AFTER the lateral-movement deny but BEFORE
	// the SMTP drop, with TCP port 25 excluded; this enables explicit
	// 465/587 destinations while keeping port 25 universally blocked.
	// The v6 rule remains after the v6 lateral-movement deny. Both are
	// BEFORE the chain's default policy, so unlisted destinations drop
	// when an allowlist exists on either chain. Free plans never populate this
	// field — apid gates the PATCH upstream. The non-/0 contract
	// is enforced by the DB trigger
	// `apps_egress_allowlist_cidr` (migration 00033, ADR-032).
	EgressAllowlist []netip.Prefix
	// PrivateNetworkCIDRs are provider-verified VPC destination ranges for
	// this app. They are rendered as explicit accept-before-deny rules and
	// longest-prefix routes through the tenant bridge. Unlike EgressAllowlist,
	// they do not change the default public-egress policy: attaching a VPC
	// augments connectivity rather than silently removing internet access.
	PrivateNetworkCIDRs []netip.Prefix
	// PrivateNetworkMTU is the common regional private-fabric MTU. Zero keeps
	// the local/provider default. It affects only the private side-link.
	PrivateNetworkMTU int
	// PrivateNetworkAllowedCIDRs is an opt-in security policy for the
	// Gregale-owned side-link. Empty means legacy allow-all within the
	// attached network CIDRs; populated ranges are admitted symmetrically.
	PrivateNetworkAllowedCIDRs []netip.Prefix
	// PrivateNetworkFirewallRules is the optional protocol/port allowlist for
	// the attached private network. Non-empty rules make both directions
	// fail-closed; empty preserves the CIDR-only behavior.
	PrivateNetworkFirewallRules []PrivateNetworkFirewallRule
	// OperatorExceptions (PR scale-out tier-1 residual Gap #4):
	// per-netns accept-before-deny list. Each entry is emitted
	// as `iifname "tap0" ip saddr <ex> accept` in the per-netns
	// forward chain, BEFORE the per-CIDR deny block. Operators
	// set this when bridged tenant traffic over an RFC1918
	// overlay (e.g. 10.42.0.0/24) would otherwise hit the §11
	// deny — same semantic as the host-side HostPolicy.
	// OperatorExceptions, gated behind the manifest flag
	// `danger_accept_rfc1918_lateral_movement`. Empty by default —
	// single-host dev keeps the legacy "deny wins on RFC1918"
	// posture.
	OperatorExceptions []netip.Prefix
	// EgressCircuitEnabled emits the ADR-201 §3 egress-circuit set, counter
	// and reject rule into the per-netns ruleset. False (the default) emits
	// nothing, so a node with FAAS_EGRESS_CIRCUIT_BREAKER off renders
	// byte-identical output to the pre-ADR-201 renderer — asserted by
	// TestNftCommandsUnchangedWhenEgressCircuitDisabled.
	//
	// Declaring the set at wake rather than on first use matters: schedd can
	// then open a circuit with a single `nft add element` against a set that
	// is already there, instead of having to create the set, the counter and
	// the rule inside a latency-sensitive transition.
	EgressCircuitEnabled bool
	// Quarantine (ADR-732) isolates a production fork: the guest may not
	// open any flow, and only the platform (via VethPeer) may open flows to
	// it. The rules live in their own base chains at QuarantinePriority on
	// the forward and input hooks, in both the ip and ip6 tables, so
	// nothing added to or inserted into the regular forward chain later
	// (allowlist, private-network or operator patches) can override them:
	// a drop in any base chain is final. False renders nothing.
	Quarantine bool
	// EgressPorts is the set of TCP destination ports the guest may open
	// connections to (ADR-361): api.TenantEgressBasePorts plus any ports
	// the app declares. Everything else the guest originates is dropped,
	// except platform services on the bridge, DNS (pinned to the bridge
	// resolver) and ADR-031 allowlisted destinations. Rendered into the
	// named nft set egress_ports. An empty set blocks all such TCP, so a
	// caller that forgets to populate it fails closed rather than open.
	EgressPorts []uint16
	// EgressConnRate / EgressConnBurst cap the new flows a guest may open
	// per second (ADR-361, per plan in pkg/api/limits.go). Zero disables
	// the limit.
	EgressConnRate  int
	EgressConnBurst int
	// EgressDestConnRate / EgressDestConnBurst cap the new flows a guest may
	// open to any single destination address per second (ADR-361 decision
	// 9). Excess flows are dropped and counted in faas_egress_flood. Zero
	// disables the limit.
	EgressDestConnRate  int
	EgressDestConnBurst int
	// DNSGated (ADR-373 decision 2) limits guest-originated TCP to
	// addresses in the egress_resolved set: addresses the guest resolved
	// through the bridge resolver recently, which vmmd adds when the
	// resolver reports an answer. ADR-031 allowlisted destinations are
	// exempt; they are accepted before the gate.
	DNSGated bool
	// DatabaseEgress (ADR 20261026150000) declares the egress_db set and
	// accepts guest TCP to its address and port pairs before the ADR-361
	// port policy: the endpoints of the app's own managed databases, added
	// by vmmd when the guest resolves their names. It is part of Config so
	// a prepared namespace built without the set is never reused.
	DatabaseEgress bool
	// ServiceAddressCIDR admits guest TCP to private service addresses
	// (ADR-576). The host DNATs that traffic onto the tenant-bridge service
	// listeners. The zero prefix admits nothing.
	ServiceAddressCIDR netip.Prefix
	// DatabaseRouteAddress admits guest TCP to the managed-database route
	// on api.DatabaseRoutePort (ADR-1027). The host DNATs it onto the
	// forwarder that relays to pgproxyd. The zero address admits nothing.
	DatabaseRouteAddress netip.Addr
}

// NewConfig fills the constant fields (tap name, /16) around the allocated names
// and IP. HostBridgeIP defaults to DefaultHostBridgeIP (legacy single-box
// 10.100.0.1); multi-host callers must use NewConfigWithBridge.
func NewConfig(instance, netnsName, vethHost, vethPeer string, hostIP netip.Addr) Config {
	return NewConfigWithBridge(instance, netnsName, vethHost, vethPeer, hostIP, DefaultHostBridgeIP)
}

// NewConfigWithBridge is the multi-host-aware variant of NewConfig. The
// bridgeIP argument is the root-ns IP the netns default-routes through
// (the .1 of the per-host /16). It MUST NOT be zero — Render-equivalent
// commands silently fail when the route points at an invalid gateway.
func NewConfigWithBridge(instance, netnsName, vethHost, vethPeer string, hostIP, bridgeIP netip.Addr) Config {
	return Config{
		Instance:          instance,
		Netns:             netnsName,
		Tap:               "tap0",
		VethHost:          vethHost,
		VethPeer:          vethPeer,
		HostIP:            hostIP,
		HostBridgeIP:      bridgeIP,
		ServiceProxyHTTPS: DefaultServiceProxyHTTPS,
		// ADR-576: part of Config so a prepared namespace (ADR-149) built
		// before the switch flipped is never reused without the admission.
		ServiceAddressCIDR:   DefaultServiceAddressCIDR,
		DatabaseRouteAddress: DefaultDatabaseRouteAddress,
		HostBits:             16,
	}
}

// hostCIDR renders HostIP with its prefix, e.g. "10.100.0.2/16".
func (c Config) hostCIDR() string {
	return fmt.Sprintf("%s/%d", c.HostIP, c.HostBits)
}

func (c Config) guestAppPort() int {
	if c.GuestAppPort < 1 || c.GuestAppPort > 65535 {
		return AppPort
	}
	return c.GuestAppPort
}

// appPortDNATRules publishes the stable :8080 on the prerouting chain to the
// guest's app port. They are the only rules GuestAppPort changes, and the
// only rules in that chain.
func (c Config) appPortDNATRules(nft func(...string) []string) [][]string {
	port := strconv.Itoa(AppPort)
	target := fmt.Sprintf("%s:%d", GuestIP, c.guestAppPort())
	rules := c.publicBridgeDNATRules(nft, true)
	rules = append(rules, nft("add", "rule", "ip", "faas", "prerouting", "iifname", c.VethPeer, "tcp", "dport", port, "dnat", "to", target))
	rules = append(rules, c.publicBridgeDNATRules(nft, false)...)
	if c.privateNetworkEnabled() {
		// Private ingress targets the stable allocated app address. DNAT
		// happens before local-delivery routing, so the address can remain
		// owned by the private veth while the guest keeps its fixed tap IP.
		for _, address := range c.privateIngressAddresses() {
			rules = append(rules, nft("add", "rule", "ip", "faas", "prerouting", "iifname", c.PrivateVethPeer,
				"ip", "daddr", address.String(), "tcp", "dport", port, "dnat", "to", target))
		}
	}
	return rules
}

// sandbox reports whether the VM is a sandbox session with a network
// (ADR-20261027090013 §6, ADR-20261112121456): it reaches no bridge service,
// managed database or private service address.
func (c Config) sandbox() bool { return c.SandboxRegistries || c.SandboxWeb }

// databaseRouteRules admits guest TCP to the database route's one port
// (ADR-1027) and drops everything else sent to the address. Like a service
// address it is a platform hop, so the accept precedes every ADR-361/373
// egress rule, and the per-instance conntrack cap still bounds it.
func (c Config) databaseRouteRules(nft func(...string) []string) [][]string {
	addr := c.DatabaseRouteAddress
	if !addr.IsValid() || !addr.Is4() {
		return nil
	}
	drop := nft("add", "rule", "ip", "faas", "forward", "iifname", c.Tap, "ip", "daddr", addr.String(), "drop")
	if c.sandbox() {
		// A sandbox session reaches no managed database (ADR-20261027090013 §6).
		return [][]string{drop}
	}
	return [][]string{
		nft("add", "rule", "ip", "faas", "forward", "iifname", c.Tap, "ip", "daddr", addr.String(), "tcp", "dport", strconv.Itoa(DatabaseRoutePort), "accept"),
		drop,
	}
}

// serviceAddressRules admits guest TCP to private service addresses
// (ADR-576) and drops everything else sent to the block. Reaching a
// same-account service is a platform hop, like the bridge service proxy, so
// the accept precedes every ADR-361/373 egress rule (fan-out, rate, non-TCP,
// DNS gate, port allowlist). It follows the per-instance conntrack cap so
// internal connections stay bounded by it. The block is outside every deny
// entry, so its position relative to the lateral-movement deny is immaterial.
func (c Config) serviceAddressRules(nft func(...string) []string) [][]string {
	prefix := c.ServiceAddressCIDR
	if !prefix.IsValid() || !prefix.Addr().Is4() {
		return nil
	}
	block := prefix.Masked().String()
	drop := nft("add", "rule", "ip", "faas", "forward", "iifname", c.Tap, "ip", "daddr", block, "drop")
	if c.sandbox() {
		// A sandbox session reaches no private service (ADR-20261027090013 §6).
		return [][]string{drop}
	}
	return [][]string{
		nft("add", "rule", "ip", "faas", "forward", "iifname", c.Tap, "ip", "daddr", block, "meta", "l4proto", "tcp", "accept"),
		drop,
	}
}

// RetargetAppPortCommands rewrites the prerouting chain of a namespace that
// NftCommands configured for another guest port so it matches c: the chain is
// flushed and c's DNAT rules added. Run them as one nft transaction
// (`nft -f`), so no packet ever sees an empty chain. A prepared, never-used
// namespace (ADR-149) is retargeted this way instead of being rebuilt.
func (c Config) RetargetAppPortCommands() [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	return append([][]string{nft("flush", "chain", "ip", "faas", "prerouting")}, c.appPortDNATRules(nft)...)
}

// TenantPortFloodOffCommand keeps other tenant ports' broadcast and multicast
// off vethHost's br-tenants port. Every new namespace sends IPv6 router
// solicitations, MLD reports and duplicate address checks, and ARP
// broadcasts; flooded to every port, they moved each instance's root-side
// veth counters (vmmd's ingress meter and the idle ladder's activity guard)
// and resumed paused apps no traffic was meant for (ADR-20261107122928
// amendment 2). Tenants reach each other only through the host, never over
// the bridge. The kernel still floods what the bridge device itself sends,
// such as the host's ARP for this lease, and unknown unicast still floods.
// It is an ip command so it joins the setup's ip batch.
func TenantPortFloodOffCommand(vethHost string) []string {
	return []string{"ip", "link", "set", "dev", vethHost, "type", "bridge_slave", "mcast_flood", "off", "bcast_flood", "off"}
}

// SetupCommands returns the ordered argv list that creates the namespace, veth
// pair, tap device, and addressing. Each element is a full command (no shell).
// The metal layer executes them in order; a failure at step N must trigger
// Teardown so nothing leaks (invariant §6.2-4/5, `make leakcheck`).
func (c Config) SetupCommands() [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns} // prefix for in-netns commands
	cmd := func(parts ...string) []string { return parts }
	inNetns := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	tap := []string{"ip", "tuntap", "add", c.Tap, "mode", "tap"}
	if c.TapUID > 0 {
		tap = append(tap, "user", strconv.Itoa(c.TapUID))
	}

	peerIntoNetns := cmd("ip", "link", "set", c.VethPeer, "netns", c.Netns)
	cmds := [][]string{
		// Namespace + loopback.
		cmd("ip", "netns", "add", c.Netns),
		inNetns("ip", "link", "set", "lo", "up"),
		// veth pair; host end onto the tenant bridge, peer end into the netns.
		cmd("ip", "link", "add", c.VethHost, "type", "veth", "peer", "name", c.VethPeer),
		cmd("ip", "link", "set", c.VethHost, "master", TenantBridge),
		TenantPortFloodOffCommand(c.VethHost),
		cmd("ip", "link", "set", c.VethHost, "up"),
		peerIntoNetns,
		// Lease IPs are reused with new veth MACs. Their bridge neighbor
		// entries outlive veth teardown and can blackhole readiness traffic
		// until ARP ages out. Invalidate only this lease before publishing it;
		// flush also succeeds on the first use, when no entry exists.
		cmd("ip", "neigh", "flush", "to", c.HostIP.String()+"/32", "dev", TenantBridge),
		inNetns("ip", "addr", "add", c.hostCIDR(), "dev", c.VethPeer),
		inNetns("ip", "link", "set", c.VethPeer, "up"),
		// tap0 for firecracker; host side of the guest /30. The jailer
		// drops Firecracker to the per-instance UID, so persistent tap
		// ownership must follow that UID or TUNSETIFF fails with EPERM.
		inNetns(tap...),
	}
	if c.IPv6 {
		// Before the tap comes up (TapIPv6MAC).
		cmds = append(cmds, inNetns("ip", "link", "set", "dev", c.Tap, "address", TapIPv6MAC))
	}
	cmds = append(cmds,
		inNetns("ip", "addr", "add", TapPrefix, "dev", c.Tap),
		inNetns("ip", "link", "set", c.Tap, "up"),
	)
	// Install the monetary gate before raising the peer: even ARP and IPv6
	// autoconfiguration must fit its financed interface-byte bound.
	if c.EgressBudgetBytes > 0 {
		// Build the no-offload ingress path while TAP is still down. The
		// last original setup command raises TAP, after this path is ready.
		tapUp := cmds[len(cmds)-1]
		cmds = append(cmds[:len(cmds)-1], c.EgressBudgetSegmentationCommands()...)
		cmds = append(cmds, tapUp)
		gate := c.EgressBudgetSetupCommands()
		at := slices.IndexFunc(cmds, func(s []string) bool { return slices.Equal(s, peerIntoNetns) }) + 1
		cmds = append(cmds[:at], append(gate, cmds[at:]...)...)
	}
	if c.PublicForwarding {
		// The marked-socket host guard fixes output to this generation. Its
		// /32 route disappears with the owned device; the bridge's /16 must
		// never become a fallback after this interface has been retired.
		cmds = append(cmds, []string{"ip", "route", "add", c.HostIP.String() + "/32", "dev", c.VethHost, "scope", "link", "src", c.HostBridgeIP.String()})
	}
	cmds = append(cmds, c.PrivateNetworkSetupCommands()...)
	// Provider-verified private destinations get an explicit route so they
	// remain stable if the default route is later adjusted by the host
	// connector. The bridge gateway is directly reachable on VethPeer.
	// Routes are installed only for ready attachments; pending/error rows
	// never cross this boundary.
	cmds = append(cmds, privateNetworkRouteCommands(c)...)
	cmds = append(cmds,
		// Route guest traffic; enable forwarding inside the netns only.
		// One sysctl process for both keys keeps setup's process count flat.
		inNetns("sysctl", "-w", "net.ipv4.ip_forward=1",
			fmt.Sprintf("net.ipv4.neigh.%s.retrans_time_ms=%d", c.Tap, TapARPRetransMs)),
		// Netns default route via the bridge IP (HostBridgeCIDR). Without
		// this, the kernel only knows two connected subnets inside the netns
		// — 10.0.0.0/30 on tap0 and 10.100.0.0/16 on VethPeer — so a guest
		// packet to e.g. 8.8.8.8 has no matching route and the kernel returns
		// ENETUNREUCH (was the silent tenant-egress P0: outbound HTTP from
		// any guest never worked on the production EX44). The real reason
		// it slipped through CI/dev: no //go:build metal test exists for
		// guest->public egress (the only Test*Metal* in pkg/netns is a
		// syntax check), and TestMetalHelloBoot only probes host->guest
		// DNAT in pkg/fcvm/manager_metal_test.go. The Lima nested-VM
		// shim also brings up br-tenants + root forwarding which masks the
		// gap, but does not install a netns default route either, so even
		// Lima does not exercise this code path end to end. The bridge IP
		// is reserved by pkg/fcvm/alloc.go (allocator hands out
		// 10.100.0.2+, never .1), so no slot-0 collision is possible.
		inNetns("ip", "route", "add", "default", "via", c.HostBridgeIP.String(), "dev", c.VethPeer),
	)
	cmds = append(cmds, c.ipv6SetupCommands()...)
	return cmds
}

func privateNetworkRouteCommands(c Config) [][]string {
	if len(c.PrivateNetworkCIDRs) == 0 || !c.HostBridgeIP.IsValid() {
		return nil
	}
	cmds := make([][]string, 0, len(c.PrivateNetworkCIDRs))
	for _, prefix := range c.PrivateNetworkCIDRs {
		dev := c.VethPeer
		args := []string{"ip", "netns", "exec", c.Netns, "ip", "route", "replace", prefix.String()}
		if c.privateNetworkEnabled() {
			dev = c.PrivateVethPeer
			if !prefix.Contains(c.PrivateNetworkAddress) {
				gateway := c.PrivateNetworkCIDRs[0].Masked().Addr().Next()
				args = append(args, "via", gateway.String())
			}
			args = append(args, "dev", dev, "src", c.PrivateNetworkAddress.String())
		} else {
			args = append(args, "via", c.HostBridgeIP.String(), "dev", dev)
		}
		cmds = append(cmds, args)
	}
	return cmds
}

// PrivateNetworkRouteCommands returns the explicit per-CIDR routes used for
// provider-verified private destinations. It is exported for the live-update
// path in fcvm; setup still uses the same helper so both paths share argv.
func (c Config) PrivateNetworkRouteCommands() [][]string {
	return privateNetworkRouteCommands(c)
}

// TeardownCommands returns the argv list to remove everything Setup created.
//
// Order matters and is the opposite of what an intuitive "delete-from-outside-in"
// would suggest: we delete the namespace FIRST, then the host-side veth end.
//
// `ip netns del` removes every interface inside the namespace (the peer veth
// and tap0) atomically, and the host-side veth follows. Doing it in the other
// order — `ip link del vhHost` then `ip netns del` — leaves the peer veth
// orphaned (only its root-ns half is gone) and the namespace delete fails
// silently in some iproute2 versions because the orphaned peer still pins a
// reference. Verified on the Lima arm64 nested-KVM guest; the EX44's iproute2
// has the same behavior, so the fix is universal.
//
// Errors from either command are tolerated by the caller (cleanup() in
// pkg/fcvm/manager.go) — a teardown that gives up would leak.
func (c Config) TeardownCommands() [][]string {
	cmds := [][]string{
		{"ip", "netns", "del", c.Netns},
		{"ip", "link", "del", c.VethHost},
	}
	if c.PrivateVethHost != "" {
		cmds = append(cmds, []string{"ip", "link", "del", c.PrivateVethHost})
	}
	return cmds
}

// PrivateNetworkSetupCommands returns only the additive side-link commands.
// It is used both by a fresh Wake and by the live attachment reconciler; the
// latter must not recreate the existing namespace or public veth.
func (c Config) PrivateNetworkSetupCommands() [][]string {
	if !c.privateNetworkEnabled() {
		return nil
	}
	prefix := c.PrivateNetworkCIDRs[0]
	nx := []string{"ip", "netns", "exec", c.Netns}
	inNetns := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	cmds := [][]string{
		// The private side-link is deliberately additive: public egress
		// keeps using VethHost/VethPeer and br-tenants.
		{"ip", "link", "add", c.PrivateVethHost, "type", "veth", "peer", "name", c.PrivateVethPeer},
		{"ip", "link", "set", c.PrivateVethHost, "master", c.PrivateNetworkBridge},
		{"ip", "link", "set", c.PrivateVethHost, "up"},
		{"ip", "link", "set", c.PrivateVethPeer, "netns", c.Netns},
		inNetns("ip", "addr", "add", fmt.Sprintf("%s/%d", c.PrivateNetworkAddress, prefix.Bits()), "dev", c.PrivateVethPeer),
	}
	if c.PrivateNetworkServiceAddress.IsValid() {
		cmds = append(cmds, inNetns("ip", "addr", "replace", c.PrivateNetworkServiceAddress.String()+"/32", "dev", c.PrivateVethPeer))
	}
	cmds = append(cmds, c.PrivateNetworkMTUCommands()...)
	// NETDEV_UP sends gratuitous ARP for every bound IPv4 address. Bind
	// the VIP and enable notification before bringing the peer up.
	cmds = append(cmds, c.PrivateNetworkARPNotifyCommand(), inNetns("ip", "link", "set", c.PrivateVethPeer, "up"))
	return cmds
}

func (c Config) PrivateNetworkARPNotifyCommand() []string {
	return []string{"ip", "netns", "exec", c.Netns, "sysctl", "-qw", "net.ipv4.conf." + c.PrivateVethPeer + ".arp_notify=1"}
}

// PrivateNetworkAnnounceCommands triggers NETDEV_CHANGEADDR after a live VIP
// bind. Linux announces every bound address with the new peer MAC, updating
// both VIP and member neighbors without changing IPs, routes or conntrack.
// The caller supplies a fresh locally administered MAC. The host-side veth's
// journaled ownership marker stays unchanged.
func (c Config) PrivateNetworkAnnounceCommands(mac string) [][]string {
	return [][]string{
		c.PrivateNetworkARPNotifyCommand(),
		{"ip", "netns", "exec", c.Netns, "ip", "link", "set", "dev", c.PrivateVethPeer, "address", mac},
	}
}

func (c Config) privateNetworkEnabled() bool {
	return c.PrivateNetworkBridge != "" && c.PrivateVethHost != "" && c.PrivateVethPeer != "" &&
		c.PrivateNetworkAddress.IsValid() && c.PrivateNetworkAddress.Is4() && len(c.PrivateNetworkCIDRs) > 0 &&
		c.PrivateNetworkCIDRs[0].IsValid() && c.PrivateNetworkCIDRs[0].Addr().Is4() &&
		c.PrivateNetworkCIDRs[0].Contains(c.PrivateNetworkAddress)
}

// NftCommands returns the per-instance nftables ruleset (spec §7) as a sequence
// of argv commands applied inside the netns. It both publishes the instance and
// enforces the ship-blocking tenant egress policy (§11). Two responsibilities:
//
//   - Publish + NAT: traffic arriving on the uplink (VethPeer) to the host
//     identity's :8080 is DNAT'd to the guest's :8080 contract; guest egress is
//     masqueraded behind the host identity.
//   - Egress filter: matched on iifname tap0 so it only touches guest-ORIGINATED
//     traffic and can never break the inbound DNAT path. Deny SMTP (25/465/587 —
//     spam is a Hetzner-abuse existential risk) and deny RFC1918 + link-local
//     (169.254.0.0/16 covers the 169.254.169.254 metadata IP) so a tenant cannot
//     move laterally into the control plane. Default policy is accept (§7
//     default-allow 80/443/53).
//
// Rules live in the netns, so TeardownCommands' `netns del` drops them — no
// explicit nft teardown is needed. Each command is a full argv (nft joins its
// argv and parses it), so this works with the same stdin-less Runner that
// executes SetupCommands. Egress bandwidth (per-plan tc) is applied by
// Config.TcCommands, called by Manager.setupNetwork between SetupCommands
// and NftResetCommands — same argv shape, runs in the root ns since tc
// operates on VethHost. Per-instance conntrack cap (spec §7) is not yet
// wired — separate follow-up.
//
// The returned slice is FATAL — every argv must exit 0. For idempotency-reset
// commands (delete/flush, which exit non-zero when the table is absent), see
// NftResetCommands; those run best-effort ahead of the ruleset so a Wake that
// re-enters an existing netns doesn't fail on `delete table`.
func (c Config) NftCommands() [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	// Builder (not a literal slice) so the optional §7 conntrack-cap
	// rule can be appended without leaving a nil element when
	// ConntrackCap == 0.
	cmds := make([][]string, 0, 16)
	add := func(argv ...string) { cmds = append(cmds, nft(argv...)) }
	add("add", "table", "ip", "faas")
	// ADR-009 fixes every guest's IPv4 identity. Reject spoofing before
	// conntrack, DNAT and established-flow exceptions, including local input.
	add("add", "chain", "ip", "faas", "guest_source", "{", "type", "filter", "hook", "prerouting", "priority", "raw", ";", "policy", "accept", ";", "}")
	add("add", "rule", "ip", "faas", "guest_source", "iifname", c.Tap, "ip", "saddr", "!=", GuestIP, "drop")
	cmds = append(cmds, c.quarantineRules(nft, "ip")...)
	// Chain policy (ADR-031). Empty EgressAllowlist → keep the
	// historical `policy accept` (every non-deny-listed destination
	// reaches the public internet, same as today). Non-empty → flip
	// to `policy drop` so the allowlist accept rule becomes the only
	// egress path; the explicit deny rules (lateral movement + SMTP)
	// still run BEFORE the accept rule so deny > allow on overlap.
	// Forwarding the policy word through a helper keeps the v4 and
	// v6 chains in lock-step — a future change to the policy
	// decision lives in one place.
	forwardPolicy := c.forwardChainPolicy()
	// Counter object for the §7 conntrack cap rule (faas_cap). Must be
	// declared before the rule that references it; nftables requires a
	// named counter to be defined as a table-level object first, then
	// referenced by name in the rule. Without this, nftables v1.0.x
	// rejects "no such file or directory" and v1.1.x silently ignores the
	// counter in the rule (the counter never increments).
	if c.ConntrackCap > 0 {
		add("add", "counter", "ip", "faas", "faas_cap", "{}")
	}
	// C1 aggregate counters. SMTP is one aggregate rule (rather than one
	// rule per port), while allowlist is the explicit terminal drop used when
	// an app has a non-empty egress allowlist.
	add("add", "counter", "ip", "faas", EgressDenyCounterSMTP, "{}")
	cmds = append(cmds, c.egressPolicyObjects(nft, "ip")...)
	if len(c.EgressAllowlist) > 0 {
		add("add", "counter", "ip", "faas", EgressDenyCounterAllowlist, "{}")
	}
	// PR-E: counter objects for the per-CIDR lateral-movement deny
	// rules (one per DenySet entry). Each named counter is referenced
	// by name in the rule below so the vmmd scrape adapter can read
	// `nft list counters` and surface per-CIDR drops on
	// <daemon>_egress_deny_total{cidr,family}. Pre-declaration is
	// required (same rationale as faas_cap above); the family tag
	// in CounterName keeps the v4 and v6 counters distinct in
	// `nft list counters` output.
	ds := c.denySet()
	for _, e := range ds.Entries {
		if e.Family == FamilyV4 {
			add("add", "counter", "ip", "faas", e.CounterName, "{}")
		}
	}
	// R8-2: count the guest's own traffic to internal destinations, so
	// billing can leave it out of app egress.
	cmds = append(cmds, c.internalEgressAccounting(nft)...)
	// NAT: publish :8080 to the guest; masquerade the guest's egress.
	add("add", "chain", "ip", "faas", "prerouting", "{", "type", "nat", "hook", "prerouting", "priority", "dstnat", ";", "}")
	cmds = append(cmds, c.appPortDNATRules(nft)...)
	add("add", "chain", "ip", "faas", "postrouting", "{", "type", "nat", "hook", "postrouting", "priority", "srcnat", ";", "}")
	add("add", "rule", "ip", "faas", "postrouting", "oifname", c.VethPeer, "masquerade")
	cmds = append(cmds, c.GuestDNSPinCommands(nft)...)
	if c.privateNetworkEnabled() {
		// Replies and guest-originated private traffic must carry the
		// stable member address on the gpn bridge. This is what makes the
		// side-link routable without changing the guest's 10.0.0.2 world.
		add("add", "rule", "ip", "faas", "postrouting", "oifname", c.PrivateVethPeer,
			"ip", "saddr", GuestIP, "snat", "to", c.PrivateNetworkAddress.String())
	}
	// ADR-119 redesign: per-netns SNAT rule was REMOVED. The legacy
	// shape (a MASQUERADE-sibling SNAT rule with `ip saddr 10.0.0.2
	// snat to <CustomerIP>`) was dead code — nftables NAT is first-
	// match + terminal, so the broad MASQUERADE above rewrites the
	// source before the specific SNAT can apply. The v1 design moves
	// SNAT authority to the host renderer (pkg/netns/policy.go::
	// HostPolicy.Render), which emits one
	// `ip saddr <per-vm-host-ip> oifname <PublicIface> snat to
	// <CustomerIP>` rule per live VM in the host's `chain
	// postrouting`. The per-VM renderer stays bare MASQUERADE.
	// Egress filter (§11): default-accept, deny from the guest side only.
	add("add", "chain", "ip", "faas", "forward", "{", "type", "filter", "hook", "forward", "priority", "filter", ";", "policy", forwardPolicy, ";", "}")
	// Accept reply traffic first. The inbound DNAT'd request is published from
	// the host identity (10.100.x.y ∈ 10.100.0.0/16), so the guest's reply
	// leaves iifname tap0 with daddr in that range — which is ALSO inside the
	// 10.0.0.0/8 lateral-movement deny below. Without this established/related
	// accept the deny would drop every reply and no published request would
	// ever complete. Guest-INITIATED (ct state new) traffic still falls through
	// to the denies, so lateral movement stays blocked.
	cmds = append(cmds, c.privateNetworkMSSCommands(nft)...)
	cmds = append(cmds, c.sandboxUDPRateRule(nft, "ip")...)
	add("add", "rule", "ip", "faas", "forward", "ct", "state", "established,related", "accept")
	if c.QualificationOnly && c.HostBridgeIP.IsValid() {
		// The node-local readiness and smoke probes use the bridge address as
		// their source. Admit only a published DNAT to this candidate's app;
		// the qualification chain remains closed to other ingress.
		add("add", "rule", "ip", "faas", "forward", "iifname", c.VethPeer,
			"oifname", c.Tap, "ip", "saddr", c.HostBridgeIP.String(),
			"ip", "daddr", GuestIP, "tcp", "dport", strconv.Itoa(c.guestAppPort()),
			"ct", "status", "dnat", "accept")
	}

	// ADR-201 §3: reject NEW connections to an upstream whose circuit is
	// open. Deliberately placed AFTER the established/related accept — an
	// open circuit must refuse new connections, never tear down calls the
	// guest already has in flight, which would convert a recoverable blip
	// into a guaranteed failure for every in-flight request.
	cmds = append(cmds, c.egressCircuitRules(nft, "ip")...)
	// ADR-169/384: admit only the reserved service-proxy ports on this host's
	// bridge address. The listener binds HostBridgeIP, so this rule gives
	// guests a cross-VM path without opening the rest of the host namespace;
	// replies are covered by the established/related rule above.
	if c.HostBridgeIP.IsValid() {
		proxyPorts := []int{ServiceProxyPort, LegacyServiceProxyPort}
		if c.QualificationOnly {
			proxyPorts = []int{ServiceProxyPort}
		}
		if c.sandbox() {
			proxyPorts = nil
		}
		if c.RehearsalRunID != "" && !c.QualificationOnly {
			proxyPorts = append(proxyPorts, rehearsalPostgresProxyPort, rehearsalObjectProxyPort)
		}
		// ADR-20261031193635 slice 6c: only a contained branch guest reaches
		// the bridge object relay; nobody else has a use for it.
		if c.EnvironmentBranchContained {
			proxyPorts = append(proxyPorts, api.EnvironmentBranchObjectRelayPort)
		}
		for _, port := range proxyPorts {
			add("add", "rule", "ip", "faas", "forward", "iifname", c.Tap,
				"ip", "daddr", c.HostBridgeIP.String(), "tcp", "dport", strconv.Itoa(port), "accept")
		}
		if c.ServiceProxyHTTPS && !c.sandbox() {
			add("add", "rule", "ip", "faas", "forward", "iifname", c.Tap,
				"ip", "daddr", c.HostBridgeIP.String(), "tcp", "dport", strconv.Itoa(ServiceProxyHTTPSPort), "accept")
		}
		dnsPort := ServiceDiscoveryDNSPort
		switch {
		case c.RehearsalRunID != "":
			dnsPort = RehearsalServiceDiscoveryDNSPort
		case c.SandboxRegistries:
			dnsPort = SandboxRegistriesDNSPort
		case c.SandboxWeb:
			dnsPort = SandboxWebDNSPort
		}
		add("add", "rule", "ip", "faas", "forward", "iifname", c.Tap,
			"ip", "daddr", c.HostBridgeIP.String(), "udp", "dport", strconv.Itoa(dnsPort), "accept")
		add("add", "rule", "ip", "faas", "forward", "iifname", c.Tap,
			"ip", "daddr", c.HostBridgeIP.String(), "tcp", "dport", strconv.Itoa(dnsPort), "accept")
		// Every other TCP port on the bridge address is refused with a reset
		// instead of falling through to the lateral-movement drop. A service
		// name the caller may not reach (a typo, another account's cache)
		// resolves to this address, so a client dialling it on its service
		// port (6379) gets "connection refused" at once rather than waiting
		// out its connect timeout. The guest already knows the address from
		// its route and DNS, so the reset discloses nothing.
		add("add", "rule", "ip", "faas", "forward", "iifname", c.Tap,
			"ip", "daddr", c.HostBridgeIP.String(), "meta", "l4proto", "tcp", "reject", "with", "tcp", "reset")
	}
	// PR scale-out tier-1 residual (Gap #4): per-netns operator
	// exception accept rules. Each entry emits
	// `iifname tap0 ip saddr <ex> accept` BEFORE the lateral-
	// movement deny (nftables is first-match, so an RFC1918
	// exception inside 10/8 must take precedence over the matching
	// `ip daddr 10.0.0.0/8 drop`). Gated behind the manifest flag
	// `danger_accept_rfc1918_lateral_movement` — operators must
	// explicitly authorize the lateral-movement consequence. Empty
	// OperatorExceptions emits zero rules; per-netns bytes are
	// byte-identical to the pre-Gap-4 output.
	if !c.QualificationOnly {
		for _, ex := range c.OperatorExceptions {
			add("add", "rule", "ip", "faas", "forward",
				"iifname", c.Tap, "ip", "saddr", ex.String(), "accept")
		}
	}
	// Provider-verified private destinations must be admitted before the
	// RFC1918 lateral-movement deny. The connector owns the readiness decision;
	// vmmd only receives these CIDRs on a ready wake and still keeps all other
	// RFC1918 destinations denied.
	if !c.QualificationOnly && len(c.PrivateNetworkFirewallRules) > 0 {
		cmds = append(cmds, c.ForwardPrivateNetworkFirewallRules(nft)...)
		// A non-empty rule set is an explicit allowlist. Drop unmatched private
		// egress before the general chain policy can accept it.
		if destinations := c.privateNetworkPolicyDestinations(); len(destinations) > 0 {
			var v4 []string
			for _, prefix := range destinations {
				if prefix.IsValid() && prefix.Addr().Is4() {
					v4 = append(v4, prefix.String())
				}
			}
			if len(v4) > 0 {
				add("add", "rule", "ip", "faas", "forward", "iifname", c.Tap, "ip", "daddr", "{", strings.Join(v4, ","), "}", "goto", EgressDropChain)
			}
		}
	} else if !c.QualificationOnly {
		if rule := c.ForwardPrivateNetworkRule(nft); rule != nil {
			cmds = append(cmds, rule)
		}
	}
	if !c.QualificationOnly && c.privateNetworkEnabled() {
		// DNAT'd private ingress is now addressed to the guest tap IP;
		// admit only the published application port on the private side.
		if len(c.PrivateNetworkFirewallRules) > 0 {
			cmds = append(cmds, c.privateFirewallIngressRules(nft)...)
			add("add", "rule", "ip", "faas", "forward", "iifname", c.PrivateVethPeer, "drop")
		} else {
			args := []string{"add", "rule", "ip", "faas", "forward", "iifname", c.PrivateVethPeer}
			if len(c.PrivateNetworkAllowedCIDRs) > 0 {
				args = append(args, "ip", "saddr", "{", strings.Join(prefixStrings(c.PrivateNetworkAllowedCIDRs), ","), "}")
			}
			args = append(args, "ip", "daddr", GuestIP, "tcp", "dport", strconv.Itoa(c.guestAppPort()), "ct", "status", "dnat", "accept")
			add(args...)
			if len(c.PrivateNetworkAllowedCIDRs) > 0 {
				add("add", "rule", "ip", "faas", "forward", "iifname", c.PrivateVethPeer, "drop")
			}
		}
	}
	// Spec §7 cap (only when ConntrackCap > 0): drop new forward flows whose
	// origin conntrack table already holds > N entries, so one misbehaving
	// tenant can't exhaust the host-wide conntrack table. Sits AFTER the
	// established/related accept (reply packets on existing flows keep flowing
	// regardless of count) and BEFORE the SMTP / lateral-movement drops (a
	// misbehaving app scanning many denied destinations still hits the cap).
	// `ct count over` is the native nft conntrack primitive (nft ≥ 1.0.7);
	// the named counter makes `nft list counters` PR-C-readable.
	if rule := c.forwardConnlimitRule(nft); rule != nil {
		cmds = append(cmds, rule)
	}
	if !c.QualificationOnly {
		// ADR-031 restricts guest-originated egress, not published ingress.
		// Admit only TCP DNAT from the public peer onto the guest TAP, after
		// the conntrack cap. Keep this rule even with an empty allowlist:
		// a live policy update can switch the chain to drop without a wake.
		// DNAT status preserves port retargeting without admitting direct
		// access to unpublished guest ports or bypassing guest egress rules.
		add("add", "rule", "ip", "faas", "forward", "iifname", c.VethPeer,
			"oifname", c.Tap, "ip", "daddr", GuestIP, "meta", "l4proto", "tcp",
			"ct", "status", "dnat", "accept")
		if c.PublicForwarding && c.HostBridgeIP.IsValid() && c.HostIP.IsValid() {
			add("add", "rule", "ip", "faas", "forward", "iifname", c.VethPeer,
				"oifname", c.Tap, "ip", "saddr", c.HostBridgeIP.String(), "ip", "daddr", GuestIP,
				"meta", "l4proto", "udp", "ct", "status", "dnat", "accept")
		}
		cmds = append(cmds, c.serviceAddressRules(nft)...)
		cmds = append(cmds, c.databaseRouteRules(nft)...)
	}

	// Lateral-movement deny (spec §11 + ADR-023 + ADR-034) — the v4
	// half of the shared DenySet. ADR-031 reorders this list so
	// deny > allow on overlap with the per-app EgressAllowlist accept
	// rule below. Per-CIDR rules (PR-E) so each entry's drop count
	// is observable via `nft list counters` and surfaces on
	// <daemon>_egress_deny_total{cidr,family}. The aggregate set
	// syntax (`ip daddr { … } drop`) did not allow per-CIDR counter
	// attribution; nft v1.0.6+ prefers per-key rules with counter
	// attachment. The single-counter set shape would have produced
	// one anonymous bucket for the whole list — useless for the
	// "which CIDR is this tenant hitting?" tenant support question.
	for _, e := range ds.Entries {
		if e.Family != FamilyV4 {
			continue
		}
		add("add", "rule", "ip", "faas", "forward",
			"iifname", c.Tap, "ip", "daddr", e.Prefix.String(),
			"counter", "name", e.CounterName, "goto", EgressDropChain)
	}
	// ADR-361: count new destinations (fan-out), then drop guest-originated
	// new flows over the plan's rate and anything that is not TCP, before
	// any accept below.
	cmds = append(cmds, c.egressFanoutRule(nft, "ip"))
	cmds = append(cmds, c.egressFloodRule(nft, "ip")...)
	cmds = append(cmds, c.egressRateRule(nft, "ip")...)
	cmds = append(cmds, c.sandboxUDPAcceptRules(nft, "ip")...)
	cmds = append(cmds, c.egressNonTCPRule(nft, "ip"))
	cmds = append(cmds, c.egressFlowRule(nft, "ip"))
	// ADR-20261211105334: a sandbox session's deny ranges, then its allowed
	// ranges and resolved port pairs, before the DNS gate.
	cmds = append(cmds, c.sandboxRuleChainRules(nft, "ip")...)
	// ADR-031 + ADR-032 per-app egress allowlist. Placed AFTER the
	// lateral-movement deny but BEFORE the SMTP drop so explicitly
	// allowlisted destinations can use submission ports 465/587.
	// ForwardAllowlistRule excludes TCP port 25, which remains
	// universally blocked. The rule is still after the deny block so
	// internal/private/metadata destinations cannot be allowlisted.
	// Empty EgressAllowlist means no rule and current behaviour is
	// preserved (chain-default accept does the work). The v4 helper
	// is called here, after the v4 lateral-movement drop and before
	// the SMTP deny; the v6 helper is called later, after the v6
	// lateral-movement drop. Each rule stays inside its family chain
	// block before that chain's terminal policy.
	if !c.QualificationOnly {
		if rule := c.ForwardAllowlistRule(nft); rule != nil {
			cmds = append(cmds, rule)
		}
	}
	if rule := c.egressDNSGateRule(nft, "ip"); rule != nil {
		cmds = append(cmds, rule)
	}
	// Keep the historical terminal drop rule byte-compatible for the
	// renderer contract, and put the named counter in a preceding
	// non-terminal rule so it observes the same packets. This comes
	// after the allowlist exception, so 465/587 reach explicitly
	// allowlisted destinations while port 25 still drops.
	add("add", "rule", "ip", "faas", "forward", "iifname", c.Tap, "tcp", "dport", "{", c.denySMTPPortsSet(), "}", "counter", "name", EgressDenyCounterSMTP)
	add("add", "rule", "ip", "faas", "forward", "iifname", c.Tap, "tcp", "dport", "{", c.denySMTPPortsSet(), "}", "goto", EgressDropChain)
	// ADR-361 port policy: everything not accepted above must be TCP to an
	// egress_ports port. Allowlisted destinations were accepted above on any
	// TCP port but the forbidden ones (465/587 stay open, bug hunt H69);
	// bound managed databases are accepted just before it on their own port.
	if !c.QualificationOnly {
		cmds = append(cmds, c.egressDatabaseRule(nft, "ip")...)
		cmds = append(cmds, c.egressPortRule(nft, "ip"))
	}
	if len(c.EgressAllowlist) > 0 {
		add("add", "rule", "ip", "faas", "forward", "iifname", c.Tap,
			"counter", "name", EgressDenyCounterAllowlist, "goto", EgressDropChain)
	}
	// The per-netns table is `ip faas` (not `inet faas` — nft requires an
	// ip6-family table for `ip6 daddr` rules; mixing `ip` and `ip6` matches
	// in one table is rejected). We keep the host-level table as `inet faas`
	// and accept the table-family divergence here. A future migration to a
	// per-netns `inet faas` table is a follow-up if we want to collapse the
	// two; see ADR-023 "rejected alternatives" for the trade-off.
	add("add", "table", "ip6", "faas")
	cmds = append(cmds, c.ipv6SourceRules(nft)...)
	cmds = append(cmds, c.quarantineRules(nft, "ip6")...)
	cmds = append(cmds, c.egressPolicyObjects(nft, "ip6")...)
	// Same counter object for the v6 chain — faas_cap is scoped per table,
	// so ip faas.faas_cap and ip6 faas.faas_cap are independent (ADR-023).
	if c.ConntrackCap > 0 {
		add("add", "counter", "ip6", "faas", "faas_cap", "{}")
	}
	if len(c.EgressAllowlist) > 0 {
		add("add", "counter", "ip6", "faas", EgressDenyCounterAllowlist, "{}")
	}
	// PR-E: pre-declare the v6 per-CIDR drop counters on the v6 chain
	// (mirror of the v4 loop above). Same dropped-counter-no-attach
	// risk applies — these counters must exist before the rules below
	// reference them.
	for _, e := range ds.Entries {
		if e.Family == FamilyV6 {
			add("add", "counter", "ip6", "faas", e.CounterName, "{}")
		}
	}
	add("add", "chain", "ip6", "faas", "forward", "{", "type", "filter", "hook", "forward", "priority", "filter", ";", "policy", forwardPolicy, ";", "}")
	// Accept reply traffic first (mirrors the v4 chain above) so a published
	// request's IPv6 reply isn't dropped by the lateral-movement deny.
	cmds = append(cmds, c.sandboxUDPRateRule(nft, "ip6")...)
	add("add", "rule", "ip6", "faas", "forward", "ct", "state", "established,related", "accept")
	// Circuit updates replace both families in one transaction; declare the
	// IPv6 set and rule as well, after accepting established connections.
	cmds = append(cmds, c.egressCircuitRules(nft, "ip6")...)
	// §7 cap mirrored on the v6 chain: spec mandates one per-instance budget
	// without distinguishing v4 vs v6 entries. Without this sibling a guest
	// could flood only IPv6 to exhaust the conntrack table separately. Placed
	// AFTER the established/related accept and BEFORE the ip6 daddr deny,
	// mirroring the v4 placement. Same named counter — the v4 rule's
	// faas_cap and this rule's faas_cap are independent counters (nft named
	// counters are scoped per chain/table); PR-C will need to sum them when
	// it reads cap-hit telemetry. See comments on forwardConnlimitRule.
	if rule := c.forwardConnlimitRule6(nft); rule != nil {
		cmds = append(cmds, rule)
	}
	if !c.QualificationOnly {
		if rule := c.ForwardPrivateNetworkRule6(nft); rule != nil {
			cmds = append(cmds, rule)
		}
	}
	// PR-E: per-CIDR v6 lateral-movement deny rules (mirror of the v4
	// loop above). Same observability contract: each entry's drop count
	// surfaces on <daemon>_egress_deny_total{cidr,family} via the
	// vmmd's scrape adapter.
	for _, e := range ds.Entries {
		if e.Family != FamilyV6 {
			continue
		}
		add("add", "rule", "ip6", "faas", "forward",
			"iifname", c.Tap, "ip6", "daddr", e.Prefix.String(),
			"counter", "name", e.CounterName, "goto", EgressDropChain)
	}
	// ADR-032 — per-app egress allowlist v6 mirror. Same placement
	// contract as the v4 sibling above (AFTER deny, BEFORE
	// chain-policy), only on the v6 chain. Empty EgressAllowlist or
	// a v4-only allowlist returns nil here — v6 stays at
	// chain-policy drop (because forwardChainPolicy flips when the
	// single field is non-empty), with no per-chain accept rule.
	cmds = append(cmds, c.egressFanoutRule(nft, "ip6"))
	cmds = append(cmds, c.egressFloodRule(nft, "ip6")...)
	cmds = append(cmds, c.egressRateRule(nft, "ip6")...)
	cmds = append(cmds, c.sandboxUDPAcceptRules(nft, "ip6")...)
	cmds = append(cmds, c.egressNonTCPRule(nft, "ip6"))
	cmds = append(cmds, c.egressFlowRule(nft, "ip6"))
	cmds = append(cmds, c.sandboxRuleChainRules(nft, "ip6")...)
	if !c.QualificationOnly {
		if rule := c.ForwardAllowlistRule6(nft); rule != nil {
			cmds = append(cmds, rule)
		}
	}
	if rule := c.egressDNSGateRule(nft, "ip6"); rule != nil {
		cmds = append(cmds, rule)
	}
	if !c.QualificationOnly {
		cmds = append(cmds, c.egressDatabaseRule(nft, "ip6")...)
		cmds = append(cmds, c.egressPortRule(nft, "ip6"))
	}
	if len(c.EgressAllowlist) > 0 {
		add("add", "rule", "ip6", "faas", "forward", "iifname", c.Tap,
			"counter", "name", EgressDenyCounterAllowlist, "goto", EgressDropChain)
	}
	cmds = append(cmds, c.sandboxTrafficCommands(nft, "ip")...)
	cmds = append(cmds, c.sandboxTrafficCommands(nft, "ip6")...)
	cmds = append(cmds, c.sandboxUploadCommands()...)
	cmds = append(cmds, c.ipv6NATRules(nft)...)
	cmds = append(cmds, c.privateConntrackPolicyCommands(nft)...)
	cmds = append(cmds, c.RehearsalNftCommands()...)
	cmds = append(cmds, c.EnvironmentBranchNftCommands()...)
	cmds = append(cmds, c.GuestGuardCommands()...)
	return cmds
}

// GuestGuardCommands installs the anti-spoofing guard when GuestMAC is set
// (ADR-20261027090013 §10). It hooks the tap's ingress, ahead of every
// other rule and of NAT, so a guest that is root cannot send a frame from
// another MAC, an IPv4 packet from another address, an ARP claim for
// another address, or any other protocol, IPv6 included.
func (c Config) GuestGuardCommands() [][]string {
	if c.GuestMAC == "" {
		return nil
	}
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	cmds := [][]string{
		nft("add", "table", "netdev", GuestGuardTable),
		nft("add", "counter", "netdev", GuestGuardTable, GuestSpoofCounter, "{}"),
		nft("add", "chain", "netdev", GuestGuardTable, "ingress", "{", "type", "filter", "hook", "ingress", "device", c.Tap,
			"priority", "-500", ";", "policy", "drop", ";", "}"),
		nft("add", "rule", "netdev", GuestGuardTable, "ingress", "ether", "saddr", "!=", c.GuestMAC,
			"counter", "name", GuestSpoofCounter, "drop"),
		nft("add", "rule", "netdev", GuestGuardTable, "ingress", "ether", "type", "ip", "ip", "saddr", GuestIP, "accept"),
		nft("add", "rule", "netdev", GuestGuardTable, "ingress", "ether", "type", "arp", "arp", "saddr", "ether", c.GuestMAC,
			"arp", "saddr", "ip", GuestIP, "accept"),
	}
	cmds = append(cmds, c.ipv6GuardRules(nft)...)
	return append(cmds, nft("add", "rule", "netdev", GuestGuardTable, "ingress", "counter", "name", GuestSpoofCounter, "drop"))
}

// Counter and set names for the ADR-361 tenant egress policy.
const (
	EgressDenyCounterPolicy = "faas_egress_denied"
	EgressDenyCounterRate   = "faas_egress_rate"
	EgressPortsSet          = "egress_ports"
	guestDNSChain           = "guest_dns"

	// EgressNewDstCounter counts guest-originated new flows to a destination
	// address the guest has not contacted within EgressDstTimeout. vmmd turns
	// it into distinct new destinations per minute, the fan-out signal that
	// catches scanning and spraying (ADR-361 decision 6).
	EgressNewDstCounter = "faas_egress_new_dst"
	EgressDstSet        = "egress_dsts"
	EgressDstTimeout    = "10m"
	// egressDstSetSize bounds the kernel memory of the destination set. A
	// full set stops remembering new addresses, so every further new
	// destination keeps counting: the signal saturates upward, never down.
	egressDstSetSize = 65535

	// EgressFloodCounter counts guest-originated new flows dropped because
	// one destination address received more than EgressDestConnRate per
	// second (ADR-361 decision 9). EgressDstRateSet holds one per-address
	// token bucket; idle entries expire after egressDstRateTimeout.
	EgressFloodCounter   = "faas_egress_flood"
	EgressDstRateSet     = "egress_dst_rate"
	egressDstRateTimeout = "1m"
	// EgressResolvedSet holds the addresses the guest may open TCP to under
	// DNS gating (ADR-373): each resolved address with its own timeout.
	// EgressUnresolvedCounter counts new flows dropped because their
	// destination was never resolved through the bridge resolver.
	EgressResolvedSet       = "egress_resolved"
	EgressUnresolvedCounter = "faas_egress_unresolved"
	// EgressFlowSet records every destination address and TCP port the
	// guest opened a new flow to, after the rate limits (ADR-371). vmmd
	// lists it each poll and persists the new entries to the egress flow
	// log, so an abuse report about the platform's egress address can be
	// traced to one instance. Entries refresh on every new flow and expire
	// after EgressFlowTimeout of silence.
	EgressFlowSet     = "egress_flows"
	EgressFlowTimeout = "10m"
	// EgressBlockedSet records the destination address, protocol and port
	// of every guest TCP or UDP new flow a policy rule blocked: internal and
	// metadata addresses, SMTP, ports outside egress_ports, unresolved
	// destinations, anything outside an allowlist. Policy rules `goto`
	// EgressDropChain, which updates the set and drops. Rate, flood and
	// conntrack-cap limits drop inline and are not recorded (their counters
	// cover them, and recording a flood would only churn the set). vmmd logs
	// new entries as blocked rows of the egress flow log.
	EgressBlockedSet = "egress_blocked"
	EgressDropChain  = "egress_drop"
	// egressBlockedSetSize and egressBlockedRecordRate bound what one guest
	// can make vmmd log: the policy drops run before the flood and rate
	// limits, so a guest scanning an internal range would otherwise fill the
	// set at line rate. Over the rate, attempts are still dropped and
	// counted, just not recorded; a scan shows up as its first destinations.
	egressBlockedSetSize     = 4096
	egressBlockedRecordRate  = "20/second"
	egressBlockedRecordBurst = "100"
	// EgressDatabaseSet holds address . port pairs of the app's bound managed
	// databases (ADR 20261026150000), each with the answer's timeout, so the
	// database port opens only to those addresses on every plan.
	EgressDatabaseSet = "egress_db"
	// egressDatabaseSetSize bounds the set: a database host answers with a
	// handful of addresses and an app binds a few databases.
	egressDatabaseSetSize = api.DatabaseEgressInstanceFamilyMax
)

// egressPolicyObjects declares the policy counters and the egress_ports set
// (with its elements) in one family's faas table. Counters must exist
// before the rules that name them.
func (c Config) egressPolicyObjects(nft func(...string) []string, family string) [][]string {
	addrType := "ipv4_addr"
	if family == "ip6" {
		addrType = "ipv6_addr"
	}
	cmds := [][]string{
		nft("add", "counter", family, "faas", EgressDenyCounterPolicy, "{}"),
		nft("add", "set", family, "faas", EgressPortsSet, "{", "type", "inet_service", ";", "}"),
		nft("add", "counter", family, "faas", EgressNewDstCounter, "{}"),
		nft("add", "set", family, "faas", EgressDstSet, "{", "type", addrType, ";", "flags", "dynamic,timeout", ";",
			"timeout", EgressDstTimeout, ";", "size", strconv.Itoa(egressDstSetSize), ";", "}"),
		nft("add", "set", family, "faas", EgressFlowSet, "{", "type", addrType, ".", "inet_service", ";", "flags", "dynamic,timeout", ";",
			"timeout", EgressFlowTimeout, ";", "size", strconv.Itoa(egressDstSetSize), ";", "}"),
	}
	if c.EgressConnRate > 0 {
		cmds = append(cmds, nft("add", "counter", family, "faas", EgressDenyCounterRate, "{}"))
	}
	if c.EgressDestConnRate > 0 {
		cmds = append(cmds,
			nft("add", "counter", family, "faas", EgressFloodCounter, "{}"),
			nft("add", "set", family, "faas", EgressDstRateSet, "{", "type", addrType, ";", "flags", "dynamic,timeout", ";",
				"timeout", egressDstRateTimeout, ";", "size", strconv.Itoa(egressDstSetSize), ";", "}"))
	}
	if c.DNSGated {
		cmds = append(cmds,
			nft("add", "counter", family, "faas", EgressUnresolvedCounter, "{}"),
			nft("add", "set", family, "faas", EgressResolvedSet, "{", "type", addrType, ";", "flags", "timeout", ";",
				"size", strconv.Itoa(api.DNSGatedEgressInstanceFamilyMax), ";", "}"))
	}
	if c.DatabaseEgress {
		cmds = append(cmds, nft("add", "set", family, "faas", EgressDatabaseSet, "{", "type", addrType, ".", "inet_service", ";", "flags", "timeout", ";",
			"size", strconv.Itoa(egressDatabaseSetSize), ";", "}"))
	}
	if elems := c.EgressPortElements(); elems != "" {
		cmds = append(cmds, nft("add", "element", family, "faas", EgressPortsSet, "{", elems, "}"))
	}
	cmds = append(cmds, c.sandboxRuleSetsCommands(nft, family)...)
	return append(cmds, c.egressDropChain(nft, family)...)
}

// egressDropChain declares the egress_blocked set and the egress_drop chain
// the policy drops jump to. The chain records the destination, protocol and
// port of a blocked guest TCP or UDP new flow, then drops it, so vmmd can
// log blocked attempts next to the flows that went out (ADR-371 addendum).
// The record and the drop are separate rules: a full set fails the update
// and an exceeded record rate ends the rule before it, and either way the
// next rule still drops. Recording is rate-limited per instance and the set
// is small (egressBlockedSetSize) so a scan cannot flood the log. The chain's last rule
// is an unconditional drop, so `goto egress_drop` is a drop verdict. ICMP and
// other protocols carry no port and are dropped without a record. Only
// guest-originated (tap) packets are recorded; the callers already match
// the tap, the guard keeps the record rule guest-scoped on its own.
func (c Config) egressDropChain(nft func(...string) []string, family string) [][]string {
	addrType := "ipv4_addr"
	if family == "ip6" {
		addrType = "ipv6_addr"
	}
	return [][]string{
		nft("add", "set", family, "faas", EgressBlockedSet, "{", "type", addrType, ".", "inet_proto", ".", "inet_service", ";", "flags", "dynamic,timeout", ";",
			"timeout", EgressFlowTimeout, ";", "size", strconv.Itoa(egressBlockedSetSize), ";", "}"),
		nft("add", "chain", family, "faas", EgressDropChain),
		nft("add", "rule", family, "faas", EgressDropChain, "iifname", c.Tap, "meta", "l4proto", "{", "tcp,udp", "}", "ct", "state", "new",
			"limit", "rate", egressBlockedRecordRate, "burst", egressBlockedRecordBurst, "packets",
			"update", "@"+EgressBlockedSet, "{", family, "daddr", ".", "meta", "l4proto", ".", "th", "dport", "}"),
		nft("add", "rule", family, "faas", EgressDropChain, "drop"),
	}
}

// EgressPortElements renders EgressPorts as a sorted, de-duplicated,
// comma-joined nft element list, or "" when there are none. Port 0 is
// skipped.
func (c Config) EgressPortElements() string {
	seen := make(map[uint16]bool, len(c.EgressPorts))
	ports := make([]int, 0, len(c.EgressPorts))
	for _, p := range c.EgressPorts {
		if p == 0 || seen[p] {
			continue
		}
		seen[p] = true
		ports = append(ports, int(p))
	}
	sort.Ints(ports)
	out := make([]string, len(ports))
	for i, p := range ports {
		out[i] = strconv.Itoa(p)
	}
	return strings.Join(out, ",")
}

// EgressPortsUpdateCommands replaces the egress_ports set contents in both
// families with c.EgressPorts (ADR-361). Run them as one `nft -f`
// transaction so the guest never sees an empty set. Used to update a live
// instance and to retarget an unused prepared namespace.
func (c Config) EgressPortsUpdateCommands() [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	elems := c.EgressPortElements()
	var cmds [][]string
	for _, family := range []string{"ip", "ip6"} {
		cmds = append(cmds, nft("flush", "set", family, "faas", EgressPortsSet))
		if elems != "" {
			cmds = append(cmds, nft("add", "element", family, "faas", EgressPortsSet, "{", elems, "}"))
		}
	}
	return cmds
}

// egressFanoutRule counts a guest-originated new flow whose destination is
// not in egress_dsts, then remembers the destination. It only counts, so it
// runs first: blocked and rate-limited attempts are part of the signal.
func (c Config) egressFanoutRule(nft func(...string) []string, family string) []string {
	return nft("add", "rule", family, "faas", "forward", "iifname", c.Tap, "ct", "state", "new",
		family, "daddr", "!=", "@"+EgressDstSet, "counter", "name", EgressNewDstCounter,
		"add", "@"+EgressDstSet, "{", family, "daddr", "}")
}

// egressFloodRule drops guest-originated new flows to one destination
// address beyond EgressDestConnRate per second. Each address gets its own
// token bucket in egress_dst_rate. It runs before the per-VM rate limit so
// a single-target flood is attributed to faas_egress_flood.
func (c Config) egressFloodRule(nft func(...string) []string, family string) [][]string {
	if c.EgressDestConnRate <= 0 {
		return nil
	}
	burst := max(c.EgressDestConnBurst, c.EgressDestConnRate)
	return [][]string{nft("add", "rule", family, "faas", "forward", "iifname", c.Tap, "ct", "state", "new",
		"update", "@"+EgressDstRateSet, "{", family, "daddr", "limit", "rate", "over",
		fmt.Sprintf("%d/second", c.EgressDestConnRate), "burst", strconv.Itoa(burst), "packets", "}",
		"counter", "name", EgressFloodCounter, "drop")}
}

// egressRateRule drops guest-originated new flows over EgressConnRate.
func (c Config) egressRateRule(nft func(...string) []string, family string) [][]string {
	if c.EgressConnRate <= 0 {
		return nil
	}
	burst := max(c.EgressConnBurst, c.EgressConnRate)
	return [][]string{nft("add", "rule", family, "faas", "forward", "iifname", c.Tap,
		"ct", "state", "new", "limit", "rate", "over", fmt.Sprintf("%d/second", c.EgressConnRate),
		"burst", strconv.Itoa(burst), "packets", "counter", "name", EgressDenyCounterRate, "drop")}
}

// egressNonTCPRule drops guest-originated traffic that is not TCP. Earlier
// rules have already accepted established flows, bridge services, pinned
// DNS and private networking.
func (c Config) egressNonTCPRule(nft func(...string) []string, family string) []string {
	return nft("add", "rule", family, "faas", "forward", "iifname", c.Tap,
		"meta", "l4proto", "!=", "tcp", "counter", "name", EgressDenyCounterPolicy, "goto", EgressDropChain)
}

// egressDNSGateRule drops guest-originated new TCP flows to addresses the
// guest never resolved through the bridge resolver (ADR-373). It runs after
// the ADR-031 allowlist accept, so allowlisted destinations are exempt.
func (c Config) egressDNSGateRule(nft func(...string) []string, family string) []string {
	if !c.DNSGated {
		return nil
	}
	return nft("add", "rule", family, "faas", "forward", "iifname", c.Tap, "ct", "state", "new",
		family, "daddr", "!=", "@"+EgressResolvedSet, "counter", "name", EgressUnresolvedCounter, "goto", EgressDropChain)
}

// ResolvedEgressAddCommands adds fresh addresses to the egress_resolved
// sets (ADR-373), each expiring after ttl. v4 and v6 addresses go to their
// family's set. Run them as one nft -f transaction.
// Use ResolvedEgressRefreshCommands to renew existing elements.
func (c Config) ResolvedEgressAddCommands(addrs []netip.Addr, ttl time.Duration) [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	secs := int(max(ttl, time.Second) / time.Second)
	var v4, v6 []string
	for _, a := range addrs {
		elem := fmt.Sprintf("%s timeout %ds", a.Unmap(), secs)
		if a.Unmap().Is4() {
			v4 = append(v4, elem)
		} else {
			v6 = append(v6, elem)
		}
	}
	var cmds [][]string
	if len(v4) > 0 {
		cmds = append(cmds, nft("add", "element", "ip", "faas", EgressResolvedSet, "{", strings.Join(v4, ", "), "}"))
	}
	if len(v6) > 0 {
		cmds = append(cmds, nft("add", "element", "ip6", "faas", EgressResolvedSet, "{", strings.Join(v6, ", "), "}"))
	}
	return cmds
}

// egressFlowRule records the destination and port of a guest-originated TCP
// new flow (ADR-371). It runs after the rate limits and the non-TCP drop, so
// it sees TCP flows that were not rate-limited; the port policy may still
// drop some of them.
func (c Config) egressFlowRule(nft func(...string) []string, family string) []string {
	return nft("add", "rule", family, "faas", "forward", "iifname", c.Tap, "ct", "state", "new",
		"update", "@"+EgressFlowSet, "{", family, "daddr", ".", "tcp", "dport", "}")
}

// egressDatabaseRule accepts guest TCP to a bound managed database's address
// and port (ADR 20261026150000). It runs just before the port policy, after
// the DNS gate and the SMTP drop, so it widens only egress_ports and only for
// those pairs.
func (c Config) egressDatabaseRule(nft func(...string) []string, family string) [][]string {
	if !c.DatabaseEgress {
		return nil
	}
	return [][]string{nft("add", "rule", family, "faas", "forward", "iifname", c.Tap,
		family, "daddr", ".", "tcp", "dport", "@"+EgressDatabaseSet, "accept")}
}

// DatabaseEgressAddCommands adds address . port pairs to the egress_db sets,
// each expiring after ttl. v4 and v6 addresses go to their family's set. Run
// them as one nft -f transaction.
// Use DatabaseEgressRefreshCommands to renew existing elements.
func (c Config) DatabaseEgressAddCommands(addrs []netip.Addr, port uint16, ttl time.Duration) [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	secs := int(max(ttl, time.Second) / time.Second)
	var v4, v6 []string
	for _, a := range addrs {
		elem := fmt.Sprintf("%s . %d timeout %ds", a.Unmap(), port, secs)
		if a.Unmap().Is4() {
			v4 = append(v4, elem)
		} else {
			v6 = append(v6, elem)
		}
	}
	var cmds [][]string
	if len(v4) > 0 {
		cmds = append(cmds, nft("add", "element", "ip", "faas", EgressDatabaseSet, "{", strings.Join(v4, ", "), "}"))
	}
	if len(v6) > 0 {
		cmds = append(cmds, nft("add", "element", "ip6", "faas", EgressDatabaseSet, "{", strings.Join(v6, ", "), "}"))
	}
	return cmds
}

// ResolvedEgressDeleteCommands removes addresses from the egress_resolved
// sets at once (ADR-20261210094342 §4). Each is added first with a short
// timeout, so the delete never fails on an address that already expired.
// Run the entire result in one atomic nft transaction.
func (c Config) ResolvedEgressDeleteCommands(addrs []netip.Addr) [][]string {
	var cmds [][]string
	for _, add := range c.ResolvedEgressAddCommands(addrs, time.Second) {
		del := append([]string(nil), add...)
		del[5] = "delete"
		keys := strings.Split(del[len(del)-2], ", ")
		for i, key := range keys {
			keys[i], _, _ = strings.Cut(key, " timeout ")
		}
		del[len(del)-2] = strings.Join(keys, ", ")
		cmds = append(cmds, add, del)
	}
	return cmds
}

// ResolvedEgressRefreshCommands renews timeouts on Linux 6.8 too, where
// adding an existing element succeeds without updating its expiration.
// Run the entire result in one atomic nft transaction.
func (c Config) ResolvedEgressRefreshCommands(addrs []netip.Addr, ttl time.Duration) [][]string {
	return refreshTimedElements(c.ResolvedEgressAddCommands(addrs, ttl))
}

// DatabaseEgressRefreshCommands renews bound database grants atomically.
func (c Config) DatabaseEgressRefreshCommands(addrs []netip.Addr, port uint16, ttl time.Duration) [][]string {
	return refreshTimedElements(c.DatabaseEgressAddCommands(addrs, port, ttl))
}

func refreshTimedElements(adds [][]string) [][]string {
	var cmds [][]string
	for _, add := range adds {
		// Ensure an absent key exists before deletion. Deleting and adding it
		// in the same transaction resets the expiration without a traffic gap.
		del := append([]string(nil), add...)
		del[5] = "delete"
		keys := strings.Split(del[len(del)-2], ", ")
		for i, key := range keys {
			keys[i], _, _ = strings.Cut(key, " timeout ")
		}
		del[len(del)-2] = strings.Join(keys, ", ")
		cmds = append(cmds, add, del, add)
	}
	return cmds
}

// egressPortRule drops guest-originated TCP to any port outside egress_ports.
func (c Config) egressPortRule(nft func(...string) []string, family string) []string {
	return nft("add", "rule", family, "faas", "forward", "iifname", c.Tap,
		"tcp", "dport", "!=", "@"+EgressPortsSet, "counter", "name", EgressDenyCounterPolicy, "goto", EgressDropChain)
}

// GuestDNSPinCommands redirects every DNS query the guest sends, to any
// destination, to the bridge resolver (ADR-361, ADR-170), or to the
// registries-only resolver for a sandbox in registries mode. It is its own nat
// chain so RetargetAppPortCommands, which flushes prerouting, never removes
// it.
func (c Config) GuestDNSPinCommands(nft func(...string) []string) [][]string {
	if !c.HostBridgeIP.IsValid() || !c.HostBridgeIP.Is4() {
		return nil
	}
	resolver := ServiceDiscoveryDNSPort
	switch {
	case c.SandboxRegistries:
		resolver = SandboxRegistriesDNSPort
	case c.SandboxWeb:
		resolver = SandboxWebDNSPort
	}
	target := fmt.Sprintf("%s:%d", c.HostBridgeIP, resolver)
	port := strconv.Itoa(ServiceDiscoveryDNSPort)
	return [][]string{
		nft("add", "chain", "ip", "faas", guestDNSChain, "{", "type", "nat", "hook", "prerouting", "priority", "dstnat", ";", "}"),
		nft("add", "rule", "ip", "faas", guestDNSChain, "iifname", c.Tap, "udp", "dport", port, "dnat", "to", target),
		nft("add", "rule", "ip", "faas", guestDNSChain, "iifname", c.Tap, "tcp", "dport", port, "dnat", "to", target),
	}
}

// PrivateNetworkNftCommands returns the additive rules needed when a live
// netns gains a Gregale private side-link. The full Wake ruleset is not safe to
// replay here because it would recreate counters and chains; callers append
// these rules after the side-link exists and use the existing private-route
// patch for the CIDR accept rule.
func (c Config) PrivateNetworkNftCommands() [][]string {
	if !c.privateNetworkEnabled() {
		return nil
	}
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	port := strconv.Itoa(c.guestAppPort())
	forward := []string{"insert", "rule", "ip", "faas", "forward", "iifname", c.PrivateVethPeer}
	if len(c.PrivateNetworkFirewallRules) > 0 {
		// Insert the drop first so later head-inserted accepts precede it.
		cmds := [][]string{nft("insert", "rule", "ip", "faas", "forward", "iifname", c.PrivateVethPeer, "drop")}
		for _, rule := range c.privateFirewallIngressRules(func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }) {
			if len(rule) > 5 {
				rule[5] = "insert"
			}
			cmds = append(cmds, rule)
		}
		cmds = append(cmds, nft("add", "rule", "ip", "faas", "prerouting", "iifname", c.PrivateVethPeer,
			"ip", "daddr", c.PrivateNetworkAddress.String(), "tcp", "dport", strconv.Itoa(AppPort),
			"dnat", "to", fmt.Sprintf("%s:%s", GuestIP, port)))
		cmds = append(cmds, nft("add", "rule", "ip", "faas", "postrouting", "oifname", c.PrivateVethPeer,
			"ip", "saddr", GuestIP, "snat", "to", c.PrivateNetworkAddress.String()))
		return append(cmds, c.privateServiceDNAT(nft)...)
	}
	if len(c.PrivateNetworkAllowedCIDRs) > 0 {
		forward = append(forward, "ip", "saddr", "{", strings.Join(prefixStrings(c.PrivateNetworkAllowedCIDRs), ","), "}")
	}
	forward = append(forward, "ip", "daddr", GuestIP, "tcp", "dport", port, "ct", "status", "dnat", "accept")
	cmds := [][]string{
		nft("add", "rule", "ip", "faas", "prerouting", "iifname", c.PrivateVethPeer,
			"ip", "daddr", c.PrivateNetworkAddress.String(), "tcp", "dport", strconv.Itoa(AppPort),
			"dnat", "to", fmt.Sprintf("%s:%s", GuestIP, port)),
		nft("add", "rule", "ip", "faas", "postrouting", "oifname", c.PrivateVethPeer,
			"ip", "saddr", GuestIP, "snat", "to", c.PrivateNetworkAddress.String()),
		nft(forward...),
	}
	if len(c.PrivateNetworkAllowedCIDRs) > 0 {
		cmds = append(cmds, nft("add", "rule", "ip", "faas", "forward", "iifname", c.PrivateVethPeer, "drop"))
	}
	return append(cmds, c.privateServiceDNAT(nft)...)
}

// denySet returns the DenySet to render against. Falls back to
// NewDefaultDenySet() when Config.DenySet is the zero value
// (pkg/fcvm/manager.go::Wake does not set it today — the default
// is the only contract). PR-E promotes this single-source-of-truth
// resolution so the per-CIDR deny loop and the conntrack-cap rule
// use the same DenySet (no risk of the per-CIDR loop enumerating
// one set while the cap rule reads another).
//
// Internal to NftCommands — do not invoke from anywhere else.
func (c Config) denySet() DenySet {
	if len(c.DenySet.Entries) == 0 {
		return NewDefaultDenySet()
	}
	return c.DenySet
}

// denySMTPPortsSet returns the comma-joined SMTP port set used by
// the per-netns forward chain's `tcp dport { … } drop` rule. Falls
// back to NewDefaultDenySet() when Config.DenySet is the zero value
// (pkg/fcvm/manager.go::Wake does not set it today — the default
// is the only contract).
//
// Internal to NftCommands — do not invoke from anywhere else.
func (c Config) denySMTPPortsSet() string {
	if len(c.DenySet.SMTPPorts) == 0 {
		return NewDefaultDenySet().SMTPPortsCommaSet()
	}
	return c.DenySet.SMTPPortsCommaSet()
}

// forwardConnlimitRule emits a single-element argv (or nothing when the
// cap is disabled) for the §7 per-instance conntrack cap on the IPv4
// forward chain. Factored out from NftCommands so the disabled/zero
// branch is unit-testable without forking the entire ruleset, and so
// the "stringly-quoted counter name" stays in one place. See Config.
// ConntrackCap for the rule's contract.
//
// Internal to NftCommands — do not invoke from anywhere else.
func (c Config) forwardConnlimitRule(nft func(...string) []string) []string {
	if c.ConntrackCap <= 0 {
		return nil
	}
	return nft("add", "rule", "ip", "faas", "forward", "ct", "count", "over",
		fmt.Sprintf("%d", c.ConntrackCap), "counter", "name", `"faas_cap"`, "drop")
}

// forwardConnlimitRule6 is the IPv6 sibling of forwardConnlimitRule.
// Same ConntrackCap value, table family switched to `ip6`. Both
// counters are named "faas_cap" — nft scopes named counters per
// chain/table family, so the v4 and v6 counters don't collide even
// though they share the name. PR-C reads both via `nft list
// counters` and sums them.
//
// Internal to NftCommands — do not invoke from anywhere else.
func (c Config) forwardConnlimitRule6(nft func(...string) []string) []string {
	if c.ConntrackCap <= 0 {
		return nil
	}
	return nft("add", "rule", "ip6", "faas", "forward", "ct", "count", "over",
		fmt.Sprintf("%d", c.ConntrackCap), "counter", "name", `"faas_cap"`, "drop")
}

// forwardChainPolicy returns the nft `policy` word for the per-netns
// forward chain (shared between the v4 and v6 sibling chains so the
// two stay in lock-step). Empty EgressAllowlist keeps the historical
// `accept` default — every non-deny-listed destination reaches the
// public internet, unchanged from before ADR-031. Non-empty flips
// to `drop`: the allowlist accept rule becomes the only egress path,
// the explicit lateral-movement deny rules still run BEFORE the
// accept rule (deny > allow on overlap), and the SMTP rule continues
// to block port 25 while 465/587 require an allowlisted destination.
// Unlisted destinations fall through to the chain policy and are dropped.
//
// Why not keep `policy accept` always and append a terminal
// `iifname "tap0" drop`? Two reasons: (1) the operator's intent —
// "I pinned an allowlist" — is expressed most clearly by an actual
// change of policy, not by a *new* drop rule that's easy to miss in
// argv sub-list reasoning; (2) the chain-policy word is the same
// concept across both v4 and v6 chains and stays in one helper
// instead of being duplicated in two argv builders.
//
// Internal to NftCommands — do not invoke from anywhere else.
// QuarantinePriority runs the quarantine base chains before the regular
// filter chains (priority 0). Order does not change the outcome, because a
// drop in any base chain is final, but running first keeps the drop counter
// honest: a quarantined guest's packets are counted here, not by a later
// deny rule.
const QuarantinePriority = "-10"

// QuarantineDropCounter counts packets a quarantine chain dropped.
const QuarantineDropCounter = "quarantine_drop"

// quarantineRules renders the ADR-732 isolation for one table family:
//
//   - forward: replies to flows the platform opened (established/related)
//     pass; every other packet from the guest drops; a new flow to the guest
//     is admitted only from VethPeer, the platform's path, so a private
//     network side-link cannot reach the fork.
//   - input: replies to connections the namespace opened (vmmd's bridge to
//     the guest) pass; nothing the guest starts reaches the namespace.
//
// Each chain's policy is accept so packets the chain does not match fall
// through to the regular chains unchanged.
func (c Config) quarantineRules(nft func(parts ...string) []string, family string) [][]string {
	if !c.Quarantine {
		return nil
	}
	chain := func(name, hook string) []string {
		return nft("add", "chain", family, "faas", name, "{", "type", "filter", "hook", hook,
			"priority", QuarantinePriority, ";", "policy", nftPolicyAccept, ";", "}")
	}
	rule := func(parts ...string) []string {
		return nft(append([]string{"add", "rule", family, "faas"}, parts...)...)
	}
	drop := []string{"counter", "name", QuarantineDropCounter, "drop"}
	return [][]string{
		nft("add", "counter", family, "faas", QuarantineDropCounter, "{}"),
		chain("quarantine_forward", "forward"),
		rule("quarantine_forward", "ct", "state", "established,related", "accept"),
		rule(append([]string{"quarantine_forward", "iifname", c.Tap}, drop...)...),
		rule(append([]string{"quarantine_forward", "oifname", c.Tap, "iifname", "!=", c.VethPeer}, drop...)...),
		chain("quarantine_input", "input"),
		// vmmd's per-instance bridge reaches the guest from inside this
		// namespace, so the guest's replies arrive on the input hook. Accept
		// those; drop anything the guest itself starts toward the namespace.
		rule("quarantine_input", "ct", "state", "established,related", "accept"),
		rule(append([]string{"quarantine_input", "iifname", c.Tap}, drop...)...),
	}
}

func (c Config) forwardChainPolicy() string {
	if c.QualificationOnly {
		return nftPolicyDrop
	}
	if len(c.EgressAllowlist) == 0 {
		return nftPolicyAccept
	}
	return nftPolicyDrop
}

// ForwardAllowlistRule (ADR-031 + ADR-032, tier-2 PR-B: also used
// from pkg/fcvm.Manager.UpdateEgressAllowlist for in-place netns
// patches) emits the IPv4 half of the per-app outbound IP
// allowlist accept rule, or nil when EgressAllowlist is empty or
// contains no v4 entries (so current behaviour — chain-policy
// accept — stays the default for any vmmd that hasn't been wired,
// any app that didn't PATCH the list, or any list that holds only
// v6 entries — the v6 half is emitted by ForwardAllowlistRule6).
// Shape:
//
//	nft add rule ip faas forward
//	  iifname "tap0" ip daddr { CIDR1,CIDR2,… } tcp dport != { 22,23,25,… } accept
//
// The excluded ports are api.TenantEgressAllowlistBlockedPorts: the ADR-361
// forbidden ports but 465 and 587 (bug hunt H69).
//
// The CIDR set uses comma-joined values inside `{ … }` with NO
// trailing whitespace, matching the modern-nft syntax gate at
// pkg/netns/policy.go (PR #128's comma-required regression net —
// memory `nft-cidr-set-comma-required`). Order in the v4 chain:
// AFTER lateral-movement deny and BEFORE the SMTP drop. The rule
// excludes TCP port 25, so 465/587 are enabled only for explicitly
// listed destinations while port 25 remains denied.
//
// TCP port 25 is intentionally excluded from the accept rule so the
// universal SMTP deny below remains effective. Ports 465/587 are
// therefore reachable only when their destination is explicitly listed.
// UDP and non-TCP traffic retain the existing allowlist semantics.
//
// Exported because Manager.UpdateEgressAllowlist renders the same
// argv against a live netns (in-place patch) using a per-netns
// `nft` builder; the internal NftCommands path also calls it via
// the closure it threads.
func (c Config) ForwardAllowlistRule(nft func(...string) []string) []string {
	var v4 []string
	for _, p := range c.EgressAllowlist {
		if p.Addr().Is4() {
			v4 = append(v4, p.String())
		}
	}
	if len(v4) == 0 {
		return nil
	}
	return nft("add", "rule", "ip", "faas", "forward",
		"iifname", c.Tap, "ip", "daddr", "{", strings.Join(v4, ","), "}", "tcp", "dport", "!=", "{", AllowlistBlockedPortsSet(), "}", "accept")
}

// AllowlistBlockedPortsSet renders api.TenantEgressAllowlistBlockedPorts as
// an nft set body: allowlisted destinations get every TCP port except these
// (port 25 included; 465 and 587 stay open), so an allowlist narrows egress
// without reopening the ADR-361 abuse ports (bug hunt H69).
func AllowlistBlockedPortsSet() string {
	ports := api.TenantEgressAllowlistBlockedPorts()
	parts := make([]string, len(ports))
	for i, port := range ports {
		parts[i] = strconv.Itoa(port)
	}
	return strings.Join(parts, ",")
}

// ForwardAllowlistRule6 (ADR-032 — v6 mirror of ForwardAllowlistRule;
// tier-2 PR-B: also called from pkg/fcvm.Manager.UpdateEgressAllowlist
// for the in-place v6 patch) emits the per-app outbound IPv6
// allowlist accept rule, or nil when EgressAllowlist is empty or
// contains no v6 entries. Same shape as the v4 helper but with
// the `ip6` family keyword and the `ip6 faas forward` chain (nft
// rejects mixing `ip` and `ip6 daddr` matches in one table —
// ADR-023). Order in the v6 chain: AFTER the v6 lateral-movement
// deny (deny > allow on overlap), BEFORE chain-default accept
// (unlisted destinations drop when an allowlist exists on the v6
// chain). The canonical TCP blocked-port exclusion matches the v4 public rule
// and distinguishes its handle from private and database exceptions.
//
// Exported for the same reason as ForwardAllowlistRule: the live
// in-place patch path runs against the same argv shape, just on
// a different netns.
func (c Config) ForwardAllowlistRule6(nft func(...string) []string) []string {
	var v6 []string
	for _, p := range c.EgressAllowlist {
		if !p.Addr().Is4() {
			v6 = append(v6, p.String())
		}
	}
	if len(v6) == 0 {
		return nil
	}
	return nft("add", "rule", "ip6", "faas", "forward",
		"iifname", c.Tap, "ip6", "daddr", "{", strings.Join(v6, ","), "}", "tcp", "dport", "!=", "{", AllowlistBlockedPortsSet(), "}", "accept")
}

// ForwardPrivateNetworkRule emits the v4 accept rule for provider-verified
// private destinations. It is intentionally separate from EgressAllowlist:
// attaching a VPC must not flip public egress to an allowlist-only policy.
func (c Config) ForwardPrivateNetworkRule(nft func(...string) []string) []string {
	if len(c.PrivateNetworkFirewallRules) > 0 {
		return nil
	}
	var v4 []string
	for _, p := range c.privateNetworkPolicyDestinations() {
		if p.Addr().Is4() {
			v4 = append(v4, p.String())
		}
	}
	if len(v4) == 0 {
		return nil
	}
	return nft("add", "rule", "ip", "faas", "forward",
		"iifname", c.Tap, "ip", "daddr", "{", strings.Join(v4, ","), "}", "accept")
}

// ForwardPrivateNetworkRule6 is the IPv6 sibling of
// ForwardPrivateNetworkRule. The public API currently accepts IPv4-only
// attachment ranges, but keeping the family split makes the renderer safe for
// a future dual-stack connector and mirrors the existing allowlist helpers.
func (c Config) ForwardPrivateNetworkRule6(nft func(...string) []string) []string {
	if len(c.PrivateNetworkFirewallRules) > 0 {
		return nil
	}
	var v6 []string
	for _, p := range c.privateNetworkPolicyDestinations() {
		if !p.Addr().Is4() {
			v6 = append(v6, p.String())
		}
	}
	if len(v6) == 0 {
		return nil
	}
	return nft("add", "rule", "ip6", "faas", "forward",
		"iifname", c.Tap, "ip6", "daddr", "{", strings.Join(v6, ","), "}", "accept")
}

func (c Config) privateNetworkPolicyDestinations() []netip.Prefix {
	if len(c.PrivateNetworkAllowedCIDRs) > 0 {
		return c.PrivateNetworkAllowedCIDRs
	}
	return c.PrivateNetworkCIDRs
}

func prefixStrings(prefixes []netip.Prefix) []string {
	out := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		out = append(out, prefix.String())
	}
	return out
}

// The private-policy history table survives these resets: old conntrack
// destinations must remain classified after policy withdrawal and restart.
// NftResetCommands returns the best-effort argv list that brings the
// per-netns nftables table to a clean slate before NftCommands runs.
// Each `delete table` exits non-zero when the table is absent (first
// boot, or just-rebuilt netns) — that is expected; the caller logs the
// failure and continues. The reset succeeds when the table persists
// across two back-to-back runs without an intervening TeardownCommands,
// e.g. a re-run of NftCommands after a partial failure (add table ran,
// rules didn't install), or a future code path that rerenders without
// re-creating the netns. Cold boot itself does NOT hit this branch —
// pkg/fcvm/manager.go:cleanup() always runs TeardownCommands, which
// `ip netns del`s the netns and drops every per-netns nft table with it.
//
// Best-effort, not fatal — this is the only place in the per-instance
// lifecycle where we accept nft returning non-zero. Splitting it from
// NftCommands keeps the ruleset's own commands strictly atomic.
func (c Config) NftResetCommands() [][]string {
	nx := []string{"ip", "netns", "exec", c.Netns, "nft"}
	nft := func(parts ...string) []string { return append(append([]string{}, nx...), parts...) }
	cmds := [][]string{
		nft("delete", "table", "ip", "faas"),
		// Mirror the IPv6 table reset (ADR-023 split). Same best-effort
		// shape as the v4 entry: if the table is absent (first boot, freshly
		// created netns) the delete fails and the caller continues; if the
		// table persists across rerun (partial-failure rerender), the
		// delete succeeds and the subsequent `add table ip6 faas` does not
		// collide. See NftResetCommands doc comment for why cold boot
		// itself does not exercise this branch.
		nft("delete", "table", "ip6", "faas"),
	}
	// Only a guarded VM has the guard table; others spawn no extra process.
	if c.GuestMAC != "" {
		cmds = append(cmds, nft("delete", "table", "netdev", GuestGuardTable))
	}
	return cmds
}

// TcCommands returns the argv list that applies the per-plan bandwidth
// cap (spec §7: per-instance egress cap 10 / 25 / 100 / 250 Mbit via
// tc). A root qdisc shapes only the packets its device transmits, so
// each direction needs its own:
//
//   - VethPeer, the instance namespace's end, transmits what the guest
//     sends toward the host and the internet. That is guest egress, the
//     cap the spec and the abuse desk rely on, and the same bytes ADR-046
//     meters as VethHost rx_bytes (#4382: the cap used to sit only on
//     VethHost, leaving egress unshaped). It runs inside the namespace,
//     which teardown deletes with the qdisc. The private side-link
//     carries only the account's own network and stays unshaped.
//   - VethHost, the root-namespace end, transmits traffic toward the
//     guest. That qdisc predates the egress one and keeps inbound
//     throughput as it was.
//
// tbf is the simplest single-rate shaper; an htb class hierarchy is
// unnecessary for a per-veth root cap where every instance gets its own
// qdisc on its own link. burst 32kbit / latency 400ms are conservative
// defaults — burst covers ~4× the smallest rate's packet-per-MTU
// comfortably inside tbf's limit ceiling.
//
// When EgressMbit == 0 the caller MUST skip TcCommands entirely (see
// Manager.setupNetwork's `if nc.EgressMbit > 0` guard). Returning an
// empty slice here would silently swallow a misconfigured cap; refusing
// to run the argv when zero is the clearer behaviour.
func (c Config) TcCommands() [][]string {
	rate := fmt.Sprintf("%dmbit", c.EgressMbit)
	return [][]string{
		{"tc", "qdisc", "add", "dev", c.VethHost, "root", "tbf",
			"rate", rate, "burst", "32kbit", "latency", "400ms"},
		{"ip", "netns", "exec", c.Netns, "tc", "qdisc", "add", "dev", c.VethPeer, "root", "tbf",
			"rate", rate, "burst", "32kbit", "latency", "400ms"},
	}
}

// TcResetCommands returns the best-effort argv list that removes any
// existing root qdisc on VethHost before TcCommands runs. On a fresh
// boot VethHost is brand-new and `tc qdisc del` exits non-zero (no
// qdisc to delete); the caller logs and continues. On a snapshot-
// restore Wake the netns — and VethHost — outlive the VM (the qdisc
// was applied on the prior wake and the link was kept up across
// park), so `tc qdisc del` succeeds and lets the subsequent `add`
// win. Mirrors the NftResetCommands pattern (PR #36).
//
// No teardown is needed: ip link del VethHost in TeardownCommands
// drops the host qdisc when it drops the link, and ip netns del drops
// the egress qdisc with VethPeer.
func (c Config) TcResetCommands() [][]string {
	return [][]string{
		{"tc", "qdisc", "del", "dev", c.VethHost, "root"},
		{"ip", "netns", "exec", c.Netns, "tc", "qdisc", "del", "dev", c.VethPeer, "root"},
	}
}

func (c Config) privateIngressAddresses() []netip.Addr {
	addresses := []netip.Addr{c.PrivateNetworkAddress}
	if c.PrivateNetworkServiceAddress.IsValid() && c.PrivateNetworkServiceAddress != c.PrivateNetworkAddress {
		addresses = append(addresses, c.PrivateNetworkServiceAddress)
	}
	return addresses
}

func (c Config) privateServiceDNAT(nft func(...string) []string) [][]string {
	if !c.PrivateNetworkServiceAddress.IsValid() {
		return nil
	}
	return [][]string{nft("add", "rule", "ip", "faas", "prerouting", "iifname", c.PrivateVethPeer, "ip", "daddr", c.PrivateNetworkServiceAddress.String(), "tcp", "dport", strconv.Itoa(AppPort), "dnat", "to", fmt.Sprintf("%s:%d", GuestIP, c.guestAppPort()))}
}
