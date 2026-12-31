// Package manifest is the loader + validator for the Gregale split-box
// deployment manifest (issue #911 / ADR-110).
//
// One YAML document at deploy/manifest/splitbox.yaml is the source of
// truth for every host in a multi-box fleet: hostnames, roles,
// endpoints, overlay, DNS, PostgreSQL, release digests, storage roots,
// cgroup/slice requirements, and certificate authority wiring. The
// `gregale manifest validate` subcommand and the `make lint-manifest`
// CI gate both consume this package, so every check runs through one
// canonical validation path (issue #911 completeness contract).
//
// Scope (PR-0): the schema enums and shape, the structural validator,
// the TOML table-placement check, and the wire-format (SemVer) gate.
// The renderer (PR-2), the release bundle installer (PR-3), and the
// doctor (PR-4) consume this package but ship in later PRs.
//
// Out of scope (PR-0): provisioning secrets (PR-X refactor of the
// v1 deploy/controlplane/bootstrap.sh, now RETIRED 2026-08-15 by
// issue #911 / PR-1 — see deploy/controlplane/RETIRED.md), the actual
// file generation (PR-2), runtime checks against a live fleet (PR-4).
package manifest

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"gopkg.in/yaml.v3"
)

// SchemaVersion is the contract version of the manifest schema. The
// SemVer major-version is bumped when a breaking shape change lands
// (new required field, renamed key, tightened enum). Patch-level
// changes (clarifying a comment, adding an optional field) keep the
// major version the same. The validator refuses to parse a manifest
// whose declared schema_version is not in SupportedSchemaVersions.
//
// The decision to use SemVer (per the issue #911 plan's "manifest
// versioning" open question) keeps `git_sha` release IDs and `SchemaVersion`
// manifest IDs on independent axes: a release bundle's git_sha pins
// the binary, while the manifest it ships with pins the deployment
// shape. The two compose.
const SchemaVersion = "1.0.0"

// MaxComputeNodes is the supported production fleet ceiling for the
// manifest/Ansible deployment path. It is an explicit contract rather than a
// claim about the theoretical scheduler capacity: raising it should follow a
// scale validation run and a review of resolver, firewall, and rollout costs.
const MaxComputeNodes = 1000

// SupportedSchemaVersions lists every schema_version the validator
// accepts. Schema-evolution policy: keep the previous major version on
// a bump for at least one release cycle (so an operator upgrading
// binaries can read the manifest they already have), but the renderer
// (PR-2) only knows how to render the current major. Tests pin this
// list to the canonical set so a forgotten bump surfaces at PR time.
var SupportedSchemaVersions = []string{
	SchemaVersion,
}

// Manifest is the parsed root of a split-box deployment manifest. Field
// tags follow the YAML convention from gregalemanifest (the
// customer-side gregale.yaml loader at pkg/gregalemanifest/manifest.go);
// keep this in lockstep when adding fields so the operator-facing
// `gregale manifest validate` message stays consistent.
//
// Every field is a struct (not a pointer to a primitive) so the
// validator can walk sub-trees without nil-checking. Optional fields
// have a `*…` wrapper (per the pointer-bool pattern noted in the
// MEMORY index as a working idiom for this codebase).
type Manifest struct {
	// SchemaVersion is the contract version of the manifest schema.
	// The validator refuses to load a manifest whose schema_version
	// is not in SupportedSchemaVersions. Old manifests carrying a
	// schema_version lower than SchemaVersion still parse (the
	// previous major is supported), but the renderer (PR-2) only
	// emits the current major's shape.
	SchemaVersion string `yaml:"schema_version"`

	// Fleet is the list of hosts in the deployment. Each host has a
	// role from `pkg/role.AllRoles` and a stable transport endpoint. In
	// hostname-based fleets the private_dns adapter maps that name to the
	// provider's gathered private address. Single-box deployments declare
	// a single host with role `single-box`.
	Fleet Fleet `yaml:"fleet"`

	// Daemons is the per-daemon configuration. Keys are daemon names
	// (`schedd`, `vmmd`, …); each entry carries the listener, mTLS,
	// and outbound-dial addresses that the renderer (PR-2) writes
	// into the rendered /etc/faas/*.toml.
	//
	// Cross-box wiring: `outbound` carries the dial target on a
	// split-box fleet. On a single-box install the renderer ignores
	// outbound (every dial goes over the unix socket at /run/faas/).
	Daemons Daemons `yaml:"daemons"`

	// Overlay is the per-host overlay network (Wireguard/Tailscale)
	// identity. The manifest Ansible generator uses the fleet endpoint
	// names and private_dns adapter to populate private aliases; the
	// renderer uses the same endpoint port for per-daemon target_url entries.
	Overlay Overlay `yaml:"overlay"`

	// SSH limits who may reach sshd (ADR-20261109100000). Absent keeps the
	// provider boundary in charge (GCP IAP); present, sshd answers only the
	// private network (overlay.cidr, on overlay.interface when set) and
	// AllowedCIDRs. Bare-metal fleets with a public address on every host set it.
	SSH *SSH `yaml:"ssh,omitempty"`

	// DiskEncryption encrypts each host's data volume at rest, unlocked by
	// the other hosts' Tang servers (ADR-20261109120000). Absent: plain.
	DiskEncryption *DiskEncryption `yaml:"disk_encryption,omitempty"`

	// DNS is the public-facing hostname contract. apps_domain is the
	// single source of truth — gatewayd-internal, apid, and the CLI
	// PrintOK paths all read from it; a value of `gregale.dev` produces
	// `<slug>.gregale.dev`.
	DNS DNS `yaml:"dns"`

	// PrivateDNS is the provider-neutral name-resolution contract for
	// split-box transport names. It is deliberately separate from DNS:
	// the latter describes public application URLs, while this section
	// describes how the deployment keeps fleet and mTLS names private.
	// The current managed_hosts implementation is rendered by Ansible
	// from gathered host facts, so moving between GCP, Hetzner, or
	// another bare-metal provider does not require changing daemon URLs.
	PrivateDNS PrivateDNS `yaml:"private_dns,omitempty"`

	// PublicEdge configures what the public HTTPS edge serves beyond the
	// platform zone. Today that is customer custom domains (ADR-520).
	PublicEdge PublicEdge `yaml:"public_edge,omitempty"`

	// HotPath turns on the compute nodes' request- and wake-path switches
	// (hot_path.go).
	HotPath HotPath `yaml:"hot_path,omitempty"`

	// ManagedPostgres turns on native managed PostgreSQL (ADR-1027) on the
	// fleet's database hosts (managed_postgres.go).
	ManagedPostgres *ManagedPostgres `yaml:"managed_postgres,omitempty"`

	// ServiceTCP stages private TCP service addressing (ADR-576) on the
	// compute-only hosts (service_tcp.go).
	ServiceTCP *ServiceTCP `yaml:"service_tcp,omitempty"`

	// Secretd turns on the control plane's secret opener
	// (ADR-20261110210000 §3, secretd.go).
	Secretd *Secretd `yaml:"secretd,omitempty"`

	// PostgreSQL is the database cluster configuration. The renderer
	// needs the role names, the database name, and the migration
	// policy (the manifest validator checks the migration scope is
	// within the embedded migrations/ directory).
	PostgreSQL PostgreSQL `yaml:"postgresql"`

	// Release is the immutable release-tuple anchor. The renderer
	// anchors every rendered file's hash to this tuple; the doctor
	// (PR-4) reads it from /opt/faas/releases/<id>/manifest_hash.
	// PR-0 only validates the shape; PR-3 ships the bundle/install
	// path that materialises the tuple.
	Release Release `yaml:"release"`

	// Storage is the per-host filesystem layout. The renderer
	// creates these directories with the documented ownership/modes;
	// the doctor (PR-4) checks them post-install.
	Storage Storage `yaml:"storage"`

	// Cgroups is the cgroup v2 controller requirements. The
	// renderer writes +memory +cpu +io +pids to the per-host
	// subtree_control (the only place the production path lands
	// today is deploy/lima/run-metal.sh:84 + the renderer; the
	// v1 bootstrap.sh + ansible skip it — issue #911).
	Cgroups Cgroups `yaml:"cgroups"`

	// PKI is the certificate authority wiring. The renderer issues
	// per-daemon leaves using pkg/pki.RolesForBox(); the manifest
	// declares the CA cert fingerprint the doctor enforces.
	PKI PKI `yaml:"pki"`

	// Egress is the top-level egress-policy escape hatch. The
	// DangerAcceptRFC1918LateralMovement flag + the OverlayExceptions
	// CIDR list together widen the host forward chain + per-netns
	// forward chain beyond the §11 always-deny catalog. Both must
	// be set together — a CHECK constraint on the egress_policy DB
	// row (migration 00276) enforces the pair at runtime; the
	// manifest validator (Egress.validate) enforces the same pair at
	// apply time. PR scale-out tier-1 residual (Gap #4). The flag
	// name itself is load-bearing: any operator who skims the
	// manifest sees the consequence spelled out before they can
	// flip it.
	Egress Egress `yaml:"egress,omitempty"`

	// ObjectStorage places the customer object storage gateway
	// (s3-gatewayd) under the playbooks (ADR 20261025111015). Absent keeps
	// the gateway unmanaged; strict fleet verify then fails if one runs.
	ObjectStorage ObjectStorage `yaml:"object_storage,omitempty"`

	// InternalMail installs maild, the customer email service
	// (ADR-20261209094951), on the control plane. Absent leaves it
	// uninstalled; feature gates live in the operator env file.
	InternalMail InternalMail `yaml:"internal_mail,omitempty"`

	// LogArchive is the bucket customer logs are archived to. Absent leaves
	// each host's archive credential envelope untouched.
	LogArchive LogArchive `yaml:"log_archive,omitempty"`

	// ServingProbes turns on the compute nodes' serving probe and the
	// control plane's expected-probe inventory (serving_probes.go). Absent
	// leaves the fleet unconfigured.
	ServingProbes *ServingProbes `yaml:"serving_probes,omitempty"`

	// ArtifactSigner turns on the control plane's artifact signer
	// (ADR-20261109170000). Absent keeps sign.key on the compute nodes.
	ArtifactSigner ArtifactSigner `yaml:"artifact_signer,omitempty"`

	// WorkloadIdentity turns on workload-identity tokens (ADR-1141): the
	// renderer hands its source directory to every control-plane and
	// compute host, so the roles install the JWKS and the signing key.
	WorkloadIdentity WorkloadIdentity `yaml:"workload_identity,omitempty"`

	// OutboundRelay turns on the ADR-989 app outbound relay
	// (outbound_relay.go). Absent keeps GREGALE_OUTBOUND_URL closed in apps.
	OutboundRelay OutboundRelay `yaml:"outbound_relay,omitempty"`

	// AIGateway holds the AI gateway's deployment switches (ai_gateway.go).
	// Absent keeps the AI access-token host closed.
	AIGateway AIGateway `yaml:"ai_gateway,omitempty"`
}

// ObjectStorage is the s3-gatewayd deployment contract for the control plane.
type ObjectStorage struct {
	// Gateway is "managed" (the s3_gateway_service role installs and
	// health-gates s3-gatewayd, and Prometheus scrapes it) or empty/"off".
	Gateway string `yaml:"gateway,omitempty"`
	// ConfigSrc is the controller-local provider registry JSON the role
	// copies to /etc/faas/object-storage.json. Required when managed.
	ConfigSrc string `yaml:"config_src,omitempty"`
	// ProviderEnvSrc is the optional controller-local credential env file
	// for S3-compatible providers; GCS with attached ADC needs none.
	ProviderEnvSrc string `yaml:"provider_env_src,omitempty"`
	// ComputeNodes runs the gateway on every compute node of the cell as
	// well (ADR-20261031122757). It needs the managed gateway, the app edge
	// on the compute nodes, GatewayProviderEnvSrc and every compute host's
	// port_mbps.
	ComputeNodes bool `yaml:"compute_nodes,omitempty"`
	// GatewayProviderEnvSrc is the controller-local env file holding only
	// the gateway credentials the registry's gateway_*_env fields name.
	// Compute nodes get it instead of ProviderEnvSrc, so they never hold the
	// bucket-admin credential.
	GatewayProviderEnvSrc string `yaml:"gateway_provider_env_src,omitempty"`
	// ComputePublicReads has each compute node's app edge serve public
	// bucket reads itself, with the gateway credential and a part of the
	// node's port share, instead of forwarding them to the control plane
	// (ADR-20261031122757 step 7). It needs ComputeNodes.
	ComputePublicReads bool `yaml:"compute_public_reads,omitempty"`
}

// Managed reports whether the playbooks own s3-gatewayd.
func (o ObjectStorage) Managed() bool { return o.Gateway == "managed" }

// InternalMail is maild on the control plane (ADR-20261209094951 slice 8).
// The operator keeps both files on the controller; the internal_mail_service
// role copies them under /etc/faas/secrets/internal-mail.
type InternalMail struct {
	// Service is "managed" (install, enable and start faas-maild) or
	// empty/"off".
	Service string `yaml:"service,omitempty"`
	// EnvSrc is the controller-local maild environment file: tokens, the
	// FAAS_INTERNAL_MAIL_* gates and the tenant DKIM, test zone, bounce MX
	// and SPF settings (deploy/internal-mail.env.example).
	EnvSrc string `yaml:"env_src,omitempty"`
	// AgeIdentitySrc is the controller-local age identity that seals mail
	// payloads at rest.
	AgeIdentitySrc string `yaml:"age_identity_src,omitempty"`
}

// Managed reports whether the converge installs and runs maild.
func (m InternalMail) Managed() bool { return m.Service == "managed" }

func (m InternalMail) validate() Errors {
	var errs Errors
	switch m.Service {
	case "", "off", "managed":
	default:
		errs = append(errs, Error{"internal_mail.service", fmt.Sprintf("%q must be managed or off", m.Service)})
	}
	if m.Managed() {
		if !filepath.IsAbs(m.EnvSrc) {
			errs = append(errs, Error{"internal_mail.env_src", "must be an absolute controller path when maild is managed"})
		}
		if !filepath.IsAbs(m.AgeIdentitySrc) {
			errs = append(errs, Error{"internal_mail.age_identity_src", "must be an absolute controller path when maild is managed"})
		}
	} else if m.EnvSrc != "" || m.AgeIdentitySrc != "" {
		errs = append(errs, Error{"internal_mail.service", "must be managed when env_src or age_identity_src is set"})
	}
	return errs
}

