package debugcompare_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/debugcompare"
)

func TestBuildComparesSeparateWindowsAroundCutover(t *testing.T) {
	cutover := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name            string
		cutover         time.Time
		now             time.Time
		baselineStart   time.Time
		targetStart     time.Time
		targetEnd       time.Time
		baselineClamped bool
		settlingClamped bool
		since           string
	}{
		{"direct cutover", cutover, cutover.Add(time.Hour), cutover.Add(-30 * time.Minute), cutover, cutover.Add(30 * time.Minute), false, false, ""},
		{"partial handoff minute", cutover.Add(5 * time.Second), cutover.Add(time.Hour), cutover.Add(-30 * time.Minute),
			cutover.Add(time.Minute), cutover.Add(31 * time.Minute), false, false, ""},
		{"still settling", cutover, cutover.Add(5*time.Minute + 10*time.Second), cutover.Add(-30 * time.Minute),
			cutover, cutover.Add(4 * time.Minute), false, true, ""},
		{"baseline retention", cutover, cutover.Add(24*time.Hour - 15*time.Minute), cutover.Add(-15 * time.Minute),
			cutover, cutover.Add(30 * time.Minute), true, false, ""},
		{"subminute duration", cutover, cutover.Add(time.Hour), cutover.Add(-time.Minute),
			cutover, cutover.Add(time.Minute), false, false, "90s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := api.DebugCompareRequest{Source: sourceID, Mirror: targetID, Since: tc.since, BeforeAfter: &api.DebugCompareBeforeAfterRequest{}}
			calls := 0
			out, problem := debugcompare.Build(t.Context(), "app-1", req, 1, tc.now,
				func(_ context.Context, deployment string, start, end time.Time, _ string) (map[string]debugcompare.Stats, error) {
					calls++
					switch calls {
					case 1:
						if deployment != sourceID || !start.Equal(tc.baselineStart) || !end.Equal(cutover) {
							t.Fatalf("baseline read = %s [%s, %s)", deployment, start, end)
						}
						return map[string]debugcompare.Stats{"/checkout": {P95: 180, N: 7600}}, nil
					case 2:
						if deployment != targetID || !start.Equal(tc.targetStart) || !end.Equal(tc.targetEnd) {
							t.Fatalf("target read = %s [%s, %s)", deployment, start, end)
						}
						return map[string]debugcompare.Stats{"/checkout": {P95: 330, N: 720}, "/refunds": {P95: 92, N: 10}}, nil
					default:
						t.Fatal("unexpected read")
						return nil, nil
					}
				},
				func(_ context.Context, baseline, target string) (time.Time, *api.Problem) {
					if baseline != sourceID || target != targetID {
						t.Fatalf("handoff resolved for wrong pair %s → %s", baseline, target)
					}
					return tc.cutover, nil
				})
			view := out.BeforeAfter
			if problem != nil || calls != 2 || view == nil || view.Source != "recorded_handoff" ||
				view.CutoverAt != tc.cutover.Format(time.RFC3339Nano) || out.WindowStart != "" ||
				view.BaselineWindow.RetentionClamped != tc.baselineClamped || view.TargetWindow.SettlingClamped != tc.settlingClamped {
				t.Fatalf("comparison = %+v, evidence = %+v, problem = %+v", out, view, problem)
			}
			if len(out.Routes) != 2 || out.Routes[0].SourceP95 != 180 || out.Routes[0].MirrorP95 != 330 ||
				out.Routes[0].SourceN != 7600 || out.Routes[0].MirrorN != 720 || out.Routes[1].SourceN != 0 {
				t.Fatalf("routes = %+v", out.Routes)
			}
		})
	}
}

func TestBuildManualWindowsAndUnavailableHandoffs(t *testing.T) {
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	baselineEnd := now.Add(-2 * time.Hour)
	targetEnd := now.Add(-20 * time.Minute)
	manual := api.DebugCompareRequest{Source: sourceID, Mirror: targetID, Since: "15m30s",
		BeforeAfter: &api.DebugCompareBeforeAfterRequest{
			BaselineUntil: baselineEnd.Format(time.RFC3339), TargetUntil: targetEnd.Format(time.RFC3339),
		}}
	out, problem := debugcompare.Build(t.Context(), "app-1", manual, 1, now,
		func(_ context.Context, id string, start, end time.Time, _ string) (map[string]debugcompare.Stats, error) {
			wantEnd := baselineEnd
			if id == targetID {
				wantEnd = targetEnd
			}
			if !end.Equal(wantEnd) || !start.Equal(wantEnd.Add(-15*time.Minute)) {
				t.Fatalf("manual read for %s [%s, %s)", id, start, end)
			}
			return nil, nil
		},
		func(context.Context, string, string) (time.Time, *api.Problem) {
			t.Fatal("manual windows attempted to read a cutover")
			return time.Time{}, nil
		})
	if problem != nil || out.BeforeAfter == nil || out.BeforeAfter.Source != "manual" || out.BeforeAfter.CutoverAt != "" {
		t.Fatalf("manual evidence = %+v, problem = %+v", out.BeforeAfter, problem)
	}
	for _, tc := range []struct {
		name    string
		ends    api.DebugCompareBeforeAfterRequest
		cutover time.Time
		status  int
		code    string
	}{
		{"unknown", api.DebugCompareBeforeAfterRequest{}, time.Time{}, http.StatusConflict, "release_cutover_unavailable"},
		{"pending", api.DebugCompareBeforeAfterRequest{}, now.Add(-10 * time.Second), http.StatusConflict, "release_cutover_telemetry_pending"},
		{"one manual end", api.DebugCompareBeforeAfterRequest{BaselineUntil: baselineEnd.Format(time.RFC3339)}, time.Time{}, http.StatusBadRequest, ""},
		{"partial manual minute", api.DebugCompareBeforeAfterRequest{BaselineUntil: baselineEnd.Format(time.RFC3339), TargetUntil: targetEnd.Add(30 * time.Second).Format(time.RFC3339)}, time.Time{}, http.StatusBadRequest, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, problem := debugcompare.Build(t.Context(), "app-1", api.DebugCompareRequest{Source: sourceID, Mirror: targetID, BeforeAfter: &tc.ends}, 1, now,
				func(context.Context, string, time.Time, time.Time, string) (map[string]debugcompare.Stats, error) {
					t.Fatal("unusable window reached telemetry")
					return nil, nil
				},
				func(context.Context, string, string) (time.Time, *api.Problem) { return tc.cutover, nil })
			if problem == nil || problem.Status != tc.status || (tc.code != "" && problem.Code != tc.code) {
				t.Fatalf("problem = %+v", problem)
			}
		})
	}
}

func TestRecordedCutoverRequiresExactFullTrafficPair(t *testing.T) {
	receipt := api.ReleaseDiffBaseline{
		Source: api.ReleaseDiffRecordedAtFirstTraffic, RecordedAt: "2026-12-01T14:00:00Z",
		EnteredAtFullTraffic: true,
		ServingBefore:        []api.ReleaseDiffServingRelease{{DeploymentID: sourceID, TrafficPercent: 100}},
	}
	if debugcompare.RecordedCutover(sourceID, receipt).IsZero() || !debugcompare.RecordedCutover(targetID, receipt).IsZero() {
		t.Fatal("recorded handoff was not pinned to the exact predecessor")
	}
	receipt.EnteredAtFullTraffic = false
	if !debugcompare.RecordedCutover(sourceID, receipt).IsZero() {
		t.Fatal("a partial or legacy receipt supplied an automatic handoff")
	}
}
