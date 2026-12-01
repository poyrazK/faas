package state

import (
	"encoding/json"
	"math"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	releaseEfficiencyWindow                = 15 * time.Minute
	releaseEfficiencyMinSuccesses    int64 = 100
	releaseEfficiencyMaxVolumeChange       = 0.20
	releaseEfficiencyMaxRouteChange        = 0.15
)

func releaseEfficiencyWindows(started, promoted time.Time, deploymentID string) (*api.ReleaseEfficiencyWindow, *api.ReleaseEfficiencyWindow) {
	before := started.UTC().Truncate(time.Minute)
	// Skip the cutover minute and allow one full minute for route propagation.
	first := promoted.UTC().Truncate(time.Minute).Add(2 * time.Minute)
	return &api.ReleaseEfficiencyWindow{From: before.Add(-releaseEfficiencyWindow), Until: before},
		&api.ReleaseEfficiencyWindow{DeploymentID: deploymentID, From: first, Until: first.Add(releaseEfficiencyWindow)}
}

func releaseEfficiencyComparableTraffic(before, after sqlc.ReadReleaseEfficiencyTrafficRow) (bool, error) {
	beforeCount, afterCount := float64(before.Requests), float64(after.Requests)
	if math.Abs(beforeCount-afterCount)/max(beforeCount, afterCount) > releaseEfficiencyMaxVolumeChange {
		return false, nil
	}
	var beforeRoutes, afterRoutes map[string]int64
	if err := json.Unmarshal(before.RouteCounts, &beforeRoutes); err != nil {
		return false, err
	}
	if err := json.Unmarshal(after.RouteCounts, &afterRoutes); err != nil {
		return false, err
	}
	var distance float64
	for route, requests := range beforeRoutes {
		distance += math.Abs(float64(requests)/beforeCount - float64(afterRoutes[route])/afterCount)
	}
	for route, requests := range afterRoutes {
		if _, seen := beforeRoutes[route]; !seen {
			distance += float64(requests) / afterCount
		}
	}
	return distance/2 <= releaseEfficiencyMaxRouteChange, nil
}

func releaseEfficiencyMeasurements(traffic sqlc.ReadReleaseEfficiencyTrafficRow, mbSeconds int64) *api.ReleaseEfficiencyMeasurements {
	out := &api.ReleaseEfficiencyMeasurements{
		ComputeGBSecondsPer1000Successes: float64(mbSeconds) / 1024 / float64(traffic.Successes) * 1000,
		P95MS:                            traffic.P95Ms,
		ServerErrorRatePercent:           float64(traffic.ServerErrors) / float64(traffic.Requests) * 100,
	}
	if traffic.WakeCoverage {
		wakes := float64(traffic.Wakes) / float64(traffic.Requests) * 1000
		out.WakesPer1000Requests = &wakes
	}
	return out
}
