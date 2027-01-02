package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/canary"
	"github.com/onebox-faas/faas/pkg/state"
)

type canaryHealthSummary struct {
	requests             int64
	serverErrors         int64
	p95LatencyMS         float64
	coldBootRequests     int64
	coldBootP95LatencyMS float64
	cpuUsec              int64
	cpuRequests          int64
}

type canaryHealthTestStore struct {
	state.Store
	live      []state.Deployment
	summaries map[string]canaryHealthSummary
	since     map[string]time.Time
}

func (s *canaryHealthTestStore) LiveDeployments(_ context.Context, _ string) ([]state.Deployment, error) {
	return s.live, nil
}

func (s *canaryHealthTestStore) RequestTelemetryCircuitBreakerSummary(_ context.Context, _, deploymentID string, since, _ time.Time) (int64, int64, float64, int64, float64, int64, int64, error) {
	// The first read is the health window; a later one counts fresh 5xx.
	if _, read := s.since[deploymentID]; s.since != nil && !read {
		s.since[deploymentID] = since
	}
	if summary, ok := s.summaries[deploymentID]; ok {
		return summary.requests, summary.serverErrors, summary.p95LatencyMS, summary.coldBootRequests, summary.coldBootP95LatencyMS, summary.cpuUsec, summary.cpuRequests, nil
	}
	return 0, 0, 0, 0, 0, 0, 0, nil
}

type canaryHealthPromQL struct {
	values  []float64
	queries []string
	err     error
}

func (p *canaryHealthPromQL) QueryScalar(_ context.Context, query string) (float64, error) {
	p.queries = append(p.queries, query)
	if p.err != nil {
		return 0, p.err
	}
	if len(p.values) == 0 {
		return 0, fmt.Errorf("unexpected PromQL query %q", query)
	}
	value := p.values[0]
	p.values = p.values[1:]
	return value, nil
}

// TestCanaryHealthWindowAlignsToTelemetryMinute reproduces the production-us
// hold: request telemetry is collapsed per minute, and a window starting at the
// step start (21:30:31) skipped the whole 21:30 bucket, so a 60 s stage saw
// "candidate=0 stable=0" and never advanced. Both deployments must be read
// from the start of the step's minute.
func TestCanaryHealthWindowAlignsToTelemetryMinute(t *testing.T) {
	appID, candidateID, stableID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	store := &canaryHealthTestStore{
		live: []state.Deployment{
			{ID: candidateID, AppID: appID, Scope: "production", TrafficPercent: 20},
			{ID: stableID, AppID: appID, Scope: "production", TrafficPercent: 80},
		},
		summaries: map[string]canaryHealthSummary{},
		since:     map[string]time.Time{},
	}
	stepStart := time.Date(2026, 10, 4, 21, 30, 31, 0, time.UTC)
	row := canary.CanaryRow{ID: candidateID, AppID: appID, Scope: "production", RolloutStarted: stepStart}
	prom := &canaryHealthPromQL{values: []float64{0}}
	if _, err := (&canaryStoreAdapter{store: store, promQL: prom}).CircuitBreakerObservation(context.Background(), row, stepStart, stepStart.Add(100*time.Second)); err != nil {
		t.Fatalf("CircuitBreakerObservation: %v", err)
	}
	want := time.Date(2026, 10, 4, 21, 30, 0, 0, time.UTC)
	for name, id := range map[string]string{"candidate": candidateID, "stable": stableID} {
		if got := store.since[id]; !got.Equal(want) {
			t.Errorf("%s telemetry window starts at %s, want the bucket minute %s", name, got.Format(time.TimeOnly), want.Format(time.TimeOnly))
		}
	}
}

