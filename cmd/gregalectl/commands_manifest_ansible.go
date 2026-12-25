package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/manifest"
	"github.com/onebox-faas/faas/pkg/roleTemplating"
)

// manifestAnsibleFile is one deterministic generated artifact. Keeping the
// generation pure makes the command safe to dry-run and gives the tests a
// direct contract without invoking Ansible or touching a live host.
type manifestAnsibleFile struct {
	Path string
	Body []byte
}

type manifestInternalHost struct {
	Address       string
	InventoryHost string
	Names         []string
}

const manifestGatewayEgressPort = 9092
const manifestAppErrorsPort = 9093

// manifestOutboundRelayPort is outboundd's ADR-989 app relay listener on the
// control plane; the nftables role opens it to compute CIDRs.
const manifestOutboundRelayPort = manifest.OutboundRelayPort
const manifestGithubdPort = 50053

// manifestPrivateHostsGroupVarsThreshold keeps the generated inventory
// compact as fleets grow. Below this point retaining the resolver map in each
// host_vars file preserves the small-fleet artifact shape; above it,
// the map is shared through inventory/group_vars/all.yml instead of being
// duplicated once per host (which would make generated input quadratic).
const manifestPrivateHostsGroupVarsThreshold = 32

// cmdManifestAnsible materialises the Ansible inventory shape from the same
// manifest that drives the on-host renderer. The generated inventory is
// intentionally separate from deploy/ansible/inventory/ so a fleet can use
// a manifest-specific directory without editing committed IPs or host_vars.
// It emits only the production split-box groups; the retired one-box Ansible
// path is deliberately not representable here.
func cmdManifestAnsible(args []string) int {
	fs := flag.NewFlagSet("manifest ansible", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	manifestFile := fs.String("manifest-file", "", "path to the manifest YAML file (required)")
	outputDir := fs.String("output-dir", "", "generated Ansible root (required)")
	force := fs.Bool("force", false, "replace differing generated files")
	dryRun := fs.Bool("dry-run", false, "print planned files without writing")
	jsonOut := fs.Bool("json", false, "emit structured JSON to stdout")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *manifestFile == "" || *outputDir == "" {
		fmt.Fprintln(os.Stderr, "gregalectl manifest ansible: --manifest-file and --output-dir are required")
		return 2
	}

	m, err := manifest.Load(*manifestFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gregalectl manifest ansible: load: %v\n", err)
		return 3
	}
	if errs := m.Validate(); errs != nil {
		fmt.Fprintf(os.Stderr, "gregalectl manifest ansible: invalid manifest: %s\n", errs)
		return 1
	}
	files, err := renderManifestAnsibleFiles(m, *outputDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gregalectl manifest ansible: %v\n", err)
		return 1
	}

	written := make([]string, 0, len(files))
	for _, file := range files {
		if *dryRun {
			written = append(written, file.Path)
			continue
		}
		if err := writeGeneratedAnsibleFile(file.Path, file.Body, *force); err != nil {
			fmt.Fprintf(os.Stderr, "gregalectl manifest ansible: %v\n", err)
			return 1
		}
		written = append(written, file.Path)
	}

	if *jsonOut || jsonOutput {
		jsonEmit(os.Stdout, struct {
			Manifest string   `json:"manifest"`
			Output   string   `json:"output_dir"`
			Files    []string `json:"files"`
			DryRun   bool     `json:"dry_run"`
		}{*manifestFile, *outputDir, written, *dryRun})
		return 0
	}
	for _, path := range written {
		_, _ = fmt.Fprintln(os.Stdout, path)
	}
	return 0
}

func renderManifestAnsibleFiles(m *manifest.Manifest, outputDir string) ([]manifestAnsibleFile, error) {
	if !filepath.IsAbs(outputDir) {
		return nil, fmt.Errorf("output-dir must be absolute to avoid writing inventory relative to an unexpected working directory")
	}
	if len(m.Fleet.Hosts) == 0 {
		return nil, fmt.Errorf("manifest declares no hosts")
	}
	for _, host := range m.Fleet.Hosts {
		if host.Role != roleControlPlane && host.Role != roleComputeOnly && host.Role != manifest.RoleDatabase {
			return nil, fmt.Errorf("host %s has unsupported production role %q; use control-plane, compute-only or database", host.Name, host.Role)
		}
	}
	databases, err := renderManifestDatabases(m)
	if err != nil {
		return nil, err
	}
	internalHosts, err := renderManifestInternalHosts(m)
	if err != nil {
		return nil, err
	}

	var controlPlane, computeOnly, databaseNodes []string
	var hostVars []manifestAnsibleFile
	agentNodeGatewayPlaced := false
	var postgresListenAddress string
	var postgresAllowedCIDRs []string
	var computeAllowedCIDRs []string
	var controlPlaneAllowedCIDRs []string
	var gatewaySynthTarget string
	var scheddTarget string
	var controlPlaneAPIDLoopback string
	sharedPrivateHosts := len(m.Fleet.Hosts) > manifestPrivateHostsGroupVarsThreshold
	for _, fleetHost := range m.Fleet.Hosts {
		if fleetHost.Role == roleControlPlane {
			scheddTarget, err = manifest.ServiceTCPURL(fleetHost.Role, fleetHost.Address)
			if err != nil {
				return nil, fmt.Errorf("host %s scheduler address: %w", fleetHost.Name, err)
			}
			address, _, parseErr := manifest.ParseHostPort(fleetHost.Address)
			if parseErr != nil {
				return nil, fmt.Errorf("host %s postgres address: %w", fleetHost.Name, parseErr)
			}
			controlPlaneAPIDLoopback = "http://" + net.JoinHostPort(address, "8081")
			postgresListenAddress = address
			controlPlaneAllowedCIDRs = appendHostCIDR(controlPlaneAllowedCIDRs, address, m.Overlay.CIDR)
		}
		if fleetHost.Role == roleComputeOnly {
			address, _, parseErr := manifest.ParseHostPort(fleetHost.Address)
			if parseErr != nil {
				return nil, fmt.Errorf("host %s postgres allow address: %w", fleetHost.Name, parseErr)
			}
			postgresAllowedCIDRs = appendHostCIDR(postgresAllowedCIDRs, address, m.Overlay.CIDR)
			computeAllowedCIDRs = appendHostCIDR(computeAllowedCIDRs, address, m.Overlay.CIDR)
			if gatewaySynthTarget == "" {
				// Schedd runs on the control plane. It targets the local
				// public gateway, which then uses the same DB-backed compute
				// pool as external traffic; no scheduler config names a
				// particular compute node.
				gatewaySynthTarget = "tcp://127.0.0.1:8080"
			}
		}
	}
	for _, host := range m.Fleet.Hosts {
		targetURL := ""
		ansibleHost, _, parseErr := manifest.ParseHostPort(host.Address)
		if parseErr != nil {
			return nil, fmt.Errorf("host %s: %w", host.Name, parseErr)
		}
		if host.Role == "compute-only" {
			targetURL, parseErr = manifest.TCPURL(host.Address)
			if parseErr != nil {
				return nil, fmt.Errorf("host %s target: %w", host.Name, parseErr)
			}
		}
		switch host.Role {
		case roleControlPlane:
			controlPlane = append(controlPlane, host.Name)
		case roleComputeOnly:
			computeOnly = append(computeOnly, host.Name)
		case manifest.RoleDatabase:
			// A lost node is not converged.
			if host.Database.Serving() {
				databaseNodes = append(databaseNodes, host.Name)
			}
		default:
			return nil, fmt.Errorf("host %s has unsupported production role %q; use control-plane, compute-only or database", host.Name, host.Role)
		}
		overlayCIDRs := ""
		if host.Role == roleComputeOnly {
			// The manifest's overlay CIDR is the fleet-wide network contract.
			// Only compute boxes route tenant traffic through that overlay;
			// the control plane keeps the canonical empty list.
			overlayCIDRs = m.Overlay.CIDR
		}
		privateHosts := internalHosts
		if sharedPrivateHosts {
			privateHosts = nil
		}
		hostScheddTarget, targetErr := manifestScheddTarget(m, host, scheddTarget)
		if targetErr != nil {
			return nil, fmt.Errorf("host %s schedd target: %w", host.Name, targetErr)
		}
		body := renderManifestHostVars(host, ansibleHost, targetURL, gatewaySynthTarget, hostScheddTarget, controlPlaneAPIDLoopback, privateHosts, overlayCIDRs, m.Overlay, m.SSH, m.DNS.Mode, m.DNS.OriginPull, m.PrivateDNS.Mode, m.PrivateDNS.Zone, postgresListenAddress, postgresAllowedCIDRs, computeAllowedCIDRs, controlPlaneAllowedCIDRs, m.Storage.FastRoot)
		body += renderDomainLayoutVars(m.DNS)
		diskVars, diskErr := renderDiskEncryptionVars(m, host)
		if diskErr != nil {
			return nil, diskErr
		}
		body += diskVars
		if host.Role == roleControlPlane {
			body += renderCustomDomainEdgeVars(m.PublicEdge.CustomDomains)
			body += renderScheddListenVars(m)
			body += renderObjectStorageGatewayVars(m.ObjectStorage)
			body += renderInternalMailVars(m.InternalMail)
			if standby := m.PostgreSQL.Standby; standby != nil {
				// ADR-1344 §8: the primary admits replication from the
				// standby's address and keeps its slot.
				body += fmt.Sprintf("faas_postgres_standby_address: %q\n", standby.Address)
			}
		}
		secretdVars, secretdErr := renderSecretdVars(m.Secretd, m.Fleet.Hosts, host)
		if secretdErr != nil {
			return nil, secretdErr
		}
		body += secretdVars
		body += databases.hostVars(host, hostScheddTarget)
		body += renderServiceTCPVars(m.ServiceTCP, host)
		body += renderComputeEdgeVars(m.PublicEdge, host, postgresListenAddress, computeAllowedCIDRs)
		body += renderPeerEntryVars(m.PublicEdge, m.Fleet.Hosts, host)
		exactVars, exactErr := renderExactPeerVars(m.Fleet.Hosts, host)
		if exactErr != nil {
			return nil, exactErr
		}
		body += exactVars
		body += renderHotPathVars(m.HotPath, m.Daemons.Schedd, host)
		if host.Role == roleControlPlane {
			body += renderEdgeDNSVars(m.PublicEdge, m.Fleet.Hosts, m.DNS.AppsDomain)
		}
		body += renderComputeObjectGatewayVars(m.ObjectStorage, host)
		if host.Role == roleControlPlane {
			body += renderAgentProxydNodeScrapeVars(m.Egress.AgentGateway, m.Fleet.Hosts)
		}
		body += renderLogArchiveVars(m.LogArchive, host.Role == roleComputeOnly)
		probeVars, probeErr := renderServingProbeVars(m.ServingProbes, m.Fleet.Hosts)
		if probeErr != nil {
			return nil, probeErr
		}
		body += probeVars
		signerVars, signerErr := renderArtifactSignerVars(m.ArtifactSigner, m.Fleet.Hosts, host)
		if signerErr != nil {
			return nil, fmt.Errorf("host %s artifact signer: %w", host.Name, signerErr)
		}
		body += signerVars
		body += renderWorkloadIdentityVars(m.WorkloadIdentity)
		body += renderOutboundRelayVars(m.OutboundRelay, host)
		body += renderAIGatewayVars(m.AIGateway, host)
		if host.Role == roleComputeOnly && m.Egress.TenantGateway != nil {
			gatewayVars, gwErr := renderTenantEgressGatewayVars(m.Egress.TenantGateway, canonicalComputeNodeName(host.Name, roleTemplating.Role(host.Role)))
			if gwErr != nil {
				return nil, fmt.Errorf("host %s tenant egress gateway: %w", host.Name, gwErr)
			}
			body += gatewayVars
		}
		if gw := m.Egress.AgentGateway; host.Role == roleComputeOnly && gw != nil {
			name := canonicalComputeNodeName(host.Name, roleTemplating.Role(host.Role))
			// A node-placed gateway's underlay is local: only its own host
			// is a client (ADR-20261117185346 amendment 2026-12-06). The
			// manifest may name it with or without the .faas suffix.
			here := gw.PlacedOn(host.Name, name)
			if !gw.NodePlaced() || here {
				agentVars, agErr := renderAgentEgressGatewayVars(gw, name)
				if agErr != nil {
					return nil, fmt.Errorf("host %s agent egress gateway: %w", host.Name, agErr)
				}
				body += agentVars
			}
			if here {
				agentNodeGatewayPlaced = true
				nodeVars, ngErr := renderAgentNodeGatewayVars(gw)
				if ngErr != nil {
					return nil, fmt.Errorf("host %s agent egress gateway: %w", host.Name, ngErr)
				}
				body += nodeVars
				if gw.IPv6 {
					ipv6Vars, v6Err := renderAgentGatewayIPv6Vars(gw, name)
					if v6Err != nil {
						return nil, fmt.Errorf("host %s agent egress gateway: %w", host.Name, v6Err)
					}
					body += ipv6Vars
				}
			}
		}
		if host.Role == roleComputeOnly && m.Egress.SandboxNodeEgress {
			// ADR-20261112121456 §3 amendment 1.
			body += "faas_sandbox_web_node_egress: true\n"
		}
		if host.Role == roleComputeOnly && m.Egress.TenantIPv6 && m.Egress.TenantGateway == nil {
			// ADR-20261213134629 §4, §6.
			body += "faas_tenant_ipv6: true\nmasquerade_cidr_v6: " + tenantIPv6Prefix + "\n"
		}
		hostVars = append(hostVars, manifestAnsibleFile{
			Path: filepath.Join(outputDir, "inventory", "host_vars", host.Name+".yml"),
			Body: []byte(body),
		})
	}

	var inventory bytes.Buffer
	inventory.WriteString("# Generated by gregalectl manifest ansible; do not hand-edit.\n")
	writeInventoryGroup(&inventory, "control_plane", controlPlane)
	writeInventoryGroup(&inventory, "compute_nodes", computeOnly)
	if len(databaseNodes) > 0 {
		writeInventoryGroup(&inventory, "database_nodes", databaseNodes)
	}
	if gw := m.Egress.TenantGateway; gw != nil {
		if slices.Contains(controlPlane, tenantEgressGatewayHost) || slices.Contains(computeOnly, tenantEgressGatewayHost) || slices.Contains(databaseNodes, tenantEgressGatewayHost) {
			return nil, fmt.Errorf("fleet host name %q is reserved for the tenant egress gateway", tenantEgressGatewayHost)
		}
		gatewayVars, err := renderTenantEgressGatewayHostVars(gw)
		if err != nil {
			return nil, fmt.Errorf("tenant egress gateway: %w", err)
		}
		writeInventoryGroup(&inventory, "tenant_egress_gateway", []string{tenantEgressGatewayHost})
		hostVars = append(hostVars, manifestAnsibleFile{
			Path: filepath.Join(outputDir, "inventory", "host_vars", tenantEgressGatewayHost+".yml"),
			Body: []byte(gatewayVars),
		})
	}
	if gw := m.Egress.AgentGateway; gw.NodePlaced() && gw.Node != "" && !agentNodeGatewayPlaced {
		return nil, fmt.Errorf("egress.agent_gateway.node %q is not a compute-only host of the fleet", gw.Node)
	}
	if gw := m.Egress.AgentGateway; gw != nil && !gw.NodePlaced() {
		if slices.Contains(controlPlane, agentEgressGatewayHost) || slices.Contains(computeOnly, agentEgressGatewayHost) || slices.Contains(databaseNodes, agentEgressGatewayHost) {
			return nil, fmt.Errorf("fleet host name %q is reserved for the agent egress gateway", agentEgressGatewayHost)
		}
		agentVars, err := renderAgentEgressGatewayHostVars(gw)
		if err != nil {
			return nil, fmt.Errorf("agent egress gateway: %w", err)
		}
		writeInventoryGroup(&inventory, "agent_egress_gateway", []string{agentEgressGatewayHost})
		hostVars = append(hostVars, manifestAnsibleFile{
			Path: filepath.Join(outputDir, "inventory", "host_vars", agentEgressGatewayHost+".yml"),
			Body: []byte(agentVars),
		})
	}
	if standby := m.PostgreSQL.Standby; standby != nil {
		if gw := m.Egress.TenantGateway; gw != nil && standby.Name == tenantEgressGatewayHost {
			return nil, fmt.Errorf("postgresql.standby name %q is reserved for the tenant egress gateway", tenantEgressGatewayHost)
		}
		standbyDiskVars, err := renderStandbyDiskEncryptionVars(m, standby)
		if err != nil {
			return nil, fmt.Errorf("postgresql.standby disk encryption: %w", err)
		}
		writeInventoryGroup(&inventory, "postgres_standby", []string{standby.Name})
		hostVars = append(hostVars, manifestAnsibleFile{
			Path: filepath.Join(outputDir, "inventory", "host_vars", standby.Name+".yml"),
			Body: []byte(renderPostgresStandbyHostVars(standby) + standbyDiskVars),
		})
	}
	files := []manifestAnsibleFile{{
		Path: filepath.Join(outputDir, "inventory", "hosts.ini"),
		Body: inventory.Bytes(),
	}}
	if sharedPrivateHosts {
		files = append(files, manifestAnsibleFile{
			Path: filepath.Join(outputDir, "inventory", "group_vars", "all.yml"),
			Body: []byte(renderManifestPrivateResolverVars(internalHosts, m.PrivateDNS.Mode, m.PrivateDNS.Zone)),
		})
	}
	files = append(files, hostVars...)
	return files, nil
}

// renderScheddListenVars hands the control plane's schedd bind to the
// control_plane_service role, which renders it into both schedd's
// FAAS_SCHEDD_LISTEN_ADDR and faas-schedd.socket (ADR-1736). The renderer
// writes the same bind into schedd.toml, so the three cannot disagree.
// renderInternalMailVars installs and starts maild on the control plane when
// the manifest manages it (ADR-20261209094951 slice 8). Unmanaged emits
// nothing, so the role keeps its defaults and maild stays uninstalled.
func renderInternalMailVars(m manifest.InternalMail) string {
	if !m.Managed() {
		return ""
	}
	var b strings.Builder
	b.WriteString("faas_internal_mail_managed: true\n")
	b.WriteString("faas_internal_mail_enabled: true\n")
	fmt.Fprintf(&b, "faas_internal_mail_env_src: %q\n", m.EnvSrc)
	fmt.Fprintf(&b, "faas_internal_mail_age_identity_src: %q\n", m.AgeIdentitySrc)
	return b.String()
}

// renderObjectStorageGatewayVars places s3-gatewayd under the playbooks when
// the manifest manages it (ADR 20261025111015). Unmanaged emits nothing, so
// an existing hand-run gateway is never started or stopped by a converge.
func renderObjectStorageGatewayVars(o manifest.ObjectStorage) string {
	if !o.Managed() {
		return ""
	}
	var b strings.Builder
	b.WriteString("faas_object_storage_gateway_managed: true\n")
	fmt.Fprintf(&b, "faas_object_storage_config_src: %q\n", o.ConfigSrc)
	if o.ProviderEnvSrc != "" {
		fmt.Fprintf(&b, "faas_object_storage_provider_env_src: %q\n", o.ProviderEnvSrc)
	}
	return b.String()
}

// renderComputeObjectGatewayVars runs the object gateway on a compute host
// (ADR-20261031122757): the provider registry, the gateway-only credential,
// and the host's share of its port in bytes per second, from its declared
// port speed and api.ObjectGatewayNodePortSharePercent. With
// compute_public_reads the app edge's public reads take
// api.ObjectGatewayPublicReadSharePercent of the share and s3-gatewayd the
// rest. The control plane gets only the switch, which turns on its scrape of
// the compute gateways and their s3 tunnel connectors.
func renderComputeObjectGatewayVars(o manifest.ObjectStorage, host manifest.Host) string {
	if !o.ComputeNodes {
		return ""
	}
	switch host.Role {
	case roleControlPlane:
		return "faas_object_gateway_on_compute_nodes: true\n"
	case roleComputeOnly:
	default:
		return ""
	}
	share := int64(host.PortMbps) * 1_000_000 / 8 * api.ObjectGatewayNodePortSharePercent / 100
	var publicReads int64
	if o.ComputePublicReads {
		publicReads = share * api.ObjectGatewayPublicReadSharePercent / 100
	}
	var b strings.Builder
	b.WriteString("faas_object_gateway_on_compute_nodes: true\n")
	fmt.Fprintf(&b, "faas_object_storage_config_src: %q\n", o.ConfigSrc)
	fmt.Fprintf(&b, "faas_object_storage_gateway_provider_env_src: %q\n", o.GatewayProviderEnvSrc)
	fmt.Fprintf(&b, "faas_object_gateway_max_bytes_per_second: %d\n", share-publicReads)
	if o.ComputePublicReads {
		b.WriteString("faas_object_public_reads_on_compute_nodes: true\n")
		fmt.Fprintf(&b, "faas_object_public_read_max_bytes_per_second: %d\n", publicReads)
	}
	return b.String()
}

// renderServingProbeVars hands every host the same serving probe fleet: the
// control plane's expected-probe inventory and each compute node's probe read
// it (docs/ops/serving-probe.md). Keys are the compute nodes' canonical names,
// which the probe looks its own policy up by (faas_node_name). Absent leaves
// the roles' unconfigured default (null).
func renderServingProbeVars(p *manifest.ServingProbes, hosts []manifest.Host) (string, error) {
	if p == nil {
		return "", nil
	}
	fleet := map[string]map[string]any{}
	for _, host := range hosts {
		if host.Role == roleComputeOnly {
			fleet[canonicalComputeNodeName(host.Name, roleTemplating.RoleComputeOnly)] = p.Policy()
		}
	}
	// JSON is YAML flow syntax; it keeps the exact body one quoted scalar.
	encoded, err := json.Marshal(fleet)
	if err != nil {
		return "", fmt.Errorf("serving probe fleet: %w", err)
	}
	return "faas_serving_probe_fleet: " + string(encoded) + "\n", nil
}

// renderLogArchiveVars hands the manifest's archive bucket to the log_archive
// role on every host, which writes it into archive-creds.json. Absent emits
// nothing, so a converge never rewrites an envelope the operator provisioned.
// With compute_write_only a compute-only host gets the write-only envelope
// and, with static auth, the create-only key pair.
func renderLogArchiveVars(l manifest.LogArchive, computeOnly bool) string {
	if !l.Configured() {
		return ""
	}
	region := l.Region
	if region == "" {
		region = "auto"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "faas_log_archive_bucket: %q\n", l.Bucket)
	fmt.Fprintf(&b, "faas_log_archive_endpoint: %q\n", l.Endpoint)
	fmt.Fprintf(&b, "faas_log_archive_region: %q\n", region)
	writeOnly := computeOnly && l.ComputeWriteOnly
	if l.Auth == "static" {
		credentials := l.CredentialsSrc
		if writeOnly {
			credentials = l.ComputeCredentialsSrc
		}
		b.WriteString("faas_log_archive_auth_mode: \"\"\n")
		fmt.Fprintf(&b, "faas_log_archive_credentials_src: %q\n", credentials)
	} else {
		fmt.Fprintf(&b, "faas_log_archive_auth_mode: %q\n", l.Auth)
	}
	if writeOnly {
		b.WriteString("faas_log_archive_write_only: true\n")
	}
	return b.String()
}

// renderArtifactSignerVars turns the manifest's artifact_signer on
// (ADR-20261109170000): the control plane runs signd on its private address,
// and every compute node's imaged signs app layers through it. signd stays on
// the private network, so the address is the control plane's manifest
// address, never a public one.
func renderArtifactSignerVars(a manifest.ArtifactSigner, hosts []manifest.Host, host manifest.Host) (string, error) {
	if !a.Enabled || (host.Role != roleControlPlane && host.Role != roleComputeOnly) {
		return "", nil
	}
	var cp string
	for _, h := range hosts {
		if h.Role == roleControlPlane {
			address, _, err := manifest.ParseHostPort(h.Address)
			if err != nil {
				return "", fmt.Errorf("control plane %s address: %w", h.Name, err)
			}
			cp = address
			break
		}
	}
	if cp == "" {
		return "", fmt.Errorf("artifact_signer needs a control-plane host with a private address")
	}
	target := "tcp://" + net.JoinHostPort(cp, strconv.Itoa(a.ListenPort()))
	if host.Role == roleControlPlane {
		return fmt.Sprintf("faas_signd_listen: %q\n", target), nil
	}
	return fmt.Sprintf("faas_imaged_signd_target: %q\nfaas_compute_sign_key_retired: %t\n", target, a.RetireComputeKey), nil
}

// renderOutboundRelayVars opens the ADR-989 app outbound relay when the
// manifest turns it on. Compute vmmd already dials outboundd.faas (see
// renderManifestHostVars); this adds the two switches that complete it:
// outboundd's relay listener on the control plane, which also issues its
// server leaf, and each compute node's relay client leaf. Without them vmmd
// logs "outbound relay disabled" and apps' GREGALE_OUTBOUND_URL (managed
// integrations, the AI gateway) answers nothing. The listener binds every
// interface like the control plane's other compute-facing listeners; the
// nftables role admits only compute CIDRs to it.
func renderOutboundRelayVars(r manifest.OutboundRelay, host manifest.Host) string {
	if !r.Enabled {
		return ""
	}
	switch host.Role {
	case roleControlPlane:
		return fmt.Sprintf("faas_outboundd_relay_listen: %q\n", fmt.Sprintf("tcp://0.0.0.0:%d", manifestOutboundRelayPort))
	case roleComputeOnly:
		return "faas_vmmd_outbound_relay_tls_managed: true\n"
	}
	return ""
}

// renderAIGatewayVars serves the AI gateway's public host (ADR-1431) when the
// manifest turns it on. The one control-plane switch drives the whole host:
// the public_edge role adds it to Caddy, control_plane_service opens
// outboundd's loopback listener behind it, and apid lists AI access tokens.
func renderAIGatewayVars(a manifest.AIGateway, host manifest.Host) string {
	if !a.PublicHost || host.Role != roleControlPlane {
		return ""
	}
	return "faas_ai_gateway_public_enabled: true\n"
}

func renderScheddListenVars(m *manifest.Manifest) string {
	if m.Daemons.Schedd == nil || m.Daemons.Schedd.Bind == "" {
		return ""
	}
	return fmt.Sprintf("faas_schedd_listen_addr: %q\n", m.Daemons.Schedd.Bind)
}

// manifestScheddTarget returns the endpoint a host-local daemon should use.
// The control-plane scheduler keeps its stable role identity; a compute host
// owns a schedd beside vmmd, so its vmmd and gatewayd clients must dial that
// host directly. Fleet host addresses describe vmmd (50051), while the schedd
// bind port comes from the manifest's schedd daemon block.
func manifestScheddTarget(m *manifest.Manifest, host manifest.Host, controlPlaneTarget string) (string, error) {
	if host.Role != roleComputeOnly {
		return controlPlaneTarget, nil
	}
	if m.Daemons.Schedd == nil {
		return "", fmt.Errorf("manifest.daemons.schedd is required for compute-only hosts")
	}
	bind := strings.TrimPrefix(m.Daemons.Schedd.Bind, "tcp://")
	if bind == m.Daemons.Schedd.Bind {
		return "", fmt.Errorf("schedd bind %q must use tcp:// for compute-only hosts", m.Daemons.Schedd.Bind)
	}
	_, portText, err := net.SplitHostPort(bind)
	if err != nil {
		return "", fmt.Errorf("schedd bind %q: %w", m.Daemons.Schedd.Bind, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("schedd bind %q has invalid port", m.Daemons.Schedd.Bind)
	}
	address, _, err := manifest.ParseHostPort(host.Address)
	if err != nil {
		return "", err
	}
	return "tcp://" + net.JoinHostPort(address, strconv.Itoa(port)), nil
}

// appendHostCIDR turns a fleet endpoint into the narrowest firewall source
// range available. Literal endpoints retain the /32 behavior used by the
// original generator. Hostname endpoints cannot be resolved safely while
// rendering, so the manifest's declared overlay CIDR becomes the explicit
// private-network boundary; this keeps hostname-based fleets functional
// without copying an address into generated Ansible files.
func appendHostCIDR(values []string, address, overlayCIDR string) []string {
	value := overlayCIDR
	if _, err := netip.ParseAddr(address); err == nil {
		value = address + "/32"
	}
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func renderManifestInternalHosts(m *manifest.Manifest) ([]manifestInternalHost, error) {
	internalHosts := make([]manifestInternalHost, 0, len(m.Fleet.Hosts))
	firstCompute := ""
	for _, host := range m.Fleet.Hosts {
		if host.Role == roleComputeOnly {
			if firstCompute == "" {
				firstCompute = host.Name
			}
		}
	}
	for _, host := range m.Fleet.Hosts {
		address, _, err := manifest.ParseHostPort(host.Address)
		if err != nil {
			return nil, fmt.Errorf("host %s: internal service address: %w", host.Name, err)
		}
		// A database node has no shared role identity: schedd binds its
		// vmmd certificate to the node's own <name>.faas.
		entry := manifestInternalHost{}
		if host.Role != manifest.RoleDatabase {
			serviceName, err := manifest.ServiceName(host.Role)
			if err != nil {
				return nil, fmt.Errorf("host %s: internal service identity: %w", host.Name, err)
			}
			entry.Names = []string{serviceName}
		}
		if _, err := netip.ParseAddr(address); err == nil {
			// Literal endpoint manifests retain their explicit address for
			// backwards compatibility with local fixtures. Keep the
			// manifest host name as a stable local alias so every entry
			// remains usable even when the endpoint is an IP literal.
			entry.Address = address
			entry.Names = append([]string{host.Name}, entry.Names...)
		} else {
			// Hostname manifests are resolved from inventory host facts by
			// the Ansible adapter. This keeps IPs out of generated config
			// and avoids depending on a public DNS provider.
			entry.InventoryHost = host.Name
			entry.Names = append([]string{address}, entry.Names...)
		}
		if host.Role == roleComputeOnly {
			// Stable hostnames are the node-specific routing records.
			// Keep the role aliases only on the first compute host as
			// compatibility fallbacks for static schedd/meterd config;
			// emitting vmmd.faas or egress.faas on every compute host
			// would make /etc/hosts resolution ambiguous.
			if host.Name == firstCompute {
				entry.Names = append(entry.Names, "egress.faas")
			} else {
				entry.Names = filterInternalHostNames(entry.Names, "vmmd.faas")
			}
		}
		if host.Role == roleControlPlane {
			// apid.faas is a stable private service identity. It resolves to
			// the control-plane address from this manifest's resolver map and
			// is independent of the provider or the host's public IP.
			entry.Names = append(entry.Names, "apid.faas")
			entry.Names = append(entry.Names, "githubd.faas")
			// ADR-989: compute vmmd dials the outboundd app relay by this
			// name, which matches the outboundd/server leaf SAN.
			entry.Names = append(entry.Names, "outboundd.faas")
		}
		internalHosts = append(internalHosts, entry)
	}
	return internalHosts, nil
}

func filterInternalHostNames(names []string, omit ...string) []string {
	blocked := make(map[string]struct{}, len(omit))
	for _, name := range omit {
		blocked[name] = struct{}{}
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if _, ok := blocked[name]; !ok {
			out = append(out, name)
		}
	}
	return out
}

func writeInventoryGroup(out *bytes.Buffer, group string, hosts []string) {
	out.WriteString("[")
	out.WriteString(group)
	out.WriteString("]\n")
	for _, host := range hosts {
		out.WriteString(host)
		out.WriteByte('\n')
	}
	out.WriteByte('\n')
}

func renderManifestHostVars(host manifest.Host, ansibleHost, targetURL, gatewaySynthTarget, scheddTarget, controlPlaneAPIDLoopback string, internalHosts []manifestInternalHost, overlayCIDRs string, overlay manifest.Overlay, ssh *manifest.SSH, publicDNSMode, publicOriginPull, privateDNSMode, privateDNSZone, postgresListenAddress string, postgresAllowedCIDRs, computeAllowedCIDRs, controlPlaneAllowedCIDRs []string, storageMountpoint string) string {
	var b strings.Builder
	canonicalNodeName := canonicalComputeNodeName(host.Name, roleTemplating.Role(host.Role))
	fmt.Fprintf(&b, "# Generated from the split-box manifest for %s; do not hand-edit.\n", host.Name)
	fmt.Fprintf(&b, "faas_box_role: %s\n", host.Role)
	fmt.Fprintf(&b, "faas_node_name: %s\n", canonicalNodeName)
	fmt.Fprintf(&b, "ansible_host: %q\n", ansibleHost)
	b.WriteString("ansible_python_interpreter: /usr/bin/python3\n")
	if host.StorageDevice != "" {
		fmt.Fprintf(&b, "faas_storage_device: %q\n", host.StorageDevice)
	}
	// ADR-20261118154632 amendment 1: node_join sizes the build slice,
	// control-plane slice and tenant fence for this many reserved builders.
	if host.BuilderReservedSlots > 0 && host.Role == roleComputeOnly {
		fmt.Fprintf(&b, "faas_builder_reserved_slots: %d\n", host.BuilderReservedSlots)
	}
	if storageMountpoint != "" {
		fmt.Fprintf(&b, "faas_storage_mountpoint: %q\n", storageMountpoint)
	}
	fmt.Fprintf(&b, "faas_overlay_provider: %q\n", overlay.Provider)
	switch overlay.Provider {
	case "tailscale":
		b.WriteString("faas_overlay_iface: tailscale0\n")
	case "wireguard":
		b.WriteString("faas_overlay_iface: wg0\n")
	case "static":
		if overlay.Interface != "" {
			fmt.Fprintf(&b, "faas_overlay_iface: %q\n", overlay.Interface)
		} else {
			b.WriteString("faas_overlay_iface: \"{{ ansible_default_ipv4.interface | default('eth0') }}\"\n")
		}
	}
	b.WriteString(renderManifestNetworkPolicyVars(overlay, ssh))
	if host.Role == roleComputeOnly && overlayCIDRs != "" {
		fmt.Fprintf(&b, "overlay_cidrs: [%q]\n", overlayCIDRs)
	} else {
		b.WriteString("overlay_cidrs: []\n")
	}
	if privateDNSMode != "" {
		fmt.Fprintf(&b, "faas_private_dns_mode: %q\n", privateDNSMode)
		fmt.Fprintf(&b, "faas_private_dns_zone: %q\n", privateDNSZone)
	}
	if len(internalHosts) > 0 {
		b.WriteString("faas_private_hosts:\n")
		for _, internalHost := range internalHosts {
			b.WriteString("  - ")
			if internalHost.Address != "" {
				fmt.Fprintf(&b, "address: %q\n", internalHost.Address)
			} else {
				fmt.Fprintf(&b, "inventory_host: %q\n", internalHost.InventoryHost)
			}
			fmt.Fprintf(&b, "    names: [%s]\n", quotedYAMLList(internalHost.Names))
		}
	}
	if host.Role == roleComputeOnly {
		b.WriteString("faas_vmmd_listen_addr: \"tcp://0.0.0.0:50051\"\n")
		fmt.Fprintf(&b, "faas_vmmd_target_url: %q\n", targetURL)
		computeAddress, _, _ := manifest.ParseHostPort(host.Address)
		fmt.Fprintf(&b, "faas_gateway_target_url: %q\n", "tcp://"+net.JoinHostPort(computeAddress, "8080"))
		fmt.Fprintf(&b, "faas_vmmd_schedd_target: %q\n", scheddTarget)
		fmt.Fprintf(&b, "faas_gatewayd_schedd_target: %q\n", scheddTarget)
		fmt.Fprintf(&b, "faas_gatewayd_apid_loopback: %q\n", controlPlaneAPIDLoopback)
		fmt.Fprintf(&b, "faas_gatewayd_egress_listen: %q\n", fmt.Sprintf("tcp://0.0.0.0:%d", manifestGatewayEgressPort))
		fmt.Fprintf(&b, "faas_gatewayd_app_errors_target: %q\n", fmt.Sprintf("tcp://apid.faas:%d", manifestAppErrorsPort))
		fmt.Fprintf(&b, "faas_githubd_target_url: %q\n", fmt.Sprintf("tcp://githubd.faas:%d", manifestGithubdPort))
		fmt.Fprintf(&b, "faas_vmmd_outbound_relay_target: %q\n", fmt.Sprintf("tcp://outboundd.faas:%d", manifestOutboundRelayPort))
		b.WriteString("faas_gateway_listen: \"0.0.0.0:8080\"\n")
		// Multi-host safety cluster PR-9 (audit F8-B): emit
		// faas_public_listen_addr so the ansible role passes
		// FAAS_PUBLIC_LISTEN_ADDR=... to gatewayd-public and
		// the PR-8 boot-time check (requirePublicBindInMultiHost)
		// does not fire. Without this emission, a correctly
		// bootstrapped fleet reaches the boot-time error and
		// refuses to start; with it, the operator only sees
		// the loopback default on a single-box dev install.
		fmt.Fprintf(&b, "faas_public_listen_addr: %q\n", renderPublicListenAddr(host))
		fmt.Fprintf(&b, "faas_public_control_addr: %q\n", renderPublicControlAddr(host))
	}
	if host.Role == roleControlPlane {
		// Public ingress discovers active compute gateways from the database.
		// This keeps the control-plane API healthy while every compute node is
		// drained and makes node add/drain a data change, not a systemd rewrite.
		b.WriteString("faas_compute_gateway_discovery: database\n")
		if publicDNSMode == "cloudflare" {
			b.WriteString("faas_cloudflare_origin_only: true\n")
			// ADR-20261103172551: the platform site admits Cloudflare's
			// ranges, which every zone uses; the operator picks the zone's
			// client certificate or, knowingly, any zone.
			switch publicOriginPull {
			case manifest.DNSOriginPullRequired:
				b.WriteString("faas_public_edge_authenticated_origin_pulls: true\n")
			case manifest.DNSOriginPullAnyZone:
				b.WriteString("faas_public_edge_allow_any_cloudflare_zone: true\n")
			}
		}
		fmt.Fprintf(&b, "faas_apid_app_errors_listen: %q\n", fmt.Sprintf("tcp://0.0.0.0:%d", manifestAppErrorsPort))
		fmt.Fprintf(&b, "faas_githubd_listen_addr: %q\n", fmt.Sprintf("tcp://0.0.0.0:%d", manifestGithubdPort))
	}
	if host.Role == roleControlPlane && gatewaySynthTarget != "" {
		b.WriteString("faas_meterd_config_managed: true\n")
		fmt.Fprintf(&b, "faas_meterd_schedd_socket: %q\n", scheddTarget)
		fmt.Fprintf(&b, "faas_meterd_egress_socket: %q\n", fmt.Sprintf("tcp://egress.faas:%d", manifestGatewayEgressPort))
		b.WriteString("faas_meterd_schedd_tls_cert_path: /etc/faas/tls/meterd/schedd-client.crt\n")
		b.WriteString("faas_meterd_schedd_tls_key_path: /etc/faas/tls/meterd/schedd-client.key\n")
		b.WriteString("faas_meterd_schedd_tls_ca_path: /etc/faas/tls/ca/ca.crt\n")
		// ADR-20261027090013: agentd dials the same schedd, with its own
		// agentd.faas leaf (agentd_service issues it for a tcp:// target).
		fmt.Fprintf(&b, "faas_agentd_schedd_target: %q\n", scheddTarget)
		fmt.Fprintf(&b, "faas_schedd_gateway_synth_target: %q\n", gatewaySynthTarget)
		// gatewayd-internal deliberately binds its control/metrics
		// listener to loopback. Do not generate an unreachable remote
		// scrape URL; the explicit empty override disables schedd's
		// optional scale-up signal until a dedicated metrics relay is
		// provisioned.
		b.WriteString("faas_schedd_gateway_metrics_url: \"\"\n")
	}
	if host.Role == roleControlPlane && postgresListenAddress != "" {
		fmt.Fprintf(&b, "faas_postgres_listen_addresses: %q\n", postgresListenAddress)
		if len(postgresAllowedCIDRs) == 0 {
			b.WriteString("faas_postgres_allowed_cidrs: []\n")
		} else {
			fmt.Fprintf(&b, "faas_postgres_allowed_cidrs: [%s]\n", quotedYAMLList(postgresAllowedCIDRs))
		}
		if len(computeAllowedCIDRs) == 0 {
			b.WriteString("faas_compute_allowed_cidrs: []\n")
		} else {
			fmt.Fprintf(&b, "faas_compute_allowed_cidrs: [%s]\n", quotedYAMLList(computeAllowedCIDRs))
		}
	}
	if host.Role == roleComputeOnly {
		if len(controlPlaneAllowedCIDRs) == 0 {
			b.WriteString("faas_control_plane_allowed_cidrs: []\n")
		} else {
			fmt.Fprintf(&b, "faas_control_plane_allowed_cidrs: [%s]\n", quotedYAMLList(controlPlaneAllowedCIDRs))
		}
	}
	return b.String()
}

// renderManifestNetworkPolicyVars carries the bare-metal network boundary
// (ADR-20261109100000) to the nftables role: the private card private-service
// traffic must arrive on, and whether sshd answers only the private network
// and the operator's sources.
func renderManifestNetworkPolicyVars(overlay manifest.Overlay, ssh *manifest.SSH) string {
	var b strings.Builder
	fmt.Fprintf(&b, "faas_private_iface: %q\n", overlay.Interface)
	if ssh == nil {
		b.WriteString("faas_ssh_restricted: false\n")
		return b.String()
	}
	b.WriteString("faas_ssh_restricted: true\n")
	fmt.Fprintf(&b, "faas_ssh_private_cidrs: [%q]\n", overlay.CIDR)
	if len(ssh.AllowedCIDRs) == 0 {
		b.WriteString("faas_ssh_allowed_cidrs: []\n")
	} else {
		fmt.Fprintf(&b, "faas_ssh_allowed_cidrs: [%s]\n", quotedYAMLList(ssh.AllowedCIDRs))
	}
	return b.String()
}

func renderManifestPrivateResolverVars(internalHosts []manifestInternalHost, privateDNSMode, privateDNSZone string) string {
	var b strings.Builder
	b.WriteString("# Generated from the split-box manifest; do not hand-edit.\n")
	if privateDNSMode != "" {
		fmt.Fprintf(&b, "faas_private_dns_mode: %q\n", privateDNSMode)
		fmt.Fprintf(&b, "faas_private_dns_zone: %q\n", privateDNSZone)
	}
	b.WriteString("faas_private_hosts:\n")
	for _, internalHost := range internalHosts {
		b.WriteString("  - ")
		if internalHost.Address != "" {
			fmt.Fprintf(&b, "address: %q\n", internalHost.Address)
		} else {
			fmt.Fprintf(&b, "inventory_host: %q\n", internalHost.InventoryHost)
		}
		fmt.Fprintf(&b, "    names: [%s]\n", quotedYAMLList(internalHost.Names))
	}
	return b.String()
}

func quotedYAMLList(values []string) string {
	quoted := make([]string, len(values))
	for i, value := range values {
		quoted[i] = fmt.Sprintf("%q", value)
	}
	return strings.Join(quoted, ", ")
}

// renderPublicListenAddr is the PR-9 emit for
// faas_public_listen_addr. Multi-host safety cluster (audit F8-B):
// the PR-8 boot-time check (gatewayd-public/main.go:625
// requirePublicBindInMultiHost) refuses to start the public
// listener on a loopback default when FAAS_NODE_NAME is set. The
// manifest renderer must emit an explicit host:port from the host
// row so the ansible role passes FAAS_PUBLIC_LISTEN_ADDR and the
// check does not fire.
//
// Single-box posture (the host's Address is loopback) is preserved
// — operators who intentionally want loopback bind keep it. Multi-
// box hosts with a public IP get that IP; multi-box hosts with
// just a private overlay address get 0.0.0.0 + the same port (the
// LB reaches the box via the public path the operator wires
// upstream).
func renderPublicListenAddr(host manifest.Host) string {
	address, port, err := manifest.ParseHostPort(host.Address)
	if err != nil || address == "" {
		return "0.0.0.0:443"
	}
	_ = port
	// Public listen addr: the public-facing host:port. Without a
	// separate PublicIP field, default to the host's address; the
	// loopback case is preserved (single-box posture).
	return net.JoinHostPort(address, "443")
}

// renderPublicControlAddr is the companion emit for
// faas_public_control_addr. Mirrors renderPublicListenAddr shape
// but pins to the canonical :9092 control listener port.
// renderCustomDomainEdgeVars emits ADR-520's switches for a control-plane
// host: the public_edge Caddy block, the nftables 80/443 opening, apid's
// customer DNS instructions and gatewayd-public's ask endpoint all key off
// these variables.
// renderDomainLayoutVars renders the apps domain the roles' apps-domain
// drop-ins and public edge read, and the ADR-20261026100000 layout the
// domain-layout drop-in reads. Nothing is rendered for an unset layout field,
// so a manifest that sets only apps_domain keeps the shared layout.
func renderDomainLayoutVars(d manifest.DNS) string {
	var b strings.Builder
	if d.AppsDomain != "" {
		fmt.Fprintf(&b, "gatewayd_apps_domain: %q\n", d.AppsDomain)
	}
	if d.PlatformDomain != "" {
		fmt.Fprintf(&b, "faas_platform_domain: %q\n", d.PlatformDomain)
	}
	if d.DeployDomain != "" {
		fmt.Fprintf(&b, "faas_deploy_domain: %q\n", d.DeployDomain)
	}
	if len(d.AppsDomainAliases) > 0 {
		fmt.Fprintf(&b, "faas_apps_domain_aliases: [%s]\n", quotedYAMLList(d.AppsDomainAliases))
	}
	if d.AppsDomainAliasMode != "" {
		fmt.Fprintf(&b, "faas_apps_domain_alias_mode: %q\n", d.AppsDomainAliasMode)
	}
	return b.String()
}

func renderCustomDomainEdgeVars(c manifest.CustomDomainsEdge) string {
	if !c.Enabled() {
		return ""
	}
	var b strings.Builder
	b.WriteString("faas_custom_domain_tls: true\n")
	fmt.Fprintf(&b, "faas_custom_domain_target: %q\n", c.Target)
	fmt.Fprintf(&b, "faas_custom_domain_addresses: [%s]\n", quotedYAMLList(c.Addresses))
	fmt.Fprintf(&b, "faas_custom_domain_acme_email: %q\n", c.ACMEEmail)
	return b.String()
}

// computeEdgePrivatePort is the control plane's private gatewayd-public port
// that compute-node app edges forward credential-bound routes to (ADR-1343).
const computeEdgePrivatePort = "8090"

// renderComputeEdgeVars turns on the compute-node app edge (ADR-1343). The
// control plane listens privately for the edges' forwarded routes; each
// compute node gets that listener as its target, and admits its peers' edges
// to gatewayd-internal for the compute-pool fallback. Nothing is rendered
// while the manifest leaves the edge off, so the roles' defaults remove it.
// renderWorkloadIdentityVars hands every control-plane and compute host the
// directory `gregalectl workload-identity init` wrote: control_plane_service
// installs its JWKS, vmmd_service its signing key (ADR-1141 amendment
// 2026-10-24). An empty source leaves issuance off.
func renderWorkloadIdentityVars(w manifest.WorkloadIdentity) string {
	if w.SourceDir == "" {
		return ""
	}
	return fmt.Sprintf("faas_workload_identity_source_dir: %q\n", w.SourceDir)
}

// renderPeerEntryVars hands a compute edge with an IPv4 entry address the
// other compute edges' IPv4 entry addresses (ADR-20261123100000). Its
// guests' 443 calls to them are DNATed to its own entry address, so an app
// calling another app's public URL stays on the node: every edge serves
// every app, the edge sees the guest's own bridge address, and the call does
// not cross the provider network between the servers' primary addresses.
// Dynamically enrolled nodes have no entry address, so public DNS never
// names them and the manifest's hosts are the whole list.
func renderPeerEntryVars(edge manifest.PublicEdge, hosts []manifest.Host, host manifest.Host) string {
	if !edge.ComputeNodes || !edge.NoFront() || host.Role != roleComputeOnly {
		return ""
	}
	own, err := netip.ParseAddr(host.EntryAddress())
	if err != nil || !own.Is4() {
		return ""
	}
	var peers []string
	for _, h := range hosts {
		if h.Role != roleComputeOnly || h.Name == host.Name {
			continue
		}
		addr, err := netip.ParseAddr(h.EntryAddress())
		if err != nil || !addr.Is4() || addr == own || slices.Contains(peers, addr.String()) {
			continue
		}
		peers = append(peers, addr.String())
	}
	if len(peers) == 0 {
		return ""
	}
	return fmt.Sprintf("faas_peer_entry_addrs: [%s]\n", quotedYAMLList(peers))
}

func renderComputeEdgeVars(edge manifest.PublicEdge, host manifest.Host, controlPlaneAddress string, computeCIDRs []string) string {
	role := host.Role
	if !edge.ComputeNodes || controlPlaneAddress == "" {
		return ""
	}
	listen := net.JoinHostPort(controlPlaneAddress, computeEdgePrivatePort)
	var b strings.Builder
	b.WriteString("faas_edge_on_compute_nodes: true\n")
	// ADR-20261102081618 step 6: entry direct runs no tunnel connector. The
	// compute roles remove it and the control plane's Prometheus stops
	// scraping it, so the verify gate and the edge alerts stop expecting it.
	if !edge.Tunnel() {
		b.WriteString("faas_edge_tunnel: false\n")
	}
	switch role {
	case roleControlPlane:
		fmt.Fprintf(&b, "faas_edge_private_listen_addr: %q\n", listen)
	case roleComputeOnly:
		fmt.Fprintf(&b, "faas_edge_control_plane_target: %q\n", "http://"+listen)
		if len(computeCIDRs) > 0 {
			fmt.Fprintf(&b, "faas_edge_peer_cidrs: [%s]\n", quotedYAMLList(computeCIDRs))
		}
		// ADR-20261031105055: route each host to the node that last served it.
		if edge.PlacementRouting {
			b.WriteString("faas_edge_placement_routing: true\n")
		}
		// ADR-20261102081618 §5: spread an app over its nodes, and serve from
		// this node's instances first.
		if edge.PlacementNodeSet {
			b.WriteString("faas_edge_placement_node_set: true\n")
		}
		if edge.LocalFirst {
			b.WriteString("faas_gateway_edge_local_first: true\n")
		}
		// ADR-20261102081618: Cloudflare also connects to the edge directly on
		// 443, so the node's firewall admits 80/443 from Cloudflare only.
		if edge.DirectEntry() {
			fmt.Fprintf(&b, "faas_edge_entry: %q\n", edge.Entry)
			b.WriteString("faas_cloudflare_origin_only: true\n")
		}
		// ADR-20261103163954 §6: with nothing in front, clients reach the
		// edge on the entry address, which takes 443 from everyone and
		// nothing else, and the edge applies the client limits itself. The
		// entry-address rules take precedence over the Cloudflare-only ones
		// above, which stay as the fail-closed fallback.
		if edge.NoFront() {
			fmt.Fprintf(&b, "faas_edge_public_front: %q\n", edge.Front)
			b.WriteString("faas_edge_client_limits: true\n")
			fmt.Fprintf(&b, "faas_public_entry_addrs: [%s]\n", quotedYAMLList([]string{host.EntryAddress()}))
			// ADR-20261110123517: the node-wide overload level.
			if edge.Overload != "" && edge.Overload != manifest.PublicEdgeOverloadOff {
				fmt.Fprintf(&b, "faas_edge_overload: %q\n", edge.Overload)
			}
		}
		// ADR-20261103163954 §3: the edge serves the certificate edgednsd
		// stored from the serve CA, its key opened with the edge-tls
		// identity.
		if cert := edgeCertificate(edge); edge.DirectEntry() && cert != nil && cert.Serve != "" {
			b.WriteString("faas_edge_public_tls_cert_source: \"database\"\n")
			fmt.Fprintf(&b, "faas_edge_public_tls_cert_ca: %q\n", cert.Serve)
		}
	}
	return b.String()
}

// renderHotPathVars hands each compute node the request- and wake-path
// switches its roles turn into drop-ins (manifest.HotPath), and the schedd
// early-freeze seconds (daemons.schedd.frozen_tier_early_freeze_after_s),
// which compute schedds read only from that drop-in. The control plane runs
// none of the daemons they touch on the request path.
func renderHotPathVars(h manifest.HotPath, schedd *manifest.DaemonConfig, host manifest.Host) string {
	if host.Role != roleComputeOnly {
		return ""
	}
	var b strings.Builder
	for _, v := range []struct {
		on   bool
		vars []string
	}{
		{h.LocalRequestIDJournal, []string{"faas_request_id_journal_local"}},
		{h.RequestTelemetryMinuteCollapse, []string{"faas_request_telemetry_minute_collapse"}},
		{h.LocalVMMDDataSocket, []string{"faas_vmmd_local_data_socket", "faas_gateway_local_vmmd_socket"}},
		{h.EdgeKeepAlivePerNode, []string{"faas_internal_keepalive_per_node"}},
		{h.EdgeBinaryHop, []string{"faas_edge_internal_hop_binary"}},
		{h.FrozenTier, []string{"faas_schedd_frozen_tier"}},
		{h.FrozenFastPath, []string{"faas_schedd_frozen_fast_path"}},
		{h.OwnerCache, []string{"faas_schedd_owner_cache"}},
	} {
		if !v.on {
			continue
		}
		for _, name := range v.vars {
			b.WriteString(name + ": true\n")
		}
	}
	if h.InvocationDispatchConcurrency > 0 {
		fmt.Fprintf(&b, "faas_schedd_invocation_dispatch_concurrency: %d\n", h.InvocationDispatchConcurrency)
	}
	if schedd != nil && schedd.FrozenTierEarlyFreezeAfterS != nil {
		fmt.Fprintf(&b, "faas_schedd_frozen_tier_early_freeze_after_s: %d\n", *schedd.FrozenTierEarlyFreezeAfterS)
	}
	return b.String()
}

// managedHostSlugs returns the labels of the names one label under
// appsDomain, sorted and without duplicates; wildcards are skipped.
func managedHostSlugs(names []string, appsDomain string) []string {
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(appsDomain), "."))
	if domain == "" {
		return nil
	}
	var slugs []string
	for _, name := range names {
		label, ok := strings.CutSuffix(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), ".")), "."+domain)
		if ok && label != "" && label != "*" && !strings.Contains(label, ".") && !slices.Contains(slugs, label) {
			slugs = append(slugs, label)
		}
	}
	slices.Sort(slugs)
	return slugs
}

