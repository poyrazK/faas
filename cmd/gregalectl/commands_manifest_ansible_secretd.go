// adr: 20261110210000
package main

import (
	"fmt"
	"net"
	"strconv"

	"github.com/onebox-faas/faas/pkg/manifest"
)

// renderSecretdVars turns on secretd when the manifest's secretd block is
// enabled. On the control plane secretd listens on the host's fleet address,
// which private_dns resolves to its private card, so the role's refusal of a
// wildcard listener holds; the same variable gives apid its staged
// PostgreSQL credential verifier (51-faas-postgres-verifier).
//
// Each compute node gets faas_secretd_target, the same address: vmmd_service
// issues the node's secretd client leaf with it, and imaged opens
// verification secrets (an MCP listing's probe secret, ADR-20261127191645)
// through secretd. schedd's peer grants follow secretd.peer_grants
// (faas_schedd_secretd_grants, off by default and rendered only when on);
// opening apps' runtime secrets, registry pulls and the other secretd paths
// keep their own per-node switches.
func renderSecretdVars(s *manifest.Secretd, hosts []manifest.Host, host manifest.Host) (string, error) {
	if s == nil || !s.Enabled {
		return "", nil
	}
	switch host.Role {
	case manifest.RoleControlPlane:
		listen, err := secretdAddress(host)
		if err != nil {
			return "", err
		}
		return "# ADR-20261110210000 §3: secretd on the control plane, from the manifest.\n" +
			fmt.Sprintf("faas_secretd_listen: %q\n", listen), nil
	case roleComputeOnly:
		for _, cp := range hosts {
			if cp.Role != manifest.RoleControlPlane {
				continue
			}
			target, err := secretdAddress(cp)
			if err != nil {
				return "", err
			}
			vars := "# ADR-20261110210000 §3: this node's secretd client leaf, for imaged's verification secrets.\n" +
				fmt.Sprintf("faas_secretd_target: %q\n", target)
			if s.PeerGrants {
				vars += "faas_schedd_secretd_grants: true\n"
			}
			return vars, nil
		}
		return "", fmt.Errorf("secretd needs a control-plane host for compute host %s", host.Name)
	}
	return "", nil
}

// secretdAddress is secretd's listener on host: its fleet address with
// secretd's port.
func secretdAddress(host manifest.Host) (string, error) {
	address, _, err := manifest.ParseHostPort(host.Address)
	if err != nil {
		return "", fmt.Errorf("host %s secretd address: %w", host.Name, err)
	}
	return "tcp://" + net.JoinHostPort(address, strconv.Itoa(manifest.SecretdPort)), nil
}
