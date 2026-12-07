//go:build !no_pg

package state_test

// ADR-127 request analytics run only on Postgres: MemStore answers every
// request_telemetry read with a sentinel error, and the apid handler tests
// inject stub stores, so these queries had no test that executed them. The
// fixtures below use hand-computed, request-weighted expectations — each
// telemetry row can stand for several requests (count > 1).

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type telemetryFixture struct {
	s       *state.PgStore
	ctx     context.Context
	account pgtype.UUID
	app     pgtype.UUID
	dep     pgtype.UUID
}

func mustPgUUID(t *testing.T, id string) pgtype.UUID {
	t.Helper()
	parsed, err := uuid.Parse(id)
	if err != nil {
		t.Fatalf("parse uuid %q: %v", id, err)
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}
}

func newTelemetryFixture(t *testing.T) telemetryFixture {
	t.Helper()
	s, ctx := pgStore(t)
	acct, app, dep := seedLiveDeploy(t, s, ctx)
	return telemetryFixture{s: s, ctx: ctx, account: mustPgUUID(t, acct), app: mustPgUUID(t, app), dep: mustPgUUID(t, dep)}
}

type telemetryRow struct {
	at         time.Time
	route      string
	method     string
	status     int32
	latency    int32
	count      int32
	cold       bool
	country    string
	consumer   string
	tenant     string
	deployment string
}

func (f telemetryFixture) insert(t *testing.T, rows ...telemetryRow) {
	t.Helper()
	for _, r := range rows {
		var consumer, tenant pgtype.UUID
		deployment := f.dep
		if r.consumer != "" {
			consumer = mustPgUUID(t, r.consumer)
		}
		if r.tenant != "" {
			tenant = mustPgUUID(t, r.tenant)
		}
		if r.deployment != "" {
			deployment = mustPgUUID(t, r.deployment)
		}
		country := r.country
		if country == "" {
			country = "__unknown__"
		}
		if err := f.s.InsertRequestTelemetry(f.ctx, sqlc.InsertRequestTelemetryParams{
			AccountID: f.account, AppID: f.app, DeploymentID: deployment, ConsumerID: consumer, PlatformTenantID: tenant,
			Route: r.route, Method: r.method, Status: r.status, LatencyMs: r.latency,
			ColdBoot: r.cold, Count: r.count,
			ReceivedAt: pgtype.Timestamptz{Time: r.at, Valid: true},
			Country:    country, UaFamily: "__unknown__", ReferrerHost: "__unknown__",
			GuestRuntime: "__unknown__", GuestOutcome: "missing",
		}); err != nil {
			t.Fatalf("InsertRequestTelemetry(%+v): %v", r, err)
		}
	}
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

// analyticsFixture seeds seven requests across two hours:
//
//	10:15 GET  /a 200 10ms ×3
//	10:25 GET  /a 500 100ms ×1
//	11:05 POST /b 200 50ms ×2 cold
//	11:20 GET  /c 404 5ms ×1 country=DE
//	09:59 GET  /a 200 1ms ×9   (before the window)
//	12:00 GET  /a 200 1ms ×9   (at the exclusive window end)
func analyticsFixture(t *testing.T) (telemetryFixture, time.Time, time.Time) {
	t.Helper()
	f := newTelemetryFixture(t)
	base := time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC)
	f.insert(t,
		telemetryRow{at: base.Add(15 * time.Minute), route: "/a", method: "GET", status: 200, latency: 10, count: 3},
		telemetryRow{at: base.Add(25 * time.Minute), route: "/a", method: "GET", status: 500, latency: 100, count: 1},
		telemetryRow{at: base.Add(65 * time.Minute), route: "/b", method: "POST", status: 200, latency: 50, count: 2, cold: true},
		telemetryRow{at: base.Add(80 * time.Minute), route: "/c", method: "GET", status: 404, latency: 5, count: 1, country: "DE"},
		telemetryRow{at: base.Add(-time.Minute), route: "/a", method: "GET", status: 200, latency: 1, count: 9},
		telemetryRow{at: base.Add(2 * time.Hour), route: "/a", method: "GET", status: 200, latency: 1, count: 9},
	)
	return f, base, base.Add(2 * time.Hour)
}

