package apidserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	testRouteBaseline  = "11111111-1111-4111-8111-111111111111"
	testRouteCandidate = "22222222-2222-4222-8222-222222222222"
	testRouteEnvID     = "33333333-3333-4333-8333-333333333333"
)

type routeReleaseTestStore struct {
	state.Store   // teststorecheck:allow release traffic type-asserts the optional routeReleaseReader
	markers       []sqlc.ListRouteTrafficReleasesRow
	list          sqlc.ListRouteTrafficReleasesParams
	reads         []sqlc.ReadRouteTrafficParams
	gaps          []string
	coverageErr   error
	coverageTimes [3]time.Time
	trafficErr    error
	environmentID string
	windowRows    []sqlc.ReadRouteReleaseWindowRow
	windowReads   []sqlc.ReadRouteReleaseWindowParams
}

func (s *routeReleaseTestStore) ListRouteTrafficReleases(_ context.Context, arg sqlc.ListRouteTrafficReleasesParams) ([]sqlc.ListRouteTrafficReleasesRow, error) {
	s.list = arg
	return s.markers, nil
}

func (s *routeReleaseTestStore) RequestTelemetryCompleteness(context.Context, string, time.Time, time.Time) ([]string, error) {
	return s.gaps, s.coverageErr
}

func (s *routeReleaseTestStore) RouteReleaseTelemetryCompleteness(_ context.Context, _ string, from, admissionUntil, completionUntil time.Time) ([]string, error) {
	s.coverageTimes = [3]time.Time{from, admissionUntil, completionUntil}
	return s.gaps, s.coverageErr
}

func (s *routeReleaseTestStore) GetEnvironmentRouteBudgets(_ context.Context, _, appID, scope string) (api.EnvironmentRouteBudgets, error) {
	return api.EnvironmentRouteBudgets{
		AppID: appID, Scope: scope, EnvironmentID: s.environmentID, Config: api.RouteMonitorConfig{AppID: appID},
	}, nil
}

func (s *routeReleaseTestStore) ReadRouteTraffic(_ context.Context, arg sqlc.ReadRouteTrafficParams) (sqlc.ReadRouteTrafficRow, error) {
	s.reads = append(s.reads, arg)
	if s.trafficErr != nil {
		return sqlc.ReadRouteTrafficRow{}, s.trafficErr
	}
	if arg.DeploymentID == stringToPgUUID(testRouteCandidate) {
		return sqlc.ReadRouteTrafficRow{Requests: 10, ErrorRequests: 1, LatencyRequests: 10, P95Ms: 150, MeasurementFingerprint: "candidate"}, nil
	}
	return sqlc.ReadRouteTrafficRow{Requests: 100, ErrorRequests: 5, LatencyRequests: 100, P95Ms: 80, MeasurementFingerprint: "baseline"}, nil
}

func TestRouteReleaseQuery(t *testing.T) {
	core := "method=GET&path=/orders"
	for _, raw := range []string{
		core, core + "&environment=staging&candidate=" + testRouteCandidate,
		core + "&environment=staging&baseline=" + testRouteCandidate + "&candidate=" + testRouteCandidate,
		core + "&environment=staging&baseline=bad&candidate=" + testRouteCandidate,
		core + "&environment=staging&compare=previous",
	} {
		if _, _, _, problem := routeReleaseQuery(raw); problem == nil {
			t.Errorf("accepted invalid release query %q", raw)
		}
	}
	valid := core + "&environment=staging&baseline=" + testRouteBaseline + "&candidate=" + testRouteCandidate
	if selection, base, candidate, problem := routeReleaseQuery(valid); problem != nil || base != testRouteBaseline ||
		candidate != testRouteCandidate || selection.selector.Get("environment") != "staging" {
		t.Fatalf("valid release pair rejected: %v %s %s %v", selection, base, candidate, problem)
	}
}

func TestRouteReleaseTrafficWindowDefaultsToSettledEvidence(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 30, 0, time.UTC)
	const retention = 48 * time.Hour
	request := httptest.NewRequest(http.MethodGet, "/?since=1h", nil)
	window, problem := routeReleaseTrafficWindow(request, now, retention, true)
	wantUntil := now.Add(-api.RouteReleaseEvidenceSettleLag).Truncate(time.Minute)
	if problem != nil || !window.Until.Equal(wantUntil) || window.Until.Sub(window.From) != time.Hour {
		t.Fatalf("comparison defaults to %v, want one hour ending %s: %v", window, wantUntil, problem)
	}
	store := &routeReleaseTestStore{}
	complete, gaps, err := readRouteReleaseCoverage(t.Context(), store, testRouteEnvID, window)
	if err != nil || complete == nil || !*complete || len(gaps) != 0 {
		t.Fatalf("the default window is still settling: %v (%v)", gaps, err)
	}
	if want := [3]time.Time{window.From, window.Until, window.Until.Add(api.CustomerRequestEnvelopeTimeout)}; store.coverageTimes != want {
		t.Fatalf("coverage bounds = %v, want %v", store.coverageTimes, want)
	}
	markers, problem := routeReleaseTrafficWindow(request, now, retention, false)
	if problem != nil || !markers.Until.Equal(now.Add(-api.RequestAnalyticsSettleLag).Truncate(time.Minute)) {
		t.Fatalf("marker listing should use the ordinary telemetry window: %v (%v)", markers, problem)
	}
	explicit := httptest.NewRequest(http.MethodGet, "/?since=1h&until=2026-12-01T11:55:00Z", nil)
	window, problem = routeReleaseTrafficWindow(explicit, now, retention, true)
	if problem != nil || !window.Until.Equal(time.Date(2026, 12, 1, 11, 55, 0, 0, time.UTC)) {
		t.Fatalf("explicit end changed: %v (%v)", window, problem)
	}
}

