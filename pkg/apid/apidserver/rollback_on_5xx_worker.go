// adr: 625 — apid evaluates first-wake 5xx auto-rollback from request telemetry.
package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/canary"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// rollbackOn5xxTelemetry is the per-deployment request summary the meterd
// canary circuit breaker already reads. Request telemetry is Postgres-only,
// so the worker is inert on a store without it.
type rollbackOn5xxTelemetry interface {
	RequestTelemetryCircuitBreakerSummary(ctx context.Context, appID, deploymentID string, since, until time.Time) (requests, serverErrors int64, p95LatencyMS float64, coldBootRequests int64, coldBootP95LatencyMS float64, cpuUsec, cpuRequests int64, err error)
}

// rollbackOn5xxBreached reports whether a release's first-wake responses
// cross the ADR-625 threshold: enough 5xx responses, and enough of them
// relative to its traffic that one failing route on a busy release does not
// revert it.
func rollbackOn5xxBreached(requests, serverErrors int64) bool {
	return serverErrors >= api.RollbackOn5xxMinServerErrors &&
		serverErrors*100 >= requests*api.RollbackOn5xxMinErrorPct
}

// rollbackOn5xxSweep evaluates every eligible release once. production-us
// hunt #4: `deploy --rollback-on-5xx` stored the opt-in and nothing read it,
// so a release answering 100% 500s stayed live. One failing candidate does
// not stop the others.
func (s *server) rollbackOn5xxSweep(ctx context.Context, now time.Time) error {
	store, ok := s.store.(state.RollbackOn5xxStore)
	telemetry, hasTelemetry := optional.As[rollbackOn5xxTelemetry](s.store)
	if !ok || !hasTelemetry {
		return nil
	}
	rows, err := store.ListRollbackOn5xxCandidates(ctx, api.RollbackOn5xxTelemetryGrace, api.RollbackOn5xxBatchSize)
	if err != nil {
		return err
	}
	for _, candidate := range rows {
		if err := s.evaluateRollbackOn5xx(ctx, telemetry, candidate, now); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.log.Warn("rollback-on-5xx: evaluate release", "app", candidate.AppID, "deployment", candidate.DeploymentID, "err", err)
		}
	}
	return nil
}

// evaluateRollbackOn5xx opens the first-wake window the first time traffic
// for the release is observed, then rolls back once the window's responses
// breach the threshold. Responses are counted from the release's creation so
// errors seen before the window was stamped still count.
func (s *server) evaluateRollbackOn5xx(ctx context.Context, telemetry rollbackOn5xxTelemetry, c state.RollbackOn5xxCandidate, now time.Time) error {
	until := now
	if c.WindowEndsAt != nil && c.WindowEndsAt.Before(now) {
		// Telemetry timestamps are minute buckets: the bucket holding the
		// window's end still belongs to the window.
		until = c.WindowEndsAt.Truncate(time.Minute).Add(time.Minute)
	}
	// Only closed minutes: gateways ship a 5xx at once but a 2xx with its
	// minute's bucket, so the open minute read 6/6 errors for a release
	// failing 3% of requests (prod 2026-11-09, ADR-625 amendment 2026-11-10).
	until = canary.ClosedTelemetryUntil(until, now)
	since := c.CreatedAt.Truncate(time.Minute)
	if !since.Before(until) {
		return nil
	}
	requests, serverErrors, _, _, _, _, _, err := telemetry.RequestTelemetryCircuitBreakerSummary(ctx, c.AppID, c.DeploymentID, since, until)
	if err != nil {
		return fmt.Errorf("read request telemetry: %w", err)
	}
	if requests == 0 {
		return nil
	}
	if c.WindowEndsAt == nil {
		if _, err := s.store.StampFirstWake(ctx, c.DeploymentID, api.RollbackOn5xxWindowMinutes); err != nil {
			return fmt.Errorf("open first-wake window: %w", err)
		}
	}
	if !rollbackOn5xxBreached(requests, serverErrors) {
		return nil
	}
	known, err := s.firstWakeKnownServerErrors(ctx, telemetry, c, since, until)
	if err != nil {
		return err
	}
	if serverErrors -= known; !rollbackOn5xxBreached(requests, serverErrors) {
		return nil
	}
	tail, covered, err := s.releaseTelemetryCoveredFrom(ctx, telemetry, since, until)
	if err != nil || !covered {
		// A gateway may have dropped rows in the window: the 2xx it lost
		// would read as a higher error rate. Judge again once coverage holds.
		return err
	}
	if tail.After(since) {
		// A gateway restart split the window: judge the part after it, which
		// must breach on its own.
		if requests, serverErrors, err = s.rollbackOn5xxCounts(ctx, telemetry, c, tail, until); err != nil || !rollbackOn5xxBreached(requests, serverErrors) {
			return err
		}
	}
	owned, closedAt, err := s.configGuardOwnsFailure(ctx, c.AppID, c.Scope, c.CreatedAt)
	if err != nil || owned {
		return err
	}
	if closedAt.After(since) && closedAt.Before(until) {
		// The guard restored or blamed the config: only requests served
		// after it closed are the code's, and they must breach on their own.
		if requests, serverErrors, err = s.rollbackOn5xxCounts(ctx, telemetry, c, closedAt, until); err != nil || !rollbackOn5xxBreached(requests, serverErrors) {
			return err
		}
	}
	return s.autoRollbackOn5xx(ctx, c, requests, serverErrors)
}

