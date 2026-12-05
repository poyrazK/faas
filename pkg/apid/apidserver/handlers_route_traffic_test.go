package apidserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routeTrafficTestStore struct {
	state.Store // teststorecheck:allow route traffic type-asserts the optional routeTrafficReader
	gaps        []string
	row         sqlc.ReadRouteTrafficRow
	read        *sqlc.ReadRouteTrafficParams
	reads       []sqlc.ReadRouteTrafficParams
	coverage    [][3]time.Time
}

func (s *routeTrafficTestStore) RouteReleaseTelemetryCompleteness(_ context.Context, _ string, from, until, completionUntil time.Time) ([]string, error) {
	s.coverage = append(s.coverage, [3]time.Time{from, until, completionUntil})
	return s.gaps, nil
}

func (s *routeTrafficTestStore) ReadRouteTraffic(_ context.Context, params sqlc.ReadRouteTrafficParams) (sqlc.ReadRouteTrafficRow, error) {
	s.read = &params
	s.reads = append(s.reads, params)
	return s.row, nil
}

func TestRouteTrafficQuery(t *testing.T) {
	selection, problem := routeTrafficQuery("method=get&path=%2Forders%2F%7Bid%7D&environment=staging&since=1h&compare=previous")
	if problem != nil || selection.path != "/orders/{id}" || selection.method != "GET" || selection.selector.Get("environment") != "staging" || !selection.compare {
		t.Fatalf("incorrect route filter: %+v %v", selection, problem)
	}
	for _, query := range []string{
		"method=GET",
		"method=GET&path=%ZZ",
		"method=GET&method=POST&path=/orders",
		"method=GET&path=/orders%3Fsecret=x",
		"method=GET&path=/orders&compare=current",
		"method=GET&path=/orders&compare=previous&compare=previous",
		url.Values{"method": {"GET"}, "path": {"/orders"}, "unknown": {"x"}}.Encode(),
	} {
		if _, problem := routeTrafficQuery(query); problem == nil {
			t.Errorf("accepted invalid query %q", query)
		}
	}
}

