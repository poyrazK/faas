package apidserver

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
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

// DuringReleaseStart runs write as a value write behind the release start check.
func (r *server) DuringReleaseStart(w http.ResponseWriter, req *http.Request, acct state.Account, write func(http.ResponseWriter)) {
	r.duringReleaseStart(func(w http.ResponseWriter, _ *http.Request, _ state.Account) { write(w) })(w, req, acct)
}