func (o ObjectStorage) validate() Errors {
	var errs Errors
	switch o.Gateway {
	case "", "off", "managed":
	default:
		errs = append(errs, Error{"object_storage.gateway", fmt.Sprintf("%q must be managed or off", o.Gateway)})
	}
	if o.Managed() && !filepath.IsAbs(o.ConfigSrc) {
		errs = append(errs, Error{"object_storage.config_src", "must be an absolute controller path when the gateway is managed"})
	}
	if o.ProviderEnvSrc != "" && !filepath.IsAbs(o.ProviderEnvSrc) {
		errs = append(errs, Error{"object_storage.provider_env_src", "must be an absolute controller path"})
	}
	if !o.Managed() && (o.ConfigSrc != "" || o.ProviderEnvSrc != "") {
		errs = append(errs, Error{"object_storage.gateway", "must be managed when config_src or provider_env_src is set"})
	}
	if o.ComputeNodes && !o.Managed() {
		errs = append(errs, Error{"object_storage.compute_nodes", "needs the managed gateway"})
	}
	if o.ComputeNodes && !filepath.IsAbs(o.GatewayProviderEnvSrc) {
		errs = append(errs, Error{"object_storage.gateway_provider_env_src", "must be an absolute controller path when the gateway runs on compute nodes"})
	}
	if !o.ComputeNodes && o.GatewayProviderEnvSrc != "" {
		errs = append(errs, Error{"object_storage.gateway_provider_env_src", "is used only with compute_nodes"})
	}
	if o.ComputePublicReads && !o.ComputeNodes {
		errs = append(errs, Error{"object_storage.compute_public_reads", "needs compute_nodes: the app edge reads with the gateway credential and port share the compute gateway gets"})
	}
	return errs
}

// validateOnCompute checks what the gateway on compute nodes needs from the
// rest of the manifest (ADR-20261031122757): the app edge runs there too, and
// every compute host declares its port speed, from which its port share is
// rendered.
func (o ObjectStorage) validateOnCompute(edge PublicEdge, hosts []Host) Errors {
	if !o.ComputeNodes {
		return nil
	}
	var errs Errors
	if !edge.ComputeNodes {
		errs = append(errs, Error{"object_storage.compute_nodes", "needs public_edge.compute_nodes: the gateway's tunnel runs beside the app edge"})
	}
	for i, h := range hosts {
		if h.Role == "compute-only" && (h.PortMbps < MinHostPortMbps || h.PortMbps > MaxHostPortMbps) {
			errs = append(errs, Error{fmt.Sprintf("fleet.hosts[%d].port_mbps", i), fmt.Sprintf("must be %d–%d Mbit/s when the object gateway runs on compute nodes", MinHostPortMbps, MaxHostPortMbps)})
		}
	}
	return errs
}

// MinHostPortMbps and MaxHostPortMbps bound a host's declared port speed.
const (
	MinHostPortMbps = 100
	MaxHostPortMbps = 100_000
)

// WorkloadIdentity names the directory `gregalectl workload-identity init`
// wrote on the Ansible controller (ADR-1141 amendment 2026-10-24). Empty
// leaves issuance off, which is the default.
type WorkloadIdentity struct {
	SourceDir string `yaml:"source_dir,omitempty"`
}

func (w WorkloadIdentity) validate() Errors {
	if w.SourceDir == "" {
		return nil
	}
	if !filepath.IsAbs(w.SourceDir) || strings.ContainsAny(w.SourceDir, "\"\\\n\r") {
		return Errors{{"workload_identity.source_dir", "must be an absolute path on the Ansible controller, without quotes, backslashes or line breaks"}}
	}
	return nil
}

// Egress is the top-level egress-policy knob. PR scale-out
// tier-1 residual (Gap #4): the RFC1918 lateral-movement
// exception is gated behind a manifest flag with a name that
// makes the consequence impossible to miss in code review.
// The DB schema (migration 00078) enforces the pairing at the
// row level; the manifest validator enforces the same pairing
// at apply time so an operator can't bypass the row-level gate
// by editing TOML directly.
type Egress struct {
	// DangerAcceptRFC1918LateralMovement enables the per-host
	// host + per-netns forward chains to emit `ip saddr <ex>
	// accept` rules BEFORE the §11 deny block. Setting this
	// without listing at least one entry in OverlayExceptions
	// is rejected by the manifest validator and by the DB
	// CHECK constraint. Default: false. Operators using an
	// RFC1918 overlay (e.g. 10.42.0.0/24) MUST enable this
	// flag AND list the overlay CIDR in OverlayExceptions —
	// otherwise the §11 deny would block bridged tenant
	// traffic to the overlay.
	DangerAcceptRFC1918LateralMovement bool `yaml:"danger_accept_rfc1918_lateral_movement,omitempty"`

	// OverlayExceptions is the explicit list of CIDRs the host
	// + per-netns forward chains accept ahead of the §11 deny
	// block. Each entry must be a valid netip.Prefix; an empty
	// list means "no exceptions" (the deny block stands).
	// Combined with DangerAcceptRFC1918LateralMovement this
	// is the only sanctioned path to route overlay traffic
	// through an RFC1918 range.
	OverlayExceptions []string `yaml:"overlay_exceptions,omitempty"`

	// TenantGateway (ADR-372) routes tenant egress from every compute node
	// through a WireGuard tunnel to a dedicated egress gateway, so tenant
	// traffic leaves from the gateway's address instead of the nodes'.
	// Absent keeps each node's direct path.
	TenantGateway *TenantEgressGateway `yaml:"tenant_gateway,omitempty"`

	// AgentGateway (ADR-20261117185346) carries every agent VM's egress
	// through its own WireGuard tunnel and public addresses, apart from
	// customer apps'. Absent keeps agent VMs on the tenant path.
	AgentGateway *AgentEgressGateway `yaml:"agent_gateway,omitempty"`

	// SandboxNodeEgress (ADR-20261112121456 §3 amendment 1) lets web-mode
	// sandbox sessions leave from their compute node's own address while
	// the fleet has no egress gateway (vmmd FAAS_SANDBOX_WEB_NODE_EGRESS).
	// The session controls stay: DNS gating, connection rates, the flow
	// log, the abuse hold and the domain budget. Moving sessions to a
	// dedicated gateway later is a manifest change: declare AgentGateway
	// and turn on its vmmd switch, which takes precedence, then drop this.
	SandboxNodeEgress bool `yaml:"sandbox_node_egress,omitempty"`

	// TenantIPv6 (ADR-20261213134629) gives VMs that leave from their
	// compute node IPv6 egress: vmmd FAAS_TENANT_IPV6, host IPv6
	// forwarding, and the fd64:fa00::/96 masquerade out the uplink. A node
	// whose uplink lacks a global IPv6 address or default route keeps
	// IPv6 off. Fleets routing tenant egress through a gateway stay IPv4.
	TenantIPv6 bool `yaml:"tenant_ipv6,omitempty"`
}

// TenantEgressGateway describes the operator-provisioned egress gateway.
type TenantEgressGateway struct {
	// Endpoint is the gateway's WireGuard listener, host:port.
	Endpoint string `yaml:"endpoint"`
	// PublicKey is the gateway's WireGuard public key (base64, 32 bytes).
	PublicKey string `yaml:"public_key"`
	// TunnelCIDR is the private IPv4 tunnel network. The gateway takes the
	// first host address; a compute node named <prefix>-<N> takes host
	// address N+1 (TenantTunnelAddress).
	TunnelCIDR string `yaml:"tunnel_cidr"`
	// SSHHost is the address Ansible uses to converge the gateway. Empty
	// means the endpoint host.
	SSHHost string `yaml:"ssh_host,omitempty"`
}

// AnsibleHost is the inventory address of the gateway.
func (g *TenantEgressGateway) AnsibleHost() string {
	if g.SSHHost != "" {
		return g.SSHHost
	}
	host, _, _ := net.SplitHostPort(g.Endpoint)
	return host
}

// ListenPort is the gateway's WireGuard UDP port from Endpoint.
func (g *TenantEgressGateway) ListenPort() int {
	_, port, _ := net.SplitHostPort(g.Endpoint)
	n, _ := strconv.Atoi(port)
	return n
}

// TenantGatewayAddress is the gateway's tunnel address: the first host
// address of tunnelCIDR.
func TenantGatewayAddress(tunnelCIDR string) (netip.Prefix, error) {
	tunnel, err := netip.ParsePrefix(tunnelCIDR)
	if err != nil || !tunnel.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("tenant tunnel CIDR %q is not IPv4", tunnelCIDR)
	}
	return netip.PrefixFrom(tunnel.Masked().Addr().Next(), tunnel.Bits()), nil
}

// tenantBridgeCIDR is the default tenant bridge network (api.HostBridgeCIDR);
// the tunnel must not overlap it or tenant replies would be misrouted.
var tenantBridgeCIDR = netip.MustParsePrefix("10.100.0.0/16")

func (g *TenantEgressGateway) validate(overlayCIDR string) Errors {
	if g == nil {
		return nil
	}
	var errs Errors
	add := func(field, msg string) { errs = append(errs, Error{"egress.tenant_gateway." + field, msg}) }
	host, port, err := net.SplitHostPort(g.Endpoint)
	if n, perr := strconv.Atoi(port); err != nil || host == "" || perr != nil || n < 1 || n > 65535 {
		add("endpoint", fmt.Sprintf("%q must be host:port", g.Endpoint))
	}
	if g.SSHHost != "" && strings.ContainsAny(g.SSHHost, " \t\n/") {
		add("ssh_host", fmt.Sprintf("%q must be a host name or address", g.SSHHost))
	}
	if key, err := base64.StdEncoding.DecodeString(g.PublicKey); err != nil || len(key) != 32 {
		add("public_key", "must be a base64 WireGuard public key (32 bytes)")
	}
	tunnel, err := netip.ParsePrefix(g.TunnelCIDR)
	switch {
	case err != nil || !tunnel.Addr().Is4():
		add("tunnel_cidr", fmt.Sprintf("%q must be an IPv4 CIDR", g.TunnelCIDR))
	case !tunnel.Addr().IsPrivate() || tunnel.Bits() < 16 || tunnel.Bits() > 29:
		add("tunnel_cidr", fmt.Sprintf("%q must be a private IPv4 network between /16 and /29", g.TunnelCIDR))
	case tunnel.Overlaps(tenantBridgeCIDR):
		add("tunnel_cidr", fmt.Sprintf("%q overlaps the tenant bridge %s", g.TunnelCIDR, tenantBridgeCIDR))
	default:
		if overlay, oerr := netip.ParsePrefix(overlayCIDR); oerr == nil && tunnel.Overlaps(overlay) {
			add("tunnel_cidr", fmt.Sprintf("%q overlaps the overlay %s", g.TunnelCIDR, overlay))
		}
	}
	return errs
}

var nodeNameIndex = regexp.MustCompile(`-(\d+)$`)

// TenantTunnelAddress is the tunnel address of the compute node nodeName in
// tunnelCIDR (ADR-372): host address N+1 for a name ending in -N. The
// gateway holds host address 1.
func TenantTunnelAddress(tunnelCIDR, nodeName string) (netip.Prefix, error) {
	tunnel, err := netip.ParsePrefix(tunnelCIDR)
	if err != nil || !tunnel.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("tenant tunnel CIDR %q is not IPv4", tunnelCIDR)
	}
	label, _, _ := strings.Cut(nodeName, ".")
	m := nodeNameIndex.FindStringSubmatch(label)
	if m == nil {
		return netip.Prefix{}, fmt.Errorf("node name %q does not end in -<number>", nodeName)
	}
	size := uint64(1) << (32 - tunnel.Bits())
	n, err := strconv.ParseUint(m[1], 10, 32)
	if err != nil || n < 1 || n+1 >= size-1 {
		return netip.Prefix{}, fmt.Errorf("node %q does not fit in tenant tunnel %s", nodeName, tunnelCIDR)
	}
	base := tunnel.Masked().Addr().As4()
	v := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
	v += uint32(n + 1) // n+1 < size <= 2^32, checked above
	addr := netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
	return netip.PrefixFrom(addr, tunnel.Bits()), nil
}

// validate enforces the pair-check at manifest-load time:
// DangerAcceptRFC1918LateralMovement is rejected when the exceptions
// list is empty (the flag without a target is a no-op that risks
// being silently flipped on by a future maintainer); an exception
// without the flag is rejected (the flag is the operator's explicit
// acknowledgement of the lateral-movement consequence — without it
// the exception would silently widen the §11 deny catalog). Each
// entry's CIDR must parse via netip.ParsePrefix. The DB CHECK
// constraint (migration 00276_egress_policy_exceptions.sql) is
// the row-level mirror of this gate.
func (e *Egress) validate(overlayCIDR string) Errors {
	errs := e.TenantGateway.validate(overlayCIDR)
	errs = append(errs, e.AgentGateway.validate(overlayCIDR, e.TenantGateway)...)
	errs = append(errs, e.AgentGateway.validateIPv6(e.TenantIPv6, e.TenantGateway)...)
	if !e.DangerAcceptRFC1918LateralMovement && len(e.OverlayExceptions) == 0 {
		// Quiet default — no flag, no exceptions. Nothing to do.
		return errs
	}
	if e.DangerAcceptRFC1918LateralMovement && len(e.OverlayExceptions) == 0 {
		errs = append(errs, Error{
			"egress",
			"danger_accept_rfc1918_lateral_movement=true requires at least one entry in overlay_exceptions (the flag is the explicit acknowledgement; without a target the flag is a no-op and risks being silently flipped on)",
		})
	}
	if len(e.OverlayExceptions) > 0 && !e.DangerAcceptRFC1918LateralMovement {
		errs = append(errs, Error{
			"egress",
			"overlay_exceptions requires danger_accept_rfc1918_lateral_movement=true (the flag is the explicit acknowledgement of the lateral-movement consequence; without it the exception would silently widen the §11 deny catalog)",
		})
	}
	for i, raw := range e.OverlayExceptions {
		path := fmt.Sprintf("egress.overlay_exceptions[%d]", i)
		if _, err := netip.ParsePrefix(raw); err != nil {
			errs = append(errs, Error{path, fmt.Sprintf("invalid CIDR %q: %v", raw, err)})
		}
	}
	return errs
}

// Fleet is the list of hosts in the deployment. Each host must have a
// unique name and a role from `pkg/role.AllRoles`. Single-box installs
// declare exactly one host with role `single-box`.
type Fleet struct {
	Hosts          []Host                `yaml:"hosts"`
	DynamicCompute *DynamicComputePolicy `yaml:"dynamic_compute,omitempty"`
}

// DynamicComputePolicy is the signed authorization boundary for adding
// compute-only hosts without publishing a new release manifest for every
// machine. The release manifest still owns daemon, PKI, storage, and network
// policy; a short-lived signed FleetEnrollmentBundle owns the provider SSH
// facts for one node. Runtime endpoints are derived from NamePrefix,
// private_dns.zone, and daemons.vmmd.bind rather than accepted from the
// provider claim.
type DynamicComputePolicy struct {
	Enabled    bool     `yaml:"enabled"`
	MaxNodes   int      `yaml:"max_nodes"`
	NamePrefix string   `yaml:"name_prefix"`
	Tags       []string `yaml:"tags,omitempty"`
}

