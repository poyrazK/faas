package state

import (
	"math"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestReleaseEfficiencyWindowsExcludeRolloutAndCutover(t *testing.T) {
	start := time.Date(2026, 11, 29, 10, 0, 21, 0, time.UTC)
	promoted := start.Add(18 * time.Minute)
	baseline, current := releaseEfficiencyWindows(start, promoted, "current")
	wantBefore := start.Truncate(time.Minute)
	wantAfter := promoted.Truncate(time.Minute).Add(2 * time.Minute)
	if baseline.Until != wantBefore || current.From != wantAfter || current.DeploymentID != "current" ||
		baseline.Until.Sub(baseline.From) != 15*time.Minute || current.Until.Sub(current.From) != 15*time.Minute {
		t.Fatalf("unexpected windows: %+v and %+v", baseline, current)
	}
}

func TestReleaseEfficiencyComparability(t *testing.T) {
	base := sqlc.ReadReleaseEfficiencyTrafficRow{
		Requests: 1000, RouteCounts: []byte(`{"GET /browse":800,"POST /checkout":200}`),
	}
	for _, tt := range []struct {
		name     string
		requests int64
		routes   string
		want     bool
	}{
		{"similar", 1100, `{"GET /browse":880,"POST /checkout":220}`, true},
		{"volume change", 1500, `{"GET /browse":1200,"POST /checkout":300}`, false},
		{"route change", 1000, `{"GET /browse":800,"GET /status":200}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			actual, err := releaseEfficiencyComparableTraffic(base, sqlc.ReadReleaseEfficiencyTrafficRow{
				Requests: tt.requests, RouteCounts: []byte(tt.routes),
			})
			if err != nil || actual != tt.want {
				t.Fatalf("comparable = %v, error = %v", actual, err)
			}
		})
	}
}

func TestReleaseEfficiencyNormalizesComputeAndWakes(t *testing.T) {
	requests := sqlc.ReadReleaseEfficiencyTrafficRow{Requests: 1000, Successes: 800, Wakes: 3, WakeCoverage: true, P95Ms: 164, ServerErrors: 20}
	out := releaseEfficiencyMeasurements(requests, 61*1024*8/10)
	if math.Abs(out.ComputeGBSecondsPer1000Successes-61) > 0.002 ||
		out.WakesPer1000Requests == nil || *out.WakesPer1000Requests != 3 ||
		out.P95MS != 164 || out.ServerErrorRatePercent != 2 {
		t.Fatalf("unexpected measurements: %+v", out)
	}
	requests.WakeCoverage = false
	if releaseEfficiencyMeasurements(requests, 1024).WakesPer1000Requests != nil {
		t.Fatal("incomplete execution labels produced a wake rate")
	}
}
