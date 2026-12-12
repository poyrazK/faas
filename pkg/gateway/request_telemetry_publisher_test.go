// request_telemetry_publisher_test.go — table-driven tests for the
// PR-B collapseRequestTelemetry aggregate.
// adr: 127
//
// The PR-A pass-through behavior is gone: every row drained from the
// recorder is now collapsed by
// (app_id, deployment_id, route, method, status, dimensions, cold_boot,
// minute_bucket, latency_bucket) into one row with Count = the number
// of originals that folded into the bucket. These tests pin the shape:
//
//   - 1000 rows in one latency bucket → 1 collapsed row with Count=1000
//   - 2 distinct routes → 2 collapsed rows with Count=100 each
//   - rows straddling a minute boundary DO NOT fold together
//   - latency buckets preserve distinct portions of the distribution
//   - warm and cold-boot rows never share a bucket, preserving cold samples
//   - TraceID: first non-empty wins
//   - ReceivedAt is truncated to the minute bucket boundary
//   - Count is clamped to >= 1 (defends against recorder-side bugs
//     that leave Count=0; the schema CHECK rejects 0 with SQLSTATE
//     23514)
//
// These tests live in package gateway so they can exercise the
// unexported collapse function directly without spinning the
// publisher goroutine.

package gateway

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// makeCollapseRow is the test-side row factory for collapse tests.
// All UUIDs default to stable test values so table-driven cases
// can mix-and-match keys. (Named makeCollapseRow to avoid collision
// with the existing makeRow helper in request_telemetry_test.go
// which has a different signature.)
func makeCollapseRow(accountID, appID, deployID uuid.UUID, route, method string, status, latencyMS int, coldBoot bool, traceID string, ts time.Time) RequestTelemetryRow {
	return RequestTelemetryRow{
		AccountID:    accountID,
		AppID:        appID,
		DeploymentID: deployID,
		Route:        route,
		Method:       method,
		Status:       status,
		LatencyMS:    latencyMS,
		ColdBoot:     coldBoot,
		TraceID:      traceID,
		ReceivedAt:   ts,
		Count:        1,
	}
}

func TestCollapseRequestTelemetry_BulkFoldsIntoOneBucket(t *testing.T) {
	t.Parallel()
	appID := uuid.New()
	deployID := uuid.New()
	accountID := uuid.New()
	// All 1000 rows land in the same minute and latency bucket.
	base := time.Date(2026, 8, 24, 18, 42, 7, 0, time.UTC)
	rows := make([]RequestTelemetryRow, 1000)
	for i := range rows {
		rows[i] = makeCollapseRow(accountID, appID, deployID,
			"GET /v1/checkout/{id}", "GET", 200, 12+i%5, false,
			"trace"+uuid.NewString()[:8], base.Add(time.Duration(i)*time.Millisecond))
	}

	collapsed := collapseRequestTelemetry(rows)
	if got, want := len(collapsed), 1; got != want {
		t.Fatalf("len(collapsed) = %d, want %d", got, want)
	}
	if got, want := collapsed[0].Count, 1000; got != want {
		t.Errorf("Count = %d, want %d", got, want)
	}
	if got, want := collapsed[0].LatencyMS, 20; got != want {
		t.Errorf("LatencyMS = %d, want %d (latency bucket upper bound)", got, want)
	}
	if collapsed[0].ColdBoot {
		t.Errorf("ColdBoot = true, want false (no cold row in bucket)")
	}
	// ReceivedAt truncated to the minute boundary.
	if got, want := collapsed[0].ReceivedAt, base.Truncate(time.Minute); got != want {
		t.Errorf("ReceivedAt = %v, want %v", got, want)
	}
}

func TestCollapseRequestTelemetrySeparatesOutboxedAndLegacyUsage(t *testing.T) {
	row := makeCollapseRow(uuid.New(), uuid.New(), uuid.New(), "GET /v1/items", "GET", 200, 10, false, "", time.Now().UTC())
	newRow := row
	newRow.EventID = uuid.New()
	newRow.UsageOutboxed = true
	collapsed := collapseRequestTelemetry([]RequestTelemetryRow{row, newRow})
	if len(collapsed) != 2 {
		t.Fatalf("collapsed=%d, want separate accounting sources", len(collapsed))
	}
}

