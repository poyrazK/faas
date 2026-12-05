// adr: 20261110210000
package main

import (
	"fmt"
	"net"
	"strconv"

	"github.com/onebox-faas/faas/pkg/manifest"
)

// renderSecretdVars turns on secretd_service on the control plane when the
// manifest's secretd block is enabled. secretd listens on the control
// plane's fleet address, which private_dns resolves to its private card, so
// the role's refusal of a wildcard listener holds. The same variable gives
// apid its staged PostgreSQL credential verifier (51-faas-postgres-verifier).
func renderSecretdVars(s *manifest.Secretd, host manifest.Host) (string, error) {
	if s == nil || !s.Enabled || host.Role != manifest.RoleControlPlane {
		return "", nil
	}
	address, _, err := manifest.ParseHostPort(host.Address)
	if err != nil {
		return "", fmt.Errorf("host %s secretd address: %w", host.Name, err)
	}
	listen := "tcp://" + net.JoinHostPort(address, strconv.Itoa(manifest.SecretdPort))
	return "# ADR-20261110210000 §3: secretd on the control plane, from the manifest.\n" +
		fmt.Sprintf("faas_secretd_listen: %q\n", listen), nil
}
