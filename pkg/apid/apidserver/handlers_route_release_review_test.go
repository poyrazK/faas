package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routeReviewTestStore struct {
	routeReleaseTestStore
	policy     api.EnvironmentRouteBudgets
	rows       []sqlc.ReadRouteReleaseOverlapRow
	args       []sqlc.ReadRouteReleaseOverlapParams
	reads      int
	overlapErr error
}

func (s *routeReviewTestStore) GetEnvironmentRouteBudgets(context.Context, string, string, string) (api.EnvironmentRouteBudgets, error) {
	s.reads++
	return s.policy, nil
}

func (s *routeReviewTestStore) ReadRouteReleaseOverlap(_ context.Context, arg sqlc.ReadRouteReleaseOverlapParams) ([]sqlc.ReadRouteReleaseOverlapRow, error) {
	s.args = append(s.args, arg)
	return s.rows, s.overlapErr
}

type unavailableRouteProjectCanaryStore struct {
	*routeReviewTestStore
	state.ProjectEnvironmentWorkloadSpecReader
	canaryReads int
}

func (s *unavailableRouteProjectCanaryStore) ReadProjectCanaryTrafficWindow(context.Context, state.App, string) (state.ProjectCanaryTrafficWindow, error) {
	s.canaryReads++
	return state.ProjectCanaryTrafficWindow{}, state.ErrRouteAnalyticsTimeout
}

