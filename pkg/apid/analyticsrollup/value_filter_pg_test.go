//go:build !no_pg

// adr: 20261103113952

package analyticsrollup_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsrollup"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// A country or consumer filter reads that value's own rows, not the route
// rows, and Unlisted counts what the writer folded for the same dimension.
func TestRollupReadsFilterByCountryAndConsumer(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "rollup-values@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "rollup-values"})
	if err != nil {
		t.Fatal(err)
	}
	hour := time.Now().UTC().Truncate(time.Hour).Add(-3 * time.Hour)
	consumer := uuid.NewString()
	row := func(minute time.Time, kind, dimension string, requests, errorRequests int64) state.RequestAnalyticsRollup {
		r := state.RequestAnalyticsRollup{
			AppID: uuid.MustParse(app.ID), AccountID: uuid.MustParse(account.ID), BucketStart: minute,
			DimensionKind: kind, Dimension: dimension, Requests: requests, ErrorRequests: errorRequests,
			RequestTimeMS: requests, LatencyMaxMS: int32(api.RequestAnalyticsLatencyBoundsMS[0]),
		}
		r.LatencyHist[0] = requests
		return r
	}
	// A route named like the country: the filter must not read it.
	route := row(hour.Add(5*time.Minute), "route", "DE", 100, 0)
	route.Method, route.Status, route.DeploymentID = "GET", 200, uuid.New()
	rows := []state.RequestAnalyticsRollup{
		route,
		row(hour.Add(5*time.Minute), "country", "DE", 60, 6),
		row(hour.Add(time.Hour+time.Minute), "country", "DE", 5, 0),
		row(hour.Add(5*time.Minute), "country", "US", 30, 0),
		row(hour.Add(6*time.Minute), "country", "__other__", 4, 0),
		row(hour.Add(5*time.Minute), "consumer_id", consumer, 12, 1),
		row(hour.Add(5*time.Minute), "consumer_id", "__anonymous__", 88, 0),
	}
	if err := store.AddRequestAnalyticsRollups(ctx, rows, []state.RequestAnalyticsCoverage{{AppID: uuid.MustParse(app.ID), CoveredSince: hour}}); err != nil {
		t.Fatal(err)
	}
	base := analyticsrollup.Query{AppID: app.ID, AccountID: account.ID, From: hour, Until: hour.Add(3 * time.Hour), GroupBy: "route", Limit: 10}
	for _, tc := range []struct {
		name, country, consumer    string
		requests, errors, unlisted int64
		series                     [3]int64
	}{
		{name: "country", country: "DE", requests: 65, errors: 6, unlisted: 4, series: [3]int64{60, 5, 0}},
		{name: "absent country", country: "FR", unlisted: 4},
		{name: "consumer", consumer: consumer, requests: 12, errors: 1, series: [3]int64{12, 0, 0}},
		{name: "anonymous", consumer: "__anonymous__", requests: 88, series: [3]int64{88, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter, err := analyticsrollup.ParseValueFilter(tc.country, tc.consumer)
			if err != nil {
				t.Fatal(err)
			}
			groups, err := analyticsrollup.Read(ctx, store, filter.Apply(base))
			if err != nil {
				t.Fatal(err)
			}
			if got := analyticsrollup.Summary(groups); got.Requests != tc.requests || got.ErrorRequests != tc.errors || len(groups) > 1 {
				t.Fatalf("groups = %+v, want one with %d requests and %d errors", groups, tc.requests, tc.errors)
			}
			if got, err := filter.Unlisted(ctx, store, base); err != nil || got != tc.unlisted {
				t.Fatalf("unlisted = %d, %v; want %d", got, err, tc.unlisted)
			}
			hourly := base
			hourly.Hourly, hourly.Limit = true, 0
			if groups, err = analyticsrollup.Read(ctx, store, filter.Apply(hourly)); err != nil {
				t.Fatal(err)
			}
			for i, p := range analyticsrollup.Timeseries(groups, base.From, base.Until, time.Hour) {
				if p.Requests != tc.series[i] {
					t.Fatalf("hour %d has %d requests, want %d", i, p.Requests, tc.series[i])
				}
			}
		})
	}
	if got, err := (analyticsrollup.ValueFilter{}).Unlisted(ctx, store, base); err != nil || got != 0 {
		t.Fatalf("unlisted without a filter = %d, %v", got, err)
	}
}
