package apidserver

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const routeTrafficReleaseLimit = 50

type routeReleaseReader interface {
	routeTrafficReader
	routeReleaseCoverageReader
	ListRouteTrafficReleases(context.Context, sqlc.ListRouteTrafficReleasesParams) ([]sqlc.ListRouteTrafficReleasesRow, error)
}

func routeReleaseQuery(raw string) (routeTrafficSelection, string, string, *api.Problem) {
	query, err := url.ParseQuery(raw)
	if err != nil {
		return routeTrafficSelection{}, "", "", api.ErrValidation("invalid release traffic query")
	}
	baseline, candidate := query.Get("baseline"), query.Get("candidate")
	_, compare := query["compare"]
	if compare || len(query["baseline"]) > 1 || len(query["candidate"]) > 1 ||
		(len(query["baseline"]) == 1 && baseline == "") || (len(query["candidate"]) == 1 && candidate == "") ||
		(baseline == "") != (candidate == "") || (baseline != "" && baseline == candidate) {
		return routeTrafficSelection{}, "", "", api.ErrValidation("select two different releases to compare")
	}
	for _, id := range []string{baseline, candidate} {
		if id != "" {
			parsed, err := uuid.Parse(id)
			if err != nil || parsed == uuid.Nil || parsed.String() != id {
				return routeTrafficSelection{}, "", "", api.ErrValidation("releases must be canonical deployment UUIDs")
			}
		}
	}
	query.Del("baseline")
	query.Del("candidate")
	selection, problem := routeTrafficQuery(query.Encode())
	if problem == nil && len(selection.selector) == 0 {
		problem = api.ErrValidation("select an environment or scope=default")
	}
	return selection, baseline, candidate, problem
}

