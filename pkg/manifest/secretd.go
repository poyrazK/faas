// adr: 20261110210000
package manifest

// Secretd turns on secretd, the control plane's opener of customer runtime
// secrets (ADR-20261110210000 §3), on the control-plane host. It listens on
// the control plane's fleet address at SecretdPort, and apid then verifies
// staged managed PostgreSQL credentials through it, which a database
// rollback (`gregale rollback --restore-databases`) and a cutover need once
// runtime credentials are sealed to the runtime domain
// (docs/runbooks/secretd.md). Each compute node gets secretd's address
// (faas_secretd_target): vmmd_service issues the node's secretd client leaf
// and imaged opens verification secrets (an MCP listing's probe secret)
// through it. schedd's peer grants follow PeerGrants. Compute nodes keep
// opening apps' runtime secrets themselves until each is switched over on
// its own.
//
// secretd also needs the runtime seal domain's identity on the control
// plane: set the GitHub environment variable
// SEAL_DOMAIN_RUNTIME_ON_CONTROL_PLANE=true before the release that turns
// this on; without it the secretd_service role stops the converge, naming
// the missing /etc/faas/secrets/domains/runtime.age. Omitted, secretd stays
// off. Hand-set role variables are not kept across a rollout, so this block
// is how it stays on.
type Secretd struct {
	Enabled bool `yaml:"enabled,omitempty"`
	// PeerGrants makes each compute node's schedd grant peers an app's
	// secrets through secretd before placing an instance there (slice
	// 3c-2, step 1 of the runbook's compute switch-over). Off, compute
	// nodes still get secretd's address for imaged's verification secrets.
	PeerGrants bool `yaml:"peer_grants,omitempty"`
}

// SecretdPort is secretd's mutual-TLS listener port on the control plane;
// the nftables role opens it to the compute hosts.
const SecretdPort = 8098

// RoleControlPlane is the fleet role of the control-plane host.
const RoleControlPlane = "control-plane"

func (m *Manifest) validateSecretd() []Error {
	if m.Secretd == nil {
		return nil
	}
	if !m.Secretd.Enabled {
		if m.Secretd.PeerGrants {
			return []Error{{"secretd.peer_grants", "requires secretd.enabled: peer grants go through the control plane's secretd"}}
		}
		return nil
	}
	for _, host := range m.Fleet.Hosts {
		if host.Role == RoleControlPlane {
			return nil
		}
	}
	return []Error{{"secretd.enabled", "requires a control-plane host: secretd runs on the control plane"}}
}