func TestExplicitProductionRouteReviewDoesNotReadProjectCanary(t *testing.T) {
	e := setup(t, api.PlanPro)
	ctx := t.Context()
	project, err := e.store.CreateProject(ctx, state.Project{AccountID: e.acct.ID, Slug: "review-production"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, ProjectID: project.ID, Slug: "review-api",
		Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 5, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	env, err := e.store.ProjectEnvironmentBySlug(ctx, e.acct.ID, project.ID, "production")
	if err != nil {
		t.Fatal(err)
	}
	createRelease := func(id string) state.Deployment {
		dep, err := e.store.CreateDeployment(ctx, state.Deployment{ID: id, AppID: app.ID, Scope: api.DefaultEnvScope, ImageDigest: "sha256:review"})
		if err != nil {
			t.Fatal(err)
		}
		return dep
	}
	baseline, candidate := createRelease(testRouteBaseline), createRelease(testRouteCandidate)
	store := &unavailableRouteProjectCanaryStore{
		ProjectEnvironmentWorkloadSpecReader: e.store,
		routeReviewTestStore: &routeReviewTestStore{
			routeReleaseTestStore: routeReleaseTestStore{Store: e.store, markers: []sqlc.ListRouteTrafficReleasesRow{
				{ID: baseline.ID, Scope: api.DefaultEnvScope},
				{ID: candidate.ID, Scope: api.DefaultEnvScope},
			}},
			policy: api.EnvironmentRouteBudgets{AppID: app.ID, Scope: "production", EnvironmentID: env.ID,
				Config: api.RouteMonitorConfig{AppID: app.ID}},
		},
	}
	e.s.store = store
	until := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
	endpoint := "/v1/apps/" + app.Slug + "/deployments/" + candidate.ID + "/route-review?environment=production&until=" + until.Format(time.RFC3339)
	reply := e.do(t, http.MethodGet, endpoint+"&baseline="+baseline.ID+"&since=1h", nil, nil)
	var review api.RouteReleaseReview
	if reply.Code != http.StatusOK || store.canaryReads != 0 || json.Unmarshal(reply.Body.Bytes(), &review) != nil ||
		review.BaselineDeployment != baseline.ID || !review.From.Equal(until.Add(-time.Hour)) || !review.Until.Equal(until) {
		t.Fatalf("explicit production review could not bypass the unavailable graph: %d %s", reply.Code, reply.Body)
	}
	if reply := e.do(t, http.MethodGet, endpoint, nil, nil); reply.Code != http.StatusServiceUnavailable || store.canaryReads != 1 {
		t.Fatalf("automatic baseline should attempt one Production graph read: %d %s (reads=%d)", reply.Code, reply.Body, store.canaryReads)
	}
}

func TestRouteReleaseReviewSharesPolicyAndKeepsRouteSamplesSeparate(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	window := requestAnalyticsWindow{From: now.Add(-time.Hour), Until: now.Add(-30 * time.Minute), AsOf: now}
	completeFrom := pgtype.Timestamptz{Time: window.From, Valid: true}
	completeUntil := pgtype.Timestamptz{Time: window.From.Add(2 * time.Minute), Valid: true}
	threshold := int64(500)
	store := &routeReviewTestStore{
		policy: api.EnvironmentRouteBudgets{AppID: testRouteEnvID, Scope: "staging", EnvironmentID: testRouteEnvID,
			BudgetSource: "environment_policy", Config: api.RouteMonitorConfig{AppID: testRouteEnvID, Enabled: true, Revision: 17,
				Routes: []api.RouteMonitorRoute{
					{Method: "GET", Path: "/quiet", MaxP95MS: 150},
					{Method: "GET", Path: "/orders", Max5xxRateBPS: &threshold},
				}}},
		rows: []sqlc.ReadRouteReleaseOverlapRow{
			{RouteOrdinal: 2, DeploymentID: testRouteBaseline, Requests: 100, WeightedSampleRequests: 100, ServerErrorRatePct: 1, P95Ms: 80, SharedMinutes: 2, SharedFrom: completeFrom, SharedUntil: completeUntil,
				LatencyRequests: 100, WeightedLatencySampleRequests: 100, LatencySharedMinutes: 2},
			{RouteOrdinal: 2, DeploymentID: testRouteCandidate, Requests: 100, WeightedSampleRequests: 100, ServerErrorRatePct: 9, P95Ms: 110, SharedMinutes: 2, SharedFrom: completeFrom, SharedUntil: completeUntil,
				LatencyRequests: 100, WeightedLatencySampleRequests: 100, LatencySharedMinutes: 2},
		},
	}
	s := &server{store: store}
	input := api.RouteReleaseReview{AppID: testRouteEnvID, EnvironmentID: testRouteEnvID, Scope: "staging",
		BaselineDeployment: testRouteBaseline, CandidateDeployment: testRouteCandidate}
	out, problem := s.readBudgetedRouteReview(t.Context(), store, testRouteBaseline, input, window, nil)
	if problem != nil || len(out.Routes) != 2 || out.Routes[0].Path != "/orders" || out.Routes[1].Path != "/quiet" {
		t.Fatalf("unexpected route review: %+v %v", out, problem)
	}
	regressed, quiet := out.Routes[0].Verdict, out.Routes[1].Verdict
	if regressed.Status != routeVerdictRegressed || regressed.BudgetRevision == nil || *regressed.BudgetRevision != 17 ||
		regressed.CandidateRequests == nil || *regressed.CandidateRequests != 100 || quiet.Status != routeVerdictUnknown || quiet.CandidateRequests != nil {
		t.Fatalf("route evidence mixed: %+v / %+v", regressed, quiet)
	}
	if errors, latency := out.Routes[0].ErrorRateDeltaPP, out.Routes[0].P95DeltaMS; errors == nil || *errors != 8 || latency == nil || *latency != 30 {
		t.Fatalf("review should show both measured changes: %+v", out.Routes[0])
	}
	if store.reads != 1 || len(store.args) != 1 || store.args[0].Scope != input.Scope || !reflect.DeepEqual(store.args[0].Paths, []string{"/quiet", "/orders"}) {
		t.Fatalf("expected one policy read and one batch: %d %+v", store.reads, store.args)
	}
	store.rows[0].RouteOrdinal, store.rows[1].RouteOrdinal = 1, 1
	exact, problem := s.routeReleaseVerdict(t.Context(), testRouteBaseline, window, api.RouteReleaseTraffic{
		AppID: input.AppID, EnvironmentID: input.EnvironmentID, Scope: input.Scope, Method: "GET", Path: "/orders",
	}, testRouteBaseline, testRouteCandidate, new(true), nil, nil)
	if problem != nil || exact == nil || !reflect.DeepEqual(*exact, regressed) {
		t.Fatalf("review verdict differs from the exact-route verdict: %+v / %+v (%v)", regressed, exact, problem)
	}

	store.overlapErr = state.ErrRouteAnalyticsTimeout
	out, problem = s.readBudgetedRouteReview(t.Context(), store, testRouteBaseline, input, window, nil)
	if problem == nil || problem.Status != http.StatusServiceUnavailable || len(out.Routes) != 0 {
		t.Fatalf("timed-out review returned route verdicts: %+v %v", out, problem)
	}
}

func TestRouteReleaseReviewWindowUsesCompletedRollout(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name               string
		completed, wantEnd time.Time
	}{
		{"whole minute", now.Add(-4 * time.Hour), now.Add(-4 * time.Hour)},
		{"partial minute", now.Add(-4*time.Hour + 35*time.Second), now.Add(-4 * time.Hour)},
		{"completion settling", now.Add(-35 * time.Second), now.Add(-api.RequestAnalyticsSettleLag)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := state.Deployment{RolloutCompletedAt: &tc.completed}
			request := httptest.NewRequest("GET", "/?since=1h", nil)
			window, err := routeReleaseReviewWindow(request, routeReleaseReviewTarget{candidate: candidate}, now, 72*time.Hour)
			if err != nil || !window.Until.Equal(tc.wantEnd) || !window.From.Equal(tc.wantEnd.Add(-time.Hour)) {
				t.Fatalf("review window = %+v (%v), want one hour ending at %s", window, err, tc.wantEnd)
			}
		})
	}
}