func TestPgRequestTelemetryAnalytics_SummaryIsRequestWeighted(t *testing.T) {
	f, since, until := analyticsFixture(t)
	got, err := f.s.RequestTelemetryAnalyticsSummary(f.ctx, sqlc.RequestTelemetryAnalyticsSummaryParams{
		AppID: f.app, AccountID: f.account, ReceivedAt: ts(since), ReceivedAt_2: ts(until),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Latencies weighted by count: 5×1, 10×3, 50×2, 100×1 (n=7). 5 is off a
	// bucket edge, so exact; the others are bucket upper bounds and each
	// percentile interpolates inside its bucket, as rollup reads do: p50 is
	// rank 3.5 of 7, 2.5 of the 3 requests into (0, 10] = 9; p95 is 0.65 into
	// (90, 100] = 97; p99 0.93 into it = 100.
	want := sqlc.RequestTelemetryAnalyticsSummaryRow{Requests: 7, ErrorRequests: 2, ColdBoots: 2, P50Ms: 9, P95Ms: 97, P99Ms: 100}
	if got.Requests != want.Requests || got.ErrorRequests != want.ErrorRequests || got.ColdBoots != want.ColdBoots ||
		got.P50Ms != want.P50Ms || got.P95Ms != want.P95Ms || got.P99Ms != want.P99Ms {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}

	empty, err := f.s.RequestTelemetryAnalyticsSummary(f.ctx, sqlc.RequestTelemetryAnalyticsSummaryParams{
		AppID: f.app, AccountID: f.account, ReceivedAt: ts(until.Add(time.Hour)), ReceivedAt_2: ts(until.Add(2 * time.Hour)),
	})
	if err != nil {
		t.Fatalf("empty window: %v", err)
	}
	if empty.Requests != 0 || empty.P95Ms != 0 {
		t.Fatalf("empty window summary = %+v, want zeros", empty)
	}
}

func TestPgRequestTelemetryAnalytics_ByRouteOrdersAndLimits(t *testing.T) {
	f, since, until := analyticsFixture(t)
	rows, err := f.s.RequestTelemetryAnalyticsByRoute(f.ctx, sqlc.RequestTelemetryAnalyticsByRouteParams{
		AppID: f.app, AccountID: f.account, ReceivedAt: ts(since), ReceivedAt_2: ts(until), Limit: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want the top 2 routes", rows)
	}
	a, b := rows[0], rows[1]
	if a.Route != "/a" || a.Method != "GET" || a.Requests != 4 || a.ErrorRequests != 1 || a.P50Ms != 7 || a.P95Ms != 98 {
		t.Fatalf("top route = %+v, want GET /a: 4 requests, 1 error, p50 7, p95 98", a)
	}
	if b.Route != "/b" || b.Method != "POST" || b.Requests != 2 || b.ColdBoots != 2 || b.P50Ms != 45 {
		t.Fatalf("second route = %+v, want POST /b: 2 requests, 2 cold, p50 45", b)
	}
}

func TestPgRequestTelemetryAnalytics_TimeseriesFillsEveryHour(t *testing.T) {
	f, since, until := analyticsFixture(t)
	rows, err := f.s.RequestTelemetryAnalyticsTimeseries(f.ctx, sqlc.RequestTelemetryAnalyticsTimeseriesParams{
		AppID: f.app, AccountID: f.account, ReceivedAt: ts(since), ReceivedAt2: ts(until),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("buckets = %d (%+v), want exactly the 10:00 and 11:00 hours of [10:00, 12:00)", len(rows), rows)
	}
	first, second := rows[0], rows[1]
	if !first.BucketStart.Time.Equal(since) || first.Requests != 4 || first.ErrorRequests != 1 || first.P50Ms != 7 {
		t.Fatalf("10:00 bucket = %+v", first)
	}
	if !second.BucketStart.Time.Equal(since.Add(time.Hour)) || second.Requests != 3 || second.ColdBoots != 2 || second.P50Ms != 43 {
		t.Fatalf("11:00 bucket = %+v", second)
	}

	// An hour with no traffic is still a bucket, zero-filled.
	gap, err := f.s.RequestTelemetryAnalyticsTimeseries(f.ctx, sqlc.RequestTelemetryAnalyticsTimeseriesParams{
		AppID: f.app, AccountID: f.account, ReceivedAt: ts(since.Add(-3 * time.Hour)), ReceivedAt2: ts(since.Add(-time.Hour)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(gap) != 2 || gap[0].Requests != 0 || gap[1].Requests != 0 {
		t.Fatalf("quiet window = %+v, want two zero buckets", gap)
	}
}

func TestPgRequestTelemetryAnalytics_TimeseriesExactRouteWindowTotals(t *testing.T) {
	f, since, until := analyticsFixture(t)
	f.insert(t,
		telemetryRow{at: since.Add(65 * time.Minute), route: "/a", method: "GET", status: 200, latency: 20, count: 20, cold: true},
		telemetryRow{at: since.Add(66 * time.Minute), route: "/a", method: "POST", status: 500, latency: 1000, count: 10},
	)
	args := sqlc.RequestTelemetryAnalyticsTimeseriesParams{
		AppID: f.app, AccountID: f.account, ReceivedAt: ts(since), ReceivedAt2: ts(until), Route: "/a", Method: "GET",
	}
	rows, err := f.s.RequestTelemetryAnalyticsTimeseries(f.ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].P95Ms != 98 || rows[1].P95Ms != 20 {
		t.Fatalf("route buckets = %+v, want two hours with p95 98 and 20, then totals", rows)
	}
	total := rows[2]
	if total.BucketStart.Valid || total.Requests != 24 || total.ErrorRequests != 1 || total.ColdBoots != 20 || total.P95Ms != 20 || total.P99Ms != 98 {
		t.Fatalf("route window totals = %+v", total)
	}
	args.Route = "/quiet"
	rows, err = f.s.RequestTelemetryAnalyticsTimeseries(f.ctx, args)
	if err != nil || len(rows) != 3 || rows[2].BucketStart.Valid || rows[2].Requests != 0 {
		t.Fatalf("quiet route buckets and totals = %+v, err = %v", rows, err)
	}
}

func TestPgRequestTelemetryAnalytics_ByDimensionFoldsTheTailIntoOther(t *testing.T) {
	f, since, until := analyticsFixture(t)
	rows, err := f.s.RequestTelemetryAnalyticsByDimension(f.ctx, sqlc.RequestTelemetryAnalyticsByDimensionParams{
		AppID: f.app, AccountID: f.account, ReceivedAt: ts(since), ReceivedAt_2: ts(until), GroupBy: "country", Limit: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	byDim := map[string]sqlc.RequestTelemetryAnalyticsByDimensionRow{}
	var total int64
	for _, r := range rows {
		byDim[stringValue(r.Dimension)] = r
		total += r.Requests
	}
	if total != 7 {
		t.Fatalf("groups = %+v; requests sum to %d, want 7 (every request lands in exactly one group)", rows, total)
	}
	if byDim["__unknown__"].Requests != 6 || byDim["__other__"].Requests != 1 {
		t.Fatalf("groups = %+v, want __unknown__=6 and the DE tail folded into __other__=1", rows)
	}
}

func TestPgRequestTelemetryAnalytics_TimeseriesGroupedKeepsEveryGroupInEveryBucket(t *testing.T) {
	f, since, until := analyticsFixture(t)
	rows, err := f.s.RequestTelemetryAnalyticsTimeseriesGrouped(f.ctx, sqlc.RequestTelemetryAnalyticsTimeseriesGroupedParams{
		AppID: f.app, AccountID: f.account, ReceivedAt: ts(since), ReceivedAt2: ts(until), GroupBy: "route", Limit: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	type key struct {
		dim, method string
		hour        int
	}
	got := map[key]int64{}
	for _, r := range rows {
		got[key{r.Dimension, r.Method, r.BucketStart.Time.UTC().Hour()}] = r.Requests
	}
	want := map[key]int64{
		{"/a", "GET", 10}: 4, {"/a", "GET", 11}: 0,
		{"__other__", "", 10}: 0, {"__other__", "", 11}: 3,
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v, want %d (2 groups × 2 buckets)", rows, len(want))
	}
	for k, v := range want {
		if n, ok := got[k]; !ok || n != v {
			t.Fatalf("%+v = %d (present=%v), want %d; rows = %+v", k, n, ok, v, rows)
		}
	}
}

// Raw-row percentiles interpolate inside the bucket a collapsed row's
// latency_ms stands for, by the bucket's width, and leave a latency off a
// bucket edge (a row the gateway kept exact) where it is.
func TestPgRequestTelemetryAnalytics_SummaryInterpolatesInsideBuckets(t *testing.T) {
	f := newTelemetryFixture(t)
	base := time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC)
	f.insert(t,
		telemetryRow{at: base, route: "/wide", method: "GET", status: 200, latency: 1050, count: 2},
		telemetryRow{at: base.Add(time.Hour), route: "/exact", method: "GET", status: 200, latency: 203, count: 1},
	)
	for _, tc := range []struct {
		name          string
		from          time.Time
		p50, p95, p99 int32
	}{
		// (1000, 1050], 2 requests: ranks 1, 1.9 and 1.98 of 2.
		{name: "50 ms bucket", from: base, p50: 1025, p95: 1048, p99: 1050},
		{name: "exact latency", from: base.Add(time.Hour), p50: 203, p95: 203, p99: 203},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.s.RequestTelemetryAnalyticsSummary(f.ctx, sqlc.RequestTelemetryAnalyticsSummaryParams{
				AppID: f.app, AccountID: f.account, ReceivedAt: ts(tc.from), ReceivedAt_2: ts(tc.from.Add(time.Hour)),
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.P50Ms != tc.p50 || got.P95Ms != tc.p95 || got.P99Ms != tc.p99 {
				t.Fatalf("p50/p95/p99 = %d/%d/%d, want %d/%d/%d", got.P50Ms, got.P95Ms, got.P99Ms, tc.p50, tc.p95, tc.p99)
			}
		})
	}
}

// The per-route cold, guest execution and guest CPU percentiles interpolate
// inside their buckets like the latency ones, and route request time reads a
// row's exact latency sum, else its latency bucket's midpoint.
func TestPgRequestTelemetryAnalytics_ByDimensionInterpolatesGuestAndColdMetrics(t *testing.T) {
	f := newTelemetryFixture(t)
	base := time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC)
	for _, p := range []sqlc.InsertRequestTelemetryParams{
		// Cold, in the (1000, 1050] latency and guest buckets and the
		// (1975, 2000] CPU bucket, with no exact sum: request time is the
		// latency bucket's midpoint, 1025 ms a request.
		{Status: 200, LatencyMs: 1050, Count: 2, ColdBoot: true, GuestRuntime: "node22", GuestDurationMs: 1050,
			GuestCpuTimeMs: 2000, GuestResourceUsageAvailable: true},
		// Warm, with the exact sum its gateway sent: 12 ms for 3 requests.
		{Status: 200, LatencyMs: 10, Count: 3, GuestRuntime: "__unknown__", LatencySumMs: pgtype.Int8{Int64: 12, Valid: true}},
	} {
		p.AccountID, p.AppID, p.DeploymentID = f.account, f.app, f.dep
		p.Route, p.Method, p.GuestOutcome = "/x", "GET", "missing"
		p.Country, p.UaFamily, p.ReferrerHost = "__unknown__", "__unknown__", "__unknown__"
		p.ReceivedAt = ts(base)
		if err := f.s.InsertRequestTelemetry(f.ctx, p); err != nil {
			t.Fatalf("InsertRequestTelemetry(%+v): %v", p, err)
		}
	}
	rows, err := f.s.RequestTelemetryAnalyticsByDimension(f.ctx, sqlc.RequestTelemetryAnalyticsByDimensionParams{
		AppID: f.app, AccountID: f.account, ReceivedAt: ts(base), ReceivedAt_2: ts(base.Add(time.Hour)), GroupBy: "route", Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want one route", rows)
	}
	r := rows[0]
	// Two requests in a 50 ms bucket: ranks 1 and 1.9 of 2 give 1025 and
	// 1048; rank 1.9 in the 25 ms CPU bucket gives 1975 + ceil(23.75).
	if r.RequestTimeMs != 2*1025+12 || r.ColdRequestP95Ms.Int32 != 1048 ||
		r.GuestExecutionP50Ms.Int32 != 1025 || r.GuestExecutionP95Ms.Int32 != 1048 || r.GuestCpuP95Ms.Int32 != 1999 {
		t.Fatalf("route = %+v, want request time 2062, cold p95 1048, guest p50/p95 1025/1048, cpu p95 1999", r)
	}
}

func stringValue(v interface{}) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return ""
	}
}

// TestPgListRequestTelemetryByApp_PagesTiesAndFilters walks the debug
// telemetry list the way apid does: keyset on (received_at, id) descending,
// with every filter at its "off" sentinel except the one under test.
func TestPgListRequestTelemetryByApp_PagesTiesAndFilters(t *testing.T) {
	f := newTelemetryFixture(t)
	at := time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC)
	// Five rows at the identical instant: the id half of the cursor must
	// carry the page walk through the tie.
	for i := 0; i < 5; i++ {
		f.insert(t, telemetryRow{at: at, route: "/tie", method: "GET", status: 200, latency: int32(10 + i), count: 1})
	}
	f.insert(t,
		telemetryRow{at: at.Add(time.Minute), route: "/slow", method: "GET", status: 503, latency: 900, count: 1, cold: true},
		telemetryRow{at: at.Add(2 * time.Minute), route: "/fast", method: "POST", status: 201, latency: 3, count: 1},
	)
	base := sqlc.ListRequestTelemetryByAppParams{
		AppID: f.app, ReceivedAt: ts(at.Add(-time.Hour)), ReceivedAt_2: ts(at.Add(time.Hour)),
		ColdBootFilter: -1, Limit: 2,
	}

	seen := map[string]int{}
	params := base
	for page := 0; page < 10; page++ {
		rows, err := f.s.ListRequestTelemetryByApp(f.ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			seen[uuid.UUID(r.ID.Bytes).String()]++
		}
		if len(rows) < int(params.Limit) {
			break
		}
		last := rows[len(rows)-1]
		params.CursorReceivedAt = last.ReceivedAt
		params.CursorID = last.ID
	}
	if len(seen) != 7 {
		t.Fatalf("walked %d distinct rows, want all 7", len(seen))
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("row %s listed %d times across pages", id, n)
		}
	}

	count := func(p sqlc.ListRequestTelemetryByAppParams) int {
		t.Helper()
		p.Limit = 100
		rows, err := f.s.ListRequestTelemetryByApp(f.ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	cases := []struct {
		name string
		edit func(*sqlc.ListRequestTelemetryByAppParams)
		want int
	}{
		{"route", func(p *sqlc.ListRequestTelemetryByAppParams) { p.Route = "/tie" }, 5},
		{"status", func(p *sqlc.ListRequestTelemetryByAppParams) { p.StatusFilter = 503 }, 1},
		{"cold only", func(p *sqlc.ListRequestTelemetryByAppParams) { p.ColdBootFilter = 1 }, 1},
		{"warm only", func(p *sqlc.ListRequestTelemetryByAppParams) { p.ColdBootFilter = 0 }, 6},
		{"min latency", func(p *sqlc.ListRequestTelemetryByAppParams) { p.MinLatencyMs = 14 }, 2},
		{"deployment", func(p *sqlc.ListRequestTelemetryByAppParams) { p.DeploymentID = uuid.UUID(f.dep.Bytes).String() }, 7},
		{"other deployment", func(p *sqlc.ListRequestTelemetryByAppParams) { p.DeploymentID = uuid.NewString() }, 0},
		{"anonymous consumer", func(p *sqlc.ListRequestTelemetryByAppParams) { p.ConsumerAnonymous = true }, 7},
		{"named consumer", func(p *sqlc.ListRequestTelemetryByAppParams) { p.ConsumerID = uuid.NewString() }, 0},
	}
	for _, tc := range cases {
		p := base
		tc.edit(&p)
		if got := count(p); got != tc.want {
			t.Errorf("%s: %d rows, want %d", tc.name, got, tc.want)
		}
	}
}

// TestPgGetRequestTelemetryByAppAndIdentifier resolves a request by its row
// id or trace id, preferring an exact id match, and never across apps.
func TestPgGetRequestTelemetryByAppAndIdentifier(t *testing.T) {
	f := newTelemetryFixture(t)
	at := time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC)
	trace := "4bf92f3577b34da6a3ce929d0e0e4736"
	if err := f.s.InsertRequestTelemetry(f.ctx, sqlc.InsertRequestTelemetryParams{
		AccountID: f.account, AppID: f.app, DeploymentID: f.dep, Route: "/t", Method: "GET",
		Status: 200, LatencyMs: 7, Count: 1, ReceivedAt: ts(at), TraceID: pgtype.Text{String: trace, Valid: true},
		Country: "__unknown__", UaFamily: "__unknown__", ReferrerHost: "__unknown__",
		GuestRuntime: "__unknown__", GuestOutcome: "missing",
	}); err != nil {
		t.Fatal(err)
	}
	window := func(id string, app pgtype.UUID) (sqlc.GetRequestTelemetryByAppAndIdentifierRow, error) {
		return f.s.GetRequestTelemetryByAppAndIdentifier(f.ctx, sqlc.GetRequestTelemetryByAppAndIdentifierParams{
			AppID: app, Identifier: id, ReceivedFrom: ts(at.Add(-time.Hour)), ReceivedUntil: ts(at.Add(time.Hour)),
		})
	}
	byTrace, err := window(trace, f.app)
	if err != nil || byTrace.Route != "/t" {
		t.Fatalf("by trace id: %+v, %v", byTrace, err)
	}
	byID, err := window(uuid.UUID(byTrace.ID.Bytes).String(), f.app)
	if err != nil || byID.ID != byTrace.ID {
		t.Fatalf("by row id: %+v, %v", byID, err)
	}
	other := newTelemetryFixture(t)
	if _, err := window(trace, other.app); err == nil {
		t.Fatal("a trace id resolved under another app")
	}
}

// TestPgListRequestTelemetryByAccountTrace returns the newest retained row per
// app of the account for one trace id, in one read (production-us hunt #7:
// the per-app lookup it replaces ran past apid's budget at 71 apps).
func TestPgListRequestTelemetryByAccountTrace(t *testing.T) {
	f := newTelemetryFixture(t)
	second, err := f.s.CreateApp(f.ctx, state.App{
		AccountID: uuid.UUID(f.account.Bytes).String(), Slug: "pg-trace-second", Type: state.AppTypeApp,
		RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60,
	})
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	other := newTelemetryFixture(t)
	at := time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC)
	trace := "4bf92f3577b34da6a3ce929d0e0e4736"
	insert := func(fx telemetryFixture, app pgtype.UUID, route, traceID string, at time.Time) {
		t.Helper()
		if err := fx.s.InsertRequestTelemetry(fx.ctx, sqlc.InsertRequestTelemetryParams{
			AccountID: fx.account, AppID: app, DeploymentID: fx.dep, Route: route, Method: "GET",
			Status: 200, LatencyMs: 7, Count: 1, ReceivedAt: ts(at), TraceID: pgtype.Text{String: traceID, Valid: true},
			Country: "__unknown__", UaFamily: "__unknown__", ReferrerHost: "__unknown__",
			GuestRuntime: "__unknown__", GuestOutcome: "missing",
		}); err != nil {
			t.Fatal(err)
		}
	}
	insert(f, f.app, "/older", trace, at.Add(-time.Minute))
	insert(f, f.app, "/newer", trace, at)
	insert(f, f.app, "/other-trace", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", at)
	insert(f, f.app, "/outside-window", trace, at.Add(-3*time.Hour))
	insert(f, mustPgUUID(t, second.ID), "/second", trace, at.Add(-time.Second))
	insert(other, other.app, "/other-account", trace, at)

	rows, err := f.s.ListRequestTelemetryByAccountTrace(f.ctx, sqlc.ListRequestTelemetryByAccountTraceParams{
		AccountID: f.account, TraceID: trace, ReceivedFrom: ts(at.Add(-time.Hour)), ReceivedUntil: ts(at.Add(time.Hour)),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[pgtype.UUID]string{}
	for _, row := range rows {
		got[row.AppID] = row.Route
	}
	want := map[pgtype.UUID]string{f.app: "/newer", mustPgUUID(t, second.ID): "/second"}
	if len(rows) != 2 || got[f.app] != want[f.app] || got[mustPgUUID(t, second.ID)] != "/second" {
		t.Fatalf("rows by app = %v, want %v", got, want)
	}
}

func TestPgRequestTelemetryExecutionPaths(t *testing.T) {
	f := newTelemetryFixture(t)
	base := time.Now().UTC().Truncate(time.Minute)
	wake := uuid.NewString()
	boot := uuid.NewString()
	for _, sample := range []struct {
		path, wakeID, route, method string
		latency, wait, count        int32
		guest                       int32
	}{
		{"warm", "", "GET /a", "GET", 20, 0, 96, 0},
		{"warm", "", "GET /a", "GET", 900, 0, 4, -1},
		{"snapshot_restore", wake, "GET /a", "GET", 400, 300, 3, 60},
		{"snapshot_restore", wake, "GET /a", "GET", 600, 480, 8, 120},
		{"fresh_boot", boot, "GET /a", "GET", 950, 800, 1, -1},
		{"", "", "GET /a", "GET", 670, 0, 2, -1},
		{"fresh_boot", uuid.NewString(), "POST /a", "POST", 2000, 1800, 10, -1},
	} {
		params := sqlc.InsertRequestTelemetryParams{
			AccountID: f.account, AppID: f.app, DeploymentID: f.dep,
			Route: sample.route, Method: sample.method, Status: 200,
			ReceivedAt: ts(base), Count: sample.count, LatencyMs: sample.latency,
			ExecutionPath: sample.path, ExecutionWakeID: sample.wakeID, WakeWaitMs: sample.wait,
			Country: "__unknown__", UaFamily: "__unknown__", ReferrerHost: "__none__",
		}
		if sample.guest >= 0 {
			params.GuestRuntime, params.GuestOutcome, params.GuestDurationMs = "node22", "ok", sample.guest
		}
		if err := f.s.InsertRequestTelemetry(f.ctx, params); err != nil {
			t.Fatal(err)
		}
	}
	f.insert(t, telemetryRow{at: base, route: "GET /a", method: "GET", latency: 2500, count: 45, status: 200, deployment: uuid.NewString()})
	rows, err := f.s.RequestTelemetryExecutionPaths(f.ctx, sqlc.RequestTelemetryExecutionPathsParams{
		AccountID: f.account, AppID: f.app, DeploymentID: f.dep, ReceivedFrom: ts(base),
		ReceivedUntil: ts(base.Add(time.Minute)), Route: "GET /a", Method: "GET", BudgetMs: 500,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]sqlc.RequestTelemetryExecutionPathsRow{
		"warm":             {Path: "warm", Requests: 100, OverBudget: 4, P95Ms: 20, GuestMeasuredRequests: 96},
		"snapshot_restore": {Path: "snapshot_restore", Requests: 11, OverBudget: 8, P95Ms: 600, P95WakeWaitMs: 480, ObservedWakes: 1, ExampleWakeID: wake, WakeMeasuredRequests: 11, GuestMeasuredRequests: 11, P95GuestMs: 120},
		"fresh_boot":       {Path: "fresh_boot", Requests: 1, OverBudget: 1, P95Ms: 950, P95WakeWaitMs: 800, ObservedWakes: 1, ExampleWakeID: boot, WakeMeasuredRequests: 1},
		"unknown":          {Path: "unknown", Requests: 2, OverBudget: 2, P95Ms: 670},
	}
	if len(rows) != len(want) {
		t.Fatalf("got %+v", rows)
	}
	for _, row := range rows {
		for _, stage := range []struct {
			id    string
			count int64
		}{
			{row.ExampleWakeRequestID, row.WakeMeasuredRequests},
			{row.ExampleGuestRequestID, row.GuestMeasuredRequests},
		} {
			if stage.count == 0 {
				if stage.id != "" {
					t.Errorf("unmeasured stage had example %s", stage.id)
				}
				continue
			}
			example, err := f.s.GetRequestTelemetryByAppAndIdentifier(f.ctx, sqlc.GetRequestTelemetryByAppAndIdentifierParams{
				AppID: f.app, Identifier: stage.id, ReceivedFrom: ts(base), ReceivedUntil: ts(base.Add(time.Minute)),
			})
			if err != nil || example.DeploymentID != f.dep || example.Route != "GET /a" {
				t.Errorf("example %q lost its selected scope: %+v, %v", stage.id, example, err)
			}
		}
		row.ExampleWakeRequestID, row.ExampleGuestRequestID = "", ""
		if row != want[row.Path] {
			t.Errorf("got %+v, want %+v", row, want[row.Path])
		}
	}
}

func TestPgRequestTelemetrySlowRoutes(t *testing.T) {
	f := newTelemetryFixture(t)
	otherAccount := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	otherApp := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	base := time.Now().UTC().Truncate(time.Minute)
	wake := uuid.NewString()
	for _, row := range []struct {
		app, account                pgtype.UUID
		route, method, path, wakeID string
		ms, count                   int32
		offset                      time.Duration
	}{
		{f.app, f.account, "POST /checkout", "POST", "snapshot_restore", wake, 700, 132, 0},
		{f.app, f.account, "POST /checkout", "POST", "snapshot_restore", wake, 600, 8, 0},
		{f.app, f.account, "POST /checkout", "POST", "", "", 600, 40, 0},
		{f.app, f.account, "POST /checkout", "POST", "warm", "", 500, 120, 0},
		{f.app, f.account, "POST /checkout", "GET", "warm", "", 600, 10, 0},
		{f.app, f.account, "__route_other__", "POST", "", "", 1000, 1000, 0},
		{f.app, f.account, "POST /checkout", "POST", "warm", "", 900, 1000, time.Hour},
		{f.app, otherAccount, "POST /checkout", "POST", "warm", "", 900, 1000, 0},
		{otherApp, f.account, "POST /billing", "POST", "warm", "", 900, 1000, 0},
		{otherApp, otherAccount, "POST /billing", "POST", "warm", "", 900, 20, 0},
	} {
		if err := f.s.InsertRequestTelemetry(f.ctx, sqlc.InsertRequestTelemetryParams{
			AccountID: row.account, AppID: row.app, DeploymentID: f.dep,
			Route: row.route, Method: row.method, Status: 200, Count: row.count,
			ReceivedAt: ts(base.Add(row.offset)), LatencyMs: row.ms, ExecutionPath: row.path,
			ExecutionWakeID: row.wakeID, Country: "__unknown__", UaFamily: "__unknown__", ReferrerHost: "__none__",
		}); err != nil {
			t.Fatal(err)
		}
	}
	data, err := f.s.RequestTelemetrySlowRoutes(f.ctx, sqlc.RequestTelemetrySlowRoutesParams{
		AppIds: []pgtype.UUID{f.app, otherApp}, AccountIds: []pgtype.UUID{f.account, otherAccount},
		ReceivedFrom: ts(base), ReceivedUntil: ts(base.Add(time.Hour)), BudgetMs: 500,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 3 {
		t.Fatalf("expected 3 ranked routes, got %+v", data)
	}
	first := data[0]
	if first.Method != "POST" || first.OverBudget != 180 || first.Requests != 300 ||
		first.OverBudgetAfterWake != 140 || first.OverBudgetUnknown != 40 || first.ObservedWakes != 1 || first.RepresentedRequests != 330 {
		t.Fatalf("wrong checkout counts: %+v", first)
	}
	if data[1].AppID != otherApp.String() || data[1].OverBudget != 20 || data[2].Method != "GET" || data[2].OverBudget != 10 {
		t.Fatalf("wrong workspace ranking: %+v", data)
	}
}