func TestRouteReleaseComparisonHonorsWindowScopeAndSample(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	window := requestAnalyticsWindow{From: now.Add(-time.Hour), Until: now.Add(-30 * time.Minute), AsOf: now}
	store := &routeReleaseTestStore{environmentID: testRouteEnvID, markers: []sqlc.ListRouteTrafficReleasesRow{
		{ID: testRouteBaseline, Scope: "staging", Revision: 42, Status: "live", TrafficPercent: 90,
			MarkerAt: pgtype.Timestamptz{Time: window.From, Valid: true}},
		{ID: testRouteCandidate, Scope: "staging", Revision: 43, Status: "live", TrafficPercent: 10},
	}}
	s := &server{store: store}
	read := func() (api.RouteReleaseTraffic, *api.Problem) {
		return s.readAppRouteReleases(t.Context(), testRouteBaseline, testRouteCandidate, testRouteEnvID,
			"staging", routeTrafficSelection{path: "/orders", method: "GET"}, window, testRouteBaseline, testRouteCandidate, nil)
	}
	reply, problem := read()
	pair := reply.Comparison
	if problem != nil || pair == nil || pair.Baseline.P95MS == nil || *pair.Baseline.P95MS != 80 ||
		pair.Candidate.Requests == nil || *pair.Candidate.Requests != 10 || pair.Candidate.P95MS != nil || pair.Candidate.ErrorRatePct != nil {
		t.Fatalf("unexpected release evidence: %+v %+v %v", reply, pair, problem)
	}
	if len(store.reads) != 2 || store.list.Scope != "staging" || store.list.EnvironmentID != stringToPgUUID(testRouteEnvID) {
		t.Fatalf("invalid scoped query: %+v %+v", store.list, store.reads)
	}
	for i, id := range []string{testRouteBaseline, testRouteCandidate} {
		args := store.reads[i]
		if args.Scope != "staging" || args.EnvironmentID != testRouteEnvID || args.DeploymentID != stringToPgUUID(id) ||
			!args.WindowFrom.Time.Equal(window.From) || !args.WindowUntil.Time.Equal(window.Until) || args.Method != "GET" || args.Path != "/orders" {
			t.Fatalf("mixed cohort or window: %+v", args)
		}
	}
	store.gaps = []string{"telemetry_coverage_unknown"}
	reply, problem = read()
	pair = reply.Comparison
	if problem != nil || pair == nil || pair.Candidate.Requests != nil || pair.Baseline.Requests != nil || len(store.reads) != 2 {
		t.Fatalf("reported traffic without evidence: %+v %v", pair, problem)
	}
	store.gaps, store.coverageErr = nil, state.ErrRouteAnalyticsTimeout
	if reply, problem := read(); problem == nil || problem.Status != http.StatusServiceUnavailable || reply.Comparison != nil {
		t.Fatalf("coverage timeout returned comparison data: %+v %v", reply, problem)
	}
	store.coverageErr, store.trafficErr = nil, state.ErrRouteAnalyticsTimeout
	if reply, problem := read(); problem == nil || problem.Status != http.StatusServiceUnavailable || reply.Comparison != nil {
		t.Fatalf("traffic timeout returned comparison data: %+v %v", reply, problem)
	}
	store.markers = store.markers[:1]
	if _, problem := read(); problem == nil || problem.Status != http.StatusNotFound {
		t.Fatalf("selected release absent from scoped history: %v", problem)
	}
}

func TestRouteReleaseComparisonKeepsProductionScopeForLegacyBaseline(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	window := requestAnalyticsWindow{From: now.Add(-time.Hour), Until: now.Add(-30 * time.Minute), AsOf: now}
	store := &routeReleaseTestStore{environmentID: testRouteEnvID, markers: []sqlc.ListRouteTrafficReleasesRow{
		{ID: testRouteBaseline, Scope: "default"},
		{ID: testRouteCandidate, Scope: "production"},
	}}
	s := &server{store: store}
	out, problem := s.readAppRouteReleases(t.Context(), testRouteBaseline, testRouteCandidate, testRouteEnvID,
		"production", routeTrafficSelection{path: "/orders", method: "GET"}, window, testRouteBaseline, testRouteCandidate, nil)
	if problem != nil || out.Comparison == nil || len(store.reads) != 2 {
		t.Fatalf("production comparison = %+v (%v), reads %+v", out.Comparison, problem, store.reads)
	}
	if baseline := store.reads[0]; baseline.Scope != "production" || baseline.DeploymentID != stringToPgUUID(testRouteBaseline) {
		t.Fatalf("legacy baseline query = %+v, want selected baseline in production scope", baseline)
	}
}
