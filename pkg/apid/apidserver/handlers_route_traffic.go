package apidserver

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routeTrafficReader interface {
	routeReleaseCoverageReader
	ReadRouteTraffic(context.Context, sqlc.ReadRouteTrafficParams) (sqlc.ReadRouteTrafficRow, error)
}

type routeTrafficSelection struct {
	path, method string
	selector     url.Values
	compare      bool
}

func (s *server) getAppRouteTraffic(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	selection, problem := routeTrafficQuery(r.URL.RawQuery)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	app, env, scope, _, problem := s.telemetryEnvironmentFor(w, r, acct, app, selection.selector, len(selection.selector) != 0)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	retention := time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
	now := time.Now().UTC()
	window, problem := parseRouteTrafficWindow(withDefaultSettledRouteEnd(r, now), now, retention, api.RouteReleaseEvidenceSettleLag)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	out := api.RouteTraffic{AppID: app.ID, Scope: scope, EnvironmentID: env.ID, Method: selection.method, Path: selection.path, From: window.From, Until: window.Until}
	if selection.compare {
		out.Previous = previousRouteTrafficWindow(window, retention)
	}
	if problem := s.readRouteTraffic(r.Context(), acct.ID, window, &out); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.scopedTelemetryIdentity(r.Context(), acct, app, env); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func routeTrafficQuery(raw string) (routeTrafficSelection, *api.Problem) {
	query, err := url.ParseQuery(raw)
	if err != nil {
		return routeTrafficSelection{}, api.ErrValidation("invalid route traffic query")
	}
	out := routeTrafficSelection{selector: url.Values{}}
	for key, values := range query {
		if len(values) != 1 || values[0] == "" {
			return routeTrafficSelection{}, api.ErrValidation("each route traffic parameter must have one value")
		}
		switch key {
		case "environment", "scope":
			out.selector[key] = values
		case "compare":
			if values[0] != "previous" {
				return routeTrafficSelection{}, api.ErrValidation("compare must be previous")
			}
			out.compare = true
		case "method", "path", "since", "until":
		default:
			return routeTrafficSelection{}, api.ErrValidation("unknown route traffic parameter")
		}
	}
	path, method, err := parseRequestAnalyticsRouteFilter(query.Get("path"), query.Get("method"))
	if err != nil {
		return routeTrafficSelection{}, api.ErrValidation(err.Error())
	}
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\x00\r\n?#") {
		return routeTrafficSelection{}, api.ErrValidation("path must be a route path beginning with /")
	}
	out.path, out.method = path, method
	return out, nil
}

func withDefaultSettledRouteEnd(r *http.Request, now time.Time) *http.Request {
	query := r.URL.Query()
	if query.Has("until") {
		return r
	}
	// Service outcomes can arrive at completion with a receipt time from
	// before forwarding. Anchor implicit lookbacks after they can arrive.
	end := now.UTC().Add(-api.RouteReleaseEvidenceSettleLag).Truncate(time.Minute)
	r = r.Clone(r.Context())
	query.Set("until", end.Format(time.RFC3339))
	r.URL.RawQuery = query.Encode()
	return r
}

// Raw telemetry includes rows collapsed by UTC minute. Reading a partial
// minute would silently drop or include requests outside the reported bounds.
func parseRouteTrafficWindow(r *http.Request, now time.Time, retention, settleLag time.Duration) (requestAnalyticsWindow, *api.Problem) {
	window, err := parseRequestAnalyticsWindowInput(r, now, retention, "24h")
	if err != nil {
		return window, api.ErrValidation(err.Error())
	}
	window = wholeSettledRouteTrafficWindow(window, settleLag)
	if !window.Until.After(window.From) {
		return window, api.ErrValidation("select a window with at least one settled whole minute of retained route traffic")
	}
	return window, nil
}

func wholeSettledRouteTrafficWindow(window requestAnalyticsWindow, settleLag time.Duration) requestAnalyticsWindow {
	settledUntil := window.AsOf.Add(-settleLag)
	until := window.Until
	if until.After(settledUntil) {
		until = settledUntil
	}
	window.From, window.Until = wholeRouteMinutes(window.From.UTC(), until.UTC())
	window.Since = window.Until.Sub(window.From)
	return window
}

func previousRouteTrafficWindow(current requestAnalyticsWindow, retention time.Duration) *api.RouteTrafficWindow {
	previous := &api.RouteTrafficWindow{
		From:  current.From.Add(-current.Until.Sub(current.From)),
		Until: current.From,
	}
	if retention > 0 && previous.From.Before(current.AsOf.Add(-retention)) {
		previous.TelemetryGaps = []string{"telemetry_outside_retention"}
	}
	return previous
}