// ComputeNodeCount returns the number of compute-only hosts in the fleet.
// Keeping this count in the manifest package gives validators, deployment
// tooling, and scale checks one definition of the production fleet size.
func (f Fleet) ComputeNodeCount() int {
	count := 0
	for _, host := range f.Hosts {
		if host.Role == "compute-only" {
			count++
		}
	}
	return count
}

// Host is one control-plane node in the fleet. `name` is the canonical
// identity (matches `compute_nodes.name` in the database) and `role`
// is one of `pkg/role.AllRoles`. `Overlay` is a pointer because the
// per-host override is optional; StorageDevice is an explicit path
// override and is empty when the host already owns its fast-root mount.
type Host struct {
	Name    string  `yaml:"name"`
	Role    string  `yaml:"role"`
	Address string  `yaml:"address,omitempty"`
	Overlay *string `yaml:"overlay,omitempty"`
	// StorageDevice is an optional provider-neutral block-device path for
	// this host's fast root. It is intentionally per-host because stable
	// /dev/disk/by-id paths differ between providers and machines. When it
	// is empty, the deployment requires an already-mounted fast root instead
	// of guessing which disk is safe to format.
	StorageDevice string `yaml:"storage_device,omitempty"`
	// Tags are free-form, opaque labels the doctor uses to filter
	// checks (e.g. `--role=compute-only` skips cert checks for the
	// egress server leaf, which lives on the control-plane box).
	Tags []string `yaml:"tags,omitempty"`
	// Database is a database host's place in schedd's database
	// scheduler (role `database` only; managed_postgres.go).
	Database *DatabaseHost `yaml:"database,omitempty"`
	// PortMbps is the speed of the host's network port in Mbit/s. A compute
	// host that runs the object gateway gets its share of it
	// (ADR-20261031122757 §3); required there, unused elsewhere.
	PortMbps int `yaml:"port_mbps,omitempty"`
	// PublicIPv4 is the address Cloudflare connects to for a compute host's
	// edge under direct entry (ADR-20261102081618): its own on bare metal,
	// an inbound-only forwarding rule on GCP. Unused elsewhere.
	PublicIPv4 string `yaml:"public_ipv4,omitempty"`
	// PublicIPv4Forwarded says public_ipv4 is an inbound-only forwarding
	// rule to the host that carries TCP 443 alone
	// (deploy/scripts/gcp-compute-edge-address.sh), not an address anyone
	// manages the host on. Under public_edge.front: none it is then the
	// host's entry address unless entry_ipv4 names another
	// (ADR-20261103163954 §2: on GCP the forwarding-rule address already
	// carries only 443).
	PublicIPv4Forwarded bool `yaml:"public_ipv4_forwarded,omitempty"`
	// EntryIPv4 is a compute host's public entry address under
	// public_edge.front: none (ADR-20261103163954 §2): on bare metal an
	// additional IP, not the address operators manage the host on, because
	// the firewall admits 443 to it from everyone and drops everything else
	// sent to it, including SSH. The DNS-only records point at it. Unused
	// elsewhere.
	EntryIPv4 string `yaml:"entry_ipv4,omitempty"`
	// BuilderReservedSlots is how many guaranteed builder slots a compute
	// host runs (ADR-20261118154632 amendment 1): node_join sizes its
	// faas-cp-build.slice, faas-cp.slice and tenant fence for them and hands
	// builderd and vmmd the count as FAAS_BUILDER_RESERVED_SLOTS. 0 (unset)
	// is one, today's slot. compute-only hosts only.
	BuilderReservedSlots int `yaml:"builder_reserved_slots,omitempty"`
}

// EntryAddress is the host's public entry address under public_edge.front:
// none: entry_ipv4, or a forwarded public_ipv4. "" when it has neither.
func (h Host) EntryAddress() string {
	if h.EntryIPv4 == "" && h.PublicIPv4Forwarded {
		return h.PublicIPv4
	}
	return h.EntryIPv4
}

// Daemons is the per-daemon configuration. Keys are daemon names;
// the renderer only writes entries for the daemons each host runs
// (a control-plane host does not need vmmd's TOML on disk).
type Daemons struct {
	Schedd           *DaemonConfig `yaml:"schedd,omitempty"`
	Vmmd             *DaemonConfig `yaml:"vmmd,omitempty"`
	Apid             *DaemonConfig `yaml:"apid,omitempty"`
	Meterd           *DaemonConfig `yaml:"meterd,omitempty"`
	Githubd          *DaemonConfig `yaml:"githubd,omitempty"`
	GatewaydPublic   *DaemonConfig `yaml:"gatewayd_public,omitempty"`
	GatewaydInternal *DaemonConfig `yaml:"gatewayd_internal,omitempty"`
	Imaged           *DaemonConfig `yaml:"imaged,omitempty"`
	Builderd         *DaemonConfig `yaml:"builderd,omitempty"`
	Profiled         *DaemonConfig `yaml:"profiled,omitempty"`
	Realtimed        *DaemonConfig `yaml:"realtimed,omitempty"`
	Outboundd        *DaemonConfig `yaml:"outboundd,omitempty"`
}

// DaemonConfig is the per-daemon configuration. `tls` carries the
// server-side mTLS material (consumed by the renderer to populate
// the loaded /etc/faas/<daemon>.toml); `outbound` is the dial target
// the daemon uses to talk to remote daemons (e.g. schedd → vmmd on
// a split-box fleet).
type DaemonConfig struct {
	// Bind is the local listen address (e.g. `unix:///run/faas/schedd.sock`
	// or `tcp://0.0.0.0:7100`). The renderer writes this into the
	// daemon's TOML `socket_path` / `listen_addr` field.
	Bind string `yaml:"bind"`

	// TLS is the on-disk material for the server side. The renderer
	// reads CertPath / KeyPath / CAPath and writes the matching
	// `tls_cert_path` / `tls_key_path` / `tls_ca_path` keys into
	// the rendered TOML.
	TLS *TLSMaterial `yaml:"tls,omitempty"`

	// GatewaydInternal's split-box peers are separate from TLS, which
	// describes a daemon's own listener, and from Outbound, which is a
	// single legacy peer shape used by schedd. Keep the three gateway
	// client/server bundles explicit so the renderer cannot silently emit
	// a plaintext control-plane connection when this daemon runs on a
	// compute-only host.
	ScheddTLS         *TLSMaterial `yaml:"schedd_tls,omitempty"`
	VMMTLS            *TLSMaterial `yaml:"vmmd_tls,omitempty"`
	EgressTLS         *TLSMaterial `yaml:"egress_tls,omitempty"`
	ScheddClientTLS   *TLSMaterial `yaml:"schedd_client_tls,omitempty"`
	AdvisoryClientTLS *TLSMaterial `yaml:"advisory_client_tls,omitempty"`
	// Opt-in guest service HTTPS uses a dedicated certificate trust domain,
	// never the daemon-to-daemon TLS material above.
	ServiceProxyHTTPSListen string       `yaml:"service_proxy_https_listen,omitempty"`
	ServiceProxyTLS         *TLSMaterial `yaml:"service_proxy_tls,omitempty"`
	ServiceProxyCAPath      string       `yaml:"service_proxy_ca_path,omitempty"`
	DataAPIInspectionCAPath string       `yaml:"data_api_inspection_ca_path,omitempty"`

	// Outbound is the dial target. On a single-box install this is
	// the unix socket; on a split-box fleet it's the tcp://
	// `<overlay-address>:<port>` of the box that runs the target
	// daemon. The renderer writes this into the daemon's TOML
	// `vmmd_target` / `schedd_target` / etc. field.
	Outbound *OutboundConfig `yaml:"outbound,omitempty"`

	// APIDLoopback is gatewayd-internal's HTTP target for the apid
	// public surface. It defaults to the local apid listener in a
	// single-box deployment; split-box manifests set it to the
	// control-plane address so compute gatewayd does not silently dial
	// its own loopback.
	APIDLoopback string `yaml:"apid_loopback,omitempty"`

	// RouteMetricsEnabled and StreamingEnabled are gatewayd-internal
	// runtime switches. Pointers preserve the distinction between an
	// omitted production default (enabled) and an explicit operator
	// override to false.
	RouteMetricsEnabled *bool `yaml:"route_metrics_enabled,omitempty"`
	StreamingEnabled    *bool `yaml:"streaming_enabled,omitempty"`

	// RateLimitMode is gatewayd-internal's [ratelimit] mode. Omitted
	// renders "central" (ADR-104 amendment 5): every gateway replica
	// consumes app, account, and edge-rule tokens from the shared
	// Postgres counters, so a limit holds across nodes instead of once
	// per node. "local" keeps one in-process bucket per gateway.
	RateLimitMode string `yaml:"ratelimit_mode,omitempty"`

	// RateLimitLease is gatewayd-internal's [ratelimit] lease (ADR-1520):
	// central counters are spent from local leases instead of one Postgres
	// consult per request. Omitted keeps the Ansible default, true. Requires
	// central mode.
	RateLimitLease *bool `yaml:"ratelimit_lease,omitempty"`

	// FrozenTierEarlyFreezeAfterS is schedd's
	// frozen_tier_early_freeze_after_s (ADR-20261021215353): freeze a quiet
	// between_requests instance this many seconds after its last request.
	// Omitted renders nothing, which keeps schedd's default
	// (api.FrozenEarlyFreezeDefaultSeconds, 15 s, whenever the frozen tier is
	// on); 0 turns it off explicitly, otherwise api.FrozenEarlyFreezeMinSeconds-
	// api.FrozenEarlyFreezeMaxSeconds. It needs schedd's frozen tier on.
	// Compute schedds receive it as a drop-in via gregalectl's hot-path vars.
	FrozenTierEarlyFreezeAfterS *int `yaml:"frozen_tier_early_freeze_after_s,omitempty"`

	// GatewaySynthTarget is schedd's optional remote gatewayd-internal
	// synthesis endpoint. It is separate from Outbound because schedd has
	// two remote peers in a split-box fleet: vmmd for placement and
	// gatewayd-internal for cron/dispatch.
	GatewaySynthTarget string `yaml:"gateway_synth_target,omitempty"`

	// GatewayMetricsURL is schedd's optional remote gatewayd-internal metrics
	// endpoint. Empty disables the scale-up scrape instead of silently
	// scraping a nonexistent loopback listener on the control plane.
	GatewayMetricsURL string `yaml:"gateway_metrics_url,omitempty"`

	// ComputeNode is the [compute_node] sub-struct consumed by vmmd
	// only. It carries the per-host bridge CIDR override, the
	// overlay CIDR the detector prefers, and the optional NIC pin
	// used by the overlay-IP auto-detector. PR scale-out tier-1
	// residual (Gaps #3 + #5) — only vmmd's DaemonConfig populates
	// this today; the renderer no-ops when nil. Other daemons'
	// DaemonConfig structs leave it nil and the catalog's
	// HostKeys[daemon].ComputeNodeBlock is empty, so the
	// validator never complains about a missing field.
	ComputeNode *ComputeNodeConfig `yaml:"compute_node,omitempty"`
}

// ComputeNodeConfig is the vmmd `[compute_node]` schema. All three
// fields are overrides; empty values fall back to per-host defaults
// (api.DefaultHostBridgeCIDR, api.DefaultOverlayCIDR, "auto-detect"
// for the NIC). The validator requires a /16 prefix for
// HostBridgeCIDR — see pkg/netns.NewConfigWithBridge and
// pkg/fcvm.SetHostIPBase for the slot-allocator contract that pins
// the prefix length.
type ComputeNodeConfig struct {
	// HostBridgeCIDR is the per-host bridge /16. The .1 is reserved
	// for the root-ns bridge; per-VM /30 leases are carved from
	// .2 onwards by pkg/fcvm.Allocator. Default: api.DefaultHostBridgeCIDR.
	HostBridgeCIDR string `yaml:"host_bridge_cidr,omitempty"`

	// OverlayCIDR is the per-host overlay subnet the vmmd overlay
	// detector prefers when multiple IPv4 candidates come back from
	// `tailscale ip -4`. Same CIDR is rendered into the host
	// forward chain's overlay-accept rules. Default: api.DefaultOverlayCIDR.
	OverlayCIDR string `yaml:"overlay_cidr,omitempty"`

	// OverlayInterface is the optional NIC pin used by the
	// overlay-IP detector. Empty means "auto-detect via the
	// existing PreferCIDR scoring path". Operators with multiple
	// NICs (LAN + tail/wg) on a single host set this to disambiguate.
	OverlayInterface string `yaml:"overlay_interface,omitempty"`
}

// TLSMaterial is the filesystem path triple for a cert / key / CA. The
// renderer asserts each file exists at apply time. Mode is the
// expected file mode (the renderer calls `pkg/pki.enforceCertMode` /
// `enforceKeyMode` to assert this).
type TLSMaterial struct {
	CertPath string `yaml:"cert_path"`
	KeyPath  string `yaml:"key_path"`
	CAPath   string `yaml:"ca_path"`
	Mode     string `yaml:"mode,omitempty"` // "0440" or "0400" etc.
}

// OutboundConfig is the dial target for a daemon that talks to a
// remote daemon. The renderer writes the dial target into the calling
// daemon's TOML.
type OutboundConfig struct {
	// Target is the dial URL (unix:// or tcp://).
	Target string `yaml:"target"`
	// TLS carries the client-side mTLS material the caller uses to
	// authenticate to the remote daemon's server leaf.
	TLS *TLSMaterial `yaml:"tls,omitempty"`
}

// Overlay is the per-host overlay network identity. The Ansible overlay
// role populates the provider-neutral private endpoint map; the overlay
// provider is one of the supported overlay kinds.
type Overlay struct {
	// Provider is the overlay implementation ("wireguard",
	// "tailscale", "static"). The validator asserts the provider is
	// supported.
	Provider string `yaml:"provider"`
	// CIDR is the overlay subnet (e.g. "10.42.0.0/24"). The renderer
	// asserts each host's Address falls within CIDR.
	CIDR string `yaml:"cidr"`
	// Interface names the private network card for the "static" provider
	// (ADR-20261109100000), e.g. an OVH vRack NIC. Empty keeps the
	// default-route interface, which is right on a cloud VPC with one NIC and
	// wrong on bare metal, where the default route is the public card. When
	// set, the host firewall accepts private-service traffic only on it.
	Interface string `yaml:"interface,omitempty"`
}

