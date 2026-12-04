package canary

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 1321
// An idle app's adaptive rollout goes to 100% once its first stage has
// advanced (amendment 1): agents redeploy quiet apps many times, and each
// later stage held about 90 s for probes while no user could be affected.
func TestProgressionOnce_IdleAppSkipsRemainingStages(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	rolloutStarted := now.Add(-3 * time.Minute)
	idle := CircuitBreakerObservation{
		Candidate:                 HealthWindow{Requests: 0, ProbeRequests: 20},
		Stable:                    HealthWindow{Requests: 3, ProbeRequests: 60},
		StableDeploymentID:        "00000000-0000-0000-0000-000000000003",
		HasStable:                 true,
		OOMSignalAvailable:        true,
		LivenessSignalAvailable:   true,
		DependencySignalAvailable: true,
	}
	row := func(step int) CanaryRow {
		return CanaryRow{
			ID:                "00000000-0000-0000-0000-000000000001",
			AppID:             "00000000-0000-0000-0000-000000000002",
			CanaryPreset:      "adaptive",
			CanaryStep:        step,
			CanaryTotalSteps:  4,
			TrafficPercent:    []int{1, 10, 50, 100}[step],
			CanaryStepStarted: now.Add(-10 * time.Second),
			RolloutStarted:    rolloutStarted,
			RolloutState:      "rolling_out",
		}
	}
	tests := []struct {
		name        string
		step        int
		observation func(CircuitBreakerObservation) CircuitBreakerObservation
		wantSteps   []int
	}{
		{name: "idle after the first stage goes to 100%", step: 1,
			observation: func(o CircuitBreakerObservation) CircuitBreakerObservation { return o }, wantSteps: []int{1, 2}},
		{name: "the first stage still waits for its evidence", step: 0,
			observation: func(o CircuitBreakerObservation) CircuitBreakerObservation { return o }},
		{name: "real traffic keeps the normal ladder", step: 1,
			observation: func(o CircuitBreakerObservation) CircuitBreakerObservation { o.Stable.Requests = 30; return o }},
		{name: "telemetry that covers less than the lookback is not idle evidence", step: 1,
			observation: func(o CircuitBreakerObservation) CircuitBreakerObservation {
				o.WindowStart = rolloutStarted.Add(-5 * time.Minute)
				return o
			}},
		{name: "a probe 5xx is not idle evidence", step: 1,
			observation: func(o CircuitBreakerObservation) CircuitBreakerObservation {
				o.Candidate.ProbeServerErrors = 3
				return o
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &observedCircuitBreakerStore{stubStore: &stubStore{rows: []CanaryRow{row(tc.step)}}, observation: tc.observation(idle)}
			apid := &decisionAPID{exactRecoveryStub: &exactRecoveryStub{stubAPID: &stubAPID{}}}
			progression := NewProgression(store, apid, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
			progression.Now = func() time.Time { return now }
			stats, err := progression.Once(context.Background())
			if err != nil {
				t.Fatalf("Once: %v", err)
			}
			if !slices.Equal(apid.expected, tc.wantSteps) || stats.IdleAppAdvanced != len(tc.wantSteps) {
				t.Fatalf("advanced steps %v (stats %+v), want %v", apid.expected, stats, tc.wantSteps)
			}
			for i, d := range apid.advanced {
				if d.Rule != api.RolloutRuleAdvanceProbeEvidence || d.Step != tc.wantSteps[i] ||
					!api.IdleAppRolloutDecision(&d, d.Step, rolloutStarted) {
					t.Errorf("decision %d = %+v, want idle-app probe evidence for step %d", i, d, tc.wantSteps[i])
				}
			}
		})
	}
}