func TestRouteReleaseReviewWindowDefaultsToSettledEvidence(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 30, 0, time.UTC)
	request := httptest.NewRequest("GET", "/?since=1h", nil)
	window, err := routeReleaseReviewWindow(request, routeReleaseReviewTarget{}, now, 72*time.Hour)
	wantUntil := now.Add(-api.RouteReleaseEvidenceSettleLag).Truncate(time.Minute)
	if err != nil || !window.Until.Equal(wantUntil) || !window.From.Equal(wantUntil.Add(-time.Hour)) {
		t.Fatalf("review window = %+v (%v), want one hour ending at %s", window, err, wantUntil)
	}
}

func TestRouteReleaseReviewWindowDefaultsToProjectCanary(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	started, ended := now.Add(-time.Hour), now.Add(-45*time.Minute+35*time.Second)
	wholeEnd := ended.Truncate(time.Minute)
	target := routeReleaseReviewTarget{projectCanary: &state.ProjectCanaryTrafficWindow{
		BaselineDeploymentID: testRouteBaseline, StartedAt: started, EndedAt: &ended,
	}}
	for _, tc := range []struct {
		query       string
		from, until time.Time
	}{
		{"since=24h", started, wholeEnd},
		{"since=5m", wholeEnd.Add(-5 * time.Minute), wholeEnd},
		{"since=2026-12-03T10:55:00Z", started.Add(-5 * time.Minute), wholeEnd},
		{"since=10m&until=2026-12-03T11:30:00Z", now.Add(-40 * time.Minute), now.Add(-30 * time.Minute)},
	} {
		request := httptest.NewRequest(http.MethodGet, "/?"+tc.query, nil)
		window, err := routeReleaseReviewWindow(request, target, now, 72*time.Hour)
		if err != nil || !window.From.Equal(tc.from) || !window.Until.Equal(tc.until) {
			t.Fatalf("%s: review bounds = %+v (%v), want %v to %v", tc.query, window, err, tc.from, tc.until)
		}
	}
}

func TestRouteReleaseReviewWindowUsesWholeAdmissionMinutes(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, query string
		from, until time.Time
	}{
		{"partial edges", "since=2026-12-01T11:00:59Z&until=2026-12-01T11:03:59Z",
			now.Add(-59 * time.Minute), now.Add(-57 * time.Minute)},
		{"explicit window still settling", "since=2026-12-01T11:58:00Z&until=2026-12-01T11:59:00Z",
			now.Add(-2 * time.Minute), now.Add(-time.Minute)},
		{"no whole minute", "since=2026-12-01T11:00:59Z&until=2026-12-01T11:01:59Z",
			time.Time{}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/?"+tc.query, nil)
			window, err := routeReleaseReviewWindow(request, routeReleaseReviewTarget{}, now, 24*time.Hour)
			if tc.from.IsZero() {
				if err == nil {
					t.Fatal("accepted a review without a whole minute")
				}
				return
			}
			if err != nil || !window.From.Equal(tc.from) || !window.Until.Equal(tc.until) || window.Since != tc.until.Sub(tc.from) {
				t.Fatalf("review bounds = %v, err = %v, want %v to %v", window, err, tc.from, tc.until)
			}
		})
	}
}