// SSH is the sshd source boundary (ADR-20261109100000).
type SSH struct {
	// AllowedCIDRs are the sources outside the private network that may reach
	// sshd: an operator bastion or VPN. Empty means the private network only.
	AllowedCIDRs []string `yaml:"allowed_cidrs,omitempty"`
}

// DNS is the public-facing hostname contract. apps_domain is the
// single source of truth — the validator refuses a manifest whose
// apps_domain disagrees with the rendered gatewayd-internal config
// (PR-4 enforces this across the running fleet).
type DNS struct {
	// AppsDomain is the platform wildcard suffix (e.g.
	// `gregale.dev`). The full app URL is
	// `<slug>.<apps_domain>`. The renderer writes this into every
	// gatewayd-internal TOML and the doctor (PR-4) enforces
	// consistency against the gatewayd-internal / apid / CLI
	// running config.
	AppsDomain string `yaml:"apps_domain"`
	// PlatformDomain, DeployDomain, AppsDomainAliases and
	// AppsDomainAliasMode split the layout (ADR-20261026100000): the site,
	// dashboard and API hosts, the deployment-preview hosts, further apps
	// domains that reach the same apps, and whether those serve or redirect.
	// Empty keeps every host under apps_domain. manifest-ansible renders them
	// as the faas_* variables the domain-layout drop-in and the public edge
	// read.
	PlatformDomain      string   `yaml:"platform_domain,omitempty"`
	DeployDomain        string   `yaml:"deploy_domain,omitempty"`
	AppsDomainAliases   []string `yaml:"apps_domain_aliases,omitempty"`
	AppsDomainAliasMode string   `yaml:"apps_domain_alias_mode,omitempty"`
	// Mode is the DNS provider ("cloudflare", "manual", "nip_io").
	// The validator rejects values outside the supported set.
	Mode string `yaml:"mode"`
	// OriginPull is how the control plane's Caddy treats Cloudflare's
	// connections when Mode is "cloudflare" (ADR-20261103172551):
	// "required" demands the zone's own origin-pull client certificate
	// (install its CA and turn on zone-level Authenticated Origin Pulls
	// first, docs/runbooks/EdgeDirectEntry.md); "any_zone" admits every
	// Cloudflare zone, knowingly, while the certificate is rolled out. Empty
	// renders neither, and the public_edge role refuses to deploy a site
	// that admits Cloudflare.
	OriginPull string `yaml:"origin_pull,omitempty"`
}

// PublicEdge is the public HTTPS edge contract beyond the platform zone.
type PublicEdge struct {
	CustomDomains CustomDomainsEdge `yaml:"custom_domains,omitempty"`
	// ComputeNodes runs the app edge on every compute node behind a
	// Cloudflare Tunnel connector (ADR-1343): *.<apps domain> is served
	// there, while the platform hosts and custom domains stay on the control
	// plane. Off by default.
	ComputeNodes bool `yaml:"compute_nodes,omitempty"`
	// PlacementRouting makes each compute edge send an app host to the
	// gatewayd-internal of the node that last served it, instead of its own
	// (ADR-20261031105055). Needs compute_nodes. Off by default.
	PlacementRouting bool `yaml:"placement_routing,omitempty"`
	// PlacementNodeSet makes each compute edge spread an app host's requests
	// over every node the app runs on, by ready instances
	// (ADR-20261102081618 §5b). Needs placement_routing.
	PlacementNodeSet bool `yaml:"placement_node_set,omitempty"`
	// LocalFirst makes each compute node's gatewayd-internal serve the
	// requests an edge forwarded from its own node's instances first, and
	// name every node of the app for the edges (§5a, §5c, §5d). Needs
	// placement_node_set: without the spread the edges would settle on one
	// node.
	LocalFirst bool `yaml:"local_first,omitempty"`
	// Entry is how Cloudflare reaches the compute edges
	// (ADR-20261102081618): "tunnel", the default, through the cell's
	// Cloudflare Tunnel; "both" also opens each edge's TLS listener on port
	// 443 for proxied address records, for the move off the tunnel and its
	// rollback. Needs compute_nodes.
	Entry string `yaml:"entry,omitempty"`
	// DNS turns on edgednsd (ADR-20261102081618 §3), which points the names
	// at the compute hosts whose edges are ready. Needs entry both.
	DNS *PublicEdgeDNS `yaml:"dns,omitempty"`
	// Front is what stands in front of the compute edges' direct entry
	// (ADR-20261103163954 §6): "cloudflare", the default, is
	// ADR-20261102081618 as written; "none" turns on DNS-only records, the
	// edges' public listener for clients that bring no Cloudflare
	// certificate, the peer address as client, port 443 open on each compute
	// host's entry_ipv4 and the client limits, together. Needs entry both.
	Front string `yaml:"front,omitempty"`
	// Overload is the compute edges' node-wide overload level
	// (ADR-20261110123517): "off", the default; "observe", which measures
	// and exports it and refuses nothing; or "on", which sheds by it. Needs
	// front none, whose client limits it extends.
	Overload string `yaml:"overload,omitempty"`
}

// PublicEdgeDNS is the Cloudflare zone and the names edgednsd manages.
type PublicEdgeDNS struct {
	ZoneID string   `yaml:"zone_id"`
	Names  []string `yaml:"names"`
	// Live makes edgednsd write records; until then it only logs and
	// counts the changes it would make.
	Live bool `yaml:"live,omitempty"`
	// Proxied are names that keep proxied records under front: none, managed
	// beside Names: the way one host goes back behind Cloudflare
	// (ADR-20261103163954 §4). A record for the exact name wins over the
	// wildcard.
	Proxied []string `yaml:"proxied,omitempty"`
	// Certificate is the apps domains' publicly trusted certificate, which
	// edgednsd orders with the DNS-01 challenge in ZoneID and the compute
	// edges serve (ADR-20261103163954 §3).
	Certificate *PublicEdgeCertificate `yaml:"certificate,omitempty"`
}

// PublicEdgeCertificate is the certificate edgednsd keeps for the apps
// domains (ADR-20261103163954 §3). Each cell's edge-tls seal domain must be
// staged first: edgednsd seals the key to its recipient, and the edges open
// it with its identity.
type PublicEdgeCertificate struct {
	// Names are the certificate's names, e.g. "*.gregale.dev".
	Names []string `yaml:"names"`
	// CA is letsencrypt-staging, the default, until the path is proven,
	// then letsencrypt.
	CA string `yaml:"ca,omitempty"`
	// Serve is the CA whose stored certificate the compute edges serve in
	// place of their certificate files: empty (the default) serves none.
	// It moves separately from CA, after edgednsd has stored a certificate
	// from it: an edge without one is not ready, so switching both at once
	// would take every edge out of DNS until the new order lands.
	Serve string `yaml:"serve,omitempty"`
	// Transparency turns on edgednsd's Certificate Transparency watch,
	// which pages on publicly trusted certificates it did not issue.
	Transparency *PublicEdgeTransparency `yaml:"transparency,omitempty"`
}

// PublicEdgeTransparency is edgednsd's Certificate Transparency watch
// (ADR-20261103163954 §3).
type PublicEdgeTransparency struct {
	// Domain is the domain whose certificates, and those of every name
	// under it, the watch reads, e.g. gregale.dev.
	Domain string `yaml:"domain"`
	// AllowNames are the names a certificate edgednsd did not issue may
	// carry without a page: a certificate whose every name is listed is
	// someone else's by design, such as the CDN's own certificate for the
	// zone ("gregale.dev", "*.gregale.dev") or a hosted site's.
	AllowNames []string `yaml:"allow_names,omitempty"`
}

// The CAs a public_edge.dns.certificate comes from.
const (
	EdgeCertificateCAStaging    = "letsencrypt-staging"
	EdgeCertificateCAProduction = "letsencrypt"
	// edgeTransparencyAllowNamesMax is
	// api.EdgeCertificateTransparencyAllowNamesMax.
	edgeTransparencyAllowNamesMax = 32
	// edgeCertificateNamesMax is api.EdgeCertificateNamesMax, which the
	// edgednsd unit refuses past.
	edgeCertificateNamesMax = 10
)

// CAOrDefault is the certificate's CA, staging when unset.
func (c PublicEdgeCertificate) CAOrDefault() string {
	if c.CA == "" {
		return EdgeCertificateCAStaging
	}
	return c.CA
}

// Public edge entries (ADR-20261102081618). direct is step 6: the cell has
// left the tunnel, so it runs no Cloudflare Tunnel connector.
const (
	PublicEdgeEntryTunnel = "tunnel"
	PublicEdgeEntryBoth   = "both"
	PublicEdgeEntryDirect = "direct"
)

// Public edge fronts (ADR-20261103163954 §6).
const (
	PublicEdgeFrontCloudflare = "cloudflare"
	PublicEdgeFrontNone       = "none"
	PublicEdgeOverloadOff     = "off"
	PublicEdgeOverloadObserve = "observe"
	PublicEdgeOverloadOn      = "on"
)

// DirectEntry reports whether the compute edges take direct connections on
// port 443 (entry both or direct).
func (e PublicEdge) DirectEntry() bool {
	return e.ComputeNodes && (e.Entry == PublicEdgeEntryBoth || e.Entry == PublicEdgeEntryDirect)
}

// Tunnel reports whether the compute edges run the Cloudflare Tunnel
// connector (entry tunnel, the default, or both).
func (e PublicEdge) Tunnel() bool {
	return e.ComputeNodes && e.Entry != PublicEdgeEntryDirect
}

// NoFront reports whether clients connect to the compute edges' entry
// addresses with nothing in front (ADR-20261103163954).
func (e PublicEdge) NoFront() bool {
	return e.DirectEntry() && e.Front == PublicEdgeFrontNone
}

// validate checks the compute-node edge against the fleet: it needs a control
// plane to forward credential-bound routes to and compute nodes to run on.
func (e PublicEdge) validate(hosts []Host) Errors {
	switch e.Entry {
	case "", PublicEdgeEntryTunnel, PublicEdgeEntryBoth, PublicEdgeEntryDirect:
	default:
		return Errors{{"public_edge.entry", fmt.Sprintf("%q is not tunnel, both or direct", e.Entry)}}
	}
	switch e.Front {
	case "", PublicEdgeFrontCloudflare:
	case PublicEdgeFrontNone:
		if !e.DirectEntry() {
			return Errors{{"public_edge.front", "none needs public_edge.compute_nodes and entry: both or direct, whose listeners clients reach"}}
		}
	default:
		return Errors{{"public_edge.front", fmt.Sprintf("%q is not cloudflare or none", e.Front)}}
	}
	switch e.Overload {
	case "", PublicEdgeOverloadOff:
	case PublicEdgeOverloadObserve, PublicEdgeOverloadOn:
		if !e.NoFront() {
			return Errors{{"public_edge.overload", "needs public_edge.front: none, whose client limits it extends"}}
		}
	default:
		return Errors{{"public_edge.overload", fmt.Sprintf("%q is not off, observe or on", e.Overload)}}
	}
	if e.PlacementNodeSet && !e.PlacementRouting {
		return Errors{{"public_edge.placement_node_set", "needs public_edge.placement_routing: it spreads the routed requests"}}
	}
	if e.LocalFirst && !e.PlacementNodeSet {
		return Errors{{"public_edge.local_first", "needs public_edge.placement_node_set: without the spread the edges would settle on one node"}}
	}
	if !e.ComputeNodes {
		if e.PlacementRouting {
			return Errors{{"public_edge.placement_routing", "needs public_edge.compute_nodes: it routes the compute edges' requests"}}
		}
		if e.Entry == PublicEdgeEntryBoth || e.Entry == PublicEdgeEntryDirect {
			return Errors{{"public_edge.entry", "needs public_edge.compute_nodes: it opens the compute edges' TLS listener"}}
		}
		return e.validateEntryAddrs(hosts)
	}
	var controlPlanes, computeNodes int
	for _, h := range hosts {
		switch h.Role {
		case "control-plane":
			controlPlanes++
		case "compute-only":
			computeNodes++
		}
	}
	var errs Errors
	if controlPlanes == 0 {
		errs = append(errs, Error{"public_edge.compute_nodes", "needs a control-plane host to forward public object reads, uploads and OTLP to"})
	}
	if computeNodes == 0 {
		errs = append(errs, Error{"public_edge.compute_nodes", "needs at least one compute-only host to run the edge"})
	}
	errs = append(errs, e.validateEntryAddrs(hosts)...)
	return append(errs, e.validateDNS(hosts)...)
}

// validateEntryAddrs checks the compute hosts' entry addresses: each needs
// one under front: none, apart from the addresses it is managed on, and no
// host takes one otherwise.
func (e PublicEdge) validateEntryAddrs(hosts []Host) Errors {
	var errs Errors
	for i, h := range hosts {
		field := fmt.Sprintf("fleet.hosts[%d].entry_ipv4", i)
		if h.PublicIPv4Forwarded && h.PublicIPv4 == "" {
			errs = append(errs, Error{fmt.Sprintf("fleet.hosts[%d].public_ipv4_forwarded", i), "needs public_ipv4, the forwarding rule's address"})
		}
		entry := h.EntryAddress()
		switch {
		case !e.NoFront() || h.Role != "compute-only":
			if h.EntryIPv4 != "" {
				errs = append(errs, Error{field, "is for a compute-only host under public_edge.front: none"})
			}
		case entry == "":
			errs = append(errs, Error{field, "is required under public_edge.front: none (or public_ipv4_forwarded): the address clients reach, apart from the one the host is managed on"})
		default:
			addr, err := netip.ParseAddr(entry)
			if err != nil || !addr.Is4() || addr.String() != entry {
				errs = append(errs, Error{field, fmt.Sprintf("%q is not an IPv4 address in canonical form", entry)})
				continue
			}
			managed, _, _ := ParseHostPort(h.Address)
			if entry == managed || (entry == h.PublicIPv4 && !h.PublicIPv4Forwarded) {
				errs = append(errs, Error{field, "must not be the host's address, or its public_ipv4 unless that is an inbound-only forwarding rule (public_ipv4_forwarded): the firewall drops SSH and every port but 443 on it"})
			}
		}
	}
	return errs
}

