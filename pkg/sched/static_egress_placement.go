package sched

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ErrStaticEgressNodeOnly refuses to move a pinned instance to a node the
// provider does not route its static egress address to.
var ErrStaticEgressNodeOnly = errors.New("sched: a pinned static egress address is routed to another node")

// staticEgressNodes returns the nodes holding the static egress address a
// wake spec pins (ADR-20261128090000). pinned is false when nothing is pinned,
// the store keeps no inventory, or only a legacy per-node TOML grant covers
// the address: those keep their unconstrained placement.
func staticEgressNodes(ctx context.Context, store state.Store, accountID, ip string) (bool, []string, error) {
	if ip == "" {
		return false, nil, nil
	}
	inventory, ok := store.(state.StaticEgressAddressStore)
	if !ok {
		return false, nil, nil
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false, nil, fmt.Errorf("sched: static egress address %q: %w", ip, err)
	}
	nodes, err := inventory.StaticEgressAddressNodeIDs(ctx, accountID, addr)
	if err != nil {
		return false, nil, fmt.Errorf("sched: static egress address node: %w", err)
	}
	return len(nodes) > 0, nodes, nil
}

// withStaticEgressPlacement gates r to the nodes holding the pinned address.
func (e *Engine) withStaticEgressPlacement(ctx context.Context, r Request, accountID, ip string) (Request, error) {
	pinned, nodes, err := staticEgressNodes(ctx, e.store, accountID, ip)
	if err != nil {
		return r, err
	}
	r.StaticEgressPinned, r.StaticEgressNodeIDs = pinned, nodes
	return r, nil
}

// staticEgressAllowsDestination reports whether a pinned instance may move to
// node; an unpinned one always may.
func staticEgressAllowsDestination(ctx context.Context, store state.Store, accountID, ip, node string) (bool, error) {
	pinned, nodes, err := staticEgressNodes(ctx, store, accountID, ip)
	if err != nil || !pinned {
		return err == nil, err
	}
	return slices.Contains(nodes, node), nil
}

// errNoStaticEgressNode refuses a static-egress session no node can carry:
// no node holds its address, so it queues as any session no node can place
// rather than leave from an address it was not promised.
func errNoStaticEgressNode(kind string) error {
	return api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "No node for this static egress",
		fmt.Sprintf("no compute node holds a %s static egress address for this session", kind))
}

// placeStaticEgress gates a static-egress session to the nodes holding its
// address (ADR-20261220090000 §3): the shared pool's nodes, or the account's
// dedicated address's node. A preferred node outside them (a volume's or a
// capture's) is dropped; a capture held only on such a node waits for its
// upload, as it does for a draining node. For a dedicated session it
// answers each node's address, which vmmd routes (§5).
func (r *AgentRunner) placeStaticEgress(ctx context.Context, a *SandboxAdmission, req *Request) (map[string]netip.Addr, error) {
	if a.StaticEgress == "" {
		return nil, nil
	}
	kind := state.StaticEgressKindSandboxPool
	switch a.StaticEgress {
	case api.SandboxStaticEgressSharedMode:
	case api.SandboxStaticEgressDedicatedMode:
		kind = state.StaticEgressKindSandboxDedicated
	default:
		return nil, fmt.Errorf("sched: sandbox static egress %q is not shared or dedicated", a.StaticEgress)
	}
	inventory, ok := r.engine.store.(state.SandboxStaticEgressStore)
	if !ok {
		return nil, errNoStaticEgressNode(a.StaticEgress)
	}
	addrs, err := inventory.SandboxStaticEgressAddresses(ctx, a.AccountID)
	if err != nil {
		return nil, fmt.Errorf("sched: sandbox static egress addresses: %w", err)
	}
	var nodes []string
	var dedicated map[string]netip.Addr
	for _, addr := range addrs {
		// An IPv6 pool address is published beside its node's IPv4 one; alone
		// it does not make the node one of the pool's.
		if !addr.IP.Is4() || addr.Kind != kind || addr.NodeID == "" || slices.Contains(nodes, addr.NodeID) {
			continue
		}
		nodes = append(nodes, addr.NodeID)
		if kind == state.StaticEgressKindSandboxDedicated {
			if dedicated == nil {
				dedicated = map[string]netip.Addr{}
			}
			dedicated[addr.NodeID] = addr.IP
		}
	}
	if len(nodes) == 0 {
		return nil, errNoStaticEgressNode(a.StaticEgress)
	}
	req.StaticEgressPinned, req.StaticEgressNodeIDs = true, nodes
	req.PreferredNodeIDs = slices.DeleteFunc(slices.Clone(req.PreferredNodeIDs), func(n string) bool { return !slices.Contains(nodes, n) })
	if a.Resume != nil && a.Resume.RequireNode && a.Resume.NodeID != "" && !slices.Contains(nodes, a.Resume.NodeID) {
		return nil, errCaptureNodeUnavailable(a.Resume.NodeID)
	}
	return dedicated, nil
}

// addrString is addr for a proto field; invalid is empty.
func addrString(addr netip.Addr) string {
	if !addr.IsValid() {
		return ""
	}
	return addr.String()
}
