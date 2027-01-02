package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/canary"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const canaryHealthTelemetryRowLimit = 10000

// errCanaryTelemetryIncomplete holds a canary whose window a gateway may have
// lost request telemetry from: neither promotion nor a breaker abort can be
// judged on partial counts.
var errCanaryTelemetryIncomplete = errors.New("canary health: request telemetry may be incomplete for this window")

// telemetryCoveredSince returns where the breaker's window starts: since
// when request telemetry covers all of it, else the start of the covered tail
// after a gateway restart, so the comparison never reads partial counts
// (ADR-625 amendment 2026-11-10) and a restart does not hold the canary until
// an operator steps in. With no covered tail the canary holds.
func (a *canaryStoreAdapter) telemetryCoveredSince(ctx context.Context, since, now time.Time) (time.Time, error) {
	from, until := since.UTC().Truncate(time.Minute), canary.ClosedTelemetryUntil(now, now)
	if reader, ok := a.store.(state.RequestTelemetryCoverageReader); ok {
		tail, covered, err := reader.RequestTelemetryCoveredFrom(ctx, from, until)
		if err != nil {
			return time.Time{}, fmt.Errorf("canary health: read telemetry coverage: %w", err)
		}
		if !covered {
			return time.Time{}, errCanaryTelemetryIncomplete
		}
		if tail.After(from) {
			return tail, nil
		}
		return since, nil
	}
	if reader, ok := a.store.(state.RequestTelemetryLossReader); ok {
		lost, err := reader.RequestTelemetryLostBetween(ctx, from, until)
		if err != nil {
			return time.Time{}, fmt.Errorf("canary health: read telemetry coverage: %w", err)
		}
		if lost {
			return time.Time{}, errCanaryTelemetryIncomplete
		}
	}
	return since, nil
}

type canaryLatencyWeight struct {
	latency int32
	weight  int64
}

type canaryHealthTelemetrySummaryReader interface {
	RequestTelemetryCircuitBreakerSummary(ctx context.Context, appID, deploymentID string, since, until time.Time) (requests, serverErrors int64, p95LatencyMS float64, coldBootRequests int64, coldBootP95LatencyMS float64, cpuUsec, cpuRequests int64, err error)
}

