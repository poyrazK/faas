package domaindns

import (
	"context"
	"fmt"
	"net"
	"strings"

	"github.com/miekg/dns"
	"github.com/onebox-faas/faas/pkg/api"
)

// LookupCNAME returns the target of host's own CNAME record, lowercased and
// without the trailing dot, or "" when it has none. net.Resolver.LookupCNAME
// cannot answer this: it follows the whole chain and fails when the last name
// has no address, as an ACME challenge delegation never has.
func LookupCNAME(ctx context.Context, host string) (string, error) {
	config, err := dns.ClientConfigFromFile("/etc/resolv.conf")
	if err != nil {
		return "", fmt.Errorf("CNAME resolver configuration: %w", err)
	}
	servers := make([]string, len(config.Servers))
	for i, server := range config.Servers {
		servers[i] = net.JoinHostPort(server, config.Port)
	}
	return LookupCNAMEAt(ctx, host, servers)
}

// LookupCNAMEAt is LookupCNAME with explicit recursive resolver endpoints.
func LookupCNAMEAt(ctx context.Context, host string, servers []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, api.DomainDoctorDNSTimeout)
	defer cancel()
	name := dns.Fqdn(strings.ToLower(host))
	response, err := query(ctx, name, dns.TypeCNAME, servers)
	if err != nil {
		return "", err
	}
	for _, answer := range response.Answer {
		if rr, ok := answer.(*dns.CNAME); ok && strings.EqualFold(rr.Hdr.Name, name) {
			return strings.TrimSuffix(strings.ToLower(rr.Target), "."), nil
		}
	}
	return "", nil
}
