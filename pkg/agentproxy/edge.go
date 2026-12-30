package agentproxy

// adr: 20261230090000 — a sandbox's calls to the platform's own edge leave a
// node-placed gateway from an address of the sandbox's own, so the edge's
// per-address limits count each sandbox apart.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"syscall"
)

// EdgeSources holds the addresses calls to the local edge leave from, one per
// agent VM. They exist only on the uplink between a node and the gateway in
// its namespace, so every node uses the same range. It equals
// manifest.AgentEdgeSources; the test pins both.
var EdgeSources = netip.MustParsePrefix("10.79.248.0/22")

// edgeAddrsMax bounds the edge addresses one registration names: a fleet's
// entry addresses.
const edgeAddrsMax = 256

// EdgeRoute is how one VM's calls to the platform's own edge leave the
// gateway. The zero value sends them out like any other call.
type EdgeRoute struct {
	// Source is the VM's address in EdgeSources.
	Source netip.Addr `json:"source"`
	// Addrs are the edges' addresses as the gateway dials them.
	Addrs []netip.Addr `json:"addrs"`
}

// EdgeSourceFor is vm's address in EdgeSources, from its low bits. A node
// slice wider than EdgeSources gives some VMs the same one, and they then
// share the edge's limits.
func EdgeSourceFor(vm netip.Addr) netip.Addr {
	b, v := EdgeSources.Addr().As4(), vm.As4()
	b[2] |= v[2] & 0x03
	b[3] = v[3]
	return netip.AddrFrom4(b)
}

func (e EdgeRoute) validate() error {
	if !e.Source.IsValid() && len(e.Addrs) == 0 {
		return nil
	}
	if !EdgeSources.Contains(e.Source) {
		return fmt.Errorf("edge source %s is not in %s", e.Source, EdgeSources)
	}
	if len(e.Addrs) == 0 || len(e.Addrs) > edgeAddrsMax {
		return fmt.Errorf("an edge route names 1 to %d addresses", edgeAddrsMax)
	}
	for _, a := range e.Addrs {
		if !publicV4(a) {
			return fmt.Errorf("edge address %s is not a public IPv4 address", a)
		}
	}
	return nil
}

// reaches reports whether dst is one of the platform's edges.
func (e EdgeRoute) reaches(dst netip.Addr) bool { return slices.Contains(e.Addrs, dst) }

// sourceFor is the address reg's VM leaves from toward dst when egress is the
// one it uses elsewhere. A dedicated address stays: it is the account's own.
func (reg Registration) sourceFor(egress, dst netip.Addr) netip.Addr {
	if reg.Edge.reaches(dst) && !reg.Egress.IsValid() {
		return reg.Edge.Source
	}
	return egress
}

// dialDirect connects reg's VM to dst from local. When local is the VM's edge
// source and the namespace does not hold it (vmmd restores the route within a
// renewal), the call leaves from the VM's usual address, whose edge limits it
// then shares with the node's other sandboxes.
func (p *Proxy) dialDirect(ctx context.Context, reg Registration, local netip.Addr, dst netip.AddrPort) (net.Conn, error) {
	c, err := p.Dial(ctx, local, dst)
	if errors.Is(err, syscall.EADDRNOTAVAIL) && local == reg.Edge.Source {
		return p.Dial(ctx, p.addressFor(reg.Addr), dst)
	}
	return c, err
}