// renderEdgeDNSVars turns on edgednsd on the control plane
// (ADR-20261102081618 §3) with the managed names and each compute host's
// public address under the name it registers with. Under front: none the
// names are DNS-only, apart from the proxied ones, and point at the entry
// addresses (ADR-20261103163954 §1).
func renderEdgeDNSVars(edge manifest.PublicEdge, hosts []manifest.Host, appsDomain string) string {
	if edge.DNS == nil || !edge.DirectEntry() {
		return ""
	}
	proxied := map[string]bool{}
	for _, name := range edge.DNS.Proxied {
		proxied[name] = true
	}
	names := make([]string, 0, len(edge.DNS.Names)+len(edge.DNS.Proxied))
	for _, name := range edge.DNS.Names {
		entry := edge.DNS.ZoneID + ":" + name
		if edge.NoFront() && !proxied[name] {
			entry += ":dns-only"
		}
		names = append(names, entry)
	}
	for _, name := range edge.DNS.Proxied {
		if !slices.Contains(edge.DNS.Names, name) {
			names = append(names, edge.DNS.ZoneID+":"+name)
		}
	}
	var addresses, private []string
	for _, h := range hosts {
		addr := h.PublicIPv4
		if edge.NoFront() {
			addr = h.EntryAddress()
		}
		if h.Role == roleComputeOnly && addr != "" {
			addresses = append(addresses, canonicalComputeNodeName(h.Name, roleTemplating.Role(h.Role))+"="+addr)
		}
		// ADR-20261107180000: edgednsd probes each edge at the manifest's
		// private address, not the registry's target_url.
		if host, _, _ := manifest.ParseHostPort(h.Address); h.Role == roleComputeOnly && host != "" {
			private = append(private, canonicalComputeNodeName(h.Name, roleTemplating.Role(h.Role))+"="+host)
		}
	}
	var b strings.Builder
	b.WriteString("faas_edgednsd_managed: true\n")
	fmt.Fprintf(&b, "faas_edgednsd_names: [%s]\n", quotedYAMLList(names))
	fmt.Fprintf(&b, "faas_edgednsd_node_addresses: [%s]\n", quotedYAMLList(addresses))
	fmt.Fprintf(&b, "faas_edgednsd_node_private_addresses: [%s]\n", quotedYAMLList(private))
	fmt.Fprintf(&b, "faas_edgednsd_dry_run: %t\n", !edge.DNS.Live)
	// ADR-20261107180000: a managed host one label under the apps domain is
	// the platform's; apid refuses that label as a new app's name.
	if slugs := managedHostSlugs(append(slices.Clone(edge.DNS.Names), edge.DNS.Proxied...), appsDomain); len(slugs) > 0 {
		fmt.Fprintf(&b, "faas_reserved_app_slugs: [%s]\n", quotedYAMLList(slugs))
	}
	// ADR-20261103163954 §3: edgednsd orders the apps domains' certificate
	// with the DNS-01 challenge in the managed zone.
	if cert := edge.DNS.Certificate; cert != nil {
		fmt.Fprintf(&b, "faas_edgednsd_certificate_names: [%s]\n", quotedYAMLList(cert.Names))
		fmt.Fprintf(&b, "faas_edgednsd_certificate_zone_id: %q\n", edge.DNS.ZoneID)
		fmt.Fprintf(&b, "faas_edgednsd_acme_ca: %q\n", cert.CAOrDefault())
		// The Certificate Transparency watch pages on certificates under
		// the domain that edgednsd did not issue.
		if ct := cert.Transparency; ct != nil {
			fmt.Fprintf(&b, "faas_edgednsd_ct_domain: %q\n", strings.ToLower(strings.TrimSpace(ct.Domain)))
			fmt.Fprintf(&b, "faas_edgednsd_ct_allow_names: [%s]\n", quotedYAMLList(ct.AllowNames))
		}
	}
	return b.String()
}