// configGuardOwnsFailure reports whether the release's configuration changed
// after it was created and that change's guard is still judging it
// (ADR-1451). Prod hunt r85: a crashing variable set after a deploy rolled
// back the innocent code while the guard closed clean. The release is judged
// again on the next sweep. A guard that restored or blamed the config does
// not own later failures (code review): closedAt names when it closed, and
// only the requests after it are the code's. The post-release watch asks the
// same question (prod recheck of r85 on rc.391).
func (s *server) configGuardOwnsFailure(ctx context.Context, appID, releaseScope string, releaseCreatedAt time.Time) (owned bool, closedAt time.Time, err error) {
	guards, ok := s.store.(state.ConfigRevisionStore)
	if !ok {
		return false, time.Time{}, nil
	}
	scopes := []string{"default"}
	if scope := strings.TrimSpace(releaseScope); scope != "" && scope != "default" {
		scopes = append(scopes, scope)
	}
	for _, scope := range scopes {
		guard, err := guards.LatestConfigGuard(ctx, appID, scope)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, time.Time{}, fmt.Errorf("read config guard: %w", err)
		}
		if !guard.LastChangeAt.After(releaseCreatedAt) {
			continue
		}
		switch guard.Status {
		case state.ConfigGuardWatching:
			return true, time.Time{}, nil
		case state.ConfigGuardRestored, state.ConfigGuardRegressed:
			if guard.ClosedAt != nil && guard.ClosedAt.After(closedAt) {
				closedAt = *guard.ClosedAt
			}
		}
	}
	return false, closedAt, nil
}

// rollbackOn5xxCounts reads the release's requests and the 5xx its
// predecessor did not already return over [since, until).
func (s *server) rollbackOn5xxCounts(ctx context.Context, telemetry rollbackOn5xxTelemetry, c state.RollbackOn5xxCandidate, since, until time.Time) (int64, int64, error) {
	requests, serverErrors, _, _, _, _, _, err := telemetry.RequestTelemetryCircuitBreakerSummary(ctx, c.AppID, c.DeploymentID, since, until)
	if err != nil {
		return 0, 0, fmt.Errorf("read request telemetry: %w", err)
	}
	known, err := s.firstWakeKnownServerErrors(ctx, telemetry, c, since, until)
	if err != nil {
		return 0, 0, err
	}
	return requests, serverErrors - known, nil
}

// releaseTelemetryCoveredFrom returns the start of the longest tail of
// [from, until) request telemetry fully covers, falling back to the all-or-
// nothing loss check for a store that cannot find one.
func (s *server) releaseTelemetryCoveredFrom(ctx context.Context, telemetry any, from, until time.Time) (time.Time, bool, error) {
	reader, ok := telemetry.(state.RequestTelemetryCoverageReader)
	if !ok {
		reader, ok = s.store.(state.RequestTelemetryCoverageReader)
	}
	if !ok {
		lost, err := s.releaseTelemetryLost(ctx, telemetry, from, until)
		return from, err == nil && !lost, err
	}
	tail, covered, err := reader.RequestTelemetryCoveredFrom(ctx, from, until)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read request telemetry coverage: %w", err)
	}
	return tail, covered, nil
}

// knownServerErrorTelemetry is the optional reader for 5xx a predecessor
// already returned on the same method, route and status; Postgres request
// telemetry implements it.
type knownServerErrorTelemetry interface {
	RequestTelemetryKnownServerErrors(ctx context.Context, appID, releaseID string, releaseSince, releaseUntil time.Time, baselineID string, baselineSince, baselineUntil time.Time) (int64, error)
}

