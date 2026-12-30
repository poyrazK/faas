package pki

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Feature leaves are certificates a host carries only once an operator turns
// on the feature that needs them. They are deliberately not in Roles or
// RolesForBox: nothing requires them, so trust-bundle validation, bundle
// installs and renewal of the required set never look at them, and adding
// one never blocks a rollout of hosts that lack it (the v0.1.18-rc.255
// failure TestRolesForBoxMatchLiveHosts pins). Each lives in its own
// directory under the PKI root, which InstallTrustBundle leaves alone, and
// the feature's own deployment issues and renews it with EnsureFeatureLeaves.
// vmmd's relay client leaf is the one exception (SharedDirectoryFeatureLeaf):
// it sits beside vmmd's required leaves, at the path vmmd's relay drop-in
// has named on every split-box compute node since ADR-989. Trust-bundle
// installs and renewals replace only the required leaves' own files, so they
// leave it alone too.

// FeatureLiveQueries is the live-query hub's mTLS (ADR-20261016151947):
// livequeryd's server leaf on the control plane, and realtimed's client leaf
// on the hosts that run realtimed. realtimed verifies hubs as
// livequeryd.faas, and livequeryd accepts only realtimed.faas.
const FeatureLiveQueries = "live-queries"

// Live-query leaf identities.
const (
	LivequerydServerName = "livequeryd.faas"
	RealtimedLiveClient  = "realtimed.faas"
)

// FeaturePlatformLogs is the platform log pipeline's mTLS
// (ADR-20261023124955 §2): Loki's server leaf on the control plane, and the
// client leaves of the Promtail on every host and of Prometheus and Grafana
// on the control plane. Every client verifies Loki as loki.faas. Loki
// accepts any leaf this CA signed, so the private-network rule on its port is
// what keeps other hosts out.
const FeaturePlatformLogs = "platform-logs"

// Platform-log leaf identities.
const (
	LokiServerName       = "loki.faas"
	PromtailLokiClient   = "promtail.faas"
	PrometheusLokiClient = "prometheus.faas"
	GrafanaLokiClient    = "grafana.faas"
)

// FeatureOutboundRelay is the ADR-989 app relay's mTLS on a split box:
// outboundd's relay server leaf on the control plane, and vmmd's relay client
// leaf on each compute node. vmmd verifies the relay as outboundd.faas, and
// outboundd accepts a client only when its CN is a registered compute node,
// so the client leaf carries the node's identity (RoleUsesNodeIdentity: it
// is in vmmd's directory).
const FeatureOutboundRelay = "outbound-relay"

// Outbound relay leaf identities. The client leaf's CN is the compute node's
// name; VmmdRelayClient is only its placeholder in the role table.
const (
	OutbounddRelayServerName = "outboundd.faas"
	VmmdRelayClient          = "vmmd.faas"
)

// FeatureArtifactSigner is the control-plane artifact signer's mTLS
// (ADR-20261109170000): signd's server leaf on the control plane, and
// imaged's client leaf on each compute node. imaged verifies signd as
// signd.faas; signd accepts a client only when its CN is a registered
// compute node and signs only for the node building the deployment, so the
// client leaf carries the node's identity (RoleUsesNodeIdentity).
const FeatureArtifactSigner = "artifact-signer"

// Artifact signer leaf identities. The client leaf's CN is the compute
// node's name; ImagedSigndClient is only its placeholder in the role table.
const (
	SigndServerName      = "signd.faas"
	ImagedSigndClient    = "imaged.faas"
	SigndClientDirectory = "signd-client"
)

// FeatureSecretOpener is the control plane's secret opener's mTLS
// (ADR-20261110210000 §3): secretd's server leaf on the control plane, and
// vmmd's secretd client leaf on each compute node. vmmd verifies secretd as
// secretd.faas; secretd maps the client leaf's CN to the calling compute node
// and opens an app's secrets only for its owner or a node the owner granted,
// so the client leaf carries the node's identity (RoleUsesNodeIdentity).
const FeatureSecretOpener = "secret-opener"

