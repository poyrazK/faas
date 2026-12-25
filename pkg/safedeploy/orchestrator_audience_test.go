package safedeploy

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261224150000 — a customer stage is stuck only after its set time
// plus the wait for its customers' requests.
func TestOrchestrator_CustomerStageHasItsOwnDeadline(t *testing.T) {
	adaptive, _ := canary.LookupPreset("adaptive")
	stages, err := json.Marshal(canary.WithAudience(adaptive, canary.Audience{Plans: []string{"pro"}}, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		step    int
		age     time.Duration
		aborted int
	}{
		{name: "inside the set time", age: 45 * time.Minute},
		{name: "waiting for requests", age: 20 * time.Hour},
		{name: "past the deadline", age: time.Hour + api.CanaryAudienceMaxWait + time.Minute, aborted: 1},
		{name: "a later stage keeps the 30 minutes", step: 1, age: 2 * StuckAfterDuration, aborted: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newStubStore()
			started := time.Now().Add(-tc.age)
			dep := seedDeployment(stub, t, func(d *state.Deployment) {
				d.RolloutState = "rolling_out"
				d.CanaryPreset, d.CanaryStages, d.CanaryStep, d.CanaryTotalSteps = "custom", stages, tc.step, len(adaptive.Stages)+1
				d.CanaryStepStartedAt, d.RolloutStartedAt = &started, &started
			})
			recovery := &rolloutRecoveryStub{}
			o := NewOrchestrator(stub, discardLog(), "meterd:safedeploy", "")
			o.Targets = rolloutTargetStub{app: state.App{ID: dep.AppID, Slug: "demo-app"}}
			o.Recovery = recovery
			stats, _, err := o.Once(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if stats.AutoAborted != tc.aborted || recovery.calls != tc.aborted {
				t.Fatalf("aborted %d (recovery calls %d), want %d", stats.AutoAborted, recovery.calls, tc.aborted)
			}
		})
	}
}