func TestCollapseRequestTelemetryPreservesAdmissionMinute(t *testing.T) {
	finished := time.Date(2026, 12, 3, 11, 12, 4, 0, time.UTC)
	late := makeCollapseRow(uuid.New(), uuid.New(), uuid.New(), "GET /checkout", "GET", 200, 20, false, "", finished)
	late.AdmittedMinute = finished.Add(-time.Minute).Truncate(time.Minute)
	quick := late
	quick.AdmittedMinute = finished.Truncate(time.Minute)
	rows := collapseRequestTelemetry([]RequestTelemetryRow{late, quick, late})
	if len(rows) != 2 || rows[0].Count != 2 || rows[1].Count != 1 ||
		!rows[0].AdmittedMinute.Equal(late.AdmittedMinute) || !rows[1].AdmittedMinute.Equal(quick.AdmittedMinute) ||
		!rows[0].ReceivedAt.Equal(finished.Truncate(time.Minute)) || !rows[1].ReceivedAt.Equal(rows[0].ReceivedAt) {
		t.Fatalf("completion-minute aggregation lost distinct admission cohorts: %+v", rows)
	}
}

func TestCollapseRequestTelemetrySeparatesConsumers(t *testing.T) {
	t.Parallel()
	accountID, appID, deploymentID := uuid.New(), uuid.New(), uuid.New()
	base := time.Date(2026, 8, 24, 18, 42, 0, 0, time.UTC)
	consumerA, consumerB := uuid.NewString(), uuid.NewString()
	rows := []RequestTelemetryRow{
		makeCollapseRow(accountID, appID, deploymentID, "GET /v1/usage", "GET", 200, 20, false, "", base),
		makeCollapseRow(accountID, appID, deploymentID, "GET /v1/usage", "GET", 200, 20, false, "", base.Add(time.Second)),
		makeCollapseRow(accountID, appID, deploymentID, "GET /v1/usage", "GET", 200, 20, false, "", base.Add(2*time.Second)),
	}
	rows[0].ConsumerID = consumerA
	rows[1].ConsumerID = consumerA
	rows[2].ConsumerID = consumerB

	collapsed := collapseRequestTelemetry(rows)
	if len(collapsed) != 2 {
		t.Fatalf("len(collapsed) = %d, want 2 consumer buckets", len(collapsed))
	}
	counts := map[string]int{}
	for _, row := range collapsed {
		counts[row.ConsumerID] = row.Count
	}
	if counts[consumerA] != 2 || counts[consumerB] != 1 {
		t.Fatalf("consumer counts = %#v, want %s=2 and %s=1", counts, consumerA, consumerB)
	}
}

func TestCollapseRequestTelemetrySeparatesTenantLinkTransition(t *testing.T) {
	accountID, appID, deploymentID := uuid.New(), uuid.New(), uuid.New()
	minute := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	consumer := uuid.NewString()
	rows := []RequestTelemetryRow{
		makeCollapseRow(accountID, appID, deploymentID, "GET /v1/usage", "GET", 200, 20, false, "", minute),
		makeCollapseRow(accountID, appID, deploymentID, "GET /v1/usage", "GET", 200, 20, false, "", minute.Add(time.Second)),
	}
	rows[0].ConsumerID, rows[1].ConsumerID = consumer, consumer
	rows[1].PlatformTenantID = uuid.NewString()
	got := collapseRequestTelemetry(rows)
	if len(got) != 2 || got[0].Count != 1 || got[1].Count != 1 {
		t.Fatalf("link transition collapsed across tenant boundary: %+v", got)
	}
}

// adr: 239
func TestCollapseRequestTelemetrySeparatesTenantSurfaces(t *testing.T) {
	accountID, appID, deploymentID := uuid.New(), uuid.New(), uuid.New()
	minute := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	first := makeCollapseRow(accountID, appID, deploymentID, "GET /", "GET", 200, 20, false, "", minute)
	first.PlatformTenantID = uuid.NewString()
	first.PlatformTenantSurfaceID = uuid.NewString()
	second := first
	second.EventID = uuid.New()
	second.PlatformTenantSurfaceID = uuid.NewString()
	got := collapseRequestTelemetry([]RequestTelemetryRow{first, second})
	if len(got) != 2 || got[0].Count != 1 || got[1].Count != 1 {
		t.Fatalf("surface rows collapsed across host binding: %+v", got)
	}
}

