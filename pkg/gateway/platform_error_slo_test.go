package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// A request whose budget expired while the app was handling it is the
// customer's slow endpoint, not a platform error: it must not feed
// gateway_platform_errors_total and the public availability SLO
// (Hunt 11 H11-34). Platform-side failures still count.
func TestPlatformErrorForSLO(t *testing.T) {
	tests := []struct {
		name   string
		status int
		write  func(http.ResponseWriter, *http.Request)
		stamp  bool // guest sent response headers
		want   bool
	}{
		{"app held the request past its budget", http.StatusGatewayTimeout, writeRequestBudgetExceededForRequest, false, false},
		{"budget spent waiting for capacity", http.StatusGatewayTimeout, func(w http.ResponseWriter, r *http.Request) {
			writeRequestBudgetExceeded(w, r, requestBudgetDetailCapacity)
		}, false, true},
		{"wake failure", http.StatusServiceUnavailable, nil, false, true},
		{"guest returned the 5xx", http.StatusInternalServerError, nil, true, false},
		{"success", http.StatusOK, nil, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &firstByteRecorder{}
			r := httptest.NewRequest(http.MethodGet, "/slow", nil)
			r = r.WithContext(WithFirstByteRecorder(r.Context(), rec))
			if tt.stamp {
				rec.record(time.Now())
			}
			if tt.write != nil {
				tt.write(httptest.NewRecorder(), r)
			}
			if got := platformErrorForSLO(r, tt.status); got != tt.want {
				t.Fatalf("platformErrorForSLO = %t, want %t", got, tt.want)
			}
		})
	}
}

// callStatusOutcome sorts a consumer call for the app's status
// (ADR-20261209184217 §1): only answered calls carry a latency; a platform
// 5xx follows platformErrorForSLO; the app's own slow endpoint and every
// other gateway-authored error are refusals.
func TestCallStatusOutcome(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		write       func(http.ResponseWriter, *http.Request)
		stamp       bool
		wantOutcome string
		wantLatency int
	}{
		{"answered", http.StatusOK, nil, true, api.APICallOutcomeOK, 120},
		{"answered 4xx is the app's answer", http.StatusNotFound, nil, true, api.APICallOutcomeOK, 120},
		{"app 5xx", http.StatusBadGateway, nil, true, api.APICallOutcomeAppError, 120},
		{"wake failure", http.StatusServiceUnavailable, nil, false, api.APICallOutcomePlatformError, 0},
		{"app held the request past its budget", http.StatusGatewayTimeout, writeRequestBudgetExceededForRequest, false, api.APICallOutcomeRefused, 0},
		{"gateway auth refusal", http.StatusUnauthorized, nil, false, api.APICallOutcomeRefused, 0},
		{"plan cap", http.StatusTooManyRequests, nil, false, api.APICallOutcomeRefused, 0},
		{"served by the gateway", http.StatusNotModified, nil, false, api.APICallOutcomeOK, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &firstByteRecorder{}
			r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
			r = r.WithContext(WithFirstByteRecorder(r.Context(), rec))
			if tt.stamp {
				rec.record(time.Now())
			}
			if tt.write != nil {
				tt.write(httptest.NewRecorder(), r)
			}
			outcome, latency := callStatusOutcome(r, tt.status, 120)
			if outcome != tt.wantOutcome || latency != tt.wantLatency {
				t.Fatalf("callStatusOutcome = %q, %d; want %q, %d", outcome, latency, tt.wantOutcome, tt.wantLatency)
			}
		})
	}
}
