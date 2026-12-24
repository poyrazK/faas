package canary

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	apicanary "github.com/onebox-faas/faas/pkg/api/canary"
)

// adr: 20261224150000 — a customer stage ends after its set time and 20 real
// requests from the chosen customers; probes and quiet apps never end it.
func TestProgressionOnce_CustomerStage(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	adaptive, _ := apicanary.LookupPreset("adaptive")
	stages, err := json.Marshal(apicanary.WithAudience(adaptive, apicanary.Audience{Plans: []string{"pro"}}, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	observe := func(candidate, stable HealthWindow) CircuitBreakerObservation {
		return CircuitBreakerObservation{Candidate: candidate, Stable: stable,
			StableDeploymentID: decisionStableID, HasStable: true,
			OOMSignalAvailable: true, LivenessSignalAvailable: true, CPURequestSignalAvailable: true, DependencySignalAvailable: true}
	}
	busy := HealthWindow{Requests: 500}
	for _, tc := range []struct {
		name        string
		elapsed     time.Duration
		observation CircuitBreakerObservation
		advance     bool
		abort       bool
		hold        string
	}{
		{name: "healthy after the set time", elapsed: 61 * time.Minute, observation: observe(HealthWindow{Requests: 40}, busy), advance: true},
		{name: "healthy before the set time", elapsed: 30 * time.Minute, observation: observe(HealthWindow{Requests: 400}, busy)},
		{name: "too few requests", elapsed: 3 * time.Hour, observation: observe(HealthWindow{Requests: 19}, busy), hold: api.RolloutRuleHoldInsufficient},
		{name: "probes do not count", elapsed: 3 * time.Hour, observation: observe(HealthWindow{ProbeRequests: 300}, HealthWindow{ProbeRequests: 300}), hold: api.RolloutRuleHoldInsufficient},
		{name: "a quiet serving release", elapsed: 61 * time.Minute, observation: observe(HealthWindow{Requests: 25}, HealthWindow{Requests: 2}), advance: true},
		{name: "errors beside a quiet serving release", elapsed: 61 * time.Minute, observation: observe(HealthWindow{Requests: 25, ServerErrors: 5}, HealthWindow{Requests: 2}), hold: api.RolloutRuleHoldInsufficient},
		{name: "a regression aborts early", elapsed: 10 * time.Minute, observation: observe(HealthWindow{Requests: 100, ServerErrors: 60}, busy), abort: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := CanaryRow{ID: "00000000-0000-0000-0000-000000000001", AppID: "00000000-0000-0000-0000-000000000002",
				CanaryPreset: "custom", CanaryStages: stages, CanaryTotalSteps: len(adaptive.Stages) + 1,
				CanaryStepStarted: now.Add(-tc.elapsed), RolloutStarted: now.Add(-tc.elapsed), RolloutState: "rolling_out"}
			store := &observedCircuitBreakerStore{stubStore: &stubStore{rows: []CanaryRow{row}}, observation: tc.observation}
			apid := &decisionAPID{exactRecoveryStub: &exactRecoveryStub{stubAPID: &stubAPID{}}}
			progression := NewProgression(store, apid, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
			progression.Now = func() time.Time { return now }
			if _, err := progression.Once(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := len(apid.expected) == 1; got != tc.advance {
				t.Fatalf("advanced %v, want %v", apid.expected, tc.advance)
			}
			if got := len(apid.aborted) == 1; got != tc.abort {
				t.Fatalf("aborted %+v, want %v", apid.aborted, tc.abort)
			}
			if tc.advance && (len(apid.advanced) != 1 || apid.advanced[0].Rule != api.RolloutRuleAdvanceHealthy) {
				t.Fatalf("advance decision = %+v", apid.advanced)
			}
			if tc.hold != "" && (len(apid.holds) != 1 || apid.holds[0].Rule != tc.hold) {
				t.Fatalf("holds = %+v, want %s", apid.holds, tc.hold)
			}
		})
	}
}
