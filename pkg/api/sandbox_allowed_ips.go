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

// SandboxAllowlists are the IP allowlists a gateway checks before it serves
// a session's port (ADR-20261224140700 §2, §4).
type SandboxAllowlists struct {
	// Account holds on every port of every session; nil is no restriction.
	Account []netip.Prefix
	// Ports maps each port that has its own list to it.
	Ports map[int][]netip.Prefix
}

// Allows reports whether client may reach port: it must be on the account's
// list and on the port's, where they exist. A list that exists but is empty
// admits nobody, and no list admits an unknown client address.
func (l SandboxAllowlists) Allows(port int, client netip.Addr) bool {
	if l.Account != nil && !sandboxListHolds(l.Account, client) {
		return false
	}
	list, restricted := l.Ports[port]
	return !restricted || sandboxListHolds(list, client)
}

func sandboxListHolds(list []netip.Prefix, client netip.Addr) bool {
	client = client.Unmap().WithZone("")
	return client.IsValid() && slices.ContainsFunc(list, func(p netip.Prefix) bool { return p.Contains(client) })
}
