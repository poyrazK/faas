package apidserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/dbqueryinsights"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresPromotionCaptureRequiresAccountWideRead(t *testing.T) {
	s := &server{}
	for _, tc := range []struct {
		name string
		key  state.APIKey
		want bool
	}{
		{"postgres read", state.APIKey{Scopes: []string{api.ScopeManagedPostgresRead}}, true},
		{"app-bound postgres read", state.APIKey{Scopes: []string{api.ScopeManagedPostgresRead}, AppID: "app-id"}, false},
		{"project-limited postgres read", state.APIKey{Scopes: []string{api.ScopeManagedPostgresRead}, ProjectLimited: true}, false},
		{"project read", state.APIKey{Scopes: []string{api.ScopeAppsRead}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/v1/projects/shop/environments/production/promotions/example", nil)
			r = r.WithContext(authmw.WithPrincipal(r.Context(), state.Account{ID: "account"}, &tc.key, nil))
			if got := s.canReadPostgresPromotionCapture(r); got != tc.want {
				t.Fatalf("capture read allowed = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestPromotionCaptureRetriesIncompleteSamplesDuringIngestion(t *testing.T) {
	end := time.Now()
	for _, code := range []string{"low_coverage", "no_observations"} {
		result := &postgresdiagnosis.PromotionQueryImpact{Code: code, After: &postgresdiagnosis.IncidentWindow{End: end}}
		if !retryPostgresPromotionCapture(result, end) {
			t.Fatalf("%s finalized before the sample grace period", code)
		}
		if retryPostgresPromotionCapture(result, end.Add(dbqueryinsights.Interval)) {
			t.Fatalf("%s still pending after the sample grace period", code)
		}
		result.Code = "promotion_query_windows_compared"
		if retryPostgresPromotionCapture(result, end) {
			t.Fatal("a complete comparison waited for the sample grace period")
		}
	}
}

func TestPostgresPromotionCaptureReadinessQuery(t *testing.T) {
	for _, tc := range []struct {
		query          string
		check, invalid bool
	}{
		{"", false, false},
		{"?check=false", false, false},
		{"?check=true", true, false},
		{"?check=1", false, true},
		{"?check=true&check=true", false, true},
	} {
		t.Run(tc.query, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/postgres-query-capture"+tc.query, nil)
			got, problem := postgresPromotionCaptureCheckRequested(r)
			if got != tc.check || (problem != nil) != tc.invalid {
				t.Fatalf("check = %t, problem = %v", got, problem)
			}
		})
	}
}
