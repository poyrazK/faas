package reposcan

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// composeHostGateway is Docker's extra_hosts value for the machine running
// the container. A guest has no such host to reach.
const composeHostGateway = "host-gateway"

// composeHostname reads a service's hostname (ADR-20261208090000).
func composeHostname(raw any) (string, error) {
	if raw == nil {
		return "", nil
	}
	name, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("hostname must be a string")
	}
	name = strings.TrimSpace(name)
	return name, api.ValidateGuestHostname(name)
}

// composeExtraHosts reads a service's extra_hosts (ADR-20261208090000): a
// list of "host:ip" or "host=ip" (IPv6 may be bracketed), or a mapping of
// host to one IP or a list of them. host-gateway is left out with a warning:
// a guest has no host machine to reach.
func composeExtraHosts(raw any) ([]api.HostEntry, []string, error) {
	type pair struct{ host, ip string }
	var pairs []pair
	switch typed := raw.(type) {
	case nil:
		return nil, nil, nil
	case []any:
		for _, item := range typed {
			text, ok := item.(string)
			if !ok {
				return nil, nil, fmt.Errorf("extra_hosts entries must be \"host:ip\" or \"host=ip\"")
			}
			sep := "="
			if !strings.Contains(text, "=") {
				sep = ":"
			}
			host, ip, found := strings.Cut(text, sep)
			if !found {
				return nil, nil, fmt.Errorf("extra_hosts entry %q must be \"host:ip\" or \"host=ip\"", text)
			}
			pairs = append(pairs, pair{host, ip})
		}
	case map[string]any:
		for _, host := range slices.Sorted(maps.Keys(typed)) {
			switch value := typed[host].(type) {
			case string:
				pairs = append(pairs, pair{host, value})
			case []any:
				for _, item := range value {
					ip, ok := item.(string)
					if !ok {
						return nil, nil, fmt.Errorf("extra_hosts %s must map to IP addresses", host)
					}
					pairs = append(pairs, pair{host, ip})
				}
			default:
				return nil, nil, fmt.Errorf("extra_hosts %s must map to an IP address", host)
			}
		}
	default:
		return nil, nil, fmt.Errorf("extra_hosts must be a list or a mapping")
	}
	var entries []api.HostEntry
	var warnings []string
	for _, p := range pairs {
		host := strings.TrimSpace(p.host)
		ip := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(p.ip), "["), "]")
		if ip == composeHostGateway {
			warnings = append(warnings, fmt.Sprintf("extra_hosts %s:host-gateway left out: a service has no host machine to reach; call other services through depends_on", host))
			continue
		}
		entries = append(entries, api.HostEntry{Host: host, IP: ip})
	}
	if err := api.ValidateHostEntries(entries); err != nil {
		return nil, nil, err
	}
	return entries, warnings, nil
}