// firstWakeKnownServerErrors counts the release's 5xx the release it replaced
// also returned, on the same method, route and status, from
// RollbackOn5xxKnownErrorLookback before the release until now. Hunt 34
// H34-17: five requests to a route that answers 500 in every release rolled
// a healthy release back.
func (s *server) firstWakeKnownServerErrors(ctx context.Context, telemetry rollbackOn5xxTelemetry, c state.RollbackOn5xxCandidate, since, until time.Time) (int64, error) {
	reader, ok := telemetry.(knownServerErrorTelemetry)
	if !ok {
		return 0, nil
	}
	target, err := s.rollbackOn5xxTarget(ctx, c)
	if errors.Is(err, state.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	known, err := reader.RequestTelemetryKnownServerErrors(ctx, c.AppID, c.DeploymentID, since, until,
		target.ID, c.CreatedAt.Add(-api.RollbackOn5xxKnownErrorLookback), until)
	if err != nil {
		return 0, fmt.Errorf("read known server errors: %w", err)
	}
	return known, nil
}

// releaseTelemetryLost reports whether a gateway may have lost request
// telemetry over [from, until) (ADR-625 amendment 2026-11-10). A store
// without coverage records (MemStore) reports complete coverage.
func (s *server) releaseTelemetryLost(ctx context.Context, telemetry any, from, until time.Time) (bool, error) {
	reader, ok := telemetry.(state.RequestTelemetryLossReader)
	if !ok {
		reader, ok = s.store.(state.RequestTelemetryLossReader)
	}
	if !ok {
		return false, nil
	}
	lost, err := reader.RequestTelemetryLostBetween(ctx, from, until)
	if err != nil {
		return false, fmt.Errorf("read request telemetry coverage: %w", err)
	}
	return lost, nil
}

// autoRollbackOn5xx hands the release's predecessor to the same
// readiness-gated rollback the REST and dashboard surfaces use, then records
// the reason so later sweeps skip the release.
func (s *server) autoRollbackOn5xx(ctx context.Context, c state.RollbackOn5xxCandidate, requests, serverErrors int64) error {
	app, err := s.store.AppByID(ctx, c.AppID)
	if err != nil {
		return fmt.Errorf("load app: %w", err)
	}
	acct, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		return fmt.Errorf("load account: %w", err)
	}
	target, err := s.rollbackOn5xxTarget(ctx, c)
	if errors.Is(err, state.ErrNotFound) {
		// The release has no predecessor in its scope (a first deploy):
		// there is nothing to revert to, so leave it serving.
		return nil
	}
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(state.WithExpectedRollbackCurrent(ctx, c.DeploymentID), http.MethodPost, "/", nil)
	if err != nil {
		return err
	}
	targetID := target.ID
	if _, _, problem := s.rollbackAppCore(request, acct, app, api.RollbackRequest{TargetDeploymentID: &targetID}, state.RollbackTriggerAuto5xx); problem != nil {
		if problem.Code == api.CodeRollbackCrossesRelease {
			// ADR-1448: automation never runs code on changes it has not
			// served with. The release keeps serving; a person decides.
			return s.rollbackOn5xxSkipped(ctx, c, acct, app, target.ID, requests, serverErrors, problem)
		}
		return fmt.Errorf("roll back to %s: %s: %s", target.ID, problem.Code, problem.Detail)
	}
	if _, err := s.store.MarkAutoRollback(ctx, c.DeploymentID, string(state.AutoRollbackReasonThresholdExceeded), time.Now().UTC()); err != nil {
		return fmt.Errorf("record auto-rollback: %w", err)
	}
	// The rollback is requested, not yet done; the outcome worker records
	// whether the previous release actually served again (ADR-1446). The
	// decision tells the customer why their release stopped serving: before
	// Hunt 34 (H34-17) release summary still showed the canary's "advance".
	s.recordFirstWakeRollbackDecision(ctx, c.DeploymentID, firstWake5xxDecision(target.ID, requests, serverErrors, ""))
	s.log.Warn("rollback-on-5xx: rollback requested", "app", app.ID, "deployment", c.DeploymentID,
		"target", target.ID, "requests", requests, "server_errors", serverErrors)
	s.audit.Emit(ctx, "app.auto_rollback_on_5xx", &acct.ID, map[string]any{
		"app_id": app.ID, "from": c.DeploymentID, "to": target.ID,
		"requests": requests, "server_errors": serverErrors, "reason": string(state.AutoRollbackReasonThresholdExceeded),
	})
	return nil
}