// validateDNS checks public_edge.dns: edgednsd sends Cloudflare to the TLS
// listeners entry both opens, at the compute hosts' public addresses.
func (e PublicEdge) validateDNS(hosts []Host) Errors {
	if e.DNS == nil {
		return nil
	}
	var errs Errors
	if !e.DirectEntry() {
		errs = append(errs, Error{"public_edge.dns", "needs public_edge.entry: both or direct, whose TLS listeners the records point at"})
	}
	if strings.TrimSpace(e.DNS.ZoneID) == "" {
		errs = append(errs, Error{"public_edge.dns.zone_id", "is required"})
	}
	if len(e.DNS.Names) == 0 {
		errs = append(errs, Error{"public_edge.dns.names", "needs at least one host name"})
	}
	if len(e.DNS.Proxied) > 0 && !e.NoFront() {
		errs = append(errs, Error{"public_edge.dns.proxied", "is for public_edge.front: none; under Cloudflare every name is proxied"})
	}
	seen := map[string]bool{}
	for i, name := range e.DNS.Proxied {
		if strings.TrimSpace(name) == "" || seen[name] {
			errs = append(errs, Error{fmt.Sprintf("public_edge.dns.proxied[%d]", i), fmt.Sprintf("%q is empty or listed twice", name)})
		}
		seen[name] = true
	}
	errs = append(errs, e.DNS.Certificate.validate()...)
	addressed := 0
	for i, h := range hosts {
		if h.PublicIPv4 == "" {
			continue
		}
		if addr, err := netip.ParseAddr(h.PublicIPv4); err != nil || !addr.Is4() {
			errs = append(errs, Error{fmt.Sprintf("fleet.hosts[%d].public_ipv4", i), fmt.Sprintf("%q is not an IPv4 address", h.PublicIPv4)})
		} else if h.Role == "compute-only" {
			addressed++
		}
	}
	// Under front: none the records point at the entry addresses
	// validateEntryAddrs requires instead.
	if addressed == 0 && !e.NoFront() {
		errs = append(errs, Error{"public_edge.dns", "needs a compute-only host with public_ipv4"})
	}
	return errs
}

// validate checks public_edge.dns.certificate; nil is valid.
func (c *PublicEdgeCertificate) validate() Errors {
	if c == nil {
		return nil
	}
	var errs Errors
	if len(c.Names) == 0 || len(c.Names) > edgeCertificateNamesMax {
		errs = append(errs, Error{"public_edge.dns.certificate.names", fmt.Sprintf("needs 1 to %d names", edgeCertificateNamesMax)})
	}
	seen := map[string]bool{}
	for i, name := range c.Names {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "" || seen[lower] || !strings.Contains(strings.TrimPrefix(lower, "*."), ".") || strings.Contains(strings.TrimPrefix(lower, "*."), "*") {
			errs = append(errs, Error{fmt.Sprintf("public_edge.dns.certificate.names[%d]", i), fmt.Sprintf("%q is empty, listed twice, or not a host name or *. wildcard", name)})
		}
		seen[lower] = true
	}
	if !contains([]string{"", EdgeCertificateCAStaging, EdgeCertificateCAProduction}, c.CA) {
		errs = append(errs, Error{"public_edge.dns.certificate.ca", fmt.Sprintf("unsupported %q (allowed: %s|%s)", c.CA, EdgeCertificateCAStaging, EdgeCertificateCAProduction)})
	}
	if !contains([]string{"", EdgeCertificateCAStaging, EdgeCertificateCAProduction}, c.Serve) {
		errs = append(errs, Error{"public_edge.dns.certificate.serve", fmt.Sprintf("unsupported %q (allowed: empty, %s or %s)", c.Serve, EdgeCertificateCAStaging, EdgeCertificateCAProduction)})
	}
	return append(errs, c.Transparency.validate()...)
}

func (t *PublicEdgeTransparency) validate() Errors {
	if t == nil {
		return nil
	}
	var errs Errors
	domain := strings.ToLower(strings.TrimSpace(t.Domain))
	if domain == "" || strings.Contains(domain, "*") || !strings.Contains(domain, ".") {
		errs = append(errs, Error{"public_edge.dns.certificate.transparency.domain", fmt.Sprintf("%q is not a domain name", t.Domain)})
	}
	if len(t.AllowNames) > edgeTransparencyAllowNamesMax {
		errs = append(errs, Error{"public_edge.dns.certificate.transparency.allow_names", fmt.Sprintf("at most %d names, not %d", edgeTransparencyAllowNamesMax, len(t.AllowNames))})
	}
	seen := map[string]bool{}
	for i, name := range t.AllowNames {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "" || seen[lower] || !strings.Contains(strings.TrimPrefix(lower, "*."), ".") || strings.Contains(strings.TrimPrefix(lower, "*."), "*") {
			errs = append(errs, Error{fmt.Sprintf("public_edge.dns.certificate.transparency.allow_names[%d]", i), fmt.Sprintf("%q is empty, listed twice, or not a host name or *. wildcard", name)})
		}
		seen[lower] = true
	}
	return errs
}

// CustomDomainsEdgeModeOnDemand selects ADR-520's self-hosted customer
// certificates.
const CustomDomainsEdgeModeOnDemand = "on_demand"

// CustomDomainsEdge configures customer custom domains at the public edge
// (ADR-520). With mode on_demand the control plane's Caddy obtains and
// renews a certificate per customer hostname after gatewayd-public confirms
// the hostname is a verified custom domain, and customers connect to the
// edge directly.
type CustomDomainsEdge struct {
	// Mode is "on_demand" or empty (disabled).
	Mode string `yaml:"mode,omitempty"`
	// Target is the hostname customers CNAME their domain to. It must
	// resolve straight to the control plane's public address; a record
	// proxied by a CDN cannot complete ACME validation for the customer
	// name.
	Target string `yaml:"target,omitempty"`
	// Addresses are the edge's public IPs offered for zone-apex A/AAAA
	// records, where a CNAME is not allowed.
	Addresses []string `yaml:"addresses,omitempty"`
	// ACMEEmail is the ACME account contact for expiry and policy notices.
	ACMEEmail string `yaml:"acme_email,omitempty"`
}

// Enabled reports whether on-demand customer certificates are configured.
func (c CustomDomainsEdge) Enabled() bool { return c.Mode == CustomDomainsEdgeModeOnDemand }

func (c *CustomDomainsEdge) validate(dns DNS) Errors {
	if c.Mode == "" {
		if c.Target != "" || len(c.Addresses) > 0 || c.ACMEEmail != "" {
			return Errors{{"public_edge.custom_domains.mode", "is required when other custom_domains fields are set (allowed: on_demand)"}}
		}
		return nil
	}
	var errs Errors
	if c.Mode != CustomDomainsEdgeModeOnDemand {
		errs = append(errs, Error{"public_edge.custom_domains.mode",
			fmt.Sprintf("unsupported %q (allowed: on_demand)", c.Mode)})
	}
	switch {
	case c.Target == "":
		errs = append(errs, Error{"public_edge.custom_domains.target", "is required"})
	case !looksLikeHostname(c.Target):
		errs = append(errs, Error{"public_edge.custom_domains.target",
			fmt.Sprintf("target %q must be a valid hostname (e.g. edge.gregale.dev)", c.Target)})
	case dns.Mode == "cloudflare" && strings.EqualFold(c.Target, dns.AppsDomain):
		errs = append(errs, Error{"public_edge.custom_domains.target",
			"the apps-domain apex is proxied by Cloudflare; use a DNS-only record such as edge." + dns.AppsDomain})
	}
	for i, raw := range c.Addresses {
		if _, err := netip.ParseAddr(raw); err != nil {
			errs = append(errs, Error{fmt.Sprintf("public_edge.custom_domains.addresses[%d]", i),
				fmt.Sprintf("%q is not an IP address", raw)})
		}
	}
	if !strings.Contains(c.ACMEEmail, "@") {
		errs = append(errs, Error{"public_edge.custom_domains.acme_email", "is required (ACME account contact)"})
	}
	return errs
}

// PrivateDNS is the private transport-name resolution contract. The
// managed_hosts mode is provider-neutral: Ansible derives the address for
// each inventory host from its private/default interface and writes one
// generated block to /etc/hosts on every node. Operators with a separate
// private DNS service may keep the same manifest names and replace the
// resolver adapter later without changing daemon configuration.
type PrivateDNS struct {
	// Mode selects the private resolver adapter. managed_hosts is the
	// built-in adapter and is the portable default for small fleets.
	Mode string `yaml:"mode,omitempty"`
	// Zone is the private hostname suffix used for fleet endpoint names.
	// It is normally the same suffix as dns.apps_domain, but remains an
	// explicit field so a future private DNS adapter can use a separate
	// split-horizon zone without changing the manifest shape.
	Zone string `yaml:"zone,omitempty"`
}

// PostgreSQL is the database cluster configuration. The renderer needs
// the role names and the database name to write the per-daemon
// `pg_hba.conf` / `pg_ident.conf` entries (the `faas_map` ident map
// is the v1 bootstrap.sh-only today — RETIRED 2026-08-15 by issue #911
// / PR-1; PR-2 / PR-X wire it into the renderer).
type PostgreSQL struct {
	// DSN is the connection string the daemons use (`postgres://…`).
	// The validator only checks the shape; the renderer writes it
	// into the per-daemon TOML `db_url` field.
	DSN string `yaml:"dsn"`
	// Database is the database name (default `faas`).
	Database string `yaml:"database"`
	// MigrationMaxSlot is legacy manifest metadata from the sequential-ID
	// era. ADR-142 makes MAX(version_id) insufficient for readiness, so new
	// code must compare the complete embedded migration set with the ledger.
	// Retained for schema-v1 manifest compatibility only.
	MigrationMaxSlot int `yaml:"migration_max_slot"`
	// Policy is the migration policy (`off`, `on-boot`,
	// `on-boot-offline`). `on-boot-offline` is the single-box dev
	// default; the multi-box fleet convention is `on-boot`.
	Policy string `yaml:"policy"`
	// Standby is the warm standby of ADR-1344 §8: an asynchronous streaming
	// replica of the control plane's cluster on a host outside the fleet.
	// It is not a control-plane host, so the singleton leases stay off and
	// it serves nothing until an operator promotes it. Absent means none.
	Standby *PostgresStandby `yaml:"standby,omitempty"`
}

// PostgresStandby is the host that runs the warm-standby replica.
type PostgresStandby struct {
	// Name is the standby's inventory host name. It must not collide with a
	// fleet host, because a promotion turns it into the control-plane host.
	Name string `yaml:"name"`
	// Address is the private IP the standby replicates from. The primary
	// admits replication from this address only, and it must lie inside
	// overlay.cidr so WAL never crosses the public internet unencrypted.
	Address string `yaml:"address"`
	// SSHHost is the address Ansible uses to converge the standby. Empty
	// means Address.
	SSHHost string `yaml:"ssh_host,omitempty"`
}

// AnsibleHost is the inventory address of the standby.
func (s *PostgresStandby) AnsibleHost() string {
	if s.SSHHost != "" {
		return s.SSHHost
	}
	return s.Address
}

// cgnatPrefix is RFC 6598 shared address space, where Tailscale assigns
// overlay addresses; netip's IsPrivate does not cover it.
var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// validatePostgresStandby checks the warm standby (ADR-1344 §8). It needs
// exactly one control-plane host to replicate, a name that no fleet host
// uses, and an address on the private overlay.
func (m *Manifest) validatePostgresStandby() Errors {
	s := m.PostgreSQL.Standby
	if s == nil {
		return nil
	}
	var errs Errors
	add := func(field, msg string) { errs = append(errs, Error{"postgresql.standby." + field, msg}) }
	switch {
	case s.Name == "":
		add("name", "is required")
	case !validNodeName(s.Name):
		add("name", fmt.Sprintf("invalid host name %q (use lowercase letters, digits, dots, or dashes)", s.Name))
	default:
		for _, h := range m.Fleet.Hosts {
			if h.Name == s.Name {
				add("name", fmt.Sprintf("%q is already a fleet host; the standby must be a separate host", s.Name))
			}
		}
	}
	addr, err := netip.ParseAddr(s.Address)
	overlay, overlayErr := netip.ParsePrefix(m.Overlay.CIDR)
	switch {
	case err != nil || addr.Zone() != "":
		add("address", fmt.Sprintf("%q must be an IP address (the primary admits replication from it)", s.Address))
	case overlayErr == nil && !overlay.Contains(addr):
		add("address", fmt.Sprintf("%q is outside overlay.cidr %s; replication must stay on the private overlay", s.Address, overlay))
	case overlayErr != nil && !addr.IsPrivate() && !cgnatPrefix.Contains(addr):
		add("address", fmt.Sprintf("%q must be a private address; replication must not cross the public internet", s.Address))
	}
	if s.SSHHost != "" && strings.ContainsAny(s.SSHHost, " \t\n/") {
		add("ssh_host", fmt.Sprintf("%q must be a host name or address", s.SSHHost))
	}
	controlPlanes := 0
	for _, h := range m.Fleet.Hosts {
		if h.Role == "control-plane" {
			controlPlanes++
		}
	}
	if controlPlanes != 1 {
		add("name", fmt.Sprintf("needs exactly one control-plane host to replicate, found %d", controlPlanes))
	}
	return errs
}

// Release is the immutable release-tuple anchor. PR-0 only validates
// the shape; PR-3 ships the bundle/install path that materialises
// the tuple at /opt/faas/releases/<id>/.
type Release struct {
	// ID is the release identifier (`git describe` output, e.g.
	// `v1.4.0-12-gabc1234`). The renderer writes this into the
	// immutable release directory.
	ID string `yaml:"id"`
	// GitSHA is the commit hash the ID was built from. The doctor
	// (PR-4) asserts the running binary's SHA matches the manifest's
	// GitSHA on every box.
	GitSHA string `yaml:"git_sha"`
	// Architecture is the target architecture (`x86_64`, `arm64`).
	// The renderer refuses a manifest whose architecture disagrees
	// with the host's `uname -m`. The validator allows the canonical
	// set; PR-3 may extend with `arm64` for Lima metal targets.
	Architecture string `yaml:"architecture"`
	// FirecrackerVersion is the Firecracker semver (e.g. `1.10.0`).
	// The doctor (PR-4) reads `snapshots.fc_version` and asserts it
	// matches this value.
	//
	// Distinct from FirecrackerDigest (the canonical binary's
	// sha256) — the gate-B cross-box mTLS hardening requires the
	// snapshot restore path to match the on-disk FC. The version
	// is the human-readable wire; the digest is the integrity check.
	FirecrackerVersion string `yaml:"firecracker_version"`
	// FirecrackerDigest is the sha256 of the Firecracker binary
	// the renderer places at /opt/faas/current/bin/firecracker.
	FirecrackerDigest string `yaml:"firecracker_digest"`
	// KernelDigest is the kernel image sha256. The renderer
	// places the kernel image at `kernel_path` and the doctor
	// asserts the on-disk hash matches.
	KernelDigest string `yaml:"kernel_digest"`
	// BuilderBaseDigest is the builder base image digest. The doctor
	// asserts `FAAS_BUILDER_BASE_REF` resolves to this digest.
	BuilderBaseDigest string `yaml:"builder_base_digest"`
	// AgentBaseDigest is the linux/amd64 agent-base image digest the release
	// was built with (ADR-20261027090010 §2). Optional: when set, compute
	// join stages ghcr.io/poyrazk/agent-base@sha256:<digest> on every compute
	// node instead of group_vars' imaged_agent_base_ref. A release must carry
	// this key before any release writes it (docs/release-compatibility.md):
	// an older gregalectl rejects a key it does not know.
	AgentBaseDigest string `yaml:"agent_base_digest,omitempty"`
	// SandboxCodeInterpreterDigest, SandboxUbuntuDigest and
	// SandboxDesktopDigest are the linux/amd64 digests of the sandbox preset
	// images the release was built with (ghcr.io/poyrazk/sandbox-<name>).
	// Optional like AgentBaseDigest: when set, control-plane convergence
	// renders the code-interpreter and ubuntu images into apid and compute
	// join stages the desktop base, instead of group_vars' pins. A release
	// must carry these keys before any release writes them.
	SandboxCodeInterpreterDigest string `yaml:"sandbox_code_interpreter_digest,omitempty"`
	SandboxUbuntuDigest          string `yaml:"sandbox_ubuntu_digest,omitempty"`
	SandboxDesktopDigest         string `yaml:"sandbox_desktop_digest,omitempty"`
	// RuntimeBaseDigest is the runtime base image digest. The doctor
	// asserts the runtime layer's root digest matches.
	RuntimeBaseDigest string `yaml:"runtime_base_digest"`
	// RuntimeBaseRefs is the immutable OCI reference for each supported
	// function runtime. It is optional for backwards-compatible manifests,
	// but production manifests that carry it must contain the complete set so
	// the provider-neutral compute join can stage one identical contract for
	// builderd and imaged.
	RuntimeBaseRefs map[string]string `yaml:"runtime_base_refs,omitempty"`
}

