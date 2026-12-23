package apidserver

import (
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/prometheus/client_golang/prometheus"
)

// jobPrefixMetrics count prefix listings and the run-scoped task requests
// (ADR-20261215090000, the beta gate): the load run and
// FaasJobPrefixRunsFailing read them.
type jobPrefixMetrics struct {
	listings *prometheus.CounterVec
	duration prometheus.Histogram
	tasks    *prometheus.CounterVec
}

var (
	// One listing attempt's result. refused is an attempt the customer's
	// job, bucket, plan or budget stopped (a budget is still retried);
	// failed is one the platform caused or that kept failing; retrying is a
	// transient error retried later; lease_lost is an attempt another apid
	// took over.
	jobPrefixListingResults = []string{"listed", "empty", "cancelled", "lease_lost", "refused", "retrying", "failed"}
	jobPrefixTaskRoutes     = []string{"credentials", "objects"}
	// One runtime request's result. refused is a task that is not live or
	// presented the wrong capability; canceled a request its client gave up.
	jobPrefixTaskResults = []string{"served", "refused", "not_enabled", "bucket_unavailable", "limit", "canceled", "unavailable"}
)

func newJobPrefixMetrics(reg prometheus.Registerer, prefix string) *jobPrefixMetrics {
	m := &jobPrefixMetrics{
		listings: registerOrExisting(reg, prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: prefix + "_job_prefix_listings_total",
			Help: "Prefix-run listing attempts by result.",
		}, []string{"result"})),
		duration: registerOrExisting(reg, prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    prefix + "_job_prefix_listing_duration_seconds",
			Help:    "Time a prefix-run listing attempt took from claim to a listed or empty result.",
			Buckets: []float64{0.5, 1, 2, 5, 10, 30, 60, 120, 300, 600},
		})),
		tasks: registerOrExisting(reg, prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: prefix + "_job_prefix_task_requests_total",
			Help: "Prefix-run task runtime requests (run-scoped credential or object list) by route and result.",
		}, []string{"route", "result"})),
	}
	for _, result := range jobPrefixListingResults {
		m.listings.WithLabelValues(result)
	}
	for _, route := range jobPrefixTaskRoutes {
		for _, result := range jobPrefixTaskResults {
			m.tasks.WithLabelValues(route, result)
		}
	}
	return m
}

// registerOrExisting registers c, or returns the collector already
// registered under its name (a server rebuilt on the same registry).
func registerOrExisting[C prometheus.Collector](reg prometheus.Registerer, c C) C {
	if err := reg.Register(c); err != nil {
		var already prometheus.AlreadyRegisteredError
		if !errors.As(err, &already) {
			panic(err)
		}
		return already.ExistingCollector.(C)
	}
	return c
}

// listing counts one listing attempt; took is observed for listed and empty
// results. A nil receiver (no metrics registry) is a no-op.
func (m *jobPrefixMetrics) listing(result string, took time.Duration) {
	if m == nil {
		return
	}
	m.listings.WithLabelValues(result).Inc()
	if result == "listed" || result == "empty" {
		m.duration.Observe(took.Seconds())
	}
}

// task counts one runtime request; a nil receiver is a no-op.
func (m *jobPrefixMetrics) task(route, result string) {
	if m == nil {
		return
	}
	m.tasks.WithLabelValues(route, result).Inc()
}

// jobPrefixIssueResult names the result of a failed credential issue from
// the status its problem answered with: a 4xx is the customer's bucket,
// budget or limit; a 5xx is apid's or storage's unless the client gave up.
// Storage missing behind a bucket the task found ready is the platform's
// drift, though it answers 404.
func jobPrefixIssueResult(r *http.Request, err error, status int) string {
	switch {
	case errors.Is(err, objectstorage.ErrNotFound) && r.Context().Err() == nil:
		return "unavailable"
	case status == http.StatusTooManyRequests, status == http.StatusPaymentRequired:
		return "limit"
	case status >= 400 && status < 500:
		return "bucket_unavailable"
	default:
		return jobPrefixFailureResult(r, err, "bucket_unavailable")
	}
}

// jobPrefixFailureResult names the result of a failed lookup: canceled when
// the task's client gave up, notFound when the row is gone, and unavailable
// (apid's fault, counted by FaasJobPrefixRunsFailing) otherwise.
func jobPrefixFailureResult(r *http.Request, err error, notFound string) string {
	switch {
	case r.Context().Err() != nil:
		// Only the task's own request ending is the client's; a cancel from
		// apid's side (a draining pool) is apid failing to serve.
		return "canceled"
	case errors.Is(err, state.ErrNotFound):
		return notFound
	default:
		return "unavailable"
	}
}
