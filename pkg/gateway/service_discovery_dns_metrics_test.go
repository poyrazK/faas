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
	got := guestDNSSamples(t, metrics)
	want := map[string]uint64{
		"a/capture/ok": 2, "a/upstream/servfail": 2, "a/upstream/answer": 1, "a/upstream/nodata": 1, "a/grant/error": 1, "a/forward/answer": 1, "a/forward/blocked": 1,
		"aaaa/capture/ok": 2, "aaaa/upstream/servfail": 2, "aaaa/upstream/nodata": 1, "aaaa/upstream/answer": 1, "aaaa/forward/nodata": 1, "aaaa/forward/filtered": 1,
		"other/capture/error": 1, "other/upstream/servfail": 1, "other/upstream/nxdomain": 1, "other/forward/nxdomain": 1,
	}
	if !maps.Equal(got, want) {
		t.Fatalf("guest DNS samples = %v, want %v", got, want)
	}
}

func guestDNSSamples(t *testing.T, metrics *Metrics) map[string]uint64 {
	t.Helper()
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
	return got
}

// A silent first resolver exhausts the budget. No remaining resolver can
// receive a packet, and it must not skew the attempt count or latency.
func TestServiceDiscoveryDNSAttemptBudget(t *testing.T) {
	silent := startServiceDNSFixture(t, dns.HandlerFunc(func(dns.ResponseWriter, *dns.Msg) {}))
	backup := startServiceDNSFixture(t, dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		t.Error("contacted backup after deadline")
		_ = w.WriteMsg(new(dns.Msg).SetReply(req))
	}))
	for _, tc := range []struct {
		name   string
		budget time.Duration
		want   map[string]uint64
	}{
		{"expired before first attempt", -time.Second, map[string]uint64{}},
		{"expired before backup", 250 * time.Millisecond, map[string]uint64{"a/upstream/error": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metrics := NewMetrics()
			h, err := NewServiceDiscoveryDNSHandler(netip.MustParseAddr("10.100.0.1"), []string{silent, backup}, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			h.WithMetrics(metrics)
			ctx, cancel := context.WithTimeout(t.Context(), tc.budget)
			defer cancel()
			resp, _, outcome := h.resolveForwardedDNS(ctx, &serviceDiscoveryResponseWriter{}, new(dns.Msg).SetQuestion("budget.example.", dns.TypeA), forwardedDNSOwner{})
			if resp.Rcode != dns.RcodeServerFailure || outcome != "servfail" {
				t.Fatalf("response %v, outcome %q", resp, outcome)
			}
			if got := guestDNSSamples(t, metrics); !maps.Equal(got, tc.want) {
				t.Fatalf("DNS samples = %v, want %v", got, tc.want)
			}
		})
	}
}

type dnsDeliveryWriter struct {
	serviceDiscoveryResponseWriter
	writeErr error
}

func (w *dnsDeliveryWriter) WriteMsg(msg *dns.Msg) error {
	w.msg = msg
	return w.writeErr
}

func TestServiceDiscoveryDNSDeliveryOutcomes(t *testing.T) {
	upstream := startServiceDNSFixture(t, dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		resp := new(dns.Msg).SetReply(req)
		name := req.Question[0].Name
		switch name {
		case "large.example.":
			if _, tcp := w.RemoteAddr().(*net.TCPAddr); !tcp {
				resp.Truncated = true
			} else {
				for range 40 {
					resp.Answer = append(resp.Answer, serviceDNSAddress(name, "198.51.100.10"))
				}
			}
		case "denied.example.":
			resp.Answer = []dns.RR{serviceDNSAlias(name, "pool.supportxmr.com.")}
		case "failed.example.":
			resp.Rcode = dns.RcodeServerFailure
		default:
			resp.Answer = []dns.RR{serviceDNSAddress(name, "198.51.100.11")}
		}
		_ = w.WriteMsg(resp)
	}))
	writeErr := errors.New("failed guest write")
	for _, tc := range []struct {
		name                            string
		writeErr                        error
		truncated                       bool
		rcode                           int
		upstreamOutcome, forwardOutcome string
	}{
		{"large.example.", nil, true, dns.RcodeSuccess, "answer", "truncated"},
		{"large.example.", writeErr, true, dns.RcodeSuccess, "answer", "write_error"},
		{"address.example.", writeErr, false, dns.RcodeSuccess, "answer", "write_error"},
		{"denied.example.", writeErr, false, dns.RcodeNameError, "nodata", "write_error"},
		{"failed.example.", writeErr, false, dns.RcodeServerFailure, "servfail", "write_error"},
	} {
		t.Run(tc.name+"/"+tc.forwardOutcome, func(t *testing.T) {
			metrics := NewMetrics()
			h, err := NewServiceDiscoveryDNSHandler(netip.MustParseAddr("10.100.0.1"), []string{upstream}, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			h.WithMetrics(metrics).WithBlocklist(NewDNSBlocklist(nil), nil)
			w := &dnsDeliveryWriter{writeErr: tc.writeErr}
			h.ServeDNS(w, new(dns.Msg).SetQuestion(tc.name, dns.TypeA))
			if w.msg == nil || w.msg.Truncated != tc.truncated || w.msg.Rcode != tc.rcode {
				t.Fatalf("unexpected guest response: %v", w.msg)
			}
			want := map[string]uint64{"a/upstream/" + tc.upstreamOutcome: 1, "a/forward/" + tc.forwardOutcome: 1}
			if got := guestDNSSamples(t, metrics); !maps.Equal(got, want) {
				t.Fatalf("DNS samples = %v, want %v", got, want)
			}
		})
	}
}
