package apidserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestQueryInsightsRejectsAmbiguousFixedWindows(t *testing.T) {
	s := &server{managedPostgres: &managedpostgres.Service{}}
	const from = "2026-11-26T10:00:00Z"
	const to = "2026-11-26T10:30:00Z"
	for _, query := range []string{
		"from=" + from,
		"to=" + to,
		"from=invalid&to=" + to,
		"from=" + from + "&to=" + to + "&since_seconds=300",
		"from=" + from + "&from=" + from + "&to=" + to,
	} {
		req := httptest.NewRequest(http.MethodGet, "/query-insights?"+query, nil)
		rec := httptest.NewRecorder()
		s.getManagedPostgresQueryInsights(rec, req, state.Account{})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("request %q got %d, want 400", query, rec.Code)
		}
	}
}
