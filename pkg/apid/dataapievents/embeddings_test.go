package dataapievents

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

type fakeEmbeddingReports struct {
	account, app string
	report       api.DataAPIEmbeddingReport
}

func (r *fakeEmbeddingReports) RecordEmbeddings(_ context.Context, accountID, appID string, report api.DataAPIEmbeddingReport, _ time.Time) error {
	r.account, r.app, r.report = accountID, appID, report
	return nil
}

func (f *fixture) serveEmbeddingStatus(reports EmbeddingReportStore, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, api.DataAPIEmbeddingStatusPath, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	EmbeddingStatusHandler{Verifier: f.handler.Verifier, Store: f.store, Reports: reports, Now: func() time.Time { return now }}.ServeHTTP(w, r)
	return w
}

// A live runtime reports embedding progress for its own app, under its usage identity.
func TestEmbeddingStatusHandlerStoresTheAppsOwnReport(t *testing.T) {
	f := newFixture(t)
	reports := &fakeEmbeddingReports{}
	body := `{"version":1,"tables":[{"table":"docs","model":"text-embedding-3-small","pending":3,"failed":1,"oldest_pending_at":"2026-10-22T11:00:00Z","last_failure_code":"embedding_refused_401"}],"last_embedded_at":"2026-10-22T11:59:00Z"}`
	w := f.serveEmbeddingStatus(reports, f.token(t, workloadidentity.DataAPIUsageAudience), body)
	if w.Code != http.StatusNoContent || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if reports.app != f.store.app.ID || reports.account != f.store.app.AccountID || len(reports.report.Tables) != 1 || reports.report.Tables[0].Pending != 3 ||
		reports.report.Tables[0].LastFailureCode != "embedding_refused_401" || reports.report.LastEmbeddedAt == nil {
		t.Fatalf("stored %+v", reports)
	}
}

func TestEmbeddingStatusHandlerRefusesOtherIdentitiesAndBadReports(t *testing.T) {
	f := newFixture(t)
	reports := &fakeEmbeddingReports{}
	usage := f.token(t, workloadidentity.DataAPIUsageAudience)
	table := func(fields string) string {
		return `{"version":1,"tables":[{"table":"docs","model":"m",` + fields + `}]}`
	}
	valid := `{"version":1,"tables":[]}`
	for name, tc := range map[string]struct {
		token, body string
		want        int
	}{
		"no token":           {"", valid, http.StatusUnauthorized},
		"events audience":    {f.token(t, workloadidentity.DataAPIEventsAudience), valid, http.StatusUnauthorized},
		"unknown field":      {usage, `{"version":1,"tables":[],"rows":[]}`, http.StatusBadRequest},
		"version":            {usage, `{"version":2,"tables":[]}`, http.StatusBadRequest},
		"no tables":          {usage, `{"version":1}`, http.StatusBadRequest},
		"bad table":          {usage, `{"version":1,"tables":[{"table":"Docs","model":"m","pending":0,"failed":0}]}`, http.StatusBadRequest},
		"bad model":          {usage, `{"version":1,"tables":[{"table":"docs","model":"a b","pending":0,"failed":0}]}`, http.StatusBadRequest},
		"duplicate":          {usage, `{"version":1,"tables":[{"table":"docs","model":"m","pending":0,"failed":0},{"table":"docs","model":"m","pending":0,"failed":0}]}`, http.StatusBadRequest},
		"negative":           {usage, table(`"pending":-1,"failed":0`), http.StatusBadRequest},
		"pending w/o oldest": {usage, table(`"pending":2,"failed":0`), http.StatusBadRequest},
		"future":             {usage, table(`"pending":1,"failed":0,"oldest_pending_at":"2026-10-23T12:00:00Z"`), http.StatusBadRequest},
		"code":               {usage, table(`"pending":0,"failed":1,"last_failure_code":"Bad Code"`), http.StatusBadRequest},
		"two values":         {usage, valid + valid, http.StatusBadRequest},
		"oversized":          {usage, `{"version":1,"tables":[]` + strings.Repeat(" ", api.DataAPIEmbeddingReportMaxBytes) + `}`, http.StatusBadRequest},
	} {
		if w := f.serveEmbeddingStatus(reports, tc.token, tc.body); w.Code != tc.want {
			t.Errorf("%s: status %d, want %d: %s", name, w.Code, tc.want, w.Body)
		}
	}
	if reports.app != "" {
		t.Fatalf("a refused report was stored: %+v", reports)
	}
}