func TestRouteTrafficEvidence(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	from := now.Add(-time.Hour)
	settled := now.Add(-api.RouteReleaseEvidenceSettleLag).Truncate(time.Minute)
	lastSeen := settled.Add(-time.Minute)
	for _, tc := range []struct {
		name    string
		gaps    []string
		row     sqlc.ReadRouteTrafficRow
		known   bool
		wantGap string
	}{
		{name: "unknown delivery", gaps: []string{"telemetry_coverage_unknown"}},
		{name: "known loss", gaps: []string{"gateway_buffer_overwrite"}},
		{name: "ambiguous attribution", row: sqlc.ReadRouteTrafficRow{Requests: 5, AmbiguousScope: true}, wantGap: "telemetry_scope_unknown"},
		{name: "unclassified same-method traffic", row: sqlc.ReadRouteTrafficRow{RouteUnknown: true}, wantGap: "telemetry_route_unknown"},
		{name: "old telemetry without admission evidence", row: sqlc.ReadRouteTrafficRow{AdmissionUnknown: true}, wantGap: "telemetry_admission_unknown"},
		{name: "zero requests", known: true},
		{name: "last seen and error rate", row: sqlc.ReadRouteTrafficRow{
			Requests: 10, ErrorRequests: 2, LatencyRequests: 10, P95Ms: 42, LastObservedAt: pgtype.Timestamptz{Time: lastSeen, Valid: true},
		}, known: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &routeTrafficTestStore{gaps: tc.gaps, row: tc.row}
			server := &server{store: store}
			out := api.RouteTraffic{
				AppID: "11111111-1111-1111-1111-111111111111", EnvironmentID: "stage-id",
				Scope: "staging", Method: "GET", Path: "/orders", From: from, Until: settled,
			}
			window := requestAnalyticsWindow{From: from, Until: settled, AsOf: now}
			if problem := server.readRouteTraffic(t.Context(), out.AppID, window, &out); problem != nil {
				t.Fatal(problem)
			}
			wantCoverage := [3]time.Time{from, settled, settled.Add(api.CustomerRequestEnvelopeTimeout)}
			if len(store.coverage) != 1 || store.coverage[0] != wantCoverage {
				t.Fatalf("coverage = %v, want %v", store.coverage, wantCoverage)
			}
			if store.read != nil && (store.read.Scope != "staging" || store.read.EnvironmentID != "stage-id" || !store.read.WindowUntil.Time.Equal(settled) ||
				!store.read.CohortCompletedUntil.Valid || !store.read.CohortCompletedUntil.Time.Equal(wantCoverage[2])) {
				t.Fatalf("unexpected SQL parameters %+v", store.read)
			}
			if len(tc.gaps) > 0 && store.read != nil {
				t.Fatal("read route traffic without complete delivery")
			}
			if !tc.known {
				if out.Requests != nil || out.ErrorRatePct != nil || out.P95MS != nil {
					t.Fatalf("reported incomplete route metrics: %+v", out)
				}
				if tc.wantGap != "" && (len(out.TelemetryGaps) != 1 || out.TelemetryGaps[0] != tc.wantGap) {
					t.Fatalf("telemetry gaps = %v, want %s", out.TelemetryGaps, tc.wantGap)
				}
				return
			}
			if out.TelemetryComplete == nil || !*out.TelemetryComplete || out.Requests == nil || *out.Requests != tc.row.Requests {
				t.Fatalf("lost complete route count: %+v", out)
			}
			if tc.row.Requests > 0 && (out.LastObservedAt == nil || !out.LastObservedAt.Equal(lastSeen) || out.ErrorRatePct == nil || *out.ErrorRatePct != 20 || out.P95MS == nil || *out.P95MS != 42) {
				t.Fatalf("incorrect traffic metrics: %+v", out)
			}
		})
	}
}

func TestRouteReleaseTrafficRequiresLatencySamplesForP95(t *testing.T) {
	from := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
	until := from.Add(time.Hour)
	params := sqlc.ReadRouteTrafficParams{
		DeploymentID:         stringToPgUUID(testRouteCandidate),
		CohortCompletedUntil: pgtype.Timestamptz{Time: until.Add(api.CustomerRequestEnvelopeTimeout), Valid: true},
	}
	for _, count := range []int64{0, api.RouteHealthMinLatencyRequests - 1, api.RouteHealthMinLatencyRequests} {
		store := &routeTrafficTestStore{row: sqlc.ReadRouteTrafficRow{
			Requests: 200, ErrorRequests: 10, LatencyRequests: count, P95Ms: 42,
		}}
		out := api.RouteTrafficWindow{From: from, Until: until}
		_, err := readConfirmedRouteTraffic(t.Context(), store, params, &out, nil)
		if err != nil || out.Requests == nil || *out.Requests != 200 || out.ErrorRatePct == nil || *out.ErrorRatePct != 5 {
			t.Fatalf("latency count %d changed traffic totals: %+v (%v)", count, out, err)
		}
		if count < api.RouteHealthMinLatencyRequests && out.P95MS != nil ||
			count == api.RouteHealthMinLatencyRequests && (out.P95MS == nil || *out.P95MS != 42) {
			t.Fatalf("unexpected p95 for %d latency samples: %v", count, out.P95MS)
		}
	}
}

