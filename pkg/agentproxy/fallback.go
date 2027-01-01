package agentproxy

// adr: 20261213134629 amendment 2026-12-31 — a site whose IPv6 address does
// not answer is reached over IPv4. The proxy accepts the VM's connection
// before it dials, so the VM's own fallback (RFC 8305) never sees the
// failure and the proxy has to do it.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// ipv4FallbackDelay is how long an IPv6 dial may take before an IPv4 one
// starts beside it.
const ipv4FallbackDelay = time.Second

// reached is a connection to a destination: the address it reached and the
// one it left from.
type reached struct {
	conn  net.Conn
	dst   netip.AddrPort
	local netip.Addr
}

var errPolicyChanged = errors.New("the VM's network rules changed during the dial")

// dialNamed connects reg's VM to dst, or, when dst is IPv6 and does not
// answer, to an IPv4 address of host (siblingV4). Only an OpenWeb
// registration falls back: any other VM may reach the addresses its rules
// let it look up, and host is only what it claims to want.
func (p *Proxy) dialNamed(ctx context.Context, reg Registration, c *vmConn, host string, local netip.Addr, dst netip.AddrPort) (reached, error) {
	if !dst.Addr().Is6() || !reg.OpenWeb || reg.Egress.IsValid() {
		conn, err := p.dialDirect(ctx, reg, local, dst)
		return reached{conn, dst, local}, err
	}
	type result struct {
		reached
		err error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan result, 2)
	try := func(local netip.Addr, dst netip.AddrPort) {
		conn, err := p.dialDirect(ctx, reg, local, dst)
		results <- result{reached{conn, dst, local}, err}
	}
	go try(local, dst)
	pending, fellBack := 1, false
	fallBack := func() {
		pending, fellBack = pending+1, true
		go func() {
			addr, err := p.siblingV4(ctx, host, dst.Addr())
			if err != nil {
				results <- result{err: err}
				return
			}
			try(reg.sourceFor(p.addressFor(reg.Addr), addr), netip.AddrPortFrom(addr, dst.Port()))
		}()
	}
	delay := time.NewTimer(ipv4FallbackDelay)
	defer delay.Stop()
	var first error
	for {
		select {
		case <-delay.C:
			if !fellBack {
				fallBack()
			}
		case r := <-results:
			pending--
			if r.err != nil {
				if first == nil {
					first = r.err
				}
				if !fellBack {
					fallBack()
				} else if pending == 0 {
					return reached{}, first
				}
				continue
			}
			if pending > 0 {
				go func() {
					if late := <-results; late.err == nil {
						_ = late.conn.Close()
					}
				}()
			}
			if r.dst.Addr().Is4() && !p.Registry.trackFallback(reg.Addr, c) {
				_ = r.conn.Close()
				return reached{}, errPolicyChanged
			}
			return r.reached, nil
		}
	}
}

// siblingV4 is a public IPv4 address of host, which must also name dst: a VM
// that claims another host than the one it looked up gets nowhere new.
func (p *Proxy) siblingV4(ctx context.Context, host string, dst netip.Addr) (netip.Addr, error) {
	resolve := p.Resolve
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	addrs, err := resolve(ctx, host)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("look up the host's IPv4 address: %w", err)
	}
	var v4 netip.Addr
	named := false
	for _, a := range addrs {
		a = a.Unmap()
		named = named || a == dst
		if !v4.IsValid() && publicV4(a) {
			v4 = a
		}
	}
	if !named || !v4.IsValid() {
		return netip.Addr{}, errors.New("the host has no public IPv4 address beside the one dialed")
	}
	return v4, nil
}

// trackFallback marks c as having fallen back to an address its VM did not
// dial, so the end of OpenWeb cuts it. It reports false when that has
// already happened.
func (r *Registry) trackFallback(addr netip.Addr, c *vmConn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if reg, live := r.regs[addr]; live && !reg.OpenWeb {
		return false
	}
	c.fellBack = true
	return true
}