// edgeCertificate is the manifest's apps-domain certificate, nil without one.
func edgeCertificate(edge manifest.PublicEdge) *manifest.PublicEdgeCertificate {
	if edge.DNS == nil {
		return nil
	}
	return edge.DNS.Certificate
}

func renderPublicControlAddr(host manifest.Host) string {
	address, _, err := manifest.ParseHostPort(host.Address)
	if err != nil || address == "" {
		return "0.0.0.0:9092"
	}
	return net.JoinHostPort(address, "9092")
}

func writeGeneratedAnsibleFile(path string, body []byte, force bool) error {
	if existing, err := os.ReadFile(path); err == nil {
		if bytes.Equal(existing, body) {
			return nil
		}
		if !force {
			return fmt.Errorf("refusing to overwrite differing generated file %s; use --force", path)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", filepath.Dir(path), err)
	}
	return os.WriteFile(path, body, 0o644)
}

// tenantEgressIface is the WireGuard interface compute nodes route tenant
// egress through when the manifest declares a tenant gateway (ADR-372).
const tenantEgressIface = "wg-tenant"

// renderTenantEgressGatewayVars is the compute host's ADR-372 tunnel
// contract: the gateway endpoint and key, the tunnel network and this
// node's tunnel address, derived from its name so dynamically joined nodes
// get a stable address too.
func renderTenantEgressGatewayVars(g *manifest.TenantEgressGateway, nodeName string) (string, error) {
	addr, err := manifest.TenantTunnelAddress(g.TunnelCIDR, nodeName)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "faas_tenant_egress_iface: %q\n", tenantEgressIface)
	fmt.Fprintf(&b, "faas_tenant_egress_gateway_endpoint: %q\n", g.Endpoint)
	fmt.Fprintf(&b, "faas_tenant_egress_gateway_public_key: %q\n", g.PublicKey)
	fmt.Fprintf(&b, "faas_tenant_egress_tunnel_cidr: %q\n", g.TunnelCIDR)
	fmt.Fprintf(&b, "faas_tenant_egress_tunnel_address: %q\n", addr.String())
	return b.String(), nil
}