// CircuitBreakerObservation reads bounded per-deployment request telemetry
// for the candidate and its sole serving predecessor, and checks the
// candidate's platform OOM counter. The request telemetry reader is internal
// to meterd; the customer-facing debug telemetry plan gate does not apply.
func (a *canaryStoreAdapter) CircuitBreakerObservation(ctx context.Context, row canary.CanaryRow, since, now time.Time) (canary.CircuitBreakerObservation, error) {
	if a.store == nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: nil store")
	}
	if since.IsZero() || !since.Before(now) {
		since = now.Add(-5 * time.Minute)
	}

	appID, err := pgUUID(row.AppID)
	if err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: parse app id: %w", err)
	}
	candidateID, err := pgUUID(row.ID)
	if err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: parse candidate id: %w", err)
	}

	out := canary.CircuitBreakerObservation{}
	live, err := a.store.LiveDeployments(ctx, row.AppID)
	if err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: list live deployments: %w", err)
	}
	var stable *state.Deployment
	for i := range live {
		if live[i].ID == row.ID || live[i].Scope != row.Scope || live[i].TrafficPercent <= 0 {
			continue
		}
		if stable != nil {
			return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: multiple serving predecessors for deployment %s", row.ID)
		}
		stable = &live[i]
	}
	if stable != nil {
		if since, err = a.telemetryCoveredSince(ctx, since, now); err != nil {
			return canary.CircuitBreakerObservation{}, err
		}
		stableID, parseErr := pgUUID(stable.ID)
		if parseErr != nil {
			return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: parse stable deployment id: %w", parseErr)
		}
		out.WindowStart = since
		out.StableDeploymentID = stable.ID
		out.HasStable = true
		out.Stable, err = a.deploymentHealthWindow(ctx, appID, stableID, since, now)
		if err != nil {
			return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: read stable telemetry: %w", err)
		}
	}
	if stable == nil {
		// A first release has no safe rollback target. The canary still uses
		// its startup-readiness and smoke checks, but cannot run a comparison
		// breaker that promises to restore a prior revision.
		out.OOMSignalAvailable = true
		return out, nil
	}
	out.Candidate, err = a.deploymentHealthWindow(ctx, appID, candidateID, since, now)
	if err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: read candidate telemetry: %w", err)
	}
	if out.CandidateRecentServerErrors, err = a.recentServerErrors(ctx, appID, candidateID, now); err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: read recent candidate errors: %w", err)
	}
	if err := a.addProbeEvidence(ctx, row, since, now, &out); err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: read synthetic probe totals: %w", err)
	}
	_, out.CPURequestSignalAvailable = a.store.(canaryHealthTelemetrySummaryReader)

	if a.promQL == nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: Prometheus client is not configured")
	}
	coverageQuery := `(count({__name__=~".*_workload_oom_kills_total"}) or vector(0))`
	coverage, err := a.promQL.QueryScalar(ctx, coverageQuery)
	if err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: query workload OOM metric coverage: %w", err)
	}
	if coverage <= 0 {
		// Do not treat a missing metric family as a healthy zero. The metrics
		// registry exports an always-present sentinel series when its OOM
		// instrumentation is online.
		return out, nil
	}
	rolloutSince := row.RolloutStarted
	if rolloutSince.IsZero() || !rolloutSince.Before(now) {
		rolloutSince = since
	}
	window := now.Sub(rolloutSince)
	if window < time.Minute {
		window = time.Minute
	}
	if window > 10*time.Minute {
		window = 10 * time.Minute
	}
	query := fmt.Sprintf(
		`(sum(increase({__name__=~".*_workload_oom_kills_total",app=%s,deployment=%s}[%ds])) or vector(0))`,
		strconv.Quote(row.AppID), strconv.Quote(row.ID), int(window.Seconds()))
	out.OOMKills, err = a.promQL.QueryScalar(ctx, query)
	if err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: query candidate OOM counter: %w", err)
	}
	out.OOMSignalAvailable = true

	// ADR-1446 crash-loop gate: liveness-driven restarts need no request
	// sample, so they catch a crash-looping release on a quiet app. The same
	// always-present sentinel series proves the family is exported.
	livenessCoverage, err := a.promQL.QueryScalar(ctx, `(count({__name__=~".*_liveness_restarts_total"}) or vector(0))`)
	if err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: query liveness restart metric coverage: %w", err)
	}
	if livenessCoverage <= 0 {
		return out, nil
	}
	if out.CandidateLivenessRestarts, err = a.livenessRestarts(ctx, row.AppID, row.ID, int(window.Seconds())); err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: query candidate liveness restarts: %w", err)
	}
	if out.StableLivenessRestarts, err = a.livenessRestarts(ctx, row.AppID, out.StableDeploymentID, int(window.Seconds())); err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: query stable liveness restarts: %w", err)
	}
	out.LivenessSignalAvailable = true

	dependencyCoverageQuery := `(count({__name__=~".*_service_dependency_calls_total"}) or vector(0))`
	dependencyCoverage, err := a.promQL.QueryScalar(ctx, dependencyCoverageQuery)
	if err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: query managed dependency metric coverage: %w", err)
	}
	if dependencyCoverage <= 0 {
		return out, nil
	}
	candidateCalls, candidateErrors, err := a.dependencyCallSummary(ctx, row.AppID, row.ID, int(window.Seconds()))
	if err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: read candidate managed dependency counters: %w", err)
	}
	stableCalls, stableErrors, err := a.dependencyCallSummary(ctx, row.AppID, out.StableDeploymentID, int(window.Seconds()))
	if err != nil {
		return canary.CircuitBreakerObservation{}, fmt.Errorf("canary health: read stable managed dependency counters: %w", err)
	}
	out.Candidate.DependencyCalls = candidateCalls
	out.Candidate.DependencyErrors = candidateErrors
	out.Stable.DependencyCalls = stableCalls
	out.Stable.DependencyErrors = stableErrors
	out.DependencySignalAvailable = true
	return out, nil
}