// Secret opener leaf identities. The client leaf's CN is the compute node's
// name; VmmdSecretdClient is only its placeholder in the role table.
const (
	SecretdServerName          = "secretd.faas"
	VmmdSecretdClient          = "vmmd-secretd.faas"
	SecretdClientDirectory     = "secretd-client"
	ApidPostgresVerifierClient = "apid-postgres-verifier.faas"
	// ApidDeveloperExecClient is apid's leaf for `gregale env exec`
	// (ADR-20261128195037 §3): it may call only OpenAppSecretsForDeveloper.
	ApidDeveloperExecClient = "apid-developer-exec.faas"
	// ApidRegistryCheckClient is apid's leaf for a project deploy's registry
	// image check (ADR-20261205140000): it may call only
	// CheckRegistryImages.
	ApidRegistryCheckClient = "apid-registry-check.faas"
	// ApidSandboxCredentialsClient is apid's leaf for a sandbox session's
	// secret group credentials (ADR-20261208174206 §4): it may call only
	// SealSandboxCredential.
	ApidSandboxCredentialsClient = "apid-sandbox-credentials.faas"
	// ApidA2ACredentialsClient is apid's leaf for the secret group values an
	// organization sends to outside A2A agents (ADR-20261218143724
	// amendment 14): it may call only OpenA2ACredential.
	ApidA2ACredentialsClient = "apid-a2a-credentials.faas"
	// AgentdSecretdClient is agentd's leaf for the secrets of the agent runs it
	// starts (ADR-20261226200000 §6): it may call only
	// SealAgentRunCredentials.
	AgentdSecretdClient = "agentd-secretd.faas"
)

// FeatureDBLogin is the per-node database logins of ADR-20261110210000
// slice 1c-2: one client leaf per compute daemon, whose CN is that daemon's
// login on this node (DBNodeLogin). PostgreSQL authenticates the login by the
// leaf (pg_hba `cert`, which requires the CN to equal the user name), and
// compute_node_db_logins maps the login to the node, so a node's daemons can
// write only their own node's placement inputs. The control plane holds no
// such leaf.
const FeatureDBLogin = "db-login"

// DBClientDirectory holds a compute node's database client leaves, one file
// per daemon unit.
const DBClientDirectory = "db-client"

// DBLoginDaemonRoles maps each compute daemon unit to its database role
// (scripts/ci/compute_db_roles.py UNIT_ROLES); a per-node login is named
// after the role.
var DBLoginDaemonRoles = map[string]string{
	"faas-vmmd":                 "faas_vmmd",
	"faas-schedd":               "faas_node_schedd",
	"faas-imaged":               "faas_imaged",
	"faas-builderd":             "faas_builderd",
	"faas-gatewayd-internal":    "faas_gatewayd_internal",
	"faas-gatewayd-public-edge": "faas_gatewayd_edge",
}

// DBNodeLogin names a daemon's login on one compute node: its role and the
// first 12 hex digits of SHA-256(node name). node_join.yml derives the same
// name with Ansible's hash('sha256') filter, and compute_node_db_logins
// checks the shape (^faas_[a-z0-9_]{1,58}$).
func DBNodeLogin(daemonRole, nodeName string) string {
	sum := sha256.Sum256([]byte(nodeName))
	return daemonRole + "_" + hex.EncodeToString(sum[:])[:12]
}

// FeatureAgentd is agentd's client leaf for schedd (ADR-20261027090010,
// ADR-20261027090013): agentd drives agent runs and sandbox sessions through
// the control plane's schedd, which admits it by this CN. It is a feature
// leaf, not a required one, so a control plane that runs no agentd never
// needs it and existing hosts need no issuance migration; the agentd_service
// role issues and renews it. Control plane only.
const FeatureAgentd = "agentd"

// AgentdScheddClient is agentd's schedd client CN.
const AgentdScheddClient = "agentd.faas"

// FeatureForwarder is forwardd's overlay listener (connection-survival ADR
// §6): a server leaf on each compute node that runs forwardd with
// forward_listen_addr. Its CN is the compute node's name (RoleUsesNodeIdentity:
// it is in ForwarddDirectory), so a gateway that dials a node's forwardd can
// check it reached that node; its SAN is forwardd.faas, the name callers
// dial. Compute nodes only.
const FeatureForwarder = "forwarder"

// forwardd's leaf identity. The server leaf's CN is the compute node's name;
// ForwarddServerName is its SAN and its placeholder in the role table.
const (
	ForwarddServerName = "forwardd.faas"
	ForwarddDirectory  = "forwardd"
)

// FeatureComputeOnly reports whether feature has leaves on compute hosts
// only.
func FeatureComputeOnly(feature string) bool {
	return feature == FeatureDBLogin || feature == FeatureForwarder
}