// agentEgressIface is the WireGuard interface agent VMs' egress leaves
// through when the manifest declares an agent gateway (ADR-20261117185346).
const agentEgressIface = "wg-agent"

// agentEgressGatewayHost is the inventory name of the agent gateway. It may
// share an address with the tenant gateway's inventory host.
const agentEgressGatewayHost = "agent-egress-gateway"

// renderAgentEgressGatewayVars is the compute host's side of the agent
// tunnel: the gateway endpoint and key, and this node's slice of the tunnel
// with its own address, both derived from its name (ADR-20261117185346 §2).
func renderAgentEgressGatewayVars(g *manifest.AgentEgressGateway, nodeName string) (string, error) {
	slice, addr, err := manifest.AgentNodeSlice(g.TunnelCIDR, g.Prefix(), nodeName)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "faas_agent_egress_iface: %q\n", agentEgressIface)
	fmt.Fprintf(&b, "faas_agent_egress_gateway_endpoint: %q\n", g.ClientEndpoint())
	fmt.Fprintf(&b, "faas_agent_egress_gateway_public_key: %q\n", g.PublicKey)
	fmt.Fprintf(&b, "faas_agent_egress_tunnel_cidr: %q\n", g.TunnelCIDR)
	fmt.Fprintf(&b, "faas_agent_egress_node_slice: %q\n", slice.String())
	fmt.Fprintf(&b, "faas_agent_egress_node_address: %q\n", addr.String()+"/32")
	gw, err := manifest.AgentGatewayAddress(g.TunnelCIDR)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&b, "faas_agent_egress_gateway_address: %q\n", gw.Addr().String())
	proxyURL := ""
	if g.Proxy {
		if proxyURL, err = manifest.AgentProxyURL(g.TunnelCIDR); err != nil {
			return "", err
		}
	}
	fmt.Fprintf(&b, "faas_agent_egress_proxy_url: %q\n", proxyURL)
	if g.Sessions {
		// ADR-20261117185346 §3: vmmd sends sessions through the gateway.
		b.WriteString("faas_agent_egress_gateway: true\n")
	}
	return b.String(), nil
}