// addProbeEvidence adds the stage's synthetic probe responses (ADR-1446:
// apid's default probe, plus any ADR-847 route probes). Evidence counts only
// when both sides were probed and fewer than half of either side's probes
// were rejected by the app's own auth, the ADR-847 rule for "unknown".
func (a *canaryStoreAdapter) addProbeEvidence(ctx context.Context, row canary.CanaryRow, since, now time.Time, out *canary.CircuitBreakerObservation) error {
	probes, ok := a.store.(state.DefaultRouteProbeStore)
	if !ok {
		return nil
	}
	candidate, stable, err := probes.RouteProbeTotals(ctx, row.AppID, row.ID, out.StableDeploymentID, since, now)
	if err != nil {
		return err
	}
	if !probeEvidenceUsable(candidate) || !probeEvidenceUsable(stable) {
		return nil
	}
	out.Candidate.ProbeRequests = candidate.Requests - candidate.Unauthenticated
	out.Candidate.ProbeServerErrors = candidate.ServerErrors
	out.Stable.ProbeRequests = stable.Requests - stable.Unauthenticated
	out.Stable.ProbeServerErrors = stable.ServerErrors
	return nil
}

func probeEvidenceUsable(t state.RouteProbeTotal) bool {
	return t.Requests > 0 && float64(t.Unauthenticated) < api.RouteHealthProbeUnauthenticatedShare*float64(t.Requests)
}

func (a *canaryStoreAdapter) livenessRestarts(ctx context.Context, appID, deploymentID string, windowSeconds int) (float64, error) {
	query := fmt.Sprintf(
		`(sum(increase({__name__=~".*_liveness_restarts_total",app=%s,deployment=%s}[%ds])) or vector(0))`,
		strconv.Quote(appID), strconv.Quote(deploymentID), windowSeconds)
	value, err := a.promQL.QueryScalar(ctx, query)
	if err != nil {
		return 0, err
	}
	return math.Max(0, value), nil
}

func (a *canaryStoreAdapter) dependencyCallSummary(ctx context.Context, appID, deploymentID string, windowSeconds int) (calls, errors int64, err error) {
	if windowSeconds <= 0 || appID == "" || deploymentID == "" {
		return 0, 0, fmt.Errorf("invalid managed dependency query window or identity")
	}
	base := fmt.Sprintf(
		`__name__=~".*_service_dependency_calls_total",app=%s,deployment=%s`,
		strconv.Quote(appID), strconv.Quote(deploymentID))
	window := fmt.Sprintf("[%ds]", windowSeconds)
	callQuery := fmt.Sprintf(`(sum(increase({%s}%s)) or vector(0))`, base, window)
	errorQuery := fmt.Sprintf(`(sum(increase({%s,outcome="error"}%s)) or vector(0))`, base, window)
	callValue, err := a.promQL.QueryScalar(ctx, callQuery)
	if err != nil {
		return 0, 0, err
	}
	errorValue, err := a.promQL.QueryScalar(ctx, errorQuery)
	if err != nil {
		return 0, 0, err
	}
	return int64(math.Round(math.Max(0, callValue))), int64(math.Round(math.Max(0, errorValue))), nil
}

// recentServerErrors counts the 5xx a deployment answered after the last
// closed telemetry minute. Gateways ship those rows at once.
func (a *canaryStoreAdapter) recentServerErrors(ctx context.Context, appID, deploymentID pgtype.UUID, now time.Time) (int64, error) {
	window, err := a.healthWindowBetween(ctx, appID, deploymentID, canary.ClosedTelemetryUntil(now, now), now)
	return window.ServerErrors, err
}