// Storage is the per-host filesystem layout. The renderer creates
// these directories with the documented ownership/modes.
type Storage struct {
	// FastRoot is the high-I/O scrub path (default `/srv/fc`). The
	// renderer asserts this is on a fast filesystem (xfs with
	// `noatime`) and the subdirectories below exist on disk.
	FastRoot string `yaml:"fast_root"`
	// SpoolRoot is the per-daemon write-queue path (default
	// `/var/spool/faas`).
	SpoolRoot string `yaml:"spool_root"`
	// LogRoot is the structured-log path (default `/var/log/faas`).
	LogRoot string `yaml:"log_root"`
	// RunDir is the unix-socket directory (default `/run/faas`).
	// The renderer creates `/run/faas/stream` with mode 0770
	// root:faas — closes the `vmmd-stream-bridge` bind race that
	// bit the GCP deploy.
	RunDir string `yaml:"run_dir"`
}

// Cgroups is the cgroup v2 controller requirements. The renderer
// writes +memory +cpu +io +pids to the per-host subtree_control.
// This is the only place the production path lands this today.
type Cgroups struct {
	// Slice is the cgroup slice the control plane (or compute node)
	// runs under (default `faas-cp.slice` for the control plane,
	// `faas-tenant.slice` for the compute node).
	Slice string `yaml:"slice"`
	// Controllers is the comma-separated list of controllers the
	// slice's subtree_control must enable. The validator rejects
	// empty / `memory`-absent lists (issue #911 calls out the
	// `memory` controller as load-bearing for tenant admission).
	Controllers string `yaml:"controllers"`
}

// PKI is the certificate authority wiring. The renderer issues
// per-daemon leaves via `pkg/pki.RolesForBox()`; the manifest
// declares the CA cert fingerprint the doctor enforces.
type PKI struct {
	// RootDir is the per-box TLS root (default `/etc/faas/tls`).
	RootDir string `yaml:"root_dir"`
	// CAFingerprint is the SHA-256 fingerprint of the CA cert the
	// renderer writes to RootDir/ca/ca.crt. The doctor (PR-4)
	// asserts every per-daemon leaf's CA matches this fingerprint.
	CAFingerprint string `yaml:"ca_fingerprint"`
	// AllowedSANs is the canonical SAN list the renderer writes
	// into every leaf. Per-host SANs come from the host's
	// compute_nodes row at runtime; AllowedSANs is the static
	// platform-level set.
	AllowedSANs []string `yaml:"allowed_sans,omitempty"`
}

// =====================================================================
// Validation
// =====================================================================

// Error is the wire-format for validation failures. The CLI renders
// these as a path/value/message triple so operators can fix the
// offending YAML at the source.
type Error struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (e Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Path, e.Message)
}

// Errors is a collection of validation failures. The validator
// collects every failure (not just the first) so a single
// `gregale manifest validate` run reports every broken invariant —
// the issue #911 doctor pattern requires exhaustive output.
type Errors []Error

func (e Errors) Error() string {
	if len(e) == 0 {
		return ""
	}
	parts := make([]string, len(e))
	for i, err := range e {
		parts[i] = err.Error()
	}
	return strings.Join(parts, "; ")
}

// Is allows errors.Is(err, ErrInvalid) to test for a validation
// failure type without coupling to the concrete Errors slice.
func (e Errors) Is(target error) bool {
	return target == ErrInvalid
}

// ErrInvalid is the sentinel a caller can match against when a
// validation produces errors. Wrap with errors.Is; the concrete
// Errors slice carries the per-field path/message detail.
var ErrInvalid = errors.New("manifest: invalid")

// Load reads a manifest from path. The file must be UTF-8 YAML; the
// loader rejects TOML manifests explicitly (the
// `gregalemanifest.` customer-side loader does the same; keeping the
// rule consistent across the two surfaces).
func Load(path string) (*Manifest, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("manifest: read %s: %w", path, err)
	}
	if strings.HasSuffix(path, ".toml") {
		return nil, errors.New("manifest: TOML manifests are not supported (rename to .yaml)")
	}
	return Parse(b)
}

// Parse decodes raw YAML bytes into a Manifest and validates the
// shape. The function returns the parsed manifest on success, or
// the parse error otherwise. Call Validate() to run the field
// validation.
func Parse(b []byte) (*Manifest, error) {
	dec := yaml.NewDecoder(bytesReader(b))
	dec.KnownFields(true)
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("manifest: empty file")
		}
		return nil, fmt.Errorf("manifest: parse: %w", err)
	}
	return &m, nil
}

// Validate runs the full validation pass and returns an Errors
// slice aggregating every failure. The function never short-circuits
// on the first failure — the validator is exhaustive per the issue
// #911 doctor pattern.
//
// The validation order is intentional:
//
//  1. SchemaVersion (constant-time check before any field walk).
//  2. Fleet shape (hosts, names, roles).
//  3. Daemons shape (TOML table-placement against the rendered
//     /etc/faas/*.toml).
//  4. Overlay + DNS (cross-references between the two).
//  5. PostgreSQL + Release (DNS-reachable policy check).
//  6. Storage + Cgroups (filesystem path safety).
//  7. PKI (SAN list shape).
//
// Each step appends to the same Errors slice; the returned Errors
// is sorted by field path so the output is deterministic.
func (m *Manifest) Validate() Errors {
	var errs Errors
	if m.SchemaVersion == "" {
		errs = append(errs, Error{"schema_version", "is required"})
	} else if !contains(SupportedSchemaVersions, m.SchemaVersion) {
		errs = append(errs, Error{
			"schema_version",
			fmt.Sprintf("unsupported version %q (supported: %v)",
				m.SchemaVersion, SupportedSchemaVersions),
		})
	}
	errs = append(errs, m.Fleet.validate()...)
	errs = append(errs, m.validateDynamicCompute()...)
	errs = append(errs, m.validateFleetEndpoints()...)
	errs = append(errs, m.validateBuilderReservedSlots()...)
	errs = append(errs, m.Daemons.validate()...)
	errs = append(errs, m.Overlay.validate()...)
	errs = append(errs, m.SSH.validate()...)
	errs = append(errs, m.validateDiskEncryption()...)
	errs = append(errs, m.DNS.validate()...)
	errs = append(errs, m.PrivateDNS.validate()...)
	errs = append(errs, m.PublicEdge.CustomDomains.validate(m.DNS)...)
	errs = append(errs, m.PublicEdge.validate(m.Fleet.Hosts)...)
	errs = append(errs, m.validateDirectEntryOffPlatformDomain()...)
	errs = append(errs, m.HotPath.validate(m.PublicEdge)...)
	errs = append(errs, m.validatePrivateResolution()...)
	errs = append(errs, m.PostgreSQL.validate()...)
	errs = append(errs, m.validatePostgresStandby()...)
	errs = append(errs, m.Release.validate()...)
	errs = append(errs, m.Storage.validate()...)
	errs = append(errs, m.Cgroups.validate()...)
	errs = append(errs, m.PKI.validate()...)
	errs = append(errs, m.Egress.validate(m.Overlay.CIDR)...)
	errs = append(errs, m.validateManagedPostgres()...)
	errs = append(errs, m.validateServiceTCP()...)
	errs = append(errs, m.validateSecretd()...)
	errs = append(errs, m.ObjectStorage.validate()...)
	errs = append(errs, m.InternalMail.validate()...)
	errs = append(errs, m.ObjectStorage.validateOnCompute(m.PublicEdge, m.Fleet.Hosts)...)
	errs = append(errs, m.LogArchive.validate()...)
	errs = append(errs, m.ServingProbes.validate()...)
	errs = append(errs, m.ArtifactSigner.validate()...)
	errs = append(errs, m.WorkloadIdentity.validate()...)
	errs = append(errs, m.AIGateway.validate(m.DNS)...)
	if len(errs) > 0 {
		return errs
	}
	return nil
}

// ParseHostPort parses the manifest endpoint shape used by split-box
// hosts. Unix endpoints remain valid for a single-box manifest, but a
// multi-host fleet must expose a routable host:port endpoint so the
// renderer and Ansible can derive the same dial target without an
// operator-maintained IP copy.
func ParseHostPort(raw string) (host string, port int, err error) {
	if strings.HasPrefix(raw, "unix://") {
		return "", 0, fmt.Errorf("unix endpoint is only valid for a single-box host")
	}
	if raw == "" {
		return "", 0, fmt.Errorf("endpoint is empty")
	}
	host, portText, err := net.SplitHostPort(raw)
	if err != nil {
		return "", 0, fmt.Errorf("endpoint %q must be host:port: %w", raw, err)
	}
	if host == "" {
		return "", 0, fmt.Errorf("endpoint %q has an empty host", raw)
	}
	if _, ipErr := netip.ParseAddr(host); ipErr != nil && !validNodeName(host) {
		return "", 0, fmt.Errorf("endpoint %q has an invalid host %q", raw, host)
	}
	port, err = strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("endpoint %q has invalid port %q", raw, portText)
	}
	if ip, parseErr := netip.ParseAddr(host); parseErr == nil && ip.IsUnspecified() {
		return "", 0, fmt.Errorf("endpoint %q uses an unspecified host address", raw)
	}
	return host, port, nil
}

// TCPURL converts a manifest host endpoint into the canonical dial URL
// used by vmmd and compute_nodes.target_url. The bind address remains a
// separate setting; this helper must never produce tcp://0.0.0.0.
func TCPURL(raw string) (string, error) {
	host, port, err := ParseHostPort(raw)
	if err != nil {
		return "", err
	}
	return "tcp://" + net.JoinHostPort(host, strconv.Itoa(port)), nil
}

// ServiceName returns the private mTLS DNS identity for a split-box role.
// These names are intentionally independent of public Cloudflare DNS: the
// internal PKI issues role certificates for them. Literal-IP manifests get
// generated /etc/hosts mappings; hostname manifests must resolve these names
// through the manifest's private resolver adapter.
func ServiceName(role string) (string, error) {
	switch role {
	case "control-plane":
		return "schedd.faas", nil
	case "compute-only":
		return "vmmd.faas", nil
	default:
		return "", fmt.Errorf("role %q has no split-box service identity", role)
	}
}

// ServiceTCPURL returns the mTLS-verifiable target for a split-box host.
// ParseHostPort supplies the port from the manifest endpoint, while the
// service identity supplies the TLS ServerName used by grpc-go.
func ServiceTCPURL(role, raw string) (string, error) {
	_, port, err := ParseHostPort(raw)
	if err != nil {
		return "", err
	}
	name, err := ServiceName(role)
	if err != nil {
		return "", err
	}
	return "tcp://" + net.JoinHostPort(name, strconv.Itoa(port)), nil
}

// validateBuilderReservedSlots bounds each host's builder_reserved_slots to
// api.BuilderReservedSlotsMin..Max and keeps it to compute-only hosts, the
// only ones that run builderd.
func (m *Manifest) validateBuilderReservedSlots() Errors {
	var errs Errors
	for i, h := range m.Fleet.Hosts {
		if h.BuilderReservedSlots == 0 {
			continue
		}
		path := fmt.Sprintf("fleet.hosts[%d].builder_reserved_slots", i)
		if h.Role != "compute-only" {
			errs = append(errs, Error{path, "applies only to a compute-only host, which runs builderd"})
			continue
		}
		if h.BuilderReservedSlots < api.BuilderReservedSlotsMin || h.BuilderReservedSlots > api.BuilderReservedSlotsMax {
			errs = append(errs, Error{path, fmt.Sprintf("must be %d–%d (ADR-20261118154632 amendment 1)", api.BuilderReservedSlotsMin, api.BuilderReservedSlotsMax)})
		}
	}
	return errs
}

func (m *Manifest) validateFleetEndpoints() Errors {
	if len(m.Fleet.Hosts) <= 1 {
		return nil
	}
	var errs Errors
	for i, h := range m.Fleet.Hosts {
		path := fmt.Sprintf("fleet.hosts[%d].address", i)
		if h.Address == "" {
			errs = append(errs, Error{path, "is required for a multi-host fleet"})
			continue
		}
		host, _, err := ParseHostPort(h.Address)
		if err != nil {
			errs = append(errs, Error{path, err.Error()})
			continue
		}
		// IP endpoints should be inside the declared mesh. Hostnames are
		// intentionally allowed: they are resolved by the operator's
		// private DNS or /etc/hosts contract and may not be statically
		// checked here.
		ip, parseErr := netip.ParseAddr(host)
		if parseErr == nil && m.Overlay.CIDR != "" {
			prefix, prefixErr := netip.ParsePrefix(m.Overlay.CIDR)
			if prefixErr == nil && !prefix.Contains(ip) {
				errs = append(errs, Error{path,
					fmt.Sprintf("IP %q is outside overlay.cidr %q", host, m.Overlay.CIDR)})
			}
		}
	}
	return errs
}