func TestCollapseRequestTelemetry_PreservesLatencyDistribution(t *testing.T) {
	t.Parallel()
	appID := uuid.New()
	deployID := uuid.New()
	accountID := uuid.New()
	base := time.Date(2026, 8, 24, 18, 42, 0, 0, time.UTC)
	rows := make([]RequestTelemetryRow, 0, 100)
	for i := 0; i < 95; i++ {
		rows = append(rows, makeCollapseRow(accountID, appID, deployID,
			"GET /v1/foo", "GET", 200, 20, false, "", base))
	}
	for i := 0; i < 5; i++ {
		rows = append(rows, makeCollapseRow(accountID, appID, deployID,
			"GET /v1/foo", "GET", 200, 800, false, "", base))
	}

	collapsed := collapseRequestTelemetry(rows)
	if got, want := len(collapsed), 2; got != want {
		t.Fatalf("len(collapsed) = %d, want %d latency buckets", got, want)
	}
	counts := make(map[int]int)
	for _, row := range collapsed {
		counts[row.LatencyMS] = row.Count
	}
	if got, want := counts[20], 95; got != want {
		t.Errorf("20ms bucket count = %d, want %d", got, want)
	}
	if got, want := counts[800], 5; got != want {
		t.Errorf("800ms bucket count = %d, want %d", got, want)
	}
}

func TestCollapseRequestTelemetry_PreservesGuestOutcomes(t *testing.T) {
	t.Parallel()
	appID := uuid.New()
	deployID := uuid.New()
	accountID := uuid.New()
	base := time.Date(2026, 8, 24, 18, 42, 0, 0, time.UTC)
	rows := []RequestTelemetryRow{
		{AccountID: accountID, AppID: appID, DeploymentID: deployID, Route: "GET /v1/foo", Method: "GET", Status: 200, LatencyMS: 40, GuestDurationMS: 12, GuestRuntime: "node22", GuestOutcome: "ok", ReceivedAt: base, Count: 1},
		{AccountID: accountID, AppID: appID, DeploymentID: deployID, Route: "GET /v1/foo", Method: "GET", Status: 200, LatencyMS: 40, GuestDurationMS: 12, GuestRuntime: "node22", GuestOutcome: "http_error", GuestErrorClass: "http_5xx", ReceivedAt: base, Count: 1},
	}
	collapsed := collapseRequestTelemetry(rows)
	if got, want := len(collapsed), 2; got != want {
		t.Fatalf("len(collapsed) = %d, want %d", got, want)
	}
	if collapsed[0].GuestOutcome != "ok" || collapsed[1].GuestOutcome != "http_error" {
		t.Fatalf("guest outcomes collapsed incorrectly: %+v", collapsed)
	}
}

func TestCollapseRequestTelemetry_PreservesMeasuredGuestResourceBuckets(t *testing.T) {
	appID, deployID, accountID := uuid.New(), uuid.New(), uuid.New()
	base := time.Date(2026, 8, 24, 18, 42, 0, 0, time.UTC)
	rows := []RequestTelemetryRow{
		{AccountID: accountID, AppID: appID, DeploymentID: deployID, Route: "GET /users", Method: "GET", Status: 200, LatencyMS: 20, GuestCPUTimeMS: 3, GuestPeakRSSMB: 64, GuestResourceUsageAvailable: true, ReceivedAt: base, Count: 1},
		{AccountID: accountID, AppID: appID, DeploymentID: deployID, Route: "GET /users", Method: "GET", Status: 200, LatencyMS: 20, GuestCPUTimeMS: 101, GuestPeakRSSMB: 65, GuestResourceUsageAvailable: true, ReceivedAt: base, Count: 1},
		{AccountID: accountID, AppID: appID, DeploymentID: deployID, Route: "GET /users", Method: "GET", Status: 200, LatencyMS: 20, ReceivedAt: base, Count: 1},
	}
	collapsed := collapseRequestTelemetry(rows)
	if len(collapsed) != 3 {
		t.Fatalf("collapsed rows = %d, want distinct unavailable and measured CPU buckets: %+v", len(collapsed), collapsed)
	}
	measured := map[int]int{}
	unavailable := false
	for _, row := range collapsed {
		if !row.GuestResourceUsageAvailable {
			unavailable = true
			continue
		}
		measured[row.GuestCPUTimeMS] = row.GuestPeakRSSMB
	}
	if !unavailable || measured[3] != 64 || measured[105] != 80 {
		t.Fatalf("resource buckets = measured:%v unavailable:%t", measured, unavailable)
	}
}

