// adr: 373 — timing the guest resolver's ordered egress checks.
package gateway

import (
	"time"

	"github.com/miekg/dns"
	"github.com/prometheus/client_golang/prometheus"
)

func newGuestDNSDuration() *prometheus.HistogramVec {
	return prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "gateway_guest_dns_duration_seconds",
		Help:    "Guest DNS forwarding latency by question type, phase and outcome. One forward per response write attempt, one upstream per resolver started within budget including TCP fallback, capture and grant only when called.",
		Buckets: []float64{.00025, .0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2},
	}, []string{"qtype", "phase", "outcome"})
}

// WithMetrics records timings for forwarded questions. No question name,
// address, upstream identity, tenant or raw error becomes a label.
func (h *ServiceDiscoveryDNSHandler) WithMetrics(m *Metrics) *ServiceDiscoveryDNSHandler {
	h.metrics = m
	return h
}

func (h *ServiceDiscoveryDNSHandler) observeDNS(qtype uint16, phase, outcome string, start time.Time) {
	if h.metrics == nil || h.metrics.guestDNSDuration == nil {
		return
	}
	kind := "other"
	switch qtype {
	case dns.TypeA:
		kind = "a"
	case dns.TypeAAAA:
		kind = "aaaa"
	}
	h.metrics.guestDNSDuration.WithLabelValues(kind, phase, outcome).Observe(time.Since(start).Seconds())
}

func dnsHookOutcome(err error) string {
	if err != nil {
		return "error"
	}
	return "ok"
}

// Inspect the unfiltered upstream response. A CNAME chain without the
// requested record is still a no-data response to an address lookup.
func dnsUpstreamOutcome(qtype uint16, resp *dns.Msg, err error) string {
	switch {
	case err != nil || resp == nil:
		return "error"
	case resp.Truncated:
		return "truncated"
	case resp.Rcode == dns.RcodeServerFailure:
		return "servfail"
	case resp.Rcode == dns.RcodeNameError:
		return "nxdomain"
	case resp.Rcode != dns.RcodeSuccess:
		return "other_rcode"
	}
	if qtype == dns.TypeA || qtype == dns.TypeAAAA {
		for _, rr := range resp.Answer {
			if rr.Header().Rrtype == qtype {
				return "answer"
			}
		}
		return "nodata"
	}
	if len(resp.Answer) == 0 {
		return "nodata"
	}
	return "answer"
}
