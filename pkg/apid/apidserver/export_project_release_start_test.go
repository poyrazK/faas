package apidserver

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/routeprobe"
)

const RuntimeConfigProjectReleaseStart = runtimeConfigProjectReleaseStart

type releaseStartProbes func(deploymentID string) routeprobe.Outcome

func (releaseStartProbes) Configured() bool { return true }

func (f releaseStartProbes) Probe(ctx context.Context, _, deploymentID, token, _, _ string) (routeprobe.Outcome, error) {
	if token == "" {
		return routeprobe.Unattributed, nil
	}
	return f(deploymentID), ctx.Err()
}

// SetReleaseStartProbes answers route probes with outcome.
func (r *server) SetReleaseStartProbes(t *testing.T, outcome func(deploymentID string) routeprobe.Outcome) {
	t.Helper()
	delay, probes := routeProbeChallengeDelay, r.routeProbes
	routeProbeChallengeDelay, r.routeProbes = 0, releaseStartProbes(outcome)
	t.Cleanup(func() { routeProbeChallengeDelay, r.routeProbes = delay, probes })
}
