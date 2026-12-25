package gateway

import (
	"context"
	"net/netip"
	"strings"

	"github.com/google/uuid"
	"github.com/miekg/dns"

	"github.com/onebox-faas/faas/pkg/api"
)

// SandboxSessionAddressLookup returns the address at which the caller at
// remoteAddr reaches a sandbox session. ok=false means the session did not let
// that app in, or that there is no such session: the caller is not told which.
type SandboxSessionAddressLookup func(ctx context.Context, remoteAddr, sandboxID string) (addr netip.Addr, ok bool, err error)

// WithSandboxSessionAddresses answers <session id>.sandbox.internal for apps
// (ADR-20261225075804 §1). No name under sandbox.internal is then forwarded.
func (h *ServiceDiscoveryDNSHandler) WithSandboxSessionAddresses(lookup SandboxSessionAddressLookup) *ServiceDiscoveryDNSHandler {
	h.sandboxAddr = lookup
	return h
}

const sandboxSessionDNSSuffix = "." + api.SandboxPrivateGroupLabel + ".internal"

// serveSandboxSession answers a question under sandbox.internal and reports
// whether it was one.
func (h *ServiceDiscoveryDNSHandler) serveSandboxSession(w dns.ResponseWriter, req *dns.Msg) bool {
	if h.sandboxAddr == nil {
		return false
	}
	session, asked := "", false
	for _, q := range req.Question {
		name := strings.TrimSuffix(strings.ToLower(q.Name), ".")
		if label, ok := strings.CutSuffix(name, sandboxSessionDNSSuffix); ok {
			session, asked = label, true
		}
	}
	if !asked {
		return false
	}
	if len(req.Question) != 1 {
		h.writeRcode(w, req, dns.RcodeFormatError)
		return true
	}
	if len(session) != 36 || uuid.Validate(session) != nil {
		h.writeRcode(w, req, dns.RcodeNameError)
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), serviceDiscoveryTimeout)
	defer cancel()
	addr, ok, err := h.sandboxAddr(ctx, remoteAddress(w), session)
	switch {
	case err != nil:
		h.log.Warn("service discovery DNS: sandbox session lookup failed", "sandbox_id", session, "err", err)
		h.writeRcode(w, req, dns.RcodeServerFailure)
		return true
	case !ok || !addr.Is4():
		h.writeRcode(w, req, dns.RcodeNameError)
		return true
	}
	msg := new(dns.Msg)
	msg.SetReply(req)
	msg.Authoritative = true
	// Only an A question has an answer; any other type gets an empty one.
	if q := req.Question[0]; q.Qtype == dns.TypeA {
		msg.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: serviceDiscoveryTTL}, A: addr.AsSlice()}}
	}
	if err := w.WriteMsg(msg); err != nil {
		h.log.Debug("service discovery DNS response failed", "err", err)
	}
	return true
}
