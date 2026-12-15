// adr: 373
package gateway

import (
	"context"
	"errors"
	"maps"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestServiceDiscoveryDNSForwardTimings(t *testing.T) {
	metrics := NewMetrics()
	first := startServiceDNSFixture(t, dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		_ = w.WriteMsg(new(dns.Msg).SetRcode(req, dns.RcodeServerFailure))
	}))
	second := startServiceDNSFixture(t, dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		resp := new(dns.Msg).SetReply(req)
		name := req.Question[0].Name
		switch name {
		case "address.example.":
			resp.Answer = []dns.RR{serviceDNSAddress(name, "198.51.100.1")}
		case "alias.example.":
			resp.Answer = []dns.RR{serviceDNSAlias(name, "target.example.")}
		case "filtered.example.":
			resp.Answer = []dns.RR{&dns.AAAA{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeAAAA, Class: dns.ClassINET, Ttl: 60}, AAAA: net.ParseIP("2001:db8::1")}}
		case "blocked.example.":
			resp.Answer = []dns.RR{serviceDNSAlias(name, "pool.supportxmr.com.")}
		case "missing.example.":
			resp.Rcode = dns.RcodeNameError
		}
		_ = w.WriteMsg(resp)
	}))
	h, err := NewServiceDiscoveryDNSHandler(netip.MustParseAddr("10.100.0.1"), []string{first, second}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.WithMetrics(metrics).WithBlocklist(NewDNSBlocklist(nil), nil)
	h.WithResolvedEgressPreparation(func(_ context.Context, _, name string) (ResolvedEgressHook, bool, error) {
		if name == "missing.example" {
			return nil, false, errors.New("capture unavailable")
		}
		return func(context.Context, string, string, []netip.Addr, time.Duration) error {
			return errors.New("grant unavailable")
		}, false, nil
	})
	for _, tc := range []struct {
		name           string
		qtype          uint16
		rcode, answers int
	}{
		{"address.example.", dns.TypeA, dns.RcodeSuccess, 1},
		{"alias.example.", dns.TypeAAAA, dns.RcodeSuccess, 1},
		{"filtered.example.", dns.TypeAAAA, dns.RcodeSuccess, 0},
		{"blocked.example.", dns.TypeA, dns.RcodeNameError, 0},
		{"missing.example.", dns.TypeTXT, dns.RcodeNameError, 0},
	} {
		w := &serviceDiscoveryResponseWriter{remote: &net.UDPAddr{IP: net.ParseIP("10.100.0.2"), Port: 1234}}
		h.ServeDNS(w, new(dns.Msg).SetQuestion(tc.name, tc.qtype))
		if w.msg == nil || w.msg.Rcode != tc.rcode || len(w.msg.Answer) != tc.answers {
			t.Fatalf("unexpected answer for %s: %v", tc.name, w.msg)
		}
	}
	families, err := metrics.Registry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]uint64{}
	for _, family := range families {
		if family.GetName() != "gateway_guest_dns_duration_seconds" {
			continue
		}
		for _, series := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range series.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if len(labels) != 3 {
				t.Fatalf("unexpected labels: %v", labels)
			}
			key := labels["qtype"] + "/" + labels["phase"] + "/" + labels["outcome"]
			got[key] = series.GetHistogram().GetSampleCount()
		}
	}
	want := map[string]uint64{
		"a/capture/ok": 2, "a/upstream/servfail": 2, "a/upstream/answer": 1, "a/upstream/nodata": 1, "a/grant/error": 1, "a/forward/answer": 1, "a/forward/blocked": 1,
		"aaaa/capture/ok": 2, "aaaa/upstream/servfail": 2, "aaaa/upstream/nodata": 1, "aaaa/upstream/answer": 1, "aaaa/forward/nodata": 1, "aaaa/forward/filtered": 1,
		"other/capture/error": 1, "other/upstream/servfail": 1, "other/upstream/nxdomain": 1, "other/forward/nxdomain": 1,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("guest DNS samples = %v, want %v", got, want)
	}
}