// DynamicComputeHost derives the runtime topology entry for a signed dynamic
// compute enrollment. Provider claims intentionally cannot choose daemon
// endpoints: the node name is constrained by the release policy and the
// endpoint is derived from the manifest's private DNS zone and vmmd port.
func (m *Manifest) DynamicComputeHost(name, storageDevice string) (Host, error) {
	policy := m.Fleet.DynamicCompute
	if policy == nil || !policy.Enabled {
		return Host{}, errors.New("fleet.dynamic_compute is not enabled")
	}
	if !dynamicComputeNodeNameRe.MatchString(name) || !strings.HasPrefix(name, policy.NamePrefix) {
		return Host{}, fmt.Errorf("node %q is outside dynamic compute name prefix %q", name, policy.NamePrefix)
	}
	if storageDevice != "" && !filepath.IsAbs(storageDevice) {
		return Host{}, fmt.Errorf("storage device %q must be an absolute path", storageDevice)
	}
	if m.PrivateDNS.Mode != "managed_hosts" || m.PrivateDNS.Zone == "" {
		return Host{}, errors.New("dynamic compute requires private_dns.mode=managed_hosts and a private_dns.zone")
	}
	bind := strings.TrimPrefix(m.Daemons.Vmmd.Bind, "tcp://")
	if bind == m.Daemons.Vmmd.Bind {
		return Host{}, errors.New("daemons.vmmd.bind must be a tcp endpoint for dynamic compute")
	}
	_, portText, err := net.SplitHostPort(bind)
	if err != nil {
		return Host{}, fmt.Errorf("derive dynamic compute endpoint: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return Host{}, fmt.Errorf("derive dynamic compute endpoint: invalid vmmd port %q", portText)
	}
	zone := strings.TrimSuffix(strings.ToLower(m.PrivateDNS.Zone), ".")
	address := net.JoinHostPort(name+"."+zone, strconv.Itoa(port))
	return Host{
		Name:          name,
		Role:          "compute-only",
		Address:       address,
		StorageDevice: storageDevice,
		Tags:          append([]string(nil), policy.Tags...),
	}, nil
}

func (m *Manifest) validateDynamicCompute() Errors {
	policy := m.Fleet.DynamicCompute
	if policy == nil {
		return nil
	}
	var errs Errors
	if !policy.Enabled {
		if policy.MaxNodes != 0 || policy.NamePrefix != "" || len(policy.Tags) != 0 {
			errs = append(errs, Error{"fleet.dynamic_compute", "disabled policy must not set max_nodes, name_prefix, or tags"})
		}
		return errs
	}
	if policy.MaxNodes <= 0 {
		errs = append(errs, Error{"fleet.dynamic_compute.max_nodes", "must be positive when dynamic compute is enabled"})
	} else if policy.MaxNodes < m.Fleet.ComputeNodeCount() {
		errs = append(errs, Error{"fleet.dynamic_compute.max_nodes",
			fmt.Sprintf("must be at least the %d declared compute nodes", m.Fleet.ComputeNodeCount())})
	} else if policy.MaxNodes > MaxComputeNodes {
		errs = append(errs, Error{"fleet.dynamic_compute.max_nodes",
			fmt.Sprintf("must not exceed the supported ceiling of %d", MaxComputeNodes)})
	}
	if policy.NamePrefix == "" {
		errs = append(errs, Error{"fleet.dynamic_compute.name_prefix", "is required when dynamic compute is enabled"})
	} else if !dynamicComputePrefixRe.MatchString(policy.NamePrefix) {
		errs = append(errs, Error{"fleet.dynamic_compute.name_prefix", "must be a lowercase DNS-label prefix using only letters, digits, or dashes"})
	}
	if m.PrivateDNS.Mode != "managed_hosts" || m.PrivateDNS.Zone == "" {
		errs = append(errs, Error{"fleet.dynamic_compute", "requires private_dns.mode=managed_hosts and a private_dns.zone"})
	}
	if _, err := m.DynamicComputeHost(policy.NamePrefix+"0", ""); err != nil {
		errs = append(errs, Error{"fleet.dynamic_compute", err.Error()})
	}
	seenTags := make(map[string]struct{}, len(policy.Tags))
	for i, tag := range policy.Tags {
		path := fmt.Sprintf("fleet.dynamic_compute.tags[%d]", i)
		if strings.TrimSpace(tag) == "" {
			errs = append(errs, Error{path, "must not be empty"})
		} else if _, exists := seenTags[tag]; exists {
			errs = append(errs, Error{path, fmt.Sprintf("duplicate tag %q", tag)})
		}
		seenTags[tag] = struct{}{}
	}
	return errs
}

// validatePrivateResolution makes hostname-based split-box manifests
// declare an explicit private resolver adapter. Without this gate a typo in
// the deployment shape can silently fall through to public DNS, which is
// especially dangerous when the public zone is managed by Cloudflare.
// validateDirectEntryOffPlatformDomain keeps the platform domain off direct
// entry once apps have their own domain (ADR-20261112114642, R8-6). Every
// compute node holds the direct-entry certificate's key, so a name under the
// platform domain there would let a compromised node answer for the site,
// dashboard, API (`api.`), object storage (`s3.`) or operations host with a
// browser-trusted certificate. Old app hosts under the platform domain stay
// reachable as an alias through the proxied control-plane path, which serves
// the Cloudflare-only Origin CA certificate.
//
// While the platform domain is the apps domain (one shared domain, the
// pilot's layout) the split is not possible and nothing is refused.
func (m *Manifest) validateDirectEntryOffPlatformDomain() Errors {
	edge := m.PublicEdge
	if edge.DNS == nil {
		return nil
	}
	// An invalid layout is DNS.validate's error; there is no split to guard.
	d, layoutErr := hostidentity.NewDomains(m.DNS.PlatformDomain, m.DNS.AppsDomain, m.DNS.DeployDomain, m.DNS.AppsDomainAliases, m.DNS.AppsDomainAliasMode)
	if layoutErr != nil {
		return Errors{}
	}
	if d.Platform == "" || d.Platform == d.Apps {
		return nil
	}
	under := func(name string) bool {
		host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
		host = strings.TrimPrefix(host, "*.")
		return host == d.Platform || strings.HasSuffix(host, "."+d.Platform)
	}
	var errs Errors
	if cert := edge.DNS.Certificate; cert != nil {
		for i, name := range cert.Names {
			if under(name) {
				errs = append(errs, Error{fmt.Sprintf("public_edge.dns.certificate.names[%d]", i), fmt.Sprintf(
					"%q is under the platform domain %s; compute nodes would hold a browser-trusted key for the site, dashboard and API. Name only the apps domain %s", name, d.Platform, d.Apps)})
			}
		}
	}
	proxied := map[string]bool{}
	for _, name := range edge.DNS.Proxied {
		proxied[name] = true
	}
	for i, name := range edge.DNS.Names {
		if under(name) && edge.NoFront() && !proxied[name] {
			errs = append(errs, Error{fmt.Sprintf("public_edge.dns.names[%d]", i), fmt.Sprintf(
				"%q is under the platform domain %s and would point straight at the compute nodes; keep it behind Cloudflare (public_edge.dns.proxied) or drop it", name, d.Platform)})
		}
	}
	return errs
}

func (m *Manifest) validatePrivateResolution() Errors {
	if len(m.Fleet.Hosts) <= 1 {
		return nil
	}
	for _, h := range m.Fleet.Hosts {
		host, _, err := ParseHostPort(h.Address)
		if err != nil {
			continue
		}
		if _, ipErr := netip.ParseAddr(host); ipErr != nil && m.PrivateDNS.Mode == "" {
			return Errors{{"private_dns.mode",
				fmt.Sprintf("is required for hostname endpoint %q; declare the provider-neutral managed_hosts adapter", host)}}
		}
		if _, ipErr := netip.ParseAddr(host); ipErr != nil && m.PrivateDNS.Mode == "managed_hosts" && m.PrivateDNS.Zone != "" {
			zone := strings.TrimSuffix(strings.ToLower(m.PrivateDNS.Zone), ".")
			lowerHost := strings.ToLower(strings.TrimSuffix(host, "."))
			if lowerHost != zone && !strings.HasSuffix(lowerHost, "."+zone) {
				return Errors{{"fleet.hosts",
					fmt.Sprintf("hostname endpoint %q is outside private_dns.zone %q", host, m.PrivateDNS.Zone)}}
			}
		}
	}
	return nil
}

// =====================================================================
// Per-section validators
// =====================================================================

func (f *Fleet) validate() Errors {
	var errs Errors
	if len(f.Hosts) == 0 {
		errs = append(errs, Error{"fleet.hosts", "must declare at least one host"})
		return errs
	}
	seen := make(map[string]bool, len(f.Hosts))
	for i, h := range f.Hosts {
		path := fmt.Sprintf("fleet.hosts[%d]", i)
		if h.Name == "" {
			errs = append(errs, Error{path + ".name", "is required"})
		} else if !validNodeName(h.Name) {
			errs = append(errs, Error{path + ".name",
				fmt.Sprintf("invalid node name %q (use lowercase letters, digits, dots, or dashes)", h.Name)})
		} else if seen[h.Name] {
			errs = append(errs, Error{path + ".name",
				fmt.Sprintf("duplicate host %q (host names must be unique)", h.Name)})
		}
		seen[h.Name] = true
		if h.Role == "" {
			errs = append(errs, Error{path + ".role", "is required"})
		} else if !roleKnown(h.Role) {
			errs = append(errs, Error{path + ".role",
				fmt.Sprintf("unknown role %q (allowed: single-box|control-plane|compute-only|database)", h.Role)})
		}
		if h.Address != "" && !looksLikeHostPort(h.Address) {
			errs = append(errs, Error{path + ".address",
				fmt.Sprintf("address %q must be host:port or unix://path", h.Address)})
		}
		if h.StorageDevice != "" && !filepath.IsAbs(h.StorageDevice) {
			errs = append(errs, Error{path + ".storage_device",
				fmt.Sprintf("storage_device %q must be an absolute device path", h.StorageDevice)})
		}
	}
	computeNodeCount := f.ComputeNodeCount()
	if computeNodeCount > MaxComputeNodes {
		errs = append(errs, Error{"fleet.hosts",
			fmt.Sprintf("declares %d compute-only hosts; maximum supported is %d", computeNodeCount, MaxComputeNodes)})
	}
	// Single-box sanity: at most one host when role == single-box.
	// Single-box sanity: at most one host when role == single-box is
	// the canonical shape and requires no further checks; the split-box
	// branch below catches the multi-host case where role combinations
	// matter (control-plane + compute-only).
	if len(f.Hosts) > 1 {
		hasCtl, hasCompute := false, false
		for _, h := range f.Hosts {
			if h.Role == "control-plane" {
				hasCtl = true
			}
			if h.Role == "compute-only" {
				hasCompute = true
			}
		}
		if hasCtl && hasCompute {
			// canonical split-box shape — no error.
		} else if !hasCtl && !hasCompute {
			errs = append(errs, Error{"fleet.hosts",
				"multi-host fleets must declare at least one control-plane and one compute-only role"})
		}
	}
	return errs
}

func (d *Daemons) validate() Errors {
	var errs Errors
	// TOML table-placement check (issue #911 calls out the bug
	// class where keys landed in the wrong table). The check
	// verifies each daemon's `tls` material is non-empty when the
	// daemon opts into cross-box mTLS (Bind is tcp://). The
	// renderer (PR-2) writes these into the matching TOML table;
	// the validator catches the misplacement at parse time.
	for name, dc := range map[string]*DaemonConfig{
		"schedd":            d.Schedd,
		"vmmd":              d.Vmmd,
		"apid":              d.Apid,
		"meterd":            d.Meterd,
		"githubd":           d.Githubd,
		"gatewayd_public":   d.GatewaydPublic,
		"gatewayd_internal": d.GatewaydInternal,
		"imaged":            d.Imaged,
		"builderd":          d.Builderd,
		"realtimed":         d.Realtimed,
		"profiled":          d.Profiled,
		"outboundd":         d.Outboundd,
	} {
		if dc == nil {
			continue
		}
		path := fmt.Sprintf("daemons.%s", name)
		if dc.Bind == "" {
			errs = append(errs, Error{path + ".bind", "is required"})
		}
		if dc.TLS != nil {
			errs = append(errs, dc.TLS.validate(path+".tls")...)
		}
		if dc.ScheddTLS != nil {
			errs = append(errs, dc.ScheddTLS.validate(path+".schedd_tls")...)
		}
		if dc.VMMTLS != nil {
			errs = append(errs, dc.VMMTLS.validate(path+".vmmd_tls")...)
		}
		if dc.EgressTLS != nil {
			errs = append(errs, dc.EgressTLS.validate(path+".egress_tls")...)
		}
		if dc.ScheddClientTLS != nil {
			errs = append(errs, dc.ScheddClientTLS.validate(path+".schedd_client_tls")...)
		}
		if dc.AdvisoryClientTLS != nil {
			errs = append(errs, dc.AdvisoryClientTLS.validate(path+".advisory_client_tls")...)
		}
		if dc.Outbound != nil {
			errs = append(errs, dc.Outbound.validate(path+".outbound")...)
		}
		if dc.RateLimitMode != "" {
			if name != "gatewayd_internal" {
				errs = append(errs, Error{path + ".ratelimit_mode", "is only valid for gatewayd_internal"})
			} else if !contains(RateLimitModes, dc.RateLimitMode) {
				errs = append(errs, Error{path + ".ratelimit_mode",
					fmt.Sprintf("unsupported %q (allowed: %s)", dc.RateLimitMode, strings.Join(RateLimitModes, "|"))})
			}
		}
		if dc.RateLimitLease != nil {
			if name != "gatewayd_internal" {
				errs = append(errs, Error{path + ".ratelimit_lease", "is only valid for gatewayd_internal"})
			} else if *dc.RateLimitLease && dc.RateLimitMode != "" && dc.RateLimitMode != "central" {
				errs = append(errs, Error{path + ".ratelimit_lease", fmt.Sprintf("requires ratelimit_mode central, got %q", dc.RateLimitMode)})
			}
		}
		if dc.FrozenTierEarlyFreezeAfterS != nil {
			if name != "schedd" {
				errs = append(errs, Error{path + ".frozen_tier_early_freeze_after_s", "is only valid for schedd"})
			} else if v := *dc.FrozenTierEarlyFreezeAfterS; v != 0 && (v < api.FrozenEarlyFreezeMinSeconds || v > api.FrozenEarlyFreezeMaxSeconds) {
				errs = append(errs, Error{path + ".frozen_tier_early_freeze_after_s",
					fmt.Sprintf("must be 0 or %d-%d, got %d", api.FrozenEarlyFreezeMinSeconds, api.FrozenEarlyFreezeMaxSeconds, v)})
			}
		}
	}
	return errs
}

// RateLimitModes are the gatewayd-internal [ratelimit] modes. The daemon
// arms the shared backend only for "central" and treats anything else as
// local, so the manifest rejects a typo instead of rendering it.
var RateLimitModes = []string{"central", "local"}

// DefaultRateLimitMode is the mode rendered when a manifest omits
// daemons.gatewayd_internal.ratelimit_mode.
const DefaultRateLimitMode = "central"

func (t *TLSMaterial) validate(path string) Errors {
	var errs Errors
	if t.CertPath == "" {
		errs = append(errs, Error{path + ".cert_path", "is required"})
	}
	if t.KeyPath == "" {
		errs = append(errs, Error{path + ".key_path", "is required"})
	}
	if t.CAPath == "" {
		errs = append(errs, Error{path + ".ca_path", "is required"})
	}
	if t.Mode != "" {
		// Octal string of the form "0xxx"; reject plaintext so an
		// operator typo can't land a 0600 key on disk.
		if !validOctalMode(t.Mode) {
			errs = append(errs, Error{path + ".mode",
				fmt.Sprintf("mode %q must be an octal string (e.g. \"0400\")", t.Mode)})
		}
	}
	return errs
}

func (o *OutboundConfig) validate(path string) Errors {
	var errs Errors
	if o.Target == "" {
		errs = append(errs, Error{path + ".target", "is required"})
	}
	if o.TLS != nil {
		errs = append(errs, o.TLS.validate(path+".tls")...)
	}
	return errs
}

func (o *Overlay) validate() Errors {
	var errs Errors
	if o.Provider == "" {
		errs = append(errs, Error{"overlay.provider", "is required"})
	} else if !contains([]string{"wireguard", "tailscale", "static"}, o.Provider) {
		errs = append(errs, Error{"overlay.provider",
			fmt.Sprintf("unsupported %q (allowed: wireguard|tailscale|static)", o.Provider)})
	}
	if o.Interface != "" {
		if !ifaceNameRe.MatchString(o.Interface) {
			errs = append(errs, Error{"overlay.interface",
				fmt.Sprintf("%q is not a network interface name (at most 15 of [A-Za-z0-9_.-])", o.Interface)})
		} else if o.Provider != "static" {
			errs = append(errs, Error{"overlay.interface",
				fmt.Sprintf("applies to the static provider only; %s names its own interface", o.Provider)})
		}
	}
	if o.CIDR == "" {
		errs = append(errs, Error{"overlay.cidr", "is required"})
	} else if !validCIDR(o.CIDR) {
		errs = append(errs, Error{"overlay.cidr",
			fmt.Sprintf("cidr %q must be a valid IPv4 CIDR (e.g. 10.42.0.0/24)", o.CIDR)})
	}
	return errs
}

var ifaceNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,15}$`)

func (s *SSH) validate() Errors {
	if s == nil {
		return nil
	}
	var errs Errors
	for i, cidr := range s.AllowedCIDRs {
		path := fmt.Sprintf("ssh.allowed_cidrs[%d]", i)
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			errs = append(errs, Error{path, fmt.Sprintf("%q is not a CIDR", cidr)})
			continue
		}
		if ones, _ := network.Mask.Size(); ones == 0 {
			errs = append(errs, Error{path, fmt.Sprintf("%q admits every address; leave the ssh section out instead", cidr)})
		}
	}
	return errs
}

func (d *DNS) validate() Errors {
	var errs Errors
	if d.AppsDomain == "" {
		errs = append(errs, Error{"dns.apps_domain", "is required"})
	} else if !looksLikeHostname(d.AppsDomain) {
		errs = append(errs, Error{"dns.apps_domain",
			fmt.Sprintf("apps_domain %q must be a valid hostname (e.g. gregale.dev)", d.AppsDomain)})
	} else if _, err := hostidentity.NewDomains(d.PlatformDomain, d.AppsDomain, d.DeployDomain, d.AppsDomainAliases, d.AppsDomainAliasMode); err != nil {
		errs = append(errs, Error{"dns", err.Error()})
	}
	if d.Mode == "" {
		errs = append(errs, Error{"dns.mode", "is required"})
	} else if !contains([]string{"cloudflare", "manual", "nip_io"}, d.Mode) {
		errs = append(errs, Error{"dns.mode",
			fmt.Sprintf("unsupported %q (allowed: cloudflare|manual|nip_io)", d.Mode)})
	}
	switch {
	case d.OriginPull == "":
	case !contains([]string{DNSOriginPullRequired, DNSOriginPullAnyZone}, d.OriginPull):
		errs = append(errs, Error{"dns.origin_pull",
			fmt.Sprintf("unsupported %q (allowed: %s|%s)", d.OriginPull, DNSOriginPullRequired, DNSOriginPullAnyZone)})
	case d.Mode != "cloudflare":
		errs = append(errs, Error{"dns.origin_pull", "applies only with dns.mode cloudflare"})
	}
	return errs
}

// dns.origin_pull values (ADR-20261103172551).
const (
	DNSOriginPullRequired = "required"
	DNSOriginPullAnyZone  = "any_zone"
)

func (d *PrivateDNS) validate() Errors {
	var errs Errors
	if d.Mode == "" {
		// Literal endpoint manifests do not need a private resolver
		// adapter. Hostname fleets are checked by validatePrivateResolution.
		return nil
	}
	if d.Mode != "managed_hosts" {
		errs = append(errs, Error{"private_dns.mode",
			fmt.Sprintf("unsupported %q (allowed: managed_hosts)", d.Mode)})
	}
	if d.Zone == "" {
		errs = append(errs, Error{"private_dns.zone", "is required when private_dns.mode is set"})
	} else if !looksLikeHostname(d.Zone) {
		errs = append(errs, Error{"private_dns.zone",
			fmt.Sprintf("zone %q must be a valid hostname (e.g. gregale.dev)", d.Zone)})
	}
	return errs
}

func (p *PostgreSQL) validate() Errors {
	var errs Errors
	if p.DSN == "" {
		errs = append(errs, Error{"postgresql.dsn", "is required"})
	}
	if p.Database == "" {
		errs = append(errs, Error{"postgresql.database", "is required"})
	}
	if p.MigrationMaxSlot <= 0 {
		errs = append(errs, Error{"postgresql.migration_max_slot",
			"must be > 0 (the migrations/ embedded set's max slot)"})
	}
	if !contains([]string{"off", "on-boot", "on-boot-offline"}, p.Policy) {
		errs = append(errs, Error{"postgresql.policy",
			fmt.Sprintf("unsupported %q (allowed: off|on-boot|on-boot-offline)", p.Policy)})
	}
	return errs
}

func (r *Release) validate() Errors {
	var errs Errors
	if r.ID == "" {
		errs = append(errs, Error{"release.id", "is required"})
	}
	if r.GitSHA == "" {
		errs = append(errs, Error{"release.git_sha", "is required"})
	} else if !validSHA1(r.GitSHA) {
		errs = append(errs, Error{"release.git_sha",
			fmt.Sprintf("git_sha %q must be a 40-char hex string", r.GitSHA)})
	}
	for _, x := range []struct {
		path string
		val  string
	}{
		{"release.architecture", r.Architecture},
		{"release.firecracker_version", r.FirecrackerVersion},
	} {
		if x.val == "" {
			errs = append(errs, Error{x.path, "is required"})
			continue
		}
		// Architecture is a token (x86_64 / arm64); FirecrackerVersion
		// is a semver (1.10.0). Both are non-empty short strings; we
		// don't enforce a regex here because the renderer (PR-2)
		// cross-checks against the host's `uname -m` and the
		// /opt/faas/current/bin/firecracker --version output.
		if strings.ContainsAny(x.val, " \t\n") {
			errs = append(errs, Error{x.path,
				fmt.Sprintf("%q must not contain whitespace", x.val)})
		}
	}
	for _, x := range []struct {
		path string
		val  string
	}{
		{"release.firecracker_digest", r.FirecrackerDigest},
		{"release.kernel_digest", r.KernelDigest},
		{"release.builder_base_digest", r.BuilderBaseDigest},
		{"release.runtime_base_digest", r.RuntimeBaseDigest},
	} {
		if x.val == "" {
			errs = append(errs, Error{x.path, "is required"})
			continue
		}
		if !validSHA256(x.val) {
			errs = append(errs, Error{x.path,
				fmt.Sprintf("%q must be a 64-char sha256 digest", x.val)})
		}
	}
	for _, x := range []struct{ path, val string }{
		{"release.agent_base_digest", r.AgentBaseDigest},
		{"release.sandbox_code_interpreter_digest", r.SandboxCodeInterpreterDigest},
		{"release.sandbox_ubuntu_digest", r.SandboxUbuntuDigest},
		{"release.sandbox_desktop_digest", r.SandboxDesktopDigest},
	} {
		if x.val != "" && !validSHA256(x.val) {
			errs = append(errs, Error{x.path,
				fmt.Sprintf("%q must be a 64-char sha256 digest", x.val)})
		}
	}
	if len(r.RuntimeBaseRefs) != 0 {
		expected := []string{"minimal", "debian_parent", "node22", "python312", "go124", "go124_alpine", "node24", "python313"}
		seen := make(map[string]struct{}, len(r.RuntimeBaseRefs))
		for key, ref := range r.RuntimeBaseRefs {
			seen[key] = struct{}{}
			if ref == "" {
				errs = append(errs, Error{"release.runtime_base_refs." + key, "is required"})
				continue
			}
			digestMarker := "@sha256:"
			digestAt := strings.LastIndex(ref, digestMarker)
			if digestAt <= 0 || !validSHA256(ref[digestAt+len(digestMarker):]) {
				errs = append(errs, Error{"release.runtime_base_refs." + key,
					fmt.Sprintf("%q must be an OCI reference pinned by @sha256:<64hex>", ref)})
			}
		}
		for _, key := range expected {
			if _, ok := seen[key]; !ok {
				errs = append(errs, Error{"release.runtime_base_refs." + key, "is required"})
			}
		}
		for key := range seen {
			found := false
			for _, expectedKey := range expected {
				if key == expectedKey {
					found = true
					break
				}
			}
			if !found {
				errs = append(errs, Error{"release.runtime_base_refs." + key, "is not a supported runtime"})
			}
		}
	}
	return errs
}

func (s *Storage) validate() Errors {
	var errs Errors
	for _, x := range []struct {
		path, val string
	}{
		{"storage.fast_root", s.FastRoot},
		{"storage.spool_root", s.SpoolRoot},
		{"storage.log_root", s.LogRoot},
		{"storage.run_dir", s.RunDir},
	} {
		if x.val == "" {
			errs = append(errs, Error{x.path, "is required"})
			continue
		}
		if !filepath.IsAbs(x.val) {
			errs = append(errs, Error{x.path,
				fmt.Sprintf("%q must be an absolute path", x.val)})
		}
	}
	return errs
}

func (c *Cgroups) validate() Errors {
	var errs Errors
	if c.Slice == "" {
		errs = append(errs, Error{"cgroups.slice", "is required"})
	}
	if c.Controllers == "" {
		errs = append(errs, Error{"cgroups.controllers", "is required"})
		return errs
	}
	// `memory` is load-bearing for tenant admission (issue #911). The
	// validator refuses an empty/missing `memory` on the controller list
	// — there's no migration path that lets the renderer recover from
	// a missing memory controller.
	parts := strings.Split(c.Controllers, ",")
	has := make(map[string]bool, len(parts))
	for _, p := range parts {
		has[strings.TrimSpace(p)] = true
	}
	if !has["memory"] {
		errs = append(errs, Error{"cgroups.controllers",
			"must include \"memory\" (issue #911): tenant admission depends on memory.max == plan + 8 MB"})
	}
	if !has["cpu"] {
		errs = append(errs, Error{"cgroups.controllers",
			"must include \"cpu\""})
	}
	return errs
}

func (p *PKI) validate() Errors {
	var errs Errors
	if p.RootDir == "" {
		errs = append(errs, Error{"pki.root_dir", "is required"})
	} else if !filepath.IsAbs(p.RootDir) {
		errs = append(errs, Error{"pki.root_dir",
			fmt.Sprintf("%q must be an absolute path", p.RootDir)})
	}
	if p.CAFingerprint == "" {
		errs = append(errs, Error{"pki.ca_fingerprint", "is required"})
	} else if !validSHA256(p.CAFingerprint) {
		errs = append(errs, Error{"pki.ca_fingerprint",
			fmt.Sprintf("%q must be a 64-char sha256 digest", p.CAFingerprint)})
	}
	for i, san := range p.AllowedSANs {
		if !looksLikeHostname(san) {
			errs = append(errs, Error{
				fmt.Sprintf("pki.allowed_sans[%d]", i),
				fmt.Sprintf("SAN %q must be a valid hostname", san),
			})
		}
	}
	return errs
}

// =====================================================================
// Small helpers — no external validation package to keep the dep tree
// small. Issue #911 clusters share the same shape; promote to a
// pkg/validate helper if a third caller appears.
// =====================================================================

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func roleKnown(r string) bool {
	for _, v := range []string{"single-box", "control-plane", "compute-only", RoleDatabase} {
		if r == v {
			return true
		}
	}
	return false
}

var hostnameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
var nodeNameRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,61}[a-z0-9])?$`)
var dynamicComputeNodeNameRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var dynamicComputePrefixRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,61}$`)

func looksLikeHostname(s string) bool {
	return hostnameRe.MatchString(s)
}

func validNodeName(s string) bool {
	return nodeNameRe.MatchString(s) && !strings.Contains(s, "..")
}

func looksLikeHostPort(s string) bool {
	if strings.HasPrefix(s, "unix://") {
		return true
	}
	// host:port, host (no port also accepted for overlay addresses)
	if strings.Contains(s, ":") {
		return true
	}
	return looksLikeHostname(s)
}

var cidrRe = regexp.MustCompile(`^(\d{1,3}\.){3}\d{1,3}/\d{1,2}$`)

func validCIDR(s string) bool {
	return cidrRe.MatchString(s)
}

var octalModeRe = regexp.MustCompile(`^0[0-7]{3,4}$`)

func validOctalMode(s string) bool {
	return octalModeRe.MatchString(s)
}

var sha256Re = regexp.MustCompile(`^[a-f0-9]{64}$`)
var sha1Re = regexp.MustCompile(`^[a-f0-9]{40}$`)

// validSHA256 accepts only 64-char hex digests. Used for
// kernel / builder_base / runtime_base / firecracker fingerprint
// fields where the length is non-negotiable.
func validSHA256(s string) bool {
	return sha256Re.MatchString(s)
}

// validSHA1 accepts only 40-char hex strings. Used for git_sha
// (the one place length 40 is canonical).
func validSHA1(s string) bool {
	return sha1Re.MatchString(s)
}

func bytesReader(b []byte) io.Reader { return &sliceReader{b: b} }

type sliceReader struct {
	b []byte
	i int
}

func (r *sliceReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}
