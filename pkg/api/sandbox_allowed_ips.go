package api

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
)

// ParseSandboxAllowedIPs checks a sandbox port's allowed_ips and returns it
// in canonical form: ranges masked, sorted, without duplicates
// (ADR-20261224140700 §1). A bare address is a /32 or /128.
func ParseSandboxAllowedIPs(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		p, ok := parseSandboxEgressRange(s)
		if !ok {
			return nil, fmt.Errorf("%q is not an IP address or CIDR range", s)
		}
		if p.Bits() == 0 {
			return nil, errors.New(s + " is every address; send an empty list to restrict nothing")
		}
		out = append(out, p.Masked().String())
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// SandboxClientAllowed reports whether client may reach port, given the
// ports that have an allowlist. A port with a list, even an empty one,
// refuses an unknown client address (ADR-20261224140700 §4).
func SandboxClientAllowed(lists map[int][]netip.Prefix, port int, client netip.Addr) bool {
	list, restricted := lists[port]
	if !restricted {
		return true
	}
	client = client.Unmap().WithZone("")
	return client.IsValid() && slices.ContainsFunc(list, func(p netip.Prefix) bool { return p.Contains(client) })
}
