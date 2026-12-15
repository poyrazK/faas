package edgewaf

import (
	"slices"
	"sync"
	"time"
)

// slotPool is the node's in-path check slots (ADR-831 amendments 12 and 16).
// A check takes a free slot whoever runs it, so one busy account uses the
// whole pool while it is alone. A check that finds every slot busy waits up
// to the slot wait, and a freed slot goes first to a check whose account
// holds less than its share of the pool, then to the rest in arrival order.
// One account's flood of matching requests across its apps therefore cannot
// keep another account's checks waiting until they fail open as busy.
//
// A pool with a network share (withNetworkShare) also bounds what one client
// network may hold while slots are contended: a check whose network already
// holds its share does not wait for a slot (overNetwork), so one network's
// flood cannot keep the slots busy and leave other networks' checks to fail
// open as busy (ADR-20261202210153 amendment 5).
type slotPool struct {
	size     int
	share    int
	netShare int // 0: no network share

	mu      sync.Mutex
	busy    int
	held    map[string]int // granted slots by tenant
	heldNet map[string]int // granted slots by network
	queued  map[string]int // within-share waiters by tenant
	within  []*slotWaiter
	over    []*slotWaiter
}

type slotWaiter struct {
	tenant  string
	network string
	within  bool
	ready   chan struct{}
	granted bool
}

// newSlotPool returns size slots of which one tenant is served first for
// sharePercent of them (at least one).
func newSlotPool(size, sharePercent int) *slotPool {
	size = max(size, 1)
	return &slotPool{
		size:    size,
		share:   max(size*sharePercent/100, 1),
		held:    map[string]int{},
		heldNet: map[string]int{},
		queued:  map[string]int{},
	}
}

// withNetworkShare lets one client network hold sharePercent of the slots
// (at least one) while every slot is busy.
func (p *slotPool) withNetworkShare(sharePercent int) *slotPool {
	p.netShare = max(p.size*sharePercent/100, 1)
	return p
}

// acquire takes a slot for tenant, waiting up to wait when every slot is
// busy. When it times out, overShare reports that the tenant was waiting
// beyond its share: other tenants were served first.
func (p *slotPool) acquire(tenant string, wait time.Duration) (ok, overShare bool) {
	ok, overShare, _ = p.acquireFor(tenant, "", wait)
	return ok, overShare
}

// acquireFor is acquire for a check from a client network. A free slot goes
// to any check; when none is free, a check whose network already holds the
// pool's network share fails at once with overNetwork rather than wait. An
// empty network has no share.
func (p *slotPool) acquireFor(tenant, network string, wait time.Duration) (ok, overShare, overNetwork bool) {
	p.mu.Lock()
	if p.busy < p.size {
		p.grantLocked(tenant, network)
		p.mu.Unlock()
		return true, false, false
	}
	if p.netShare > 0 && network != "" && p.heldNet[network] >= p.netShare {
		p.mu.Unlock()
		return false, false, true
	}
	if wait <= 0 {
		over := p.held[tenant] >= p.share
		p.mu.Unlock()
		return false, over, false
	}
	w := &slotWaiter{tenant: tenant, network: network, ready: make(chan struct{})}
	if p.held[tenant]+p.queued[tenant] < p.share {
		w.within = true
		p.queued[tenant]++
		p.within = append(p.within, w)
	} else {
		p.over = append(p.over, w)
	}
	p.mu.Unlock()

	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-w.ready:
		return true, false, false
	case <-t.C:
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if w.granted {
		return true, false, false
	}
	if w.within {
		p.within = slices.DeleteFunc(p.within, func(x *slotWaiter) bool { return x == w })
		p.dequeuedLocked(w)
	} else {
		p.over = slices.DeleteFunc(p.over, func(x *slotWaiter) bool { return x == w })
	}
	return false, !w.within, false
}

// release frees tenant's slot, handing it straight to the next waiter.
func (p *slotPool) release(tenant string) {
	p.releaseFor(tenant, "")
}

// releaseFor frees the slot acquireFor gave tenant's check from network,
// handing it straight to the next waiter.
func (p *slotPool) releaseFor(tenant, network string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held[tenant]--; p.held[tenant] <= 0 {
		delete(p.held, tenant)
	}
	if network != "" {
		if p.heldNet[network]--; p.heldNet[network] <= 0 {
			delete(p.heldNet, network)
		}
	}
	p.busy--
	var w *slotWaiter
	switch {
	case len(p.within) > 0:
		w, p.within = p.within[0], p.within[1:]
		p.dequeuedLocked(w)
	case len(p.over) > 0:
		w, p.over = p.over[0], p.over[1:]
	default:
		return
	}
	p.grantLocked(w.tenant, w.network)
	w.granted = true
	close(w.ready)
}

func (p *slotPool) grantLocked(tenant, network string) {
	p.busy++
	p.held[tenant]++
	if network != "" {
		p.heldNet[network]++
	}
}

func (p *slotPool) dequeuedLocked(w *slotWaiter) {
	if p.queued[w.tenant]--; p.queued[w.tenant] <= 0 {
		delete(p.queued, w.tenant)
	}
}
