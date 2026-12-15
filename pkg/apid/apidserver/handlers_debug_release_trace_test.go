package apidserver

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type releaseTraceSampleStore struct {
	state.Store // teststorecheck:allow exposes the optional release trace reader used by the handler
	calls       []sqlc.ListReleaseCompareTraceSamplesParams
}

func (s *releaseTraceSampleStore) ListReleaseCompareTraceSamples(_ context.Context, arg sqlc.ListReleaseCompareTraceSamplesParams) ([]sqlc.ListReleaseCompareTraceSamplesRow, error) {
	s.calls = append(s.calls, arg)
	return []sqlc.ListReleaseCompareTraceSamplesRow{{ID: stringToPgUUID("00000000-0000-0000-0000-000000000099")}}, nil
}

func TestCompareReleaseTracesUsesExactWindowsAndWarmCohort(t *testing.T) {
	const baseline = "00000000-0000-0000-0000-000000000041"
	const target = "00000000-0000-0000-0000-000000000042"
	const route = "GET /checkout"
	app := state.App{ID: "00000000-0000-0000-0000-000000000010", AccountID: "00000000-0000-0000-0000-000000000020"}
	before := api.DebugCompareWindow{Start: "2026-11-21T10:01:00Z", End: "2026-11-21T10:15:00Z"}
	after := api.DebugCompareWindow{Start: "2026-11-21T11:01:00Z", End: "2026-11-21T11:15:00Z"}
	two, five := int64(2), int64(5)
	for _, mode := range []string{"shared", "paired", "rollout"} {
		t.Run(mode, func(t *testing.T) {
			result := api.DebugCompareResponse{
				Source: baseline, Mirror: target, RouteFilter: route, SlowRequestThresholdMS: 1000,
				WindowStart: before.Start, WindowEnd: before.End,
				Routes: []api.DebugCompareRouteStats{{Route: route, SourceSlowRequests: &two, MirrorSlowRequests: &five}},
			}
			targetWindow := before
			switch mode {
			case "paired":
				result.BeforeAfter = &api.DebugCompareBeforeAfter{BaselineWindow: before, TargetWindow: after}
				targetWindow = after
			case "rollout":
				result.RolloutStage = &api.DebugCompareRolloutStageResult{Window: &before}
			}
			store := &releaseTraceSampleStore{}
			s := &server{store: store}
			got, err := s.compareReleaseTraces(t.Context(), app, result)
			if err != nil || got == nil || len(store.calls) != 2 ||
				got.Baseline.RetainedSlowRequests != 2 || got.Target.RetainedSlowRequests != 5 {
				t.Fatalf("breakdown = %+v, %v, calls %+v", got, err, store.calls)
			}
			for i, query := range store.calls {
				deploymentID, window := baseline, before
				if i == 1 {
					deploymentID, window = target, targetWindow
				}
				if query.WindowStart.Time.Format(time.RFC3339Nano) != window.Start ||
					query.WindowEnd.Time.Format(time.RFC3339Nano) != window.End ||
					uuidFromPg(query.DeploymentID) != deploymentID ||
					uuidFromPg(query.AppID) != app.ID || uuidFromPg(query.AccountID) != app.AccountID ||
					query.Route != route || query.MinLatencyMs != 1000 || query.SampleLimit != 21 ||
					query.WarmOnly != (mode == "rollout") {
					t.Fatalf("unexpected scoped query: %+v", query)
				}
			}
		})
	}
}
