package apidserver

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/debugger"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *server) compareReleaseTraces(ctx context.Context, app state.App, comparison api.DebugCompareResponse) (*api.DebugCompareTraceBreakdown, error) {
	before := api.DebugCompareInterval{Start: comparison.WindowStart, End: comparison.WindowEnd}
	after := before
	warmOnly := comparison.RolloutStage != nil
	switch {
	case warmOnly:
		window := comparison.RolloutStage.Window
		if window == nil {
			return nil, nil
		}
		before = api.DebugCompareInterval{Start: window.Start, End: window.End}
		after = before
	case comparison.BeforeAfter != nil:
		pair := comparison.BeforeAfter
		before = api.DebugCompareInterval{Start: pair.BaselineWindow.Start, End: pair.BaselineWindow.End}
		after = api.DebugCompareInterval{Start: pair.TargetWindow.Start, End: pair.TargetWindow.End}
	}

	var baselineCount, targetCount int64
	for _, stats := range comparison.Routes {
		if stats.Route != comparison.RouteFilter {
			continue
		}
		if stats.SourceSlowRequests != nil {
			baselineCount = *stats.SourceSlowRequests
		}
		if stats.MirrorSlowRequests != nil {
			targetCount = *stats.MirrorSlowRequests
		}
		break
	}
	read := func(deploymentID string, window api.DebugCompareInterval, slowCount int64) (debugger.ReleaseTraceSamples, error) {
		sample := debugger.ReleaseTraceSamples{RetainedSlowRequests: slowCount}
		if slowCount == 0 {
			return sample, nil
		}
		// These bounds were validated and formatted by the comparison builder.
		start, _ := time.Parse(time.RFC3339Nano, window.Start)
		end, _ := time.Parse(time.RFC3339Nano, window.End)
		rows, err := s.store.ListReleaseCompareTraceSamples(ctx, sqlc.ListReleaseCompareTraceSamplesParams{
			AppID: stringToPgUUID(app.ID), AccountID: stringToPgUUID(app.AccountID),
			DeploymentID: stringToPgUUID(deploymentID), Route: comparison.RouteFilter,
			WindowStart: pgtype.Timestamptz{Time: start, Valid: true}, WindowEnd: pgtype.Timestamptz{Time: end, Valid: true},
			MinLatencyMs: int32(comparison.SlowRequestThresholdMS), WarmOnly: warmOnly,
			SampleLimit: debugger.ReleaseTraceSampleLimit + 1,
		})
		if err != nil {
			return sample, err
		}
		sample.Rows = make([]debugger.ReleaseTraceSample, 0, len(rows))
		for _, row := range rows {
			sample.Rows = append(sample.Rows, debugger.ReleaseTraceSample{
				RequestID: uuidFromPg(row.ID), TraceID: row.TraceID.String,
				TraceInferred: row.TraceInferred, Spans: row.SpansSummary,
			})
		}
		return sample, nil
	}
	baseline, err := read(comparison.Source, before, baselineCount)
	if err != nil {
		return nil, err
	}
	target, err := read(comparison.Mirror, after, targetCount)
	if err != nil {
		return nil, err
	}
	return debugger.ReleaseTraceBreakdown(comparison.RouteFilter, comparison.SlowRequestThresholdMS, baseline, target), nil
}