func TestCanaryCircuitBreakerObservationRequiresOOMMetricCoverage(t *testing.T) {
	now := time.Now().UTC()
	appID, candidateID, stableID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	store := &canaryHealthTestStore{
		live: []state.Deployment{
			{ID: candidateID, AppID: appID, Scope: "production", TrafficPercent: 10},
			{ID: stableID, AppID: appID, Scope: "production", TrafficPercent: 90},
		},
		summaries: map[string]canaryHealthSummary{
			candidateID: {requests: 30, coldBootRequests: 6, p95LatencyMS: 140, coldBootP95LatencyMS: 700, cpuUsec: 60_000_000, cpuRequests: 30},
			stableID:    {requests: 80, coldBootRequests: 10, p95LatencyMS: 100, coldBootP95LatencyMS: 500, cpuUsec: 160_000_000, cpuRequests: 80},
		},
	}
	row := canary.CanaryRow{
		ID:             candidateID,
		AppID:          appID,
		Scope:          "production",
		RolloutStarted: now.Add(-time.Minute),
	}
	t.Run("missing metric family is unavailable, not healthy zero", func(t *testing.T) {
		prom := &canaryHealthPromQL{values: []float64{0}}
		got, err := (&canaryStoreAdapter{store: store, promQL: prom}).CircuitBreakerObservation(context.Background(), row, now.Add(-2*time.Minute), now)
		if err != nil {
			t.Fatalf("CircuitBreakerObservation: %v", err)
		}
		if !got.HasStable || got.StableDeploymentID != stableID {
			t.Fatalf("stable predecessor = %+v, want %s", got, stableID)
		}
		if !got.CPURequestSignalAvailable || got.Candidate.CPURequests != 30 || got.Candidate.CPUUsec != 60_000_000 {
			t.Fatalf("CPU/request observation = available:%v candidate:%+v, want populated candidate summary", got.CPURequestSignalAvailable, got.Candidate)
		}
		if got.OOMSignalAvailable {
			t.Fatal("OOM signal marked available without an exported metric family")
		}
		if len(prom.queries) != 1 || !strings.Contains(prom.queries[0], "count(") {
			t.Fatalf("queries = %q, want only metric-coverage query", prom.queries)
		}
		if got.Candidate.ColdBootRequests != 6 || got.Candidate.ColdBootP95LatencyMS != 700 {
			t.Fatalf("candidate health = %+v, cold-boot telemetry was not propagated", got.Candidate)
		}
	})

	t.Run("coverage permits exact deployment OOM query", func(t *testing.T) {
		prom := &canaryHealthPromQL{values: []float64{1, 0, 1, 0, 0, 1, 30, 6, 80, 1}}
		got, err := (&canaryStoreAdapter{store: store, promQL: prom}).CircuitBreakerObservation(context.Background(), row, now.Add(-2*time.Minute), now)
		if err != nil {
			t.Fatalf("CircuitBreakerObservation: %v", err)
		}
		if !got.OOMSignalAvailable || got.OOMKills != 0 {
			t.Fatalf("OOM observation = available:%v kills:%g, want available/zero", got.OOMSignalAvailable, got.OOMKills)
		}
		if !got.DependencySignalAvailable || got.Candidate.DependencyCalls != 30 || got.Candidate.DependencyErrors != 6 ||
			got.Stable.DependencyCalls != 80 || got.Stable.DependencyErrors != 1 {
			t.Fatalf("dependency observation = available:%v candidate:%+v stable:%+v", got.DependencySignalAvailable, got.Candidate, got.Stable)
		}
		if !got.LivenessSignalAvailable || got.CandidateLivenessRestarts != 0 || got.StableLivenessRestarts != 0 {
			t.Fatalf("liveness observation = available:%v candidate:%g stable:%g, want available/zero", got.LivenessSignalAvailable, got.CandidateLivenessRestarts, got.StableLivenessRestarts)
		}
		if len(prom.queries) != 10 || !strings.Contains(prom.queries[1], candidateID) ||
			!strings.Contains(prom.queries[3], candidateID) || !strings.Contains(prom.queries[4], stableID) ||
			!strings.Contains(prom.queries[7], candidateID) || !strings.Contains(prom.queries[9], stableID) {
			t.Fatalf("queries = %q, want OOM, liveness, and dependency coverage plus per-deployment counters", prom.queries)
		}
	})

	t.Run("missing liveness metric family is unavailable", func(t *testing.T) {
		prom := &canaryHealthPromQL{values: []float64{1, 0, 0}}
		got, err := (&canaryStoreAdapter{store: store, promQL: prom}).CircuitBreakerObservation(context.Background(), row, now.Add(-2*time.Minute), now)
		if err != nil {
			t.Fatalf("CircuitBreakerObservation: %v", err)
		}
		if !got.OOMSignalAvailable || got.LivenessSignalAvailable {
			t.Fatalf("signal availability = OOM:%v liveness:%v, want OOM available and liveness unavailable", got.OOMSignalAvailable, got.LivenessSignalAvailable)
		}
		if len(prom.queries) != 3 || !strings.Contains(prom.queries[2], "liveness_restarts_total") {
			t.Fatalf("queries = %q, want no per-deployment liveness queries when family is missing", prom.queries)
		}
	})

	t.Run("liveness restarts are read for candidate and predecessor", func(t *testing.T) {
		prom := &canaryHealthPromQL{values: []float64{1, 0, 1, 3, 1, 0}}
		got, err := (&canaryStoreAdapter{store: store, promQL: prom}).CircuitBreakerObservation(context.Background(), row, now.Add(-2*time.Minute), now)
		if err != nil {
			t.Fatalf("CircuitBreakerObservation: %v", err)
		}
		if !got.LivenessSignalAvailable || got.CandidateLivenessRestarts != 3 || got.StableLivenessRestarts != 1 {
			t.Fatalf("liveness observation = available:%v candidate:%g stable:%g, want 3 and 1", got.LivenessSignalAvailable, got.CandidateLivenessRestarts, got.StableLivenessRestarts)
		}
	})

	t.Run("missing dependency metric family is unavailable", func(t *testing.T) {
		prom := &canaryHealthPromQL{values: []float64{1, 0, 1, 0, 0, 0}}
		got, err := (&canaryStoreAdapter{store: store, promQL: prom}).CircuitBreakerObservation(context.Background(), row, now.Add(-2*time.Minute), now)
		if err != nil {
			t.Fatalf("CircuitBreakerObservation: %v", err)
		}
		if !got.OOMSignalAvailable || got.DependencySignalAvailable {
			t.Fatalf("signal availability = OOM:%v dependency:%v, want OOM available and dependency unavailable", got.OOMSignalAvailable, got.DependencySignalAvailable)
		}
		if len(prom.queries) != 6 {
			t.Fatalf("queries = %q, want no per-deployment dependency queries when family is missing", prom.queries)
		}
	})

	t.Run("Prometheus failure is surfaced", func(t *testing.T) {
		prom := &canaryHealthPromQL{err: errors.New("prometheus unavailable")}
		if _, err := (&canaryStoreAdapter{store: store, promQL: prom}).CircuitBreakerObservation(context.Background(), row, now.Add(-2*time.Minute), now); err == nil || !strings.Contains(err.Error(), "metric coverage") {
			t.Fatalf("CircuitBreakerObservation error = %v, want metric-coverage error", err)
		}
	})
}

