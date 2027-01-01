// adr: 20261123170000
package gateway

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// One free app whose candidate crash-looped marked Networking degraded on the
// public status page (production, 2026-12-29): every deployment smoke that
// found no instance counted as a platform error. A smoke is the platform
// checking a candidate, so it counts in neither side of the availability
// ratio. The same request from a customer still counts in both.
func TestDeploymentSmokeLeavesAvailabilitySeries(t *testing.T) {
	for _, tc := range []struct {
		name         string
		smoke        bool
		wakeErr      error
		wantStatus   int
		wantRequests float64
		wantErrors   float64
	}{
		{name: "smoke, wake failed", smoke: true, wakeErr: errors.New("candidate crash-looped"), wantStatus: http.StatusServiceUnavailable},
		{name: "smoke, answered", smoke: true, wantStatus: http.StatusOK},
		{name: "customer, wake failed", wakeErr: errors.New("wake failed"), wantStatus: http.StatusServiceUnavailable, wantRequests: 1, wantErrors: 1},
		{name: "customer, answered", wantStatus: http.StatusOK, wantRequests: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeBackend{
				app:  App{ID: "app-1", AccountID: "acct-1", Plan: api.PlanFree, MaxConcurrency: 1},
				host: "demo.apps.dom", upstream: "node-1", wakeErr: tc.wakeErr,
			}
			backend := &deploymentSmokeRoutingBackend{fakeBackend: fake, deploymentID: "dep-candidate", token: "test-challenge"}
			metrics := NewMetrics()
			h := NewHandlerWith(backend, metrics, nil)
			h.WithForwarding(func(Target) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					recordForwardedFirstByte(r.Context())
					w.WriteHeader(http.StatusOK)
				})
			})
			req := httptest.NewRequest(http.MethodGet, "http://demo.apps.dom/", nil)
			if tc.smoke {
				req.Header.Set(apihostingreceipt.PlatformSmokeHeader, "1")
				req.Header.Set(apihostingreceipt.PlatformSmokeDeploymentHeader, backend.deploymentID)
				req.Header.Set(apihostingreceipt.PlatformSmokeTokenHeader, backend.token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			requests := metrics.requests.WithLabelValues("app-1", string(api.PlanFree), statusClass(tc.wantStatus))
			if got := testutil.ToFloat64(requests); got != tc.wantRequests {
				t.Errorf("gateway_requests_total = %v, want %v", got, tc.wantRequests)
			}
			platformErrors := metrics.platformErrors.WithLabelValues("app-1", string(api.PlanFree))
			if got := testutil.ToFloat64(platformErrors); got != tc.wantErrors {
				t.Errorf("gateway_platform_errors_total = %v, want %v", got, tc.wantErrors)
			}
		})
	}
}

// Smoke headers without a challenge this gateway issued are ordinary traffic
// headers: a client must not be able to hide its failures from the SLO.
func TestForgedDeploymentSmokeHeadersStillCount(t *testing.T) {
	fake := &fakeBackend{
		app:  App{ID: "app-1", AccountID: "acct-1", Plan: api.PlanFree, MaxConcurrency: 1},
		host: "demo.apps.dom", upstream: "node-1", wakeErr: errors.New("wake failed"),
	}
	backend := &deploymentSmokeRoutingBackend{fakeBackend: fake, deploymentID: "dep-candidate", token: "test-challenge"}
	metrics := NewMetrics()
	h := NewHandlerWith(backend, metrics, nil)
	req := httptest.NewRequest(http.MethodGet, "http://demo.apps.dom/", nil)
	req.Header.Set(apihostingreceipt.PlatformSmokeHeader, "1")
	req.Header.Set(apihostingreceipt.PlatformSmokeDeploymentHeader, backend.deploymentID)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if got := testutil.ToFloat64(metrics.platformErrors.WithLabelValues("app-1", string(api.PlanFree))); got != 1 {
		t.Fatalf("gateway_platform_errors_total = %v, want 1", got)
	}
}
