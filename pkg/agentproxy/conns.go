package agentproxy

// adr: 20261224200000 amendment 1 — a connection keeps the broker it was
// accepted under, so replacing a VM's broker cuts its connections to every
// host the old or the new one brokers: a kept-alive connection must not go
// on using a removed value, nor get around new request rules.

import "net/netip"

// OutcomeBrokerReplaced refuses a connection whose VM got a new broker while
// it was being accepted; the VM may connect again.
const OutcomeBrokerReplaced = "broker_replaced"

// vmConn is one open connection of a VM to a named host.
type vmConn struct {
	host   string
	broker *Broker
	cut    func()
	// fellBack is set once the connection reached an IPv4 address its VM did
	// not dial (dialNamed). Guarded by Registry.mu.
	fellBack bool
}

// staleUnder reports whether b would treat c otherwise than the broker c
// was accepted under.
func (c *vmConn) staleUnder(b *Broker) bool {
	if c.broker == b || c.broker.Same(b) {
		return false
	}
	return c.broker.Brokers(c.host) || b.Brokers(c.host)
}

// track records c, open from addr, until done is called. It reports false
// when addr's broker was replaced since c's was looked up and the new one
// treats c's host otherwise.
func (r *Registry) track(addr netip.Addr, c *vmConn) (done func(), ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if reg, live := r.regs[addr]; live && c.staleUnder(reg.Broker) {
		return nil, false
	}
	if r.conns[addr] == nil {
		r.conns[addr] = map[*vmConn]struct{}{}
	}
	r.conns[addr][c] = struct{}{}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.conns[addr], c)
		if len(r.conns[addr]) == 0 {
			delete(r.conns, addr)
		}
	}, true
}

// staleConns are addr's connections b must not inherit, and without openWeb
// the ones that fell back to IPv4. Caller holds r.mu.
func (r *Registry) staleConns(addr netip.Addr, b *Broker, openWeb bool) []*vmConn {
	var out []*vmConn
	for c := range r.conns[addr] {
		if c.staleUnder(b) || c.fellBack && !openWeb {
			out = append(out, c)
		}
	}
	return out
}