// renderAgentNodeGatewayVars is a node-placed gateway's side, rendered on its
// compute host beside the client's (ADR-20261117185346 amendment
// 2026-12-06): the namespace's links, the gateway's tunnel address and the
// proxy. The gateway key is minted on the node, so the client's
// faas_agent_egress_gateway_public_key stays empty here and the
// agent_egress_node_gateway role sets it.
func renderAgentNodeGatewayVars(g *manifest.AgentEgressGateway) (string, error) {
	addr, err := manifest.AgentGatewayAddress(g.TunnelCIDR)
	if err != nil {
		return "", err
	}
	ulHost, ulGateway, upHost, upGateway := manifest.AgentNodeGatewayLinks()
	var b strings.Builder
	b.WriteString("faas_agent_egress_node_gateway: true\n")
	fmt.Fprintf(&b, "faas_agent_egress_node_underlay_host: %q\n", ulHost.String()+"/30")
	fmt.Fprintf(&b, "faas_agent_egress_node_underlay_gateway: %q\n", ulGateway.String()+"/30")
	fmt.Fprintf(&b, "faas_agent_egress_node_uplink_host: %q\n", upHost.String()+"/30")
	fmt.Fprintf(&b, "faas_agent_egress_node_uplink_gateway: %q\n", upGateway.String()+"/30")
	fmt.Fprintf(&b, "faas_agent_egress_node_uplink_network: %q\n", netip.PrefixFrom(upHost, 30).Masked().String())
	fmt.Fprintf(&b, "faas_agent_egress_node_gateway_tunnel_address: %q\n", addr.String())
	fmt.Fprintf(&b, "faas_agent_egress_listen_port: %d\n", manifest.AgentNodeGatewayListenPort)
	fmt.Fprintf(&b, "faas_agent_egress_node_prefix: %d\n", g.Prefix())
	fmt.Fprintf(&b, "faas_agentproxyd_enabled: %t\n", g.Proxy)
	fmt.Fprintf(&b, "faas_agentproxyd_registration_port: %d\n", manifest.AgentProxyRegistrationPort)
	return b.String(), nil
}