func TestRouteTrafficComparison(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	window := wholeSettledRouteTrafficWindow(requestAnalyticsWindow{From: now.Add(-time.Hour), Until: now, AsOf: now}, api.RouteReleaseEvidenceSettleLag)
	for _, retention := range []time.Duration{7 * 24 * time.Hour, time.Hour} {
		store := &routeTrafficTestStore{row: sqlc.ReadRouteTrafficRow{Requests: 1, LatencyRequests: 1, P95Ms: 42}}
		server := &server{store: store}
		response := api.RouteTraffic{
			AppID: "11111111-1111-1111-1111-111111111111", EnvironmentID: "stage-id", Scope: "staging", Method: "GET", Path: "/orders",
			From: window.From, Until: window.Until, Previous: previousRouteTrafficWindow(window, retention),
		}
		if problem := server.readRouteTraffic(t.Context(), response.AppID, window, &response); problem != nil {
			t.Fatal(problem)
		}
		previous := response.Previous
		if !previous.Until.Equal(response.From) || previous.Until.Sub(previous.From) != response.Until.Sub(response.From) {
			t.Fatalf("windows overlap or differ in length: %+v %+v", response, previous)
		}
		if retention == time.Hour {
			if previous.Requests != nil || len(store.reads) != 1 || len(previous.TelemetryGaps) != 1 || previous.TelemetryGaps[0] != "telemetry_outside_retention" {
				t.Fatalf("out-of-retention comparison read partial evidence: %+v", previous)
			}
			continue
		}
		if previous.Requests == nil || *previous.Requests != 1 || len(store.reads) != 2 {
			t.Fatalf("missing comparison evidence: %+v", previous)
		}
		wantPreviousCoverage := [3]time.Time{previous.From, previous.Until, previous.Until.Add(api.CustomerRequestEnvelopeTimeout)}
		if len(store.coverage) != 2 || store.coverage[1] != wantPreviousCoverage {
			t.Fatalf("previous-window coverage = %v, want %v", store.coverage, wantPreviousCoverage)
		}
		first, second := store.reads[0], store.reads[1]
		if second.Scope != first.Scope || second.EnvironmentID != first.EnvironmentID || second.AppID != first.AppID || second.Method != first.Method || second.Path != first.Path || !second.WindowUntil.Time.Equal(first.WindowFrom.Time) {
			t.Fatalf("comparison changed the route context: %+v to %+v", first, second)
		}
	}
}

func TestSettledWholeRouteTrafficWindow(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 4, 45, 0, time.UTC)
	lag := api.RouteReleaseEvidenceSettleLag
	wantUntil := now.Add(-lag).Truncate(time.Minute)
	wantFrom := wantUntil.Add(-time.Minute)
	query := url.Values{"since": {wantFrom.Add(-time.Second).Format(time.RFC3339)}, "until": {now.Format(time.RFC3339)}}
	req := httptest.NewRequest(http.MethodGet, "/v1/apps/demo/routes/traffic?"+query.Encode(), nil)
	window, problem := parseRouteTrafficWindow(req, now, 24*time.Hour, lag)
	if problem != nil || !window.From.Equal(wantFrom) || !window.Until.Equal(wantUntil) || window.Since != time.Minute {
		t.Fatalf("effective window = %+v, problem = %v", window, problem)
	}
	previous := previousRouteTrafficWindow(window, 24*time.Hour)
	if !previous.Until.Equal(wantFrom) || !previous.From.Equal(wantFrom.Add(-time.Minute)) {
		t.Fatalf("previous window = %+v", previous)
	}
	query.Set("since", wantFrom.Add(time.Second).Format(time.RFC3339))
	req = httptest.NewRequest(http.MethodGet, "/v1/apps/demo/routes/traffic?"+query.Encode(), nil)
	if _, problem := parseRouteTrafficWindow(req, now, 24*time.Hour, lag); problem == nil {
		t.Fatal("accepted a window without a full settled minute")
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/apps/demo/routes/traffic?since=5m", nil)
	window, problem = parseRouteTrafficWindow(withDefaultSettledRouteEnd(req, now), now, 24*time.Hour, lag)
	if problem != nil || !window.Until.Equal(wantUntil) || !window.From.Equal(wantUntil.Add(-5*time.Minute)) {
		t.Fatalf("implicit short lookback = %+v, problem = %v", window, problem)
	}
}