// rollbackOn5xxSkipped records a first-wake 5xx breach the guard could not
// roll back, as the post-release watch records its own (ADR-1445 amendment
// 2): the decision on the release carries rollback_skipped, its timeline
// shows the regression, and neither worker judges it again. The guard used to
// log the skip on every sweep and tell no one (release review 2026-11-01).
func (s *server) rollbackOn5xxSkipped(ctx context.Context, c state.RollbackOn5xxCandidate, acct state.Account, app state.App,
	targetID string, requests, serverErrors int64, problem *api.Problem) error {
	decision := firstWake5xxDecision(targetID, requests, serverErrors, problem.Code)
	if err := decision.Validate(); err != nil {
		return fmt.Errorf("first-wake 5xx decision: %w", err)
	}
	raw, err := json.Marshal(decision)
	if err != nil {
		return fmt.Errorf("encode first-wake 5xx decision: %w", err)
	}
	store, ok := s.store.(state.PostReleaseWatchStore)
	if !ok {
		return errors.New("record skipped first-wake rollback: store has no rollout decisions")
	}
	if err := store.RecordPostReleaseRolloutDecision(ctx, c.DeploymentID, raw); err != nil {
		return fmt.Errorf("record skipped first-wake rollback: %w", err)
	}
	s.log.Warn("rollback-on-5xx: skipped; the rollback would cross release commands",
		"app", app.ID, "deployment", c.DeploymentID, "target", targetID, "detail", problem.Detail)
	s.audit.Emit(ctx, "app.auto_rollback_on_5xx_skipped", &acct.ID, map[string]any{
		"app_id": app.ID, "deployment": c.DeploymentID, "target": targetID,
		"requests": requests, "server_errors": serverErrors, "reason": problem.Code,
	})
	return nil
}

// firstWake5xxDecision is the ADR-1447 record of a first-wake 5xx breach:
// rolled back to targetID, or kept serving when skipped names why not.
func firstWake5xxDecision(targetID string, requests, serverErrors int64, skipped string) api.RolloutDecision {
	return api.RolloutDecision{Kind: api.RolloutDecisionAbort, Rule: api.RolloutRuleAbortPostRelease5xx,
		Summary:        fmt.Sprintf("first-wake 5xx: %d of %d responses failed", serverErrors, requests),
		TrafficPercent: 100, StableDeploymentID: targetID,
		Candidate:       &api.RolloutDecisionSample{Requests: requests, ServerErrors: serverErrors},
		RollbackSkipped: skipped, DecidedAt: time.Now().UTC().Format(time.RFC3339Nano)}
}

// recordFirstWakeRollbackDecision stores the decision of a rollback already
// requested. The rollback stands either way, so a store error is logged.
func (s *server) recordFirstWakeRollbackDecision(ctx context.Context, deploymentID string, decision api.RolloutDecision) {
	store, ok := s.store.(state.PostReleaseWatchStore)
	if !ok || decision.Validate() != nil {
		return
	}
	raw, err := json.Marshal(decision)
	if err == nil {
		err = store.RecordPostReleaseRolloutDecision(ctx, deploymentID, raw)
	}
	if err != nil {
		s.log.Warn("rollback-on-5xx: record decision", "deployment", deploymentID, "err", err)
	}
}

// rollbackOn5xxTarget is the release the candidate replaced: the one a plain
// rollback returns to, the most recently serving in the same scope and never a
// canary aborted before it completed. The newest superseded row by creation
// could be such a canary, or a build superseded before it went live, so the
// guard rolled back to a release that never served (release review
// 2026-10-28).
func (s *server) rollbackOn5xxTarget(ctx context.Context, c state.RollbackOn5xxCandidate) (state.Deployment, error) {
	target, err := s.store.LatestSupersededDeployment(ctx, c.AppID, recoveryScope(c.Scope))
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return state.Deployment{}, state.ErrNotFound
		}
		return state.Deployment{}, fmt.Errorf("read rollback target: %w", err)
	}
	if target.ID == c.DeploymentID || !target.CreatedAt.Before(c.CreatedAt) {
		return state.Deployment{}, state.ErrNotFound
	}
	return target, nil
}

func (s *server) runRollbackOn5xxWorker(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(api.RollbackOn5xxCheckIntervalSeconds) * time.Second)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := s.rollbackOn5xxSweep(bounded, time.Now().UTC()); err != nil && ctx.Err() == nil {
			s.log.Warn("rollback-on-5xx sweep", "err", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
