// adr: 1623
package debugcompare_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/debugcompare"
)

const sourceID = "11111111-1111-4111-8111-111111111111"
const targetID = "22222222-2222-4222-8222-222222222222"

func TestBuildRetainedComparison(t *testing.T) {
	now := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	for _, mode := range []string{"default", "explicit_latest", "historical", "duration_clamp", "anchored_clamp", "one_side", "empty", "source_failure", "target_failure"} {
		t.Run(mode, func(t *testing.T) {
			req := api.DebugCompareRequest{Source: sourceID, Mirror: targetID, Route: "/orders"}
			wantEnd := now.Add(-api.RequestAnalyticsSettleLag)
			wantStart := wantEnd.Add(-time.Hour)
			clamped := false
			switch mode {
			case "explicit_latest":
				req.Until = now.Format(time.RFC3339Nano)
				wantStart, wantEnd = now.Add(-time.Hour), now
			case "historical":
				req.Since, req.Until = "2h", now.Add(-time.Hour).Format(time.RFC3339Nano)
				wantStart, wantEnd = now.Add(-3*time.Hour), now.Add(-time.Hour)
			case "duration_clamp":
				req.Since = "7d"
				wantStart = now.Add(-3 * 24 * time.Hour)
				clamped = true
			case "anchored_clamp":
				req.Since, req.Until = "2d", now.Add(-2*24*time.Hour).Format(time.RFC3339Nano)
				wantStart, wantEnd = now.Add(-3*24*time.Hour), now.Add(-2*24*time.Hour)
				clamped = true
			}
			calls := 0
			out, problem := debugcompare.Build(t.Context(), "app-1", req, 3, now, func(ctx context.Context, dep string, start, end time.Time, route string) (map[string]debugcompare.Stats, error) {
				calls++
				if !start.Equal(wantStart) || !end.Equal(wantEnd) || route != "/orders" {
					t.Fatal("query did not use the exact effective window/filter")
				}
				if (calls == 1 && dep != sourceID) || (calls == 2 && dep != targetID) {
					t.Fatal("deployment order changed")
				}
				if mode == "source_failure" || mode == "target_failure" && calls == 2 {
					return nil, errors.New("private database error")
				}
				if mode == "empty" || mode == "one_side" && calls == 2 {
					return nil, nil
				}
				stats := debugcompare.Stats{P50: 0, P95: 50, P99: 100, N: 7}
				if dep == targetID {
					stats.ServerErrors = 2
					stats.SlowRequests = 3
				}
				return map[string]debugcompare.Stats{"/orders": stats}, nil
			}, nil)
			if mode == "source_failure" || mode == "target_failure" {
				if problem == nil || problem.Status != 503 || problem.Detail == "private database error" {
					t.Fatal("read failure was hidden or leaked")
				}
				return
			}
			if problem != nil || calls != 2 || out.AppID != "app-1" || out.RetentionClamped == nil || *out.RetentionClamped != clamped || out.Since != wantEnd.Sub(wantStart).String() || out.WindowStart != wantStart.Format(time.RFC3339Nano) || out.WindowEnd != wantEnd.Format(time.RFC3339Nano) || out.RouteFilter != "/orders" {
				t.Fatalf("comparison metadata: %+v %+v", out, problem)
			}
			if mode == "empty" {
				if out.Routes == nil || len(out.Routes) != 0 {
					t.Fatal("empty union was not an explicit empty array")
				}
				return
			}
			if len(out.Routes) != 1 || out.Routes[0].SourceN != 7 || out.Routes[0].SourceP50 != 0 {
				t.Fatal("weighted counts or observed zero latency lost")
			}
			row := out.Routes[0]
			if out.ServerErrorMinRequests != api.RouteHealthMinRequests || row.SourceServerErrors == nil || *row.SourceServerErrors != 0 {
				t.Fatalf("observed zero errors or threshold lost: %+v", out)
			}
			if out.SlowRequestThresholdMS != api.DebugSlowRequestThresholdMS || row.SourceSlowRequests == nil || *row.SourceSlowRequests != 0 {
				t.Fatalf("observed zero slow requests or threshold lost: %+v", out)
			}
			if mode == "one_side" {
				if row.MirrorN != 0 || row.MirrorP95 != 0 || row.MirrorServerErrors != nil || row.MirrorSlowRequests != nil {
					t.Fatalf("missing side synthesized evidence: %+v", row)
				}
			} else if row.MirrorServerErrors == nil || *row.MirrorServerErrors != 2 {
				t.Fatalf("target error count missing: %+v", row)
			} else if row.MirrorSlowRequests == nil || *row.MirrorSlowRequests != 3 {
				t.Fatalf("target slow-request count missing: %+v", row)
			}
		})
	}
}

func TestBuildRejectsInvalidWindowsBeforeReads(t *testing.T) {
	now := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	for _, mode := range []string{"source", "target", "nil_uuid", "zero", "negative", "malformed", "overflow_days", "invalid_until", "future_until", "expired_until", "partial_minute_until", "subminute_duration"} {
		t.Run(mode, func(t *testing.T) {
			req := api.DebugCompareRequest{Source: sourceID, Mirror: targetID}
			switch mode {
			case "partial_minute_until":
				req.Until = now.Add(-30 * time.Second).Format(time.RFC3339Nano)
			case "subminute_duration":
				req.Since = "30s"
			case "source":
				req.Source = "bad"
			case "target":
				req.Mirror = "bad"
			case "nil_uuid":
				req.Source = "00000000-0000-0000-0000-000000000000"
			case "zero":
				req.Since = "0h"
			case "negative":
				req.Since = "-1h"
			case "malformed":
				req.Since = "yesterday"
			case "overflow_days":
				req.Since = "999999999999d"
			case "invalid_until":
				req.Until = "bad"
			case "future_until":
				req.Until = now.Add(time.Second).Format(time.RFC3339Nano)
			case "expired_until":
				req.Until = now.Add(-3 * 24 * time.Hour).Format(time.RFC3339Nano)
			}
			_, problem := debugcompare.Build(t.Context(), "app-1", req, 3, now, func(context.Context, string, time.Time, time.Time, string) (map[string]debugcompare.Stats, error) {
				t.Fatal("invalid selection reached telemetry")
				return nil, nil
			}, nil)
			if problem == nil || problem.Status != 400 {
				t.Fatalf("expected validation: %+v", problem)
			}
		})
	}
}

func TestBuildUsesCompleteMinutesAfterRetention(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 3, 30, 0, time.UTC)
	wantEnd := now.Add(-api.RequestAnalyticsSettleLag).Truncate(time.Minute)
	wantStart := now.Add(-24 * time.Hour).Truncate(time.Minute).Add(time.Minute)
	req := api.DebugCompareRequest{Source: sourceID, Mirror: targetID, Since: "2d"}
	calls := 0
	out, problem := debugcompare.Build(t.Context(), "app-1", req, 1, now,
		func(_ context.Context, _ string, start, end time.Time, _ string) (map[string]debugcompare.Stats, error) {
			calls++
			if !start.Equal(wantStart) || !end.Equal(wantEnd) {
				t.Fatalf("queried [%s, %s), want [%s, %s)", start, end, wantStart, wantEnd)
			}
			return nil, nil
		}, nil)
	if problem != nil || calls != 2 || out.WindowStart != wantStart.Format(time.RFC3339) ||
		out.WindowEnd != wantEnd.Format(time.RFC3339) || out.RetentionClamped == nil || !*out.RetentionClamped {
		t.Fatalf("wrong window evidence: %+v, %+v", out, problem)
	}
}
