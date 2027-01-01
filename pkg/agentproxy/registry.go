package agentproxy

import (
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Registration is one agent VM's identity, as its node's vmmd registered it
// (ADR-20261117185346 §4).
type Registration struct {
	Addr      netip.Addr
	Node      netip.Addr
	AccountID string
	SandboxID string
	Expires   time.Time
	// Upstream is the customer proxy the VM leaves through, if any
	// (ADR-20261202083459 §1). It lives only in memory.
	Upstream *Upstream
	// Broker is the session's credential broker, if any
	// (ADR-20261208174206 §3). It lives only in memory.
	Broker *Broker
	// Egress is the account's dedicated address the VM leaves from
	// (ADR-20261220090000 §5), in place of the gateway's own addresses.
	// Invalid leaves from those.
	Egress netip.Addr
	// Edge is how the VM's calls to the platform's own edge leave
	// (ADR-20261230090000).
	Edge EdgeRoute
	// OpenWeb is set for a VM that may reach any public site: its session
	// has web access and no egress rules. Only such a VM falls back to IPv4
	// when a site's IPv6 address does not answer (dialNamed).
	OpenWeb bool
}

// Slices maps agent tunnel addresses to the node slices they belong to:
// slice N of NodePrefix in Tunnel is node N's, and its first host address
// is the node's own (manifest.AgentNodeSlice).
type Slices struct {
	Tunnel     netip.Prefix
	NodePrefix int
}

// nodeOf is the node address of the slice holding addr.
func (s Slices) nodeOf(addr netip.Addr) (netip.Addr, bool) {
	if !addr.Is4() || !s.Tunnel.Contains(addr) || s.NodePrefix <= s.Tunnel.Bits() || s.NodePrefix > 30 {
		return netip.Addr{}, false
	}
	slice, err := addr.Prefix(s.NodePrefix)
	if err != nil || slice.Addr() == s.Tunnel.Masked().Addr() {
		return netip.Addr{}, false // slice 0 is the gateway's
	}
	return slice.Addr().Next(), true
}

// Registry holds the agent VMs the proxy serves. A connection from an
// address without a live registration is refused.
type Registry struct {
	slices Slices
	ttl    time.Duration
	now    func() time.Time

	mu   sync.Mutex
	regs map[netip.Addr]Registration
	// conns are the open connections of each VM (conns.go).
	conns map[netip.Addr]map[*vmConn]struct{}

	// LocalAddr reports whether an address is on one of the gateway's own
	// interfaces. A registration's dedicated egress address must be: vmmd
	// adds it to the namespace before registering. Nil refuses every
	// dedicated address.
	LocalAddr func(netip.Addr) bool

	// frozen is open while a hand-off is under way, and handedOff is set
	// once a successor serves (handoff.go); guarded by mu.
	frozen    chan struct{}
	handedOff bool
	// onBrokerChange tells a draining predecessor about a new broker or the
	// end of OpenWeb; set before the registry serves.
	onBrokerChange func(netip.Addr, brokerChange)
}

// NewRegistry is an empty registry for the tunnel's slices; a registration
// lives ttl past its last renewal.
func NewRegistry(slices Slices, ttl time.Duration, now func() time.Time) *Registry {
	if now == nil {
		now = time.Now
	}
	return &Registry{slices: slices, ttl: ttl, now: now, regs: map[netip.Addr]Registration{},
		conns: map[netip.Addr]map[*vmConn]struct{}{}}
}

// ErrNotYourSlice refuses a peer that registers an address outside its own
// node's slice, or that is not a node.
var ErrNotYourSlice = errors.New("the address is not in the registering node's slice")

// ErrEgressNotLocal refuses a dedicated egress address the gateway does
// not hold (ADR-20261220090000 §5): vmmd then fails the boot closed rather
// than let the VM leave from a shared address.
var ErrEgressNotLocal = errors.New("the dedicated egress address is not on the gateway")

// Register adds or renews addr's registration on behalf of peer, the
// node's tunnel address. A node registers only its own slice's VMs, never
// its own address. egress, when valid, is the dedicated address the VM
// leaves from; it must be a public IPv4 address on the gateway. A new
// broker cuts the VM's open connections to the hosts it or the last one
// brokers.
func (r *Registry) Register(peer, addr netip.Addr, accountID, sandboxID string, upstream *Upstream, broker *Broker,
	egress netip.Addr) (Registration, error) {
	return r.RegisterEdge(peer, addr, accountID, sandboxID, upstream, broker, egress, EdgeRoute{}, false)
}

// RegisterEdge is Register with the VM's route to the platform's own edge and
// whether it is OpenWeb.
func (r *Registry) RegisterEdge(peer, addr netip.Addr, accountID, sandboxID string, upstream *Upstream, broker *Broker,
	egress netip.Addr, edge EdgeRoute, openWeb bool) (Registration, error) {
	node, ok := r.slices.nodeOf(addr)
	if !ok || node != peer || addr == node {
		return Registration{}, ErrNotYourSlice
	}
	if accountID == "" || len(accountID) > 64 || sandboxID == "" || len(sandboxID) > 64 {
		return Registration{}, fmt.Errorf("a registration needs an account and a sandbox of at most 64 bytes")
	}
	if err := edge.validate(); err != nil {
		return Registration{}, err
	}
	if egress.IsValid() {
		if err := api.ValidateStaticEgressIP(egress); err != nil {
			return Registration{}, fmt.Errorf("dedicated egress address %s: %w", egress, err)
		}
		if upstream != nil {
			return Registration{}, errors.New("a dedicated egress address and an egress proxy exclude each other")
		}
		if r.LocalAddr == nil || !r.LocalAddr(egress) {
			return Registration{}, fmt.Errorf("%w: %s", ErrEgressNotLocal, egress)
		}
	}
	r.mu.Lock()
	if err := r.movingLocked(); err != nil {
		r.mu.Unlock()
		return Registration{}, err
	}
	before := r.regs[addr]
	if old, ok := r.regs[addr]; ok && old.Broker.Same(broker) {
		// vmmd's renewal resends the broker: keep the one with its
		// certificates (ADR-20261208174206 §5).
		broker = old.Broker
	}
	reg := Registration{Addr: addr, Node: node, AccountID: accountID, SandboxID: sandboxID, Expires: r.now().Add(r.ttl), Upstream: upstream,
		Broker: broker, Egress: egress, Edge: edge, OpenWeb: openWeb}
	r.regs[addr] = reg
	stale := r.staleConns(addr, broker, openWeb)
	r.mu.Unlock()
	for _, c := range stale {
		c.cut()
	}
	if r.onBrokerChange != nil && (before.Broker != broker || before.OpenWeb && !openWeb) {
		r.onBrokerChange(addr, brokerChange{Broker: broker.source(), OpenWeb: openWeb})
	}
	return reg, nil
}

// Unregister drops addr's registration on behalf of peer.
func (r *Registry) Unregister(peer, addr netip.Addr) error {
	if node, ok := r.slices.nodeOf(addr); !ok || node != peer {
		return ErrNotYourSlice
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.movingLocked(); err != nil {
		return err
	}
	delete(r.regs, addr)
	return nil
}

// Lookup is addr's live registration.
func (r *Registry) Lookup(addr netip.Addr) (Registration, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reg, ok := r.regs[addr]
	if !ok {
		return Registration{}, false
	}
	if !r.now().Before(reg.Expires) {
		delete(r.regs, addr)
		return Registration{}, false
	}
	return reg, true
}

// Len is the number of registrations, live or not yet swept.
func (r *Registry) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.regs)
}

// Sweep drops expired registrations.
func (r *Registry) Sweep() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for addr, reg := range r.regs {
		if !now.Before(reg.Expires) {
			delete(r.regs, addr)
		}
	}
}
