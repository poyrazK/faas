// Package debugcompare composes read-only retained deployment distributions.
package debugcompare

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type Stats struct {
	P50          int
	P95          int
	P99          int
	N            int64
	ServerErrors int64
	SlowRequests int64
}

type Fetch func(context.Context, string, time.Time, time.Time, string) (map[string]Stats, error)

type ResolveCutover func(context.Context, string, string) (time.Time, *api.Problem)

// Build uses one captured clock for both reads.
// The two sequential distributions are observations, not an atomic snapshot.
func Build(ctx context.Context, appID string, req api.DebugCompareRequest, retentionDays int, now time.Time, fetch Fetch, resolve ResolveCutover) (api.DebugCompareResponse, *api.Problem) {
	out, sourceWindow, mirrorWindow, problem := selection(ctx, appID, req, retentionDays, now, resolve)
	if problem != nil {
		return out, problem
	}
	return readStats(ctx, out, sourceWindow, mirrorWindow, fetch)
}

func readStats(ctx context.Context, out api.DebugCompareResponse, sourceWindow, mirrorWindow bounds, fetch Fetch) (api.DebugCompareResponse, *api.Problem) {
	source, err := fetch(ctx, out.Source, sourceWindow.start, sourceWindow.end, out.RouteFilter)
	if err != nil {
		return out, api.ErrCapacity("compare source")
	}
	mirror, err := fetch(ctx, out.Mirror, mirrorWindow.start, mirrorWindow.end, out.RouteFilter)
	if err != nil {
		return out, api.ErrCapacity("compare mirror")
	}
	out.Routes = merge(source, mirror)
	out.ServerErrorMinRequests = api.RouteHealthMinRequests
	out.SlowRequestThresholdMS = api.DebugSlowRequestThresholdMS
	return out, nil
}

type bounds struct {
	start time.Time
	end   time.Time
}

func selection(ctx context.Context, appID string, req api.DebugCompareRequest, retentionDays int, now time.Time, resolve ResolveCutover) (api.DebugCompareResponse, bounds, bounds, *api.Problem) {
	out := api.DebugCompareResponse{AppID: appID, Source: req.Source, Mirror: req.Mirror, RouteFilter: req.Route}
	source, sourceErr := uuid.Parse(req.Source)
	mirror, mirrorErr := uuid.Parse(req.Mirror)
	if sourceErr != nil || mirrorErr != nil || source == uuid.Nil || mirror == uuid.Nil {
		return out, bounds{}, bounds{}, api.ErrValidation("source and mirror must be nonzero deployment ids")
	}
	out.Source, out.Mirror = source.String(), mirror.String()
	if req.Windows != nil {
		before, after, problem := selectSavedComparison(ctx, &out, req, retentionDays, now, resolve)
		return out, before, after, problem
	}
	if req.BeforeAfter != nil {
		if source == mirror || req.Until != "" {
			return out, bounds{}, bounds{}, api.ErrValidation("before_after requires distinct deployments and replaces until")
		}
		before, after, problem := selectBeforeAfter(ctx, &out, req, retentionDays, now, resolve)
		return out, before, after, problem
	}
	window, clamped, problem := sharedWindow(req, retentionDays, now)
	if problem != nil {
		return out, bounds{}, bounds{}, problem
	}
	setSharedWindow(&out, window, clamped)
	return out, window, window, nil
}

func setSharedWindow(out *api.DebugCompareResponse, window bounds, clamped bool) {
	out.Since = window.end.Sub(window.start).String()
	out.WindowStart, out.WindowEnd = window.start.UTC().Format(time.RFC3339Nano), window.end.UTC().Format(time.RFC3339Nano)
	out.RetentionClamped = &clamped
}

func sharedWindow(req api.DebugCompareRequest, retentionDays int, now time.Time) (bounds, bool, *api.Problem) {
	duration, ok := lookback(req.Since)
	if !ok {
		return bounds{}, false, api.ErrValidation("since must be a positive duration or whole days")
	}
	end := now.UTC().Add(-api.RequestAnalyticsSettleLag).Truncate(time.Minute)
	if req.Until != "" {
		var err error
		end, err = time.Parse(time.RFC3339Nano, req.Until)
		if err != nil || end.After(now) || !isCompleteMinute(end) {
			return bounds{}, false, api.ErrValidation("until must be an RFC3339 minute boundary at or before now")
		}
	}
	return retainedWindow(bounds{start: end.Add(-duration), end: end}, retentionDays, now, "comparison")
}

func retainedWindow(window bounds, retentionDays int, now time.Time, label string) (bounds, bool, *api.Problem) {
	retentionClamped := false
	if retentionDays > 0 {
		floor := now.Add(-time.Duration(retentionDays) * 24 * time.Hour)
		if !window.end.After(floor) {
			return bounds{}, false, api.ErrValidation(label + " window ends outside retained telemetry")
		}
		if window.start.Before(floor) {
			window.start, retentionClamped = floor, true
		}
	}
	// The recorder timestamps collapsed rows at the beginning of the minute.
	// Only complete buckets belong to the advertised interval.
	window.start = nextCompleteMinute(window.start)
	if !window.start.Before(window.end) {
		return bounds{}, false, api.ErrValidation(label + " window must contain at least one complete telemetry minute")
	}
	return window, retentionClamped, nil
}

func lookback(raw string) (time.Duration, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Hour, true
	}
	if duration, err := time.ParseDuration(raw); err == nil && duration > 0 {
		return duration, true
	}
	if strings.HasSuffix(raw, "d") {
		days, err := strconv.ParseInt(strings.TrimSuffix(raw, "d"), 10, 64)
		if err == nil && days > 0 && days <= int64(time.Duration(1<<63-1)/(24*time.Hour)) {
			return time.Duration(days) * 24 * time.Hour, true
		}
	}
	return 0, false
}