// adr: 1446
// Probe totals join the breaker input only when both sides were probed and
// fewer than half of either side's probes hit the app's own auth.
func TestCanaryHealthAddsProbeEvidence(t *testing.T) {
	since := time.Now().UTC().Truncate(time.Minute).Add(-3 * time.Minute)
	until := since.Add(3 * time.Minute)
	tests := []struct {
		name                      string
		candidate, stable         state.RouteProbeObservation
		wantCandidate, wantStable [2]int64
	}{
		{name: "both sides probed",
			candidate:     state.RouteProbeObservation{Requests: 20, ServerErrors: 3, Unauthenticated: 2},
			stable:        state.RouteProbeObservation{Requests: 20},
			wantCandidate: [2]int64{18, 3}, wantStable: [2]int64{20, 0}},
		{name: "auth-rejected probes are unknown",
			candidate: state.RouteProbeObservation{Requests: 20, Unauthenticated: 10},
			stable:    state.RouteProbeObservation{Requests: 20}},
		{name: "an unprobed predecessor adds nothing",
			candidate: state.RouteProbeObservation{Requests: 20, ServerErrors: 20}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := state.NewMemStore()
			appID, candidateID, stableID := uuid.NewString(), uuid.NewString(), uuid.NewString()
			rows := []state.RouteProbeObservation{}
			for id, o := range map[string]state.RouteProbeObservation{candidateID: tc.candidate, stableID: tc.stable} {
				if o.Requests > 0 {
					o.DeploymentID, o.Method, o.Path, o.WindowStart = id, "GET", "/", since
					rows = append(rows, o)
				}
			}
			if err := store.RecordRouteProbeObservations(context.Background(), uuid.NewString(), appID, rows); err != nil {
				t.Fatal(err)
			}
			out := canary.CircuitBreakerObservation{StableDeploymentID: stableID}
			adapter := &canaryStoreAdapter{store: store}
			if err := adapter.addProbeEvidence(context.Background(), canary.CanaryRow{ID: candidateID, AppID: appID}, since, until, &out); err != nil {
				t.Fatal(err)
			}
			if got := [2]int64{out.Candidate.ProbeRequests, out.Candidate.ProbeServerErrors}; got != tc.wantCandidate {
				t.Fatalf("candidate probe evidence = %v, want %v", got, tc.wantCandidate)
			}
			if got := [2]int64{out.Stable.ProbeRequests, out.Stable.ProbeServerErrors}; got != tc.wantStable {
				t.Fatalf("stable probe evidence = %v, want %v", got, tc.wantStable)
			}
		})
	}
}
