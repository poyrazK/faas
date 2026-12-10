package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/prometheus/client_golang/prometheus"
)

// workloadCredentialMetrics count POST /v1/workload/object-storage/credentials
// answers by grant kind and result (ADR-20261210085843): the keyless beta's
// load run and its alert read them.
type workloadCredentialMetrics struct {
	answers *prometheus.CounterVec
}

var (
	// grant "none" is an answer given before any grant was consulted: the
	// token's caller was refused or could not be checked.
	workloadCredentialGrants  = []string{"keyless", "uses", "none"}
	workloadCredentialResults = []string{"issued", "not_granted", "bucket_required", "bucket_not_found", "limit", "caller_refused", "canceled", "unavailable"}
)

func newWorkloadCredentialMetrics(reg prometheus.Registerer, prefix string) *workloadCredentialMetrics {
	answers := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: prefix + "_workload_object_credentials_total",
		Help: "Workload object-storage credential requests by grant kind (keyless binding or uses: grant) and result.",
	}, []string{"grant", "result"})
	if err := reg.Register(answers); err != nil {
		var already prometheus.AlreadyRegisteredError
		if !errors.As(err, &already) {
			panic(err)
		}
		answers = already.ExistingCollector.(*prometheus.CounterVec)
	}
	for _, grant := range workloadCredentialGrants {
		for _, result := range workloadCredentialResults {
			answers.WithLabelValues(grant, result)
		}
	}
	return &workloadCredentialMetrics{answers: answers}
}

// record counts one answer; a nil receiver (no metrics registry) is a no-op.
func (m *workloadCredentialMetrics) record(grant, result string) {
	if m == nil {
		return
	}
	m.answers.WithLabelValues(grant, result).Inc()
}

// workloadCredentialResult names an issuing error's result label, matching
// the problem workloadCredentialProblem answers with.
func workloadCredentialResult(err error) string {
	switch {
	case err == nil:
		return "issued"
	case errors.Is(err, object.ErrWorkloadBucketAmbiguous):
		return "bucket_required"
	case errors.Is(err, object.ErrWorkloadBucketNotGranted):
		return "not_granted"
	case errors.Is(err, object.ErrWorkloadBucketNotFound):
		return "bucket_not_found"
	case errors.Is(err, object.ErrWorkloadCredentialLimit):
		return "limit"
	default:
		return "unavailable"
	}
}

// workloadCanceledOutageAfter is how long a request may run before its
// client's cancel counts as an outage: guest-init gives apid 10 s, so a
// request it abandons after 5 s or more most likely hung on the store.
const workloadCanceledOutageAfter = 5 * time.Second

// canceledEarly reports a request its client abandoned before apid could
// have been expected to answer.
func canceledEarly(r *http.Request, err error, elapsed time.Duration) bool {
	return (r.Context().Err() != nil || errors.Is(err, context.Canceled)) && elapsed < workloadCanceledOutageAfter
}

// workloadCredentialResultFor is workloadCredentialResult, except that a
// request its client abandoned early is "canceled", not an outage.
func workloadCredentialResultFor(r *http.Request, err error, elapsed time.Duration) string {
	if err != nil && canceledEarly(r, err, elapsed) {
		return "canceled"
	}
	return workloadCredentialResult(err)
}

// workloadCallerResult labels a refused caller check: a server-side failure
// is "unavailable", an early abandoned request "canceled", anything else a
// refusal.
func workloadCallerResult(r *http.Request, problem *api.Problem, elapsed time.Duration) string {
	switch {
	case canceledEarly(r, nil, elapsed):
		return "canceled"
	case problem.Status >= http.StatusInternalServerError:
		return "unavailable"
	default:
		return "caller_refused"
	}
}
