package apidserver

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestCanaryCachePrestageUsesFinalStageLead(t *testing.T) {
	started := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		steps  int
		step   int
		stages string
		leadAt time.Duration
	}{
		{name: "balanced", steps: 4, step: 2, leadAt: 90 * time.Second},
		{name: "adaptive", steps: 4, step: 2, leadAt: 30 * time.Second},
		{name: "custom", steps: 2, step: 0, leadAt: 15 * time.Second,
			stages: `[{"percent":10,"duration":"45s"},{"percent":100,"duration":"0s"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := state.Deployment{
				CanaryPreset: tc.name, CanaryStep: tc.step, CanaryTotalSteps: tc.steps,
				CanaryStages: []byte(tc.stages), CanaryStepStartedAt: &started,
			}
			if canaryCachePrestageDue(candidate, started.Add(tc.leadAt-time.Millisecond)) {
				t.Fatal("candidate was queued before the lead window")
			}
			if !canaryCachePrestageDue(candidate, started.Add(tc.leadAt)) {
				t.Fatal("candidate was not queued at the lead window")
			}
			candidate.CanaryStep++
			if canaryCachePrestageDue(candidate, started.Add(time.Hour)) {
				t.Fatal("candidate was queued after leaving the final partial stage")
			}
		})
	}
}
