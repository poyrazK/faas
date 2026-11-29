package analyticsrollup

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/requestanalytics"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestExecutionPathHistoryDistinguishesMixFromRestoreLatency(t *testing.T) {
	from := time.Date(2026, 11, 25, 6, 0, 0, 0, time.UTC)
	until := from.Add(48 * time.Hour)
	for _, tt := range []struct {
		name            string
		beforeWarm      int64
		beforeRestoreMS int
		beforeP95       int
		beforeBreach    int64
	}{
		{name: "more restores", beforeWarm: 960, beforeRestoreMS: 600, beforeP95: 595, beforeBreach: 40},
		{name: "slower restores", beforeWarm: 920, beforeRestoreMS: 100, beforeP95: 100},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// Split each day across disjoint hours to require merging the
			// histograms. The overall p95 moves 100 ms to 538 ms in both cases.
			rows := []sqlc.RequestAnalyticsExecutionPathHoursRow{
				historyRow(from, "route", tt.beforeWarm, 100),
				historyRow(from, "route_path_warm", tt.beforeWarm, 100),
				historyRow(from.Add(time.Hour), "route", 1000-tt.beforeWarm, tt.beforeRestoreMS),
				historyRow(from.Add(time.Hour), "route_path_snapshot_restore", 1000-tt.beforeWarm, tt.beforeRestoreMS),
				historyRow(from.Add(24*time.Hour), "route", 920, 100),
				historyRow(from.Add(24*time.Hour), "route_path_warm", 920, 100),
				historyRow(from.Add(25*time.Hour), "route", 80, 600),
				historyRow(from.Add(25*time.Hour), "route_path_snapshot_restore", 80, 600),
			}
			out := ExecutionPathHistory(rows, from, until, 500)
			if *out.Previous.Total.P95MS != 100 || *out.Current.Total.P95MS != 538 {
				t.Fatalf("route p95 = %d to %d", *out.Previous.Total.P95MS, *out.Current.Total.P95MS)
			}
			before, after := out.Previous.Paths[historyRestore-1], out.Current.Paths[historyRestore-1]
			if before.Requests != 1000-tt.beforeWarm || *before.P95MS != tt.beforeP95 || before.OverBudgetMin != tt.beforeBreach {
				t.Fatalf("previous restore stats = %+v", before)
			}
			if after.Requests != 80 || *after.P95MS != 595 || after.OverBudgetMin != 80 || after.OverBudgetMax != 80 {
				t.Fatalf("latest restore stats = %+v", after)
			}
			if out.Previous.Total.Requests != 1000 || out.Current.Total.Requests != 1000 ||
				!out.Previous.PathCoverageComplete || !out.Current.PathCoverageComplete {
				t.Fatalf("route totals or coverage do not reconcile: %+v %+v", out.Previous, out.Current)
			}
			if out.FirstObservedHour == nil || !out.FirstObservedHour.Equal(from) || len(out.Hours) != 48 {
				t.Fatalf("wrong hourly timeline: first=%v, hours=%d", out.FirstObservedHour, len(out.Hours))
			}
		})
	}
}

func TestExecutionPathHistoryKeepsCoverageAndBudgetUncertainty(t *testing.T) {
	from := time.Date(2026, 11, 25, 6, 0, 0, 0, time.UTC)
	until := from.Add(48 * time.Hour)
	later := from.Add(time.Hour)
	rows := []sqlc.RequestAnalyticsExecutionPathHoursRow{
		historyRow(from, "route", 3, 580),
		historyRow(from, "route_path_unknown", 1, 580),
		historyRow(later, "route", 1, 530),
		historyRow(later, "route_path_warm", 3, 530),
	}
	out := ExecutionPathHistory(rows, from, until, 550)
	if out.Previous.PathCoverageComplete || out.Previous.PathRequests != 4 || out.Previous.Total.Requests != 4 {
		t.Fatal("opposite hourly mismatches cancel in totals but must still signal incomplete coverage")
	}
	unknown := out.Previous.Paths[historyUnknown-1]
	if unknown.Requests != 1 || unknown.OverBudgetMin != 0 || unknown.OverBudgetMax != 1 {
		t.Fatalf("explicit unknown path and ambiguous budget bucket must remain visible: %+v", unknown)
	}
	if out.Previous.Total.OverBudgetMin != 0 || out.Previous.Total.OverBudgetMax != 4 {
		t.Fatalf("route budget bounds = %+v", out.Previous.Total)
	}
}

func TestExecutionPathHistoryBoundsRespectRetentionAndSettlement(t *testing.T) {
	now := time.Date(2026, 11, 27, 6, 1, 0, 0, time.UTC)
	from, until := ExecutionPathHistoryBounds(now, 3*24*time.Hour)
	if !until.Equal(now.Truncate(time.Hour).Add(-time.Hour)) || !from.Equal(now.Add(-71*time.Hour).Truncate(time.Hour)) {
		t.Fatalf("retained hours = [%v, %v)", from, until)
	}
	from, until = ExecutionPathHistoryBounds(now, 14*24*time.Hour)
	if until.Sub(from) != 7*24*time.Hour {
		t.Fatalf("Scale lookback = %v, want 168 hours", until.Sub(from))
	}
}

func historyRow(hour time.Time, kind string, requests int64, latency int) sqlc.RequestAnalyticsExecutionPathHoursRow {
	histogram := make([]int64, api.RequestAnalyticsLatencyBuckets)
	histogram[requestanalytics.LatencyBucket(latency)] = requests
	return sqlc.RequestAnalyticsExecutionPathHoursRow{
		BucketStart: state.NewPgtypeTime(hour), DimensionKind: kind, Requests: requests,
		LatencyMaxMs: int32(latency), LatencyHist: histogram,
	}
}
