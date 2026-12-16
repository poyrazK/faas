package gateway

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// TestServiceDiscoveryDNSStripsAAAAForIPv4Owners pins ADR-20261213134629 §5:
// only an owner with IPv6 egress sees AAAA records, and only it is granted them.
func TestServiceDiscoveryDNSStripsAAAAForIPv4Owners(t *testing.T) {
	for _, tc := range []struct {
		name         string
		ipv6, failed bool
		wantAnswers  int
		wantGranted  int
	}{
		{"ipv6-owner", true, false, 2, 2},
		{"ipv4-owner", false, false, 1, 1},
		{"capture-failed", true, true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := startServiceDNSFixture(t, dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
				resp := new(dns.Msg)
				resp.SetReply(req)
				name := req.Question[0].Name
				resp.Answer = []dns.RR{
					serviceDNSAddress(name, "198.51.100.10"),
					&dns.AAAA{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeAAAA, Class: dns.ClassINET, Ttl: 300}, AAAA: net.ParseIP("2001:db8::10")},
				}
				_ = w.WriteMsg(resp)
			}))
			h, err := NewServiceDiscoveryDNSHandler(netip.MustParseAddr("10.100.0.1"), []string{upstream}, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			granted := -1
			h.WithResolvedEgressPreparation(func(context.Context, string, string) (ResolvedEgressHook, bool, error) {
				if tc.failed {
					return nil, tc.ipv6, errors.New("owner unavailable")
				}
				return func(_ context.Context, _, _ string, addrs []netip.Addr, _ time.Duration) error {
					granted = len(addrs)
					return nil
				}, tc.ipv6, nil
			})
			resp := queryServiceDNSFixture(t, "udp", startServiceDNSFixture(t, h), 0)
			if granted == -1 {
				granted = 0
			}
			if resp.Rcode != dns.RcodeSuccess || len(resp.Answer) != tc.wantAnswers || granted != tc.wantGranted {
				t.Fatalf("answers=%d granted=%d, want %d/%d: %v", len(resp.Answer), granted, tc.wantAnswers, tc.wantGranted, resp)
			}
			for _, rr := range resp.Answer {
				if _, ok := rr.(*dns.AAAA); ok && !tc.ipv6 || ok && tc.failed {
					t.Fatalf("AAAA reached an owner without IPv6: %v", resp)
				}
			}
		})
	}
}
