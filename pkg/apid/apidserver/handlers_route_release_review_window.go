package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routeReleaseWindowReader interface {
	requestAnalyticsCompletenessReader
	ReadRouteReleaseWindow(context.Context, sqlc.ReadRouteReleaseWindowParams) ([]sqlc.ReadRouteReleaseWindowRow, error)
}

func (s *server) getAppRouteReleaseReviewWindow(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	selector, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || !canonicalReviewDeploymentID(r.PathValue("id")) {
		api.WriteProblem(w, api.ErrValidation("select a canonical candidate deployment UUID and valid query"))
		return
	}
	target, ok := s.loadRouteReleaseReviewTarget(w, r, acct, selector, false)
	if !ok {
		return
	}
	out, problem := s.readRouteReleaseReviewWindow(r.Context(), acct, target, time.Now().UTC(),
		time.Duration(limits.DebugTelemetryRetentionDays)*24*time.Hour)
	if problem == nil {
		problem = s.scopedTelemetryIdentity(r.Context(), acct, target.app, target.env)
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (s *server) readRouteReleaseReviewWindow(ctx context.Context, acct state.Account, target routeReleaseReviewTarget, now time.Time, retention time.Duration) (api.RouteReleaseReviewWindow, *api.Problem) {
	d := target.candidate
	out := api.RouteReleaseReviewWindow{AppID: target.app.ID, Scope: target.scope, EnvironmentID: target.env.ID, CandidateDeployment: d.ID}
	if problem := s.verifyRouteReviewCandidate(ctx, acct, target); problem != nil {
		return out, problem
	}
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	policy, problem := s.readRouteReleaseBudget(ctx, acct.ID, target.app.ID, target.scope, target.env.ID)
	if problem != nil {
		return out, problem
	}
	routes := budgetedRouteSelections(policy.Config)
	if len(routes) == 0 {
		out.Status = api.RouteReleaseWindowBudgetsUnconfigured
		return out, nil
	}
	target.projectCanary, problem = s.readRouteReviewProjectCanary(ctx, target)
	if problem != nil {
		return out, problem
	}
	start, end, status := routeReviewTargetCanaryBounds(target, now, retention)
	out.Status = status
	if status != api.RouteReleaseWindowReady {
		return out, nil
	}
	reader, ok := s.store.(routeReleaseWindowReader)
	if !ok {
		return out, api.ErrCapacity("canary traffic history is unavailable")
	}
	// Missing telemetry at either edge must not look like an idle minute
	// that can be trimmed out of the comparison.
	_, gaps, err := readRouteReleaseCoverage(ctx, reader, target.app.ID, requestAnalyticsWindow{From: start, Until: end, AsOf: now})
	if err != nil {
		return out, routeAnalyticsProblem(err, "canary telemetry coverage")
	}
	if len(gaps) > 0 {
		out.Status = api.RouteReleaseWindowUnavailable
		if slices.Contains(gaps, "telemetry_ingestion_pending") && !slices.Contains(gaps, "telemetry_window_incomplete") {
			out.Status = api.RouteReleaseWindowOpen
		}
		return out, nil
	}
	from, until := wholeRouteMinutes(start, end)
	rows, err := readRouteReviewServingOverlap(ctx, reader, acct, target, from, until, now)
	if err != nil {
		return out, routeAnalyticsProblem(err, "canary traffic history")
	}
	switch len(rows) {
	case 0:
		out.Status = api.RouteReleaseWindowMissingBaseline
	case 1:
		row := rows[0]
		if row.SharedMinutes < api.RouteHealthWindows {
			out.Status = api.RouteReleaseWindowInsufficientOverlap
			return out, nil
		}
		// Unattributed requests can supply another shared minute before or
		// after the span found using attributable traffic alone.
		canary := requestAnalyticsWindow{From: from, Until: until, AsOf: now}
		byRoute, _, problem := s.readRouteReleaseOverlap(ctx, acct.ID, target.app.ID, row.BaselineID, d.ID, canary, routes, new(true))
		if problem != nil {
			return out, problem
		}
		for i, samples := range byRoute {
			if len(samples) != 2 || samples[0].SharedMinutes < api.RouteHealthWindows {
				out.Status = api.RouteReleaseWindowInsufficientOverlap
				return out, nil
			}
			for _, signal := range newRouteVerdictSignals(routes[i]) {
				if routeReleaseCoverageGap(signal.Metric, samples...) != "" {
					out.Status = api.RouteReleaseWindowUnavailable
					return out, nil
				}
				if signal.Metric == "p95_ms" && samples[0].LatencySharedMinutes < api.RouteHealthWindows {
					out.Status = api.RouteReleaseWindowInsufficientOverlap
					return out, nil
				}
			}
		}
		out.BaselineDeployment = row.BaselineID
		out.From, out.Until = new(row.WindowFrom.Time.UTC()), new(row.WindowUntil.Time.UTC())
	default:
		out.Status = api.RouteReleaseWindowAmbiguousBaseline
	}
	return out, nil
}

func (s *server) verifyRouteReviewCandidate(ctx context.Context, acct state.Account, target routeReleaseReviewTarget) *api.Problem {
	storageScope := target.candidate.Scope
	if storageScope == "" {
		storageScope = api.DefaultEnvScope
	}
	missing := func() *api.Problem {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Release not found", "The candidate must belong to the selected environment")
	}
	if storageScope != target.scope && (target.scope != "production" || storageScope != api.DefaultEnvScope) {
		return missing()
	}
	if storageScope == api.DefaultEnvScope {
		return nil
	}
	reader, ok := s.store.(state.DeploymentWorkloadSpecReader)
	if !ok {
		return api.ErrCapacity("could not verify the candidate's environment")
	}
	spec, err := reader.ProjectEnvironmentWorkloadSpecForDeployment(ctx, acct.ID, target.app.ProjectID, target.candidate.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return api.ErrCapacity("could not verify the candidate's environment")
	}
	if err != nil || spec.EnvironmentID != target.env.ID {
		return missing()
	}
	return nil
}

func readRouteReviewServingOverlap(ctx context.Context, reader routeReleaseWindowReader, acct state.Account, target routeReleaseReviewTarget, from, until, asOf time.Time) ([]sqlc.ReadRouteReleaseWindowRow, error) {
	completionUntil := until.Add(api.CustomerRequestEnvelopeTimeout)
	if settled := asOf.Add(-api.RequestAnalyticsSettleLag); settled.Before(completionUntil) {
		completionUntil = settled
	}
	var baselineID pgtype.UUID
	if target.projectCanary != nil {
		baselineID = stringToPgUUID(target.projectCanary.BaselineDeploymentID)
	}
	return reader.ReadRouteReleaseWindow(ctx, sqlc.ReadRouteReleaseWindowParams{
		BaselineID: baselineID,
		AccountID:  stringToPgUUID(acct.ID), AppID: stringToPgUUID(target.app.ID),
		CandidateID: stringToPgUUID(target.candidate.ID), Scope: target.scope, EnvironmentID: target.env.ID,
		WindowFrom: pgtype.Timestamptz{Time: from, Valid: true}, WindowUntil: pgtype.Timestamptz{Time: until, Valid: true},
		CompletionUntil: pgtype.Timestamptz{Time: completionUntil, Valid: true},
	})
}

func (s *server) readRouteReviewProjectCanary(ctx context.Context, target routeReleaseReviewTarget) (*state.ProjectCanaryTrafficWindow, *api.Problem) {
	reader, ok := s.store.(interface {
		ReadProjectCanaryTrafficWindow(context.Context, state.App, string) (state.ProjectCanaryTrafficWindow, error)
	})
	if !ok || target.scope != "production" || target.app.ProjectID == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	window, err := reader.ReadProjectCanaryTrafficWindow(ctx, target.app, target.candidate.ID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, routeAnalyticsProblem(err, "project canary traffic window")
	case target.candidate.RolloutStartedAt != nil && target.candidate.RolloutStartedAt.After(window.StartedAt):
		return nil, nil
	default:
		return &window, nil
	}
}

func routeReviewTargetCanaryBounds(target routeReleaseReviewTarget, now time.Time, retention time.Duration) (time.Time, time.Time, string) {
	if window := target.projectCanary; window != nil {
		if window.EndedAt == nil && !window.Running {
			return time.Time{}, time.Time{}, api.RouteReleaseWindowUnavailable
		}
		return settledRouteReviewCanaryBounds(window.StartedAt, window.EndedAt, now, retention)
	}
	return routeReviewCanaryBounds(target.candidate, now, retention)
}

func routeReviewCanaryBounds(d state.Deployment, now time.Time, retention time.Duration) (time.Time, time.Time, string) {
	var zero time.Time
	if d.RolloutStartedAt == nil {
		if d.Status != state.DeployLive && !d.Status.IsTerminal() {
			return zero, zero, api.RouteReleaseWindowOpen
		}
		return zero, zero, api.RouteReleaseWindowUnavailable
	}
	end := routeReviewRolloutEnd(d)
	if end == nil && d.Status.IsTerminal() {
		return zero, zero, api.RouteReleaseWindowUnavailable
	}
	return settledRouteReviewCanaryBounds(*d.RolloutStartedAt, end, now, retention)
}

func settledRouteReviewCanaryBounds(start time.Time, end *time.Time, now time.Time, retention time.Duration) (time.Time, time.Time, string) {
	var zero time.Time
	if end == nil || end.After(now.Add(-api.RouteReleaseEvidenceSettleLag)) {
		return zero, zero, api.RouteReleaseWindowOpen
	}
	start, endTime := start.UTC(), end.UTC()
	if retention > 0 && start.Before(now.Add(-retention)) {
		return zero, zero, api.RouteReleaseWindowUnavailable
	}
	from, until := wholeRouteMinutes(start, endTime)
	if !until.After(from) {
		return zero, zero, api.RouteReleaseWindowUnavailable
	}
	return start, endTime, api.RouteReleaseWindowReady
}

func routeReviewRolloutEnd(d state.Deployment) *time.Time {
	end := d.RolloutCompletedAt
	if d.RolloutStartedAt == nil {
		return end
	}
	if end != nil && end.Before(*d.RolloutStartedAt) {
		end = nil
	}
	if stopped := d.ServingEndedAt; stopped != nil && !stopped.Before(*d.RolloutStartedAt) && (end == nil || stopped.Before(*end)) {
		end = stopped
	}
	return end
}