func TestRequestTelemetryMemoryBucketUpperBound(t *testing.T) {
	cases := []struct{ input, want int }{{0, 0}, {1, 4}, {64, 64}, {65, 80}, {256, 256}, {257, 320}, {1024, 1024}, {1025, 1280}}
	for _, tc := range cases {
		if got := requestTelemetryMemoryBucketUpperBound(tc.input); got != tc.want {
			t.Errorf("requestTelemetryMemoryBucketUpperBound(%d) = %d, want %d", tc.input, got, tc.want)
		}
	}
}

func TestRequestTelemetryCPUTimeBucketUpperBound(t *testing.T) {
	cases := []struct{ input, want int }{{0, 0}, {1, 1}, {100, 100}, {101, 105}, {500, 500}, {501, 525}, {2_000, 2_000}, {2_001, 2_100}}
	for _, tc := range cases {
		if got := requestTelemetryCPUTimeBucketUpperBound(tc.input); got != tc.want {
			t.Errorf("requestTelemetryCPUTimeBucketUpperBound(%d) = %d, want %d", tc.input, got, tc.want)
		}
	}
}

func TestRequestTelemetryLatencyBucketUpperBound(t *testing.T) {
	t.Parallel()
	cases := []struct {
		latency, want int
	}{
		{0, 0},
		{1, 10},
		{10, 10},
		{11, 20},
		{999, 1_000},
		{1_001, 1_050},
		{5_001, 5_250},
		{10_001, 11_000},
		{30_001, 35_000},
	}
	for _, tc := range cases {
		if got := requestTelemetryLatencyBucketUpperBound(tc.latency); got != tc.want {
			t.Errorf("requestTelemetryLatencyBucketUpperBound(%d) = %d, want %d", tc.latency, got, tc.want)
		}
	}
}

func TestCollapseRequestTelemetry_LatencyCardinalityIsBounded(t *testing.T) {
	t.Parallel()
	appID := uuid.New()
	deployID := uuid.New()
	accountID := uuid.New()
	base := time.Date(2026, 8, 24, 18, 42, 0, 0, time.UTC)
	rows := make([]RequestTelemetryRow, 60_000)
	for i := range rows {
		rows[i] = makeCollapseRow(accountID, appID, deployID,
			"GET /v1/foo", "GET", 200, i, false, "", base)
	}

	collapsed := collapseRequestTelemetry(rows)
	// A full minute of millisecond values must not become one row per
	// request. The configured bucket schedule has fewer than 250 possible
	// representatives over this range.
	if len(collapsed) >= 250 {
		t.Fatalf("len(collapsed) = %d, want fewer than 250 bounded latency buckets", len(collapsed))
	}
	var represented int
	for _, row := range collapsed {
		represented += row.Count
	}
	if represented != len(rows) {
		t.Fatalf("represented request count = %d, want %d", represented, len(rows))
	}
}