// renderAgentGatewayIPv6Vars is a node-placed gateway's IPv6 side, both
// ends (ADR-20261213134629 amendment 2026-12-18, G2): every IPv4 tunnel and
// uplink address mapped into its /96. The manifest accepts ipv6 only with a
// node-placed gateway and the fleet's tenant IPv6, so this host also has
// faas_tenant_ipv6.
func renderAgentGatewayIPv6Vars(g *manifest.AgentEgressGateway, nodeName string) (string, error) {
	slice, node, err := manifest.AgentNodeSlice(g.TunnelCIDR, g.Prefix(), nodeName)
	if err != nil {
		return "", err
	}
	gw, err := manifest.AgentGatewayAddress(g.TunnelCIDR)
	if err != nil {
		return "", err
	}
	_, _, upHost, upGateway := manifest.AgentNodeGatewayLinks()
	tunnel6, up6 := manifest.AgentTunnelIPv6Prefix, manifest.AgentUplinkIPv6Prefix
	gw6 := manifest.MapIPv4(tunnel6, gw.Addr())
	var b strings.Builder
	b.WriteString("faas_agent_egress_ipv6: true\n")
	fmt.Fprintf(&b, "faas_agent_egress_tunnel_cidr6: %q\n", manifest.MapIPv4Prefix(tunnel6, gw.Masked()).String())
	fmt.Fprintf(&b, "faas_agent_egress_node_slice6: %q\n", manifest.MapIPv4Prefix(tunnel6, slice).String())
	fmt.Fprintf(&b, "faas_agent_egress_node_address6: %q\n", manifest.MapIPv4(tunnel6, node).String()+"/128")
	fmt.Fprintf(&b, "faas_agent_egress_gateway_address6: %q\n", gw6.String())
	fmt.Fprintf(&b, "faas_agent_egress_node_gateway_tunnel_address6: %q\n", gw6.String()+"/128")
	fmt.Fprintf(&b, "faas_agent_egress_node_uplink_host6: %q\n", manifest.MapIPv4(up6, upHost).String()+"/126")
	fmt.Fprintf(&b, "faas_agent_egress_node_uplink_gateway6: %q\n", manifest.MapIPv4(up6, upGateway).String()+"/126")
	fmt.Fprintf(&b, "faas_agent_egress_node_uplink_network6: %q\n", manifest.MapIPv4Prefix(up6, netip.PrefixFrom(upHost, 30)).String())
	return b.String(), nil
}