func TestRouteReleaseReviewDefaultBaselineRequiresUniqueTrafficOverlap(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	window := requestAnalyticsWindow{From: now.Add(-time.Hour + time.Second), Until: now.Add(-3*time.Minute - time.Second), AsOf: now}
	const other = "44444444-4444-4444-8444-444444444444"
	store := &routeReviewTestStore{
		routeReleaseTestStore: routeReleaseTestStore{markers: []sqlc.ListRouteTrafficReleasesRow{
			{ID: testRouteBaseline, Scope: api.DefaultEnvScope, Revision: 1, Status: "live"},
			{ID: other, Scope: api.DefaultEnvScope, Revision: 2, Status: "superseded"},
			{ID: testRouteCandidate, Scope: api.DefaultEnvScope, Revision: 3, Status: "live"},
		}},
		policy: api.EnvironmentRouteBudgets{AppID: testRouteEnvID, Scope: api.DefaultEnvScope, Config: api.RouteMonitorConfig{AppID: testRouteEnvID}},
	}
	s := &server{store: store}
	acct, app := state.Account{ID: testRouteEnvID}, state.App{ID: testRouteEnvID}
	candidate := state.Deployment{ID: testRouteCandidate, Scope: api.DefaultEnvScope}
	for _, tc := range []struct {
		implicitlyServing   []sqlc.ReadRouteReleaseWindowRow
		explicit, want, why string
	}{
		{implicitlyServing: []sqlc.ReadRouteReleaseWindowRow{{BaselineID: testRouteBaseline}}, want: testRouteBaseline, why: "budgets_unconfigured"},
		{implicitlyServing: []sqlc.ReadRouteReleaseWindowRow{{BaselineID: testRouteBaseline}, {BaselineID: other}}, why: "baseline_unavailable"},
		{why: "baseline_unavailable"},
		{explicit: other, want: other, why: "budgets_unconfigured"},
	} {
		store.windowRows, store.windowReads = tc.implicitlyServing, nil
		out, problem := s.readAppRouteReleaseReview(t.Context(), acct, routeReleaseReviewTarget{app: app, scope: api.DefaultEnvScope, candidate: candidate}, tc.explicit, window, nil)
		if problem != nil || out.BaselineDeployment != tc.want || out.Reason != tc.why {
			t.Fatalf("serving releases %+v, explicit %q: review = %+v (%v)", tc.implicitlyServing, tc.explicit, out, problem)
		}
		if tc.explicit != "" {
			if len(store.windowReads) != 0 {
				t.Fatal("explicit baseline queried serving overlap")
			}
			continue
		}
		if len(store.windowReads) != 1 || !store.windowReads[0].WindowFrom.Time.Equal(now.Add(-59*time.Minute)) ||
			!store.windowReads[0].WindowUntil.Time.Equal(now.Add(-4*time.Minute)) {
			t.Fatalf("baseline selection used the wrong window: %+v", store.windowReads)
		}
	}
}

func TestRouteReleaseReviewPreservesTelemetryGaps(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	window := requestAnalyticsWindow{From: now.Add(-time.Hour), Until: now.Add(-30 * time.Minute), AsOf: now}
	input := api.RouteReleaseReview{AppID: testRouteEnvID, Scope: "staging", EnvironmentID: testRouteEnvID,
		BaselineDeployment: testRouteBaseline, CandidateDeployment: testRouteCandidate}
	for _, gaps := range [][]string{
		{"telemetry_ingestion_pending"},
		{"telemetry_coverage_unknown"},
		{"telemetry_ingestion_pending", "telemetry_window_incomplete"},
	} {
		t.Run(gaps[0], func(t *testing.T) {
			store := &routeReviewTestStore{
				routeReleaseTestStore: routeReleaseTestStore{gaps: gaps},
				policy: api.EnvironmentRouteBudgets{AppID: input.AppID, Scope: input.Scope, EnvironmentID: input.EnvironmentID,
					Config: api.RouteMonitorConfig{AppID: input.AppID, Enabled: true,
						Routes: []api.RouteMonitorRoute{{Method: "GET", Path: "/orders", MaxP95MS: 150}}}},
			}
			s := &server{store: store}
			out, problem := s.readBudgetedRouteReview(t.Context(), store, testRouteBaseline, input, window, nil)
			if problem != nil || len(out.Routes) != 1 || len(store.args) != 0 {
				t.Fatalf("unexpected review or overlap read: %+v %v %+v", out, problem, store.args)
			}
			verdict := out.Routes[0].Verdict
			if verdict.Status != routeVerdictUnknown || verdict.Reason != "telemetry_unavailable" ||
				!reflect.DeepEqual(verdict.TelemetryGaps, gaps) || verdict.MinimumSharedMinutes != api.RouteHealthWindows ||
				verdict.BaselineRequests != nil || verdict.CandidateRequests != nil {
				t.Fatalf("missing or invented evidence: %+v", verdict)
			}
		})
	}
}