// adr: 127 — amendment 2026-10-31: server errors and requests to apps with
// in-guest tracing keep a bounded number of exact rows per bucket (own trace,
// time, latency) so a request ID resolves to its request and its guest spans
// have a row; the rest fold as before and Count totals are unchanged.
func TestCollapseRequestTelemetry_KeepsBoundedExactSamples(t *testing.T) {
	t.Parallel()
	accountID, appID, deployID := uuid.New(), uuid.New(), uuid.New()
	base := time.Date(2026, 10, 31, 12, 0, 7, 0, time.UTC)
	var rows []RequestTelemetryRow
	for i := range 12 {
		row := makeCollapseRow(accountID, appID, deployID, "GET /checkout", "GET", 500, 13, false,
			fmt.Sprintf("%032x", i+1), base.Add(time.Duration(i)*time.Millisecond))
		row.exactSample = true
		row.PublicRequestID = fmt.Sprintf("public-%d", i)
		row.SubjectHash = api.SubjectHash(fmt.Sprintf("user-%d", i))
		rows = append(rows, row)
	}
	for i := range 4 {
		row := makeCollapseRow(accountID, appID, deployID, "GET /checkout", "GET", 200, 13, false,
			fmt.Sprintf("%032x", 100+i), base.Add(time.Duration(i)*time.Millisecond))
		row.SubjectHash = api.SubjectHash("user-200")
		rows = append(rows, row)
	}

	collapsed := collapseRequestTelemetry(rows)
	var exact, folded []RequestTelemetryRow
	total := 0
	for _, row := range collapsed {
		total += row.Count
		if row.Count == 1 && row.Status == 500 && row.ReceivedAt != base.Truncate(time.Minute) {
			exact = append(exact, row)
		} else {
			folded = append(folded, row)
		}
	}
	if total != 16 {
		t.Fatalf("counts sum to %d, want 16: %+v", total, collapsed)
	}
	if len(exact) != requestTelemetryExactPerBucket {
		t.Fatalf("exact rows = %d, want %d", len(exact), requestTelemetryExactPerBucket)
	}
	for i, row := range exact {
		// ADR-20261209093623 slice 3c: an exact row keeps its user.
		if row.SubjectHash != api.SubjectHash(fmt.Sprintf("user-%d", i)) {
			t.Fatalf("exact row %d subject hash = %q", i, row.SubjectHash)
		}
		if row.PublicRequestID != fmt.Sprintf("public-%d", i) || row.TraceID != fmt.Sprintf("%032x", i+1) || row.LatencyMS != 13 || !row.ReceivedAt.Equal(base.Add(time.Duration(i)*time.Millisecond)) {
			t.Fatalf("exact row %d = trace %s latency %d at %v; want its own trace, exact latency and time", i, row.TraceID, row.LatencyMS, row.ReceivedAt)
		}
	}
	// The remaining 7 errors fold into one bucket row; the 200s are not
	// exact samples and fold into their own.
	if len(folded) != 2 || folded[0].Status != 500 || folded[0].Count != 12-requestTelemetryExactPerBucket || folded[1].Count != 4 || folded[0].PublicRequestID != "" || folded[1].PublicRequestID != "" ||
		folded[0].SubjectHash != "" || folded[1].SubjectHash != "" {
		t.Fatalf("folded rows = %+v", folded)
	}
}

func TestCollapseRequestTelemetry_DistinctRoutesDoNotFold(t *testing.T) {
	t.Parallel()
	appID := uuid.New()
	deployID := uuid.New()
	accountID := uuid.New()
	base := time.Date(2026, 8, 24, 18, 42, 7, 0, time.UTC)
	var rows []RequestTelemetryRow
	for i := 0; i < 100; i++ {
		rows = append(rows, makeCollapseRow(accountID, appID, deployID,
			"GET /v1/checkout/{id}", "GET", 200, 12, false, "",
			base.Add(time.Duration(i)*time.Millisecond)))
	}
	for i := 0; i < 100; i++ {
		rows = append(rows, makeCollapseRow(accountID, appID, deployID,
			"POST /v1/login", "POST", 200, 18, false, "",
			base.Add(time.Duration(i)*time.Millisecond)))
	}

	collapsed := collapseRequestTelemetry(rows)
	if got, want := len(collapsed), 2; got != want {
		t.Fatalf("len(collapsed) = %d, want %d", got, want)
	}
	// Both should have Count=100.
	for i, row := range collapsed {
		if got, want := row.Count, 100; got != want {
			t.Errorf("collapsed[%d].Count = %d, want %d", i, got, want)
		}
	}
}

func TestCollapseRequestTelemetry_MinuteBoundarySplitsBuckets(t *testing.T) {
	t.Parallel()
	appID := uuid.New()
	deployID := uuid.New()
	accountID := uuid.New()
	// Two rows 30 seconds apart but in different minutes —
	// they MUST fold into separate buckets.
	t0 := time.Date(2026, 8, 24, 18, 42, 7, 0, time.UTC)
	t1 := time.Date(2026, 8, 24, 18, 43, 7, 0, time.UTC)
	rows := []RequestTelemetryRow{
		makeCollapseRow(accountID, appID, deployID, "GET /v1/foo", "GET", 200, 12, false, "", t0),
		makeCollapseRow(accountID, appID, deployID, "GET /v1/foo", "GET", 200, 18, false, "", t1),
	}

	collapsed := collapseRequestTelemetry(rows)
	if got, want := len(collapsed), 2; got != want {
		t.Fatalf("len(collapsed) = %d, want %d", got, want)
	}
}

