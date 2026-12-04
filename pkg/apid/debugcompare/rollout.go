package debugcompare

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

type LoadRolloutStages func(context.Context, string, string, api.DebugCompareRolloutStageRequest) ([]api.DebugCompareRolloutStage, error)

// BuildRollout selects a recorded interval and reads both deployments over its
// complete, retained telemetry minutes.
func BuildRollout(ctx context.Context, appID string, req api.DebugCompareRequest, retentionDays int, now time.Time, fetch Fetch, load LoadRolloutStages) (api.DebugCompareResponse, *api.Problem) {
	out, selected, problem := selectRollout(ctx, appID, req, retentionDays, now, load)
	if problem != nil || out.RolloutStage.Window == nil {
		return out, problem
	}
	out, problem = readStats(ctx, out, selected, selected, fetch)
	if problem != nil {
		return out, problem
	}
	out.Routes = namedComparisonRoutes(out.Routes)
	for _, row := range out.Routes {
		if row.SourceN >= out.RolloutStage.MinimumRequests && row.MirrorN >= out.RolloutStage.MinimumRequests {
			return out, nil
		}
	}
	out.RolloutStage.Status = api.DebugRolloutInsufficientSamples
	return out, nil
}

func selectRollout(ctx context.Context, appID string, req api.DebugCompareRequest, retentionDays int, now time.Time, load LoadRolloutStages) (api.DebugCompareResponse, bounds, *api.Problem) {
	out := api.DebugCompareResponse{AppID: appID, RouteFilter: req.Route, Routes: []api.DebugCompareRouteStats{}}
	source, sourceErr := uuid.Parse(req.Source)
	mirror, mirrorErr := uuid.Parse(req.Mirror)
	if sourceErr != nil || mirrorErr != nil || source == uuid.Nil || mirror == uuid.Nil || source == mirror {
		return out, bounds{}, api.ErrValidation("rollout comparison requires two distinct deployment ids")
	}
	out.Source, out.Mirror = source.String(), mirror.String()
	if req.RolloutStage == nil || req.BeforeAfter != nil || req.Since != "" || req.Until != "" {
		return out, bounds{}, api.ErrValidation("rollout comparison uses the recorded stage window")
	}
	selection := *req.RolloutStage
	var saved bounds
	if req.Windows != nil {
		if selection.ID == "" || selection.List || selection.Step != 0 {
			return out, bounds{}, api.ErrValidation("a saved rollout comparison requires the recorded stage id")
		}
		var problem *api.Problem
		saved, _, problem = parseSavedWindows(req, retentionDays, now, false)
		if problem != nil {
			return out, bounds{}, problem
		}
	}
	if selection.Step < 0 || selection.Step > 2_147_483_647 ||
		(selection.List && (selection.ID != "" || selection.Step != 0)) ||
		(selection.ID != "" && selection.Step != 0) {
		return out, bounds{}, api.ErrValidation("list rollout stages or select one stage by id or step")
	}
	if selection.ID != "" {
		id, err := uuid.Parse(selection.ID)
		if err != nil || id == uuid.Nil {
			return out, bounds{}, api.ErrValidation("rollout stage id must be a nonzero UUID")
		}
		selection.ID = id.String()
	}

	stages, err := load(ctx, out.Source, out.Mirror, selection)
	if err != nil {
		return out, bounds{}, api.ErrCapacity("could not read recorded rollout stages")
	}
	view := &api.DebugCompareRolloutStageResult{Status: api.DebugRolloutHistoryUnavailable}
	out.RolloutStage = view
	if len(stages) == 0 {
		if selection.ID != "" || selection.Step != 0 {
			view.Status = api.DebugRolloutStageUnavailable
		}
		return out, bounds{}, nil
	}
	if selection.List {
		view.Status, view.Stages = api.DebugRolloutAvailable, stages
		return out, bounds{}, nil
	}

	view.Stage = &stages[0]
	window, status := rolloutWindow(stages[0], retentionDays, now)
	if req.Windows != nil {
		if !isCompleteMinute(saved.start) || !isCompleteMinute(saved.end) ||
			saved.start.Before(nextCompleteMinute(view.Stage.StartedAt.UTC())) ||
			saved.end.After(rolloutTelemetryUntil(*view.Stage, now)) {
			return out, bounds{}, api.ErrValidation("saved window must fit within the stage's settled telemetry minutes")
		}
		effective := windowEvidence(saved, false, false)
		window, status = &effective, api.DebugRolloutAvailable
	}
	view.Window, view.Status = window, status
	view.MinimumRequests = api.RouteHealthMinLatencyRequests
	if window == nil {
		return out, bounds{}, nil
	}
	start, _ := time.Parse(time.RFC3339Nano, window.Start)
	end, _ := time.Parse(time.RFC3339Nano, window.End)
	return out, bounds{start: start, end: end}, nil
}

func rolloutWindow(stage api.DebugCompareRolloutStage, retentionDays int, now time.Time) (*api.DebugCompareWindow, string) {
	start := nextCompleteMinute(stage.StartedAt.UTC())
	settled := settledTelemetryUntil(now)
	end := rolloutTelemetryUntil(stage, now)
	if stage.EndedAt != nil && !start.Before(stage.EndedAt.UTC().Truncate(time.Minute)) {
		return nil, api.DebugRolloutNoCompleteMinutes
	}
	if !start.Before(end) {
		return nil, api.DebugRolloutSettling
	}
	clamped := false
	if retentionDays > 0 {
		floor := nextCompleteMinute(now.UTC().Add(-time.Duration(retentionDays) * 24 * time.Hour))
		if !floor.Before(end) {
			return nil, api.DebugRolloutOutsideRetention
		}
		if floor.After(start) {
			start, clamped = floor, true
		}
	}
	settlingClamped := stage.EndedAt == nil || settled.Before(stage.EndedAt.UTC().Truncate(time.Minute))
	window := windowEvidence(bounds{start: start, end: end}, clamped, settlingClamped)
	return &window, api.DebugRolloutAvailable
}

func rolloutTelemetryUntil(stage api.DebugCompareRolloutStage, now time.Time) time.Time {
	settled := settledTelemetryUntil(now)
	if stage.EndedAt != nil {
		end := stage.EndedAt.UTC().Truncate(time.Minute)
		if end.Before(settled) {
			return end
		}
	}
	return settled
}

func nextCompleteMinute(at time.Time) time.Time {
	minute := at.Truncate(time.Minute)
	if minute.Before(at) {
		return minute.Add(time.Minute)
	}
	return minute
}
