package apidserver_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261225153000
func TestValidateSpareInstancesForApp(t *testing.T) {
	stored := state.App{MaxConcurrency: 1, ScalingPolicy: &state.ScalingPolicy{SpareInstances: 3}}
	raised := 4
	for _, tc := range []struct {
		name string
		app  state.App
		plan api.Plan
		req  api.UpdateAppRequest
		want int
	}{
		{"stored value survives a downgrade", stored, api.PlanHobby, api.UpdateAppRequest{}, 0},
		{"no room", state.App{MaxConcurrency: 3}, api.PlanPro, api.UpdateAppRequest{}, 422},
		{"the same request raises the maximum", state.App{MaxConcurrency: 3}, api.PlanPro, api.UpdateAppRequest{MaxConcurrency: &raised}, 0},
		{"worker", state.App{MaxConcurrency: 5, WorkloadClass: state.WorkloadClassWorker}, api.PlanPro, api.UpdateAppRequest{}, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problem := apidserver.ValidateSpareInstancesForTest(&api.ScalingPolicy{SpareInstances: 3}, tc.plan, tc.app, &tc.req)
			got := 0
			if problem != nil {
				got = problem.Status
			}
			if got != tc.want {
				t.Fatalf("status = %d (%v), want %d", got, problem, tc.want)
			}
		})
	}
}
