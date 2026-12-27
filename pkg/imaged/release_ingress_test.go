package imaged

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// apid compares the public proxies when it accepts a deploy. The serving
// release can change while the new one builds.
func TestReleaseIsRefusedAtGoLiveWhenTheServingProxyChanged(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*state.Deployment)
		want   bool
	}{
		"canary with another proxy": {func(d *state.Deployment) { d.CanaryTotalSteps, d.TrafficPercent = 3, 10 }, true},
		"split with another proxy":  {func(d *state.Deployment) { d.TrafficPercentExplicit, d.TrafficPercent = true, 20 }, true},
		"canary, same proxy":        {func(d *state.Deployment) { d.CanaryTotalSteps, d.TrafficPercent, d.Sidecars = 3, 10, nil }, false},
		"all traffic at once":       {func(d *state.Deployment) { d.TrafficPercent = 100 }, false},
	} {
		t.Run(name, func(t *testing.T) {
			fx := seedReleaseGateWithIntent(t, false, false)
			dep := fx.candidate
			dep.CanaryTotalSteps, dep.TrafficPercentExplicit = 0, false
			dep.Sidecars = json.RawMessage(`[{"name":"proxy","type":"sidecar","port":8081,"primary_ingress":true}]`)
			tc.change(&dep)
			refused, err := fx.handler.refuseIngressMismatchSinceDeploy(context.Background(), fx.app, dep)
			if err != nil || refused != tc.want {
				t.Fatalf("refused = %v, %v; want %v", refused, err, tc.want)
			}
			got := fx.status(t)
			if failed := got.Status == state.DeployFailed; failed != tc.want {
				t.Fatalf("status = %s %q", got.Status, got.Error)
			}
			if tc.want && (got.ErrorCode != api.CodeReleaseIngressMismatch || !strings.Contains(got.Error, "--rollout immediate")) {
				t.Fatalf("error = %s %q", got.ErrorCode, got.Error)
			}
		})
	}
}