func (a *canaryStoreAdapter) deploymentHealthWindow(ctx context.Context, appID, deploymentID pgtype.UUID, since, now time.Time) (canary.HealthWindow, error) {
	// Request telemetry is collapsed into minute buckets (received_at is the
	// bucket's minute). A window that starts mid-minute, at the canary step's
	// start, would skip that whole first bucket. On production-us a 60 s stage
	// lost 21 of its requests that way and held at "insufficient request
	// samples (candidate=0 stable=0)". Align to the bucket, as the CPU window
	// in the same summary query already does for usage_minutes.
	since = since.UTC().Truncate(time.Minute)
	// Only closed minutes: an open minute holds the candidate's 5xx rows but
	// not its folded 2xx yet (ADR-625 amendment 2026-11-10).
	return a.healthWindowBetween(ctx, appID, deploymentID, since, canary.ClosedTelemetryUntil(now, now))
}

func (a *canaryStoreAdapter) healthWindowBetween(ctx context.Context, appID, deploymentID pgtype.UUID, since, until time.Time) (canary.HealthWindow, error) {
	if reader, ok := a.store.(canaryHealthTelemetrySummaryReader); ok {
		requests, serverErrors, p95, coldBootRequests, coldBootP95, cpuUsec, cpuRequests, err := reader.RequestTelemetryCircuitBreakerSummary(ctx, uuid.UUID(appID.Bytes).String(), uuid.UUID(deploymentID.Bytes).String(), since, until)
		if err != nil {
			return canary.HealthWindow{}, err
		}
		return canary.HealthWindow{
			Requests:             requests,
			ServerErrors:         serverErrors,
			P95LatencyMS:         p95,
			ColdBootRequests:     coldBootRequests,
			ColdBootP95LatencyMS: coldBootP95,
			CPUUsec:              cpuUsec,
			CPURequests:          cpuRequests,
		}, nil
	}
	rows, err := a.store.RequestTelemetryByDeployment(ctx, sqlc.RequestTelemetryByDeploymentParams{
		AppID:        appID,
		DeploymentID: deploymentID,
		ReceivedAt:   pgtype.Timestamptz{Time: since, Valid: true},
		ReceivedAt_2: pgtype.Timestamptz{Time: until, Valid: true},
		Limit:        canaryHealthTelemetryRowLimit,
	})
	if err != nil {
		return canary.HealthWindow{}, err
	}
	var out canary.HealthWindow
	latencies := make([]canaryLatencyWeight, 0, len(rows))
	coldBootLatencies := make([]canaryLatencyWeight, 0, len(rows))
	for _, row := range rows {
		weight := int64(row.Count)
		if weight <= 0 {
			continue
		}
		out.Requests += weight
		if row.Status >= 500 && row.Status < 600 {
			out.ServerErrors += weight
		}
		sample := canaryLatencyWeight{latency: row.LatencyMs, weight: weight}
		latencies = append(latencies, sample)
		if row.ColdBoot {
			out.ColdBootRequests += weight
			coldBootLatencies = append(coldBootLatencies, sample)
		}
	}
	if out.Requests == 0 {
		return out, nil
	}
	out.P95LatencyMS = weightedP95(latencies, out.Requests)
	if out.ColdBootRequests > 0 {
		out.ColdBootP95LatencyMS = weightedP95(coldBootLatencies, out.ColdBootRequests)
	}
	return out, nil
}

func weightedP95(latencies []canaryLatencyWeight, requests int64) float64 {
	sort.Slice(latencies, func(i, j int) bool { return latencies[i].latency < latencies[j].latency })
	target := int64(math.Ceil(float64(requests)*0.95)) - 1
	if target < 0 {
		target = 0
	}
	var cumulative int64
	for _, sample := range latencies {
		cumulative += sample.weight
		if cumulative > target {
			return float64(sample.latency)
		}
	}
	return 0
}

func pgUUID(value string) (pgtype.UUID, error) {
	parsed, err := uuid.Parse(value)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, nil
}