// FeatureControlPlaneOnly reports whether feature has leaves on the control
// plane only.
func FeatureControlPlaneOnly(feature string) bool {
	return feature == FeatureAgentd
}

// SharedDirectoryFeatureLeaf reports whether a feature leaf may sit in a
// required leaf's directory: only vmmd's relay client leaf does.
func SharedDirectoryFeatureLeaf(role Role) bool {
	return role.Directory == "vmmd" && role.Filename == "outboundd-client"
}

// Features lists the known feature-leaf sets.
func Features() []string {
	return []string{FeatureLiveQueries, FeaturePlatformLogs, FeatureOutboundRelay, FeatureArtifactSigner, FeatureSecretOpener, FeatureDBLogin, FeatureAgentd, FeatureForwarder}
}

// FeatureRoles returns the leaves a host of boxRole carries for feature, or
// nil for an unknown feature or a box role that carries none of it.
func FeatureRoles(feature, boxRole string) []Role {
	var controlPlane, compute []Role
	switch feature {
	case FeatureLiveQueries:
		controlPlane = []Role{{CommonName: LivequerydServerName, Kind: KindServer, Directory: "livequeryd", Filename: "server", AltNames: ProductionSANs(LivequerydServerName)}}
		compute = []Role{{CommonName: RealtimedLiveClient, Kind: KindClient, Directory: "realtimed", Filename: "livequeryd-client", AltNames: ProductionSANs(RealtimedLiveClient)}}
	case FeaturePlatformLogs:
		promtail := Role{CommonName: PromtailLokiClient, Kind: KindClient, Directory: "promtail", Filename: "loki-client", AltNames: ProductionSANs(PromtailLokiClient)}
		controlPlane = []Role{
			{CommonName: LokiServerName, Kind: KindServer, Directory: "loki", Filename: "server", AltNames: ProductionSANs(LokiServerName)},
			promtail,
			{CommonName: PrometheusLokiClient, Kind: KindClient, Directory: "prometheus", Filename: "loki-client", AltNames: ProductionSANs(PrometheusLokiClient)},
			{CommonName: GrafanaLokiClient, Kind: KindClient, Directory: "grafana", Filename: "loki-client", AltNames: ProductionSANs(GrafanaLokiClient)},
		}
		compute = []Role{promtail}
	case FeatureOutboundRelay:
		controlPlane = []Role{{CommonName: OutbounddRelayServerName, Kind: KindServer, Directory: "outboundd", Filename: "server", AltNames: ProductionSANs(OutbounddRelayServerName)}}
		compute = []Role{{CommonName: VmmdRelayClient, Kind: KindClient, Directory: "vmmd", Filename: "outboundd-client", AltNames: ProductionSANs(VmmdRelayClient)}}
	case FeatureArtifactSigner:
		controlPlane = []Role{{CommonName: SigndServerName, Kind: KindServer, Directory: "signd", Filename: "server", AltNames: ProductionSANs(SigndServerName)}}
		compute = []Role{{CommonName: ImagedSigndClient, Kind: KindClient, Directory: SigndClientDirectory, Filename: "imaged", AltNames: ProductionSANs(ImagedSigndClient)}}
	case FeatureSecretOpener:
		controlPlane = []Role{
			{CommonName: SecretdServerName, Kind: KindServer, Directory: "secretd", Filename: "server", AltNames: ProductionSANs(SecretdServerName)},
			{CommonName: ApidPostgresVerifierClient, Kind: KindClient, Directory: "secretd-verifier", Filename: "apid", AltNames: ProductionSANs(ApidPostgresVerifierClient)},
			{CommonName: ApidDeveloperExecClient, Kind: KindClient, Directory: "secretd-developer-exec", Filename: "apid", AltNames: ProductionSANs(ApidDeveloperExecClient)},
			{CommonName: ApidRegistryCheckClient, Kind: KindClient, Directory: "secretd-registry-check", Filename: "apid", AltNames: ProductionSANs(ApidRegistryCheckClient)},
			{CommonName: ApidSandboxCredentialsClient, Kind: KindClient, Directory: "secretd-sandbox-credentials", Filename: "apid", AltNames: ProductionSANs(ApidSandboxCredentialsClient)},
			{CommonName: ApidA2ACredentialsClient, Kind: KindClient, Directory: "secretd-a2a-credentials", Filename: "apid", AltNames: ProductionSANs(ApidA2ACredentialsClient)},
			{CommonName: AgentdSecretdClient, Kind: KindClient, Directory: "secretd-agentd", Filename: "agentd", AltNames: ProductionSANs(AgentdSecretdClient)},
		}
		compute = []Role{{CommonName: VmmdSecretdClient, Kind: KindClient, Directory: SecretdClientDirectory, Filename: "vmmd", AltNames: ProductionSANs(VmmdSecretdClient)}}
	case FeatureForwarder:
		compute = []Role{{CommonName: ForwarddServerName, Kind: KindServer, Directory: ForwarddDirectory, Filename: "server", AltNames: ProductionSANs(ForwarddServerName)}}
	case FeatureAgentd:
		controlPlane = []Role{{CommonName: AgentdScheddClient, Kind: KindClient, Directory: "agentd", Filename: "schedd-client", AltNames: ProductionSANs(AgentdScheddClient)}}
	case FeatureDBLogin:
		units := make([]string, 0, len(DBLoginDaemonRoles))
		for unit := range DBLoginDaemonRoles {
			units = append(units, unit)
		}
		slices.Sort(units)
		for _, unit := range units {
			// The CN is a placeholder: EnsureFeatureLeavesForNode names each
			// leaf after the daemon's login on the node.
			compute = append(compute, Role{CommonName: DBLoginDaemonRoles[unit], Kind: KindClient, Directory: DBClientDirectory, Filename: unit})
		}
	default:
		return nil
	}
	switch boxRole {
	case "control-plane":
		return controlPlane
	case "compute-only":
		return compute
	case "single-box", "":
		return featureUnion(controlPlane, compute)
	default:
		return nil
	}
}