func (s *server) readRouteTraffic(ctx context.Context, accountID string, window requestAnalyticsWindow, out *api.RouteTraffic) *api.Problem {
	reader, ok := optional.As[routeTrafficReader](s.store)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, api.RouteAnalyticsQueryTimeout)
	defer cancel()
	params := sqlc.ReadRouteTrafficParams{
		AccountID: stringToPgUUID(accountID), AppID: stringToPgUUID(out.AppID), EnvironmentID: out.EnvironmentID,
		Scope: out.Scope, Method: out.Method, Path: out.Path,
	}
	current := api.RouteTrafficWindow{From: window.From, Until: window.Until}
	lastObservedAt, err := s.readRouteTrafficWindow(ctx, reader, params, out.AppID, window.AsOf, &current)
	if err != nil {
		return routeAnalyticsProblem(err, "route traffic")
	}
	out.TelemetryComplete, out.TelemetryGaps = current.TelemetryComplete, current.TelemetryGaps
	out.Requests, out.ErrorRatePct, out.P95MS = current.Requests, current.ErrorRatePct, current.P95MS
	out.LastObservedAt = lastObservedAt
	if out.Previous != nil && len(out.Previous.TelemetryGaps) == 0 {
		if _, err := s.readRouteTrafficWindow(ctx, reader, params, out.AppID, window.AsOf, out.Previous); err != nil {
			out.Previous.TelemetryComplete = nil
			out.Previous.TelemetryGaps = []string{"telemetry_read_unavailable"}
		}
	}
	return nil
}

func (s *server) readRouteTrafficWindow(ctx context.Context, reader routeTrafficReader, params sqlc.ReadRouteTrafficParams, appID string, asOf time.Time, out *api.RouteTrafficWindow) (*time.Time, error) {
	window := requestAnalyticsWindow{From: out.From, Until: out.Until, AsOf: asOf}
	complete, gaps, err := readRouteReleaseCoverage(ctx, reader, appID, window)
	if err != nil && s.log != nil {
		s.log.Warn("route traffic completeness check failed", "app_id", appID, "err", err)
	}
	out.TelemetryComplete, out.TelemetryGaps = coverageUnknownVerdict(complete, gaps)
	if out.TelemetryComplete == nil || !*out.TelemetryComplete {
		return nil, nil
	}
	// Assign public and service requests to the same admission cohort,
	// even when their telemetry timestamps fall on different sides of it.
	params.CohortCompletedUntil = pgtype.Timestamptz{Time: out.Until.Add(api.CustomerRequestEnvelopeTimeout), Valid: true}
	return readConfirmedRouteTraffic(ctx, reader, params, out, nil)
}

func readConfirmedRouteTraffic(ctx context.Context, reader routeTrafficReader, params sqlc.ReadRouteTrafficParams, out *api.RouteTrafficWindow, fingerprint *string) (*time.Time, error) {
	minimumRequests, minimumLatencyRequests := int64(1), int64(1)
	if params.DeploymentID.Valid {
		minimumRequests, minimumLatencyRequests = api.RouteHealthMinRequests, api.RouteHealthMinLatencyRequests
	}
	params.WindowFrom = pgtype.Timestamptz{Time: out.From, Valid: true}
	params.WindowUntil = pgtype.Timestamptz{Time: out.Until, Valid: true}
	row, err := reader.ReadRouteTraffic(ctx, params)
	if err != nil {
		return nil, err
	}
	if fingerprint != nil {
		*fingerprint = row.MeasurementFingerprint
	}
	if row.AmbiguousScope {
		out.TelemetryComplete = nil
		out.TelemetryGaps = []string{"telemetry_scope_unknown"}
		return nil, nil
	}
	if row.RouteUnknown {
		out.TelemetryComplete = nil
		out.TelemetryGaps = []string{"telemetry_route_unknown"}
		return nil, nil
	}
	if row.AdmissionUnknown {
		out.TelemetryComplete = nil
		out.TelemetryGaps = []string{"telemetry_admission_unknown"}
		return nil, nil
	}
	out.Requests = &row.Requests
	if row.Requests >= minimumRequests {
		out.ErrorRatePct = new(requestErrorRatePct(row.Requests, row.ErrorRequests))
	}
	if row.LatencyRequests >= minimumLatencyRequests {
		out.P95MS = &row.P95Ms
	}
	if row.Requests > 0 && row.LastObservedAt.Valid {
		return &row.LastObservedAt.Time, nil
	}
	return nil, nil
}
