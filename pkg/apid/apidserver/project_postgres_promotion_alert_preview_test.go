package apidserver

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresPromotionAlertPreviewQuery(t *testing.T) {
	for _, tc := range []struct {
		query   string
		since   time.Duration
		percent int
		invalid bool
	}{
		{query: "?min_slowdown_percent=40", since: 7 * 24 * time.Hour, percent: 40},
		{query: "?since=24h&min_added_ms_per_minute=500", since: 24 * time.Hour},
		{query: "?since=7d", invalid: true},
		{query: "?since=31d&min_slowdown_percent=40", invalid: true},
		{query: "?since=&min_slowdown_percent=40", invalid: true},
		{query: "?since=7d&min_slowdown_percent=19", invalid: true},
		{query: "?min_slowdown_percent=40&min_slowdown_percent=45", invalid: true},
		{query: "?min_added_ms_per_minute=1.5", invalid: true},
	} {
		t.Run(tc.query, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/preview"+tc.query, nil)
			opts, since, problem := postgresPromotionAlertPreviewOptions(r)
			if (problem != nil) != tc.invalid {
				t.Fatalf("preview query returned %+v, error %v", opts, problem)
			}
			if problem == nil && (since != tc.since || tc.percent != 0 && (opts.MinLatencyIncreasePercent == nil || *opts.MinLatencyIncreasePercent != tc.percent)) {
				t.Fatalf("preview query returned %+v over %v", opts, since)
			}
		})
	}
}

func TestPostgresPromotionAlertPreviewRequiresAccountWideRead(t *testing.T) {
	s := &server{}
	for _, key := range []state.APIKey{
		{Scopes: []string{api.ScopeAppsRead}},
		{Scopes: []string{api.ScopeManagedPostgresRead}, AppID: "app"},
		{Scopes: []string{api.ScopeManagedPostgresRead}, ProjectLimited: true},
	} {
		r := httptest.NewRequest(http.MethodGet, "/preview?min_slowdown_percent=40", nil)
		r = r.WithContext(authmw.WithPrincipal(r.Context(), state.Account{ID: "account"}, &key, nil))
		w := httptest.NewRecorder()
		s.previewPostgresPromotionQueryAlert(w, r, state.Account{ID: "account"})
		if w.Code != http.StatusForbidden {
			t.Fatalf("preview authorization status for %+v = %d, want 403", key, w.Code)
		}
	}
}
