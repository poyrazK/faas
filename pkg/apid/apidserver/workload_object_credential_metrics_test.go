package apidserver_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// ADR-20261210085843: each issuing error lands on the result label the alert
// and the beta load run read; storage failures are "unavailable".
func TestWorkloadCredentialResultLabels(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, "issued"},
		{fmt.Errorf("resolve: %w", object.ErrWorkloadBucketAmbiguous), "bucket_required"},
		{object.ErrWorkloadBucketNotGranted, "not_granted"},
		{object.ErrWorkloadBucketNotFound, "bucket_not_found"},
		{object.ErrWorkloadCredentialLimit, "limit"},
		{errors.New("seal: recipient missing"), "unavailable"},
	} {
		if got := apidserver.WorkloadCredentialResult(tc.err); got != tc.want {
			t.Errorf("WorkloadCredentialResult(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestWorkloadCredentialMetricsCountByGrantAndResult(t *testing.T) {
	reg := prometheus.NewRegistry()
	apidserver.RecordWorkloadCredential(reg, "keyless", "issued")
	apidserver.RecordWorkloadCredential(reg, "keyless", "issued")
	apidserver.RecordWorkloadCredential(reg, "uses", "unavailable")
	families, err := reg.Gather()
	if err != nil || len(families) != 1 || families[0].GetName() != "apid_workload_object_credentials_total" {
		t.Fatalf("gathered %v, err %v", families, err)
	}
	// Every grant×result series exists from the start, so rate() and the
	// alert see zeroes rather than gaps.
	if n := len(families[0].GetMetric()); n != 24 {
		t.Fatalf("series = %d, want 24 pre-initialized", n)
	}
	if got := testutil.ToFloat64(counterFor(t, reg, "keyless", "issued")); got != 2 {
		t.Fatalf("keyless issued = %v, want 2", got)
	}
}

// ADR-20261210085843 amendment 1: a store failure while checking the caller
// is an outage (503, "unavailable"), not a refusal; missing rows and refusals
// stay refusals, and abandoned requests count as "canceled".
func TestWorkloadCallerChecksSeparateOutagesFromRefusals(t *testing.T) {
	storeDown := errors.New("pq: connection refused")
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{state.ErrNotFound, false},
		{fmt.Errorf("instance: %w", state.ErrNotFound), false},
		{state.ErrConflict, false},
		{storeDown, true},
	} {
		if got := apidserver.WorkloadStoreFailed(tc.err); got != tc.want {
			t.Errorf("WorkloadStoreFailed(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}

	live := httptest.NewRequest(http.MethodPost, "/v1/workload/object-storage/credentials", nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	gone := live.WithContext(ctx)
	for _, tc := range []struct {
		r      *http.Request
		status int
		want   string
	}{
		{live, http.StatusForbidden, "caller_refused"},
		{live, http.StatusUnauthorized, "caller_refused"},
		{live, http.StatusServiceUnavailable, "unavailable"},
		{gone, http.StatusServiceUnavailable, "canceled"},
	} {
		problem := api.NewProblem(tc.status, "x", "x", "x")
		if got := apidserver.WorkloadCallerResult(tc.r, problem); got != tc.want {
			t.Errorf("WorkloadCallerResult(status %d, canceled %v) = %q, want %q", tc.status, tc.r.Context().Err() != nil, got, tc.want)
		}
	}

	for _, tc := range []struct {
		r    *http.Request
		err  error
		want string
	}{
		{live, storeDown, "unavailable"},
		{gone, storeDown, "canceled"},
		{live, fmt.Errorf("issue: %w", context.Canceled), "canceled"},
		{gone, nil, "issued"},
	} {
		if got := apidserver.WorkloadCredentialResultFor(tc.r, tc.err); got != tc.want {
			t.Errorf("WorkloadCredentialResultFor(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func counterFor(t *testing.T, reg *prometheus.Registry, grant, result string) prometheus.Collector {
	t.Helper()
	// Registering an identical vector returns the existing one.
	vec := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "apid_workload_object_credentials_total",
		Help: "Workload object-storage credential requests by grant kind (keyless binding or uses: grant) and result."}, []string{"grant", "result"})
	if err := reg.Register(vec); err != nil {
		var already prometheus.AlreadyRegisteredError
		if !errors.As(err, &already) {
			t.Fatal(err)
		}
		vec = already.ExistingCollector.(*prometheus.CounterVec)
	}
	return vec.WithLabelValues(grant, result)
}