func TestCollapseRequestTelemetrySeparatesColdBootState(t *testing.T) {
	t.Parallel()
	appID := uuid.New()
	deployID := uuid.New()
	accountID := uuid.New()
	base := time.Date(2026, 8, 24, 18, 42, 0, 0, time.UTC)
	// 5 rows: first 4 warm, last 1 cold.
	var rows []RequestTelemetryRow
	for i := 0; i < 4; i++ {
		rows = append(rows, makeCollapseRow(accountID, appID, deployID,
			"GET /v1/foo", "GET", 200, 12, false, "", base))
	}
	rows = append(rows, makeCollapseRow(accountID, appID, deployID,
		"GET /v1/foo", "GET", 200, 12, true, "", base))

	collapsed := collapseRequestTelemetry(rows)
	if got, want := len(collapsed), 2; got != want {
		t.Fatalf("len(collapsed) = %d, want %d", got, want)
	}
	if collapsed[0].ColdBoot || collapsed[0].Count != 4 {
		t.Errorf("warm bucket = cold:%v count:%d, want false/4", collapsed[0].ColdBoot, collapsed[0].Count)
	}
	if !collapsed[1].ColdBoot || collapsed[1].Count != 1 {
		t.Errorf("cold bucket = cold:%v count:%d, want true/1", collapsed[1].ColdBoot, collapsed[1].Count)
	}
}

func TestCollapseRequestTelemetry_TraceIDFirstNonEmpty(t *testing.T) {
	t.Parallel()
	appID := uuid.New()
	deployID := uuid.New()
	accountID := uuid.New()
	base := time.Date(2026, 8, 24, 18, 42, 0, 0, time.UTC)
	// First 3 rows have empty trace_id; 4th row has one. The
	// aggregate should carry the 4th row's trace_id (first
	// non-empty in iteration order).
	rows := []RequestTelemetryRow{
		makeCollapseRow(accountID, appID, deployID, "GET /v1/foo", "GET", 200, 12, false, "", base),
		makeCollapseRow(accountID, appID, deployID, "GET /v1/foo", "GET", 200, 12, false, "", base),
		makeCollapseRow(accountID, appID, deployID, "GET /v1/foo", "GET", 200, 12, false, "", base),
		makeCollapseRow(accountID, appID, deployID, "GET /v1/foo", "GET", 200, 12, false, "trace-abc", base),
	}

	collapsed := collapseRequestTelemetry(rows)
	if got, want := collapsed[0].TraceID, "trace-abc"; got != want {
		t.Errorf("TraceID = %q, want %q (first non-empty wins)", got, want)
	}
}

func TestCollapseRequestTelemetry_InstanceIDIsRepresentative(t *testing.T) {
	t.Parallel()
	appID := uuid.New()
	deployID := uuid.New()
	accountID := uuid.New()
	base := time.Date(2026, 8, 24, 18, 42, 0, 0, time.UTC)
	rows := []RequestTelemetryRow{
		makeCollapseRow(accountID, appID, deployID, "GET /v1/foo", "GET", 200, 12, false, "", base),
		makeCollapseRow(accountID, appID, deployID, "GET /v1/foo", "GET", 200, 12, false, "", base.Add(time.Second)),
	}
	rows[0].InstanceID = "instance-a"
	rows[1].InstanceID = "instance-b"
	collapsed := collapseRequestTelemetry(rows)
	if len(collapsed) != 1 {
		t.Fatalf("len(collapsed) = %d, want 1", len(collapsed))
	}
	if collapsed[0].InstanceID != "" {
		t.Fatalf("InstanceID = %q, want empty for an ambiguous aggregate", collapsed[0].InstanceID)
	}
}

func TestCollapseRequestTelemetry_CountClampedToAtLeastOne(t *testing.T) {
	t.Parallel()
	appID := uuid.New()
	deployID := uuid.New()
	accountID := uuid.New()
	base := time.Date(2026, 8, 24, 18, 42, 0, 0, time.UTC)
	// A row with Count=0 (recorder-side bug surface) must clamp
	// to 1 at collapse time. The schema CHECK rejects 0; the
	// collapse is the last line of defense.
	row := makeCollapseRow(accountID, appID, deployID,
		"GET /v1/foo", "GET", 200, 12, false, "", base)
	row.Count = 0

	collapsed := collapseRequestTelemetry([]RequestTelemetryRow{row})
	if got, want := collapsed[0].Count, 1; got != want {
		t.Errorf("Count = %d, want %d (clamped to >= 1)", got, want)
	}
}

func TestCollapseRequestTelemetry_NilInputReturnsNil(t *testing.T) {
	t.Parallel()
	if got := collapseRequestTelemetry(nil); got != nil {
		t.Errorf("collapseRequestTelemetry(nil) = %v, want nil", got)
	}
}