func (s *server) getAppRouteReleases(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	selection, baseline, candidate, problem := routeReleaseQuery(r.URL.RawQuery)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	app, env, scope, _, problem := s.telemetryEnvironmentFor(w, r, acct, app, selection.selector, true)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	retention := time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
	window, problem := routeReleaseTrafficWindow(r, time.Now().UTC().Truncate(time.Microsecond), retention, baseline != "")
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	out, problem := s.readAppRouteReleases(r.Context(), acct.ID, app.ID, env.ID, scope, selection, window, baseline, candidate, nil)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.scopedTelemetryIdentity(r.Context(), acct, app, env); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if out.Comparison != nil && out.Comparison.Verdict != nil && !out.Until.After(window.AsOf.Add(-api.RouteReleaseEvidenceSettleLag)) {
		if _, digest, err := routeVerdictEvidence(out); err == nil {
			out.Comparison.EvidenceSHA256 = digest
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func routeReleaseTrafficWindow(r *http.Request, now time.Time, retention time.Duration, compare bool) (requestAnalyticsWindow, *api.Problem) {
	query := r.URL.Query()
	if compare && !query.Has("until") {
		// Leave time for requests admitted at the end of the window to finish.
		end := now.UTC().Add(-api.RouteReleaseEvidenceSettleLag).Truncate(time.Minute)
		r = r.Clone(r.Context())
		query.Set("until", end.Format(time.RFC3339))
		r.URL.RawQuery = query.Encode()
	}
	window, err := parseRequestAnalyticsWindowInput(r, now, retention, "24h")
	if err != nil {
		return window, api.ErrValidation(err.Error())
	}
	return settledWholeRouteTrafficWindow(window)
}

func (s *server) readAppRouteReleases(ctx context.Context, accountID, appID, environmentID, scope string, selection routeTrafficSelection, window requestAnalyticsWindow, baseline, candidate string, measurements *state.RouteReleaseMeasurements) (api.RouteReleaseTraffic, *api.Problem) {
	out := api.RouteReleaseTraffic{
		AppID: appID, Scope: scope, EnvironmentID: environmentID, Method: selection.method, Path: selection.path,
		From: window.From, Until: window.Until, Releases: []api.RouteTrafficRelease{},
		MinimumRequests: api.RouteHealthMinRequests, MinimumLatencyRequests: api.RouteHealthMinLatencyRequests,
	}
	reader, ok := s.store.(routeReleaseReader)
	if !ok {
		return out, api.ErrCapacity("release traffic is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	params := sqlc.ReadRouteTrafficParams{
		AccountID: stringToPgUUID(accountID), AppID: stringToPgUUID(appID), EnvironmentID: environmentID,
		Scope: scope, Method: selection.method, Path: selection.path,
	}
	rows, err := loadRouteTrafficReleaseRows(ctx, reader, accountID, appID, environmentID, scope, baseline, candidate, window.Until)
	if err != nil {
		return out, routeAnalyticsProblem(err, "route release history")
	}
	out.Releases, out.ReleasesTruncated = routeTrafficReleaseMarkers(rows), len(rows) > routeTrafficReleaseLimit
	selected := make(map[string]sqlc.ListRouteTrafficReleasesRow, 2)
	for _, row := range rows {
		if row.ID == baseline || row.ID == candidate {
			selected[row.ID] = row
		}
	}

	if baseline == "" {
		return out, nil
	}
	if len(selected) != 2 {
		return out, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Release not found", "Both releases must belong to the selected app and environment")
	}
	complete, gaps, err := readRouteReleaseCoverage(ctx, reader, appID, window)
	if err != nil {
		return out, routeAnalyticsProblem(err, "route release telemetry coverage")
	}
	complete, gaps = coverageUnknownVerdict(complete, gaps)
	read := func(row sqlc.ListRouteTrafficReleasesRow, fingerprint *string) (api.RouteTrafficWindow, error) {
		data := api.RouteTrafficWindow{From: window.From, Until: window.Until, TelemetryComplete: complete, TelemetryGaps: gaps}
		if complete == nil || !*complete {
			return data, nil
		}
		arg := params
		arg.DeploymentID = stringToPgUUID(row.ID)
		arg.CohortCompletedUntil = pgtype.Timestamptz{Time: window.Until.Add(api.CustomerRequestEnvelopeTimeout), Valid: true}
		if _, err := readConfirmedRouteTraffic(ctx, reader, arg, &data, fingerprint); err != nil {
			return data, err
		}
		return data, nil
	}
	trafficMeasurements := state.RouteReleaseTrafficMeasurement{Method: selection.method, Path: selection.path}
	baselineTraffic, err := read(selected[baseline], &trafficMeasurements.Baseline)
	if err != nil {
		return out, routeAnalyticsProblem(err, "baseline route traffic")
	}
	candidateTraffic, err := read(selected[candidate], &trafficMeasurements.Candidate)
	if err != nil {
		return out, routeAnalyticsProblem(err, "candidate route traffic")
	}
	if measurements != nil && complete != nil && *complete {
		measurements.Traffic = &trafficMeasurements
	}
	verdict, problem := s.routeReleaseVerdict(ctx, accountID, window, out, baseline, candidate, complete, gaps, measurements)
	if problem != nil {
		return out, problem
	}
	out.Comparison = &api.RouteReleaseComparison{
		BaselineDeployment: baseline, CandidateDeployment: candidate,
		Baseline: baselineTraffic, Candidate: candidateTraffic, Verdict: verdict,
	}
	return out, nil
}

func loadRouteTrafficReleaseRows(ctx context.Context, reader routeReleaseReader, accountID, appID, environmentID, scope, baseline, candidate string, until time.Time) ([]sqlc.ListRouteTrafficReleasesRow, error) {
	return reader.ListRouteTrafficReleases(ctx, sqlc.ListRouteTrafficReleasesParams{
		AccountID: stringToPgUUID(accountID), AppID: stringToPgUUID(appID), Scope: scope, EnvironmentID: stringToPgUUID(environmentID),
		BaselineID: stringToPgUUID(baseline), CandidateID: stringToPgUUID(candidate),
		WindowUntil: pgtype.Timestamptz{Time: until, Valid: true},
	})
}

func routeTrafficReleaseMarkers(rows []sqlc.ListRouteTrafficReleasesRow) []api.RouteTrafficRelease {
	markers := make([]api.RouteTrafficRelease, 0, min(len(rows), routeTrafficReleaseLimit))
	for _, row := range rows[:min(len(rows), routeTrafficReleaseLimit)] {
		marker := api.RouteTrafficRelease{DeploymentID: row.ID, Revision: row.Revision, CommitSHA: row.CommitSha.String,
			Status: row.Status, MarkerAt: row.MarkerAt.Time, MarkerKind: row.MarkerKind}
		if row.Status == "live" {
			marker.TrafficPercent = &row.TrafficPercent
		}
		markers = append(markers, marker)
	}
	return markers
}
