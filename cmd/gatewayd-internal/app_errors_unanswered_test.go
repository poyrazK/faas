package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

// Observe audit 2026-11-21 (finding 11): a 5xx the app never began to answer
// (a failed wake, a platform refusal) was filed as the app's "unhandled"
// exception, opened an HTTP issue and fired new-error alerts. It now keeps
// its own wake_failed group; a 500 the app answered is still unhandled, and
// a 502/503/504 the app answered is upstream_5xx: its own proxy or client
// could not reach a service it calls (Issues prod hunt r119).
func TestAppErrorsRecorderFilesUnanswered5xxAsWakeFailed(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		unanswered bool
		want       string
	}{
		{"app answered 500", http.StatusInternalServerError, false, "unhandled"},
		{"app answered 502", http.StatusBadGateway, false, api.IssueUpstreamErrorClass},
		{"app answered 503", http.StatusServiceUnavailable, false, api.IssueUpstreamErrorClass},
		{"app answered 504", http.StatusGatewayTimeout, false, api.IssueUpstreamErrorClass},
		{"app never answered", http.StatusServiceUnavailable, true, appErrorClassUnanswered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAppErrorsRecorder(appErrorsRecorderConfig{Enabled: true}, nil, nil, slog.Default())
			h := r.Middleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				api.PlatformIdentity{RequestID: "01995a4e-8f20-7d8c-b9e1-2e9d2bd1d4f0", AppID: "app-1", DeploymentID: "dep-1", TenantID: "acct-1"}.ApplyGuestHeaders(req.Header)
				if tc.unanswered {
					gateway.ObservedRouteCarrierFrom(req.Context()).MarkUnanswered5xx()
				}
				w.WriteHeader(tc.status)
			}))
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/checkout", nil))
			rows := r.drainBatch(10)
			if len(rows) != 1 {
				t.Fatalf("rows = %d, want 1", len(rows))
			}
			if rows[0].ErrorClass != tc.want {
				t.Fatalf("error class = %q, want %q", rows[0].ErrorClass, tc.want)
			}
		})
	}
}
