//go:build !no_pg

// adr: 20261103113952

package apidserver_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// The previous period of a country filter counts its own folded requests,
// not the current window's.
func TestRequestAnalyticsPreviousCountsItsUnlistedRequests(t *testing.T) {
	store := state.NewPgStore(pgtest.OpenMigrated(t))
	acct, err := store.CreateAccount(t.Context(), "analytics-previous-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(t.Context(), state.App{AccountID: acct.ID, Slug: "previous-unlisted"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Minute)
	from := now.Add(-time.Hour)
	row := func(at time.Time, country string, requests int64) state.RequestAnalyticsRollup {
		r := state.RequestAnalyticsRollup{AppID: uuid.MustParse(app.ID), AccountID: uuid.MustParse(acct.ID), BucketStart: at, DimensionKind: "country", Dimension: country, Requests: requests}
		r.LatencyHist[0] = requests
		return r
	}
	rows := []state.RequestAnalyticsRollup{
		row(from.Add(-30*time.Minute), "DE", 20), row(from.Add(-30*time.Minute), "__other__", 7),
		row(from.Add(30*time.Minute), "DE", 50), row(from.Add(30*time.Minute), "__other__", 4),
	}
	if err = store.AddRequestAnalyticsRollups(t.Context(), rows, []state.RequestAnalyticsCoverage{{AppID: uuid.MustParse(app.ID), CoveredSince: now.Add(-4 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	got, err := apidserver.RequestAnalyticsPreviousForTest(t.Context(), store, app, acct, from, now, "DE", nil)
	if err != nil || got == nil || got.Requests != 20 || got.UnlistedRequests != 7 {
		t.Fatalf("previous = %+v, %v; want 20 requests, 7 unlisted", got, err)
	}
	// Folded requests may be the missing country's: its count is unknown, not 0.
	for _, tc := range []struct {
		country string
		known   bool
	}{{"DE", true}, {"FR", false}} {
		groups := []api.RequestAnalyticsGroup{{Value: tc.country}}
		if _, err := apidserver.RequestAnalyticsPreviousForTest(t.Context(), store, app, acct, from, now, tc.country, groups); err != nil || (groups[0].Previous != nil) != tc.known {
			t.Fatalf("%s: previous = %+v, %v; want known %v", tc.country, groups[0].Previous, err, tc.known)
		}
	}
}
