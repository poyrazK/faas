package debugcompare_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/debugcompare"
)

func TestSavedComparisonReadsExactEffectiveWindows(t *testing.T) {
	at := func(hour, minute, second int) time.Time {
		return time.Date(2026, 12, 1, hour, minute, second, 0, time.UTC)
	}
	cutover := at(14, 0, 5)
	before := api.DebugCompareInterval{Start: at(13, 40, 0).Format(time.RFC3339), End: at(14, 0, 0).Format(time.RFC3339)}
	after := api.DebugCompareInterval{Start: at(14, 1, 0).Format(time.RFC3339), End: at(14, 20, 0).Format(time.RFC3339)}
	for _, mode := range []string{"shared", "manual", "recorded_handoff"} {
		t.Run(mode, func(t *testing.T) {
			req := api.DebugCompareRequest{Source: sourceID, Mirror: targetID}
			requested := api.DebugCompareSavedWindows{Baseline: before}
			req.Windows = &requested
			if mode != "shared" {
				requested.Target = &after
				req.BeforeAfter = &api.DebugCompareBeforeAfterRequest{}
			}
			if mode == "manual" {
				req.BeforeAfter.BaselineUntil, req.BeforeAfter.TargetUntil = before.End, after.End
			}
			calls := 0
			out, problem := debugcompare.Build(t.Context(), "app", req, 1, at(15, 0, 0),
				func(_ context.Context, deployment string, start, end time.Time, _ string) (map[string]debugcompare.Stats, error) {
					calls++
					want := before
					if deployment == targetID && mode != "shared" {
						want = after
					}
					if start.Format(time.RFC3339) != want.Start || end.Format(time.RFC3339) != want.End {
						t.Fatalf("read %s [%s, %s), want %+v", deployment, start, end, want)
					}
					return nil, nil
				}, func(context.Context, string, string) (time.Time, *api.Problem) {
					if mode != "recorded_handoff" {
						t.Fatal("read handoff for shared or manual mode")
					}
					return cutover, nil
				})
			if problem != nil || calls != 2 {
				t.Fatalf("response = %+v, problem = %+v, calls = %d", out, problem, calls)
			}
			if mode == "shared" {
				if out.WindowStart != before.Start || out.WindowEnd != before.End {
					t.Fatalf("shared interval changed: %+v", out)
				}
			} else if out.BeforeAfter == nil || out.BeforeAfter.Source != mode ||
				out.BeforeAfter.BaselineWindow.Start != before.Start || out.BeforeAfter.TargetWindow.End != after.End {
				t.Fatalf("paired intervals changed: %+v", out.BeforeAfter)
			}
		})
	}
}

func TestSavedRolloutKeepsTheOriginalCutoff(t *testing.T) {
	start := time.Date(2026, 12, 1, 14, 0, 5, 0, time.UTC)
	boundary := start.Add(30 * time.Minute)
	stage := api.DebugCompareRolloutStage{ID: "00000000-0000-4000-8000-000000000010", Step: 2,
		TargetTrafficPercent: 10, StartedAt: start, EndedAt: &boundary}
	from := start.Truncate(time.Minute).Add(time.Minute)
	until := from.Add(14 * time.Minute)
	saved := api.DebugCompareInterval{Start: from.Format(time.RFC3339), End: until.Format(time.RFC3339)}
	for _, tc := range []struct {
		name     string
		now      time.Time
		interval api.DebugCompareInterval
		code     string
	}{
		{name: "stage advanced", now: boundary.Add(time.Hour), interval: saved},
		{name: "partially expired", now: from.Add(24*time.Hour + time.Minute), interval: saved, code: "release_comparison_window_expired"},
		{name: "out of stage", now: boundary.Add(time.Hour), interval: api.DebugCompareInterval{Start: saved.Start, End: boundary.Add(time.Minute).Format(time.RFC3339)}, code: "validation_failed"},
		{name: "not settled", now: until.Add(time.Minute), interval: saved, code: "validation_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := api.DebugCompareRequest{Source: sourceID, Mirror: targetID,
				RolloutStage: &api.DebugCompareRolloutStageRequest{ID: stage.ID},
				Windows:      &api.DebugCompareSavedWindows{Baseline: tc.interval}}
			calls := 0
			out, problem := debugcompare.BuildRollout(t.Context(), "app", req, 1, tc.now,
				func(_ context.Context, _ string, observedStart, observedEnd time.Time, _ string) (map[string]debugcompare.Stats, error) {
					calls++
					if !observedStart.Equal(from) || !observedEnd.Equal(until) {
						t.Fatalf("saved cutoff moved: [%s, %s)", observedStart, observedEnd)
					}
					return map[string]debugcompare.Stats{"/checkout": {N: 700}}, nil
				}, func(_ context.Context, baseline, target string, selection api.DebugCompareRolloutStageRequest) ([]api.DebugCompareRolloutStage, error) {
					if baseline != sourceID || target != targetID || selection.ID != stage.ID {
						t.Fatalf("wrong saved stage/pair: %s → %s %+v", baseline, target, selection)
					}
					return []api.DebugCompareRolloutStage{stage}, nil
				})
			if tc.code != "" {
				if problem == nil || problem.Code != tc.code || calls != 0 {
					t.Fatalf("expected %s without telemetry reads: %+v, calls %d", tc.code, problem, calls)
				}
				if tc.code == "release_comparison_window_expired" && problem.Status != http.StatusConflict {
					t.Fatalf("expiry is not a conflict: %+v", problem)
				}
				return
			}
			if problem != nil || calls != 2 || out.RolloutStage == nil || out.RolloutStage.Window == nil ||
				out.RolloutStage.Stage.ID != stage.ID || out.RolloutStage.Window.End != saved.End {
				t.Fatalf("saved comparison = %+v, evidence = %+v, problem = %+v", out, out.RolloutStage, problem)
			}
		})
	}
}

func TestSavedPartialMinuteWindowRequiresNewComparison(t *testing.T) {
	now := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	req := api.DebugCompareRequest{Source: sourceID, Mirror: targetID, Windows: &api.DebugCompareSavedWindows{
		Baseline: api.DebugCompareInterval{Start: "2026-12-05T12:00:30Z", End: "2026-12-05T12:01:30Z"},
	}}
	_, problem := debugcompare.Build(t.Context(), "app-1", req, 1, now,
		func(context.Context, string, time.Time, time.Time, string) (map[string]debugcompare.Stats, error) {
			t.Fatal("legacy partial-minute interval reached telemetry")
			return nil, nil
		}, nil)
	if problem == nil || problem.Status != http.StatusConflict || problem.Code != "release_comparison_window_unaligned" {
		t.Fatalf("expected an unaligned-window conflict: %+v", problem)
	}
}