// renderAgentProxydNodeScrapeVars turns on the control plane's scrape of
// node-placed agentproxyd (ADR-20261117185346 amendment N6). Discovery lists
// every active compute node; the regex keeps only the manifest's hosts that
// run a gateway, the ones PlacedOn accepts: every compute-only host with
// per_node, the named one with node. A registry node outside the manifest is
// never scraped, so it cannot page. Registry names may carry the .faas
// suffix or not.
func renderAgentProxydNodeScrapeVars(g *manifest.AgentEgressGateway, hosts []manifest.Host) string {
	if !g.NodePlaced() || !g.Proxy {
		return ""
	}
	var names []string
	for _, host := range hosts {
		if host.Role == roleComputeOnly && g.PlacedOn(host.Name, canonicalComputeNodeName(host.Name, roleTemplating.Role(host.Role))) {
			names = append(names, regexp.QuoteMeta(strings.TrimSuffix(host.Name, ".faas")))
		}
	}
	if len(names) == 0 {
		return ""
	}
	nodes := "(" + strings.Join(names, "|") + `)(\.faas)?`
	return fmt.Sprintf("faas_agentproxyd_node_scrape: true\nfaas_agentproxyd_node_scrape_nodes: %q\n", nodes)
}

// renderAgentEgressGatewayHostVars is the gateway host's side of the agent
// tunnel; compute peers register their slices at converge time.
func renderAgentEgressGatewayHostVars(g *manifest.AgentEgressGateway) (string, error) {
	addr, err := manifest.AgentGatewayAddress(g.TunnelCIDR)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Generated from the split-box manifest; do not hand-edit.\n")
	fmt.Fprintf(&b, "ansible_host: %q\n", g.AnsibleHost())
	fmt.Fprintf(&b, "faas_agent_egress_iface: %q\n", agentEgressIface)
	fmt.Fprintf(&b, "faas_agent_egress_gateway_public_key: %q\n", g.PublicKey)
	fmt.Fprintf(&b, "faas_agent_egress_tunnel_cidr: %q\n", g.TunnelCIDR)
	fmt.Fprintf(&b, "faas_agent_egress_gateway_address: %q\n", addr.String())
	fmt.Fprintf(&b, "faas_agent_egress_listen_port: %d\n", g.ListenPort())
	fmt.Fprintf(&b, "faas_agent_egress_node_prefix: %d\n", g.Prefix())
	fmt.Fprintf(&b, "faas_agentproxyd_enabled: %t\n", g.Proxy)
	fmt.Fprintf(&b, "faas_agentproxyd_registration_port: %d\n", manifest.AgentProxyRegistrationPort)
	b.WriteString("faas_agent_egress_addresses:\n")
	for _, a := range g.Addresses {
		fmt.Fprintf(&b, "  - %q\n", a)
	}
	return b.String(), nil
}