// featureUnion joins two leaf lists, keeping one copy of a leaf both hold.
func featureUnion(a, b []Role) []Role {
	out := append([]Role{}, a...)
	for _, role := range b {
		if !slices.ContainsFunc(out, func(r Role) bool { return r.Directory == role.Directory && r.Filename == role.Filename }) {
			out = append(out, role)
		}
	}
	return out
}

// EnsureFeatureLeaves issues feature's leaves for boxRole under rootDir,
// signed by the CA under caRoot. A leaf is issued when it is missing, expires
// within ReissueThreshold, or lacks a SAN; otherwise it is kept. It returns
// the leaves it issued. caRoot must already hold a CA: this never creates one.
func EnsureFeatureLeaves(caRoot, rootDir, feature, boxRole string) ([]Role, error) {
	return EnsureFeatureLeavesForNode(caRoot, rootDir, feature, boxRole, "")
}

// EnsureFeatureLeavesForNode is EnsureFeatureLeaves for a compute node whose
// feature leaves include a node-identity leaf: that leaf's CN is nodeCN, and
// a kept leaf must already carry it. A compute-only node-identity leaf
// without a nodeCN is refused, because the control plane would reject it.
func EnsureFeatureLeavesForNode(caRoot, rootDir, feature, boxRole, nodeCN string) ([]Role, error) {
	if !slices.Contains(Features(), feature) {
		return nil, fmt.Errorf("pki: unknown feature %q (known: %v)", feature, Features())
	}
	roles := FeatureRoles(feature, boxRole)
	if len(roles) == 0 {
		return nil, fmt.Errorf("pki: feature %q has no leaves for box role %q", feature, boxRole)
	}
	caCert, caKey, err := loadExistingCA(CARoot(caRoot))
	if err != nil {
		return nil, err
	}
	if caCert == nil {
		return nil, fmt.Errorf("pki: no CA under %q; feature leaves are issued only by the CA's host", caRoot)
	}
	var issued []Role
	for _, role := range roles {
		commonName := ""
		if boxRole == "compute-only" && RoleUsesNodeIdentity(role) {
			if nodeCN == "" {
				return issued, fmt.Errorf("pki: feature leaf %s/%s carries the compute node's identity: pass its node name", role.Directory, role.Filename)
			}
			commonName = nodeCN
			if feature == FeatureDBLogin {
				commonName = DBNodeLogin(role.CommonName, strings.TrimSuffix(nodeCN, ".faas"))
			}
		}
		err := ensureLeafWithIdentity(rootDir, role, commonName, caCert, caKey, false, AltNames{})
		if errors.Is(err, ErrLeafNotExpiringSoon) {
			continue
		}
		if err != nil {
			return issued, fmt.Errorf("pki: feature leaf %s/%s: %w", role.Directory, role.Filename, err)
		}
		issued = append(issued, role)
	}
	return issued, nil
}
