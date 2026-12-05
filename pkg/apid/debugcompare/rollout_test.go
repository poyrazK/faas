package debugcompare_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/debugcompare"
)

func TestBuildRolloutUsesSameSettledStageWindowForExactPair(t *testing.T) {
	started := time.Date(2026, 12, 1, 14, 0, 5, 0, time.UTC)
	ended := started.Add(30 * time.Minute)
	stage := api.DebugCompareRolloutStage{ID: "00000000-0000-4000-8000-000000000010", Step: 2,
		TargetTrafficPercent: 10, StartedAt: started, EndedAt: &ended}
	selection := api.DebugCompareRolloutStageRequest{ID: stage.ID}
	req := api.DebugCompareRequest{Source: sourceID, Mirror: targetID, RolloutStage: &selection}
	reads := make(map[string]int)
	out, problem := debugcompare.BuildRollout(t.Context(), "app-1", req, 1, ended.Add(time.Hour),
		func(_ context.Context, deployment string, from, until time.Time, _ string) (map[string]debugcompare.Stats, error) {
			reads[deployment]++
			if want := started.Truncate(time.Minute).Add(time.Minute); !from.Equal(want) || !until.Equal(ended.Truncate(time.Minute)) {
				t.Fatalf("%s read [%s, %s), want [%s, %s)", deployment, from, until, want, ended.Truncate(time.Minute))
			}
			if deployment == sourceID {
				return map[string]debugcompare.Stats{"/checkout": {P95: 180, N: 7600}}, nil
			}
			return map[string]debugcompare.Stats{"/checkout": {P95: 330, N: 720}}, nil
		}, func(_ context.Context, baseline, target string, selected api.DebugCompareRolloutStageRequest) ([]api.DebugCompareRolloutStage, error) {
			if baseline != sourceID || target != targetID || selected != selection {
				t.Fatalf("selection = %s → %s %+v", baseline, target, selected)
			}
			return []api.DebugCompareRolloutStage{stage}, nil
		})
	view := out.RolloutStage
	if problem != nil || view == nil || view.Stage == nil || view.Stage.ID != stage.ID ||
		view.Status != api.DebugRolloutAvailable || view.Window == nil || view.Window.SettlingClamped ||
		reads[sourceID] != 1 || reads[targetID] != 1 || len(out.Routes) != 1 ||
		out.Routes[0].MirrorP95-out.Routes[0].SourceP95 != 150 {
		t.Fatalf("comparison = %+v, rollout = %+v, problem = %+v", out, view, problem)
	}
}

func TestBuildRolloutEvidenceStates(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 10, 0, time.UTC)
	open := api.DebugCompareRolloutStage{Step: 1, TargetTrafficPercent: 10, StartedAt: now.Add(-time.Hour)}
	settling := api.DebugCompareRolloutStage{Step: 2, TargetTrafficPercent: 50, StartedAt: now.Add(-10 * time.Second)}
	early := now.Add(-time.Minute)
	short := api.DebugCompareRolloutStage{Step: 2, TargetTrafficPercent: 50, StartedAt: early.Add(-10 * time.Second), EndedAt: &early}
	expiredEnd := now.Add(-48 * time.Hour)
	expired := api.DebugCompareRolloutStage{Step: 2, TargetTrafficPercent: 50, StartedAt: expiredEnd.Add(-time.Hour), EndedAt: &expiredEnd}
	for _, tc := range []struct {
		name    string
		selects api.DebugCompareRolloutStageRequest
		stages  []api.DebugCompareRolloutStage
		status  string
		reads   int
	}{
		{"list", api.DebugCompareRolloutStageRequest{List: true}, []api.DebugCompareRolloutStage{open, settling}, api.DebugRolloutAvailable, 0},
		{"missing history", api.DebugCompareRolloutStageRequest{List: true}, nil, api.DebugRolloutHistoryUnavailable, 0},
		{"different pair or stage", api.DebugCompareRolloutStageRequest{Step: 2}, nil, api.DebugRolloutStageUnavailable, 0},
		{"still settling", api.DebugCompareRolloutStageRequest{}, []api.DebugCompareRolloutStage{settling}, api.DebugRolloutSettling, 0},
		{"short completed stage", api.DebugCompareRolloutStageRequest{}, []api.DebugCompareRolloutStage{short}, api.DebugRolloutNoCompleteMinutes, 0},
		{"expired stage", api.DebugCompareRolloutStageRequest{}, []api.DebugCompareRolloutStage{expired}, api.DebugRolloutOutsideRetention, 0},
		{"thin traffic", api.DebugCompareRolloutStageRequest{}, []api.DebugCompareRolloutStage{open}, api.DebugRolloutInsufficientSamples, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := api.DebugCompareRequest{Source: sourceID, Mirror: targetID, RolloutStage: &tc.selects}
			reads := 0
			out, problem := debugcompare.BuildRollout(t.Context(), "app", req, 1, now,
				func(_ context.Context, _ string, _, until time.Time, _ string) (map[string]debugcompare.Stats, error) {
					reads++
					want := time.Date(2026, 12, 1, 14, 58, 0, 0, time.UTC)
					if !until.Equal(want) {
						t.Fatalf("rollout read through %s, want settled cutoff %s", until, want)
					}
					return map[string]debugcompare.Stats{"/checkout": {N: 19, P95: 180}}, nil
				}, func(context.Context, string, string, api.DebugCompareRolloutStageRequest) ([]api.DebugCompareRolloutStage, error) {
					return tc.stages, nil
				})
			view := out.RolloutStage
			if problem != nil || view == nil || view.Status != tc.status || reads != tc.reads {
				t.Fatalf("evidence = %+v, problem = %+v, reads = %d", view, problem, reads)
			}
			if tc.selects.List && len(view.Stages) != len(tc.stages) {
				t.Fatalf("list returned %d stages, want %d", len(view.Stages), len(tc.stages))
			}
			if tc.reads > 0 && (len(out.Routes) != 1 || out.Routes[0].SourceN != 19 || !view.Window.SettlingClamped) {
				t.Fatalf("sample evidence = %+v, window = %+v", out.Routes, view.Window)
			}
		})
	}
}