// tenantEgressGatewayHost is the inventory name of the ADR-372 gateway.
const tenantEgressGatewayHost = "tenant-egress-gateway"

// renderTenantEgressGatewayHostVars is the gateway host's side of the
// tunnel contract; compute peers register themselves at converge time.
// renderPostgresStandbyHostVars writes the warm standby's host vars (ADR-1344
// §8). Its private address is the replication source the primary admits, so
// the discovery play publishes it rather than the default route's address.
func renderPostgresStandbyHostVars(s *manifest.PostgresStandby) string {
	var b strings.Builder
	b.WriteString("# Generated from the split-box manifest; do not hand-edit.\n")
	fmt.Fprintf(&b, "ansible_host: %q\n", s.AnsibleHost())
	fmt.Fprintf(&b, "faas_private_address: %q\n", s.Address)
	b.WriteString("faas_postgres_standby_mode: true\n")
	return b.String()
}

func renderTenantEgressGatewayHostVars(g *manifest.TenantEgressGateway) (string, error) {
	addr, err := manifest.TenantGatewayAddress(g.TunnelCIDR)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Generated from the split-box manifest; do not hand-edit.\n")
	fmt.Fprintf(&b, "ansible_host: %q\n", g.AnsibleHost())
	fmt.Fprintf(&b, "faas_tenant_egress_iface: %q\n", tenantEgressIface)
	fmt.Fprintf(&b, "faas_tenant_egress_gateway_public_key: %q\n", g.PublicKey)
	fmt.Fprintf(&b, "faas_tenant_egress_tunnel_cidr: %q\n", g.TunnelCIDR)
	fmt.Fprintf(&b, "faas_tenant_egress_gateway_address: %q\n", addr.String())
	fmt.Fprintf(&b, "faas_tenant_egress_listen_port: %d\n", g.ListenPort())
	return b.String(), nil
}

// tenantIPv6Prefix is the per-VM host-side IPv6 prefix the host masquerades
// (ADR-20261213134629 §3); it equals netns.TenantIPv6Prefix, and both
// packages' tests pin the literal.
const tenantIPv6Prefix = "fd64:fa00::/96"
