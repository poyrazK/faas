package apidserver

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestRouteReviewCanaryBounds(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	started := now.Add(-api.RouteReleaseEvidenceSettleLag - 11*time.Minute + time.Second)
	completed := now.Add(-api.RouteReleaseEvidenceSettleLag - 5*time.Minute - time.Second)
	stopped := now.Add(-api.RouteReleaseEvidenceSettleLag - 6*time.Minute - time.Second)
	pendingEnd := now.Add(-api.RequestAnalyticsSettleLag - time.Minute)
	previousEnd := started.Add(-time.Hour)
	shortEnd := started.Add(30 * time.Second)
	expiredStart := now.Add(-25 * time.Hour)
	for _, tt := range []struct {
		name     string
		dep      state.Deployment
		want     string
		from, to time.Time
	}{
		{name: "pending deployment", dep: state.Deployment{Status: state.DeployPending}, want: api.RouteReleaseWindowOpen},
		{name: "serving without a rollout", dep: state.Deployment{Status: state.DeployLive}, want: api.RouteReleaseWindowUnavailable},
		{name: "in progress", dep: state.Deployment{Status: state.DeployLive, RolloutStartedAt: &started}, want: api.RouteReleaseWindowOpen},
		{name: "reused rollback in progress", dep: state.Deployment{Status: state.DeployLive, RolloutStartedAt: &started, RolloutCompletedAt: &previousEnd, ServingEndedAt: &previousEnd},
			want: api.RouteReleaseWindowOpen},
		{name: "still settling", dep: state.Deployment{RolloutStartedAt: &started, RolloutCompletedAt: &pendingEnd}, want: api.RouteReleaseWindowOpen},
		{name: "full rollout bounds", dep: state.Deployment{RolloutStartedAt: &started, RolloutCompletedAt: &completed},
			want: api.RouteReleaseWindowReady, from: started, to: completed},
		{name: "traffic stopped before completion", dep: state.Deployment{RolloutStartedAt: &started, RolloutCompletedAt: &completed, ServingEndedAt: &stopped},
			want: api.RouteReleaseWindowReady, from: started, to: stopped},
		{name: "part of rollout outside retention", dep: state.Deployment{RolloutStartedAt: &expiredStart, RolloutCompletedAt: &completed}, want: api.RouteReleaseWindowUnavailable},
		{name: "partial minute only", dep: state.Deployment{RolloutStartedAt: &started, RolloutCompletedAt: &shortEnd}, want: api.RouteReleaseWindowUnavailable},
		{name: "failed without closing marker", dep: state.Deployment{Status: state.DeployFailed, RolloutStartedAt: &started}, want: api.RouteReleaseWindowUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			from, until, status := routeReviewCanaryBounds(tt.dep, now, 24*time.Hour)
			if status != tt.want || !from.Equal(tt.from) || !until.Equal(tt.to) {
				t.Fatalf("bounds = %s through %s (%s), want %s through %s (%s)", from, until, status, tt.from, tt.to, tt.want)
			}
		})
	}
}

func (s *routeReleaseTestStore) ReadRouteReleaseWindow(_ context.Context, arg sqlc.ReadRouteReleaseWindowParams) ([]sqlc.ReadRouteReleaseWindowRow, error) {
	s.windowReads = append(s.windowReads, arg)
	return s.windowRows, nil
}

func TestRouteReviewWindowWaitsForPendingDelivery(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	from := now.Add(-api.RouteReleaseEvidenceSettleLag - 10*time.Minute).Truncate(time.Minute)
	until := from.Add(5 * time.Minute)
	started := from.Add(-15 * time.Second)
	completed := until.Add(20 * time.Second)
	target := routeReleaseReviewTarget{
		app: state.App{ID: testRouteBaseline}, scope: api.DefaultEnvScope,
		candidate: state.Deployment{ID: testRouteCandidate, Scope: api.DefaultEnvScope, RolloutStartedAt: &started, RolloutCompletedAt: &completed},
	}
	store := &routeReviewTestStore{
		policy: api.EnvironmentRouteBudgets{AppID: target.app.ID, Scope: target.scope, Config: api.RouteMonitorConfig{
			AppID: target.app.ID, Enabled: true, Routes: []api.RouteMonitorRoute{{Method: "GET", Path: "/checkout", MaxP95MS: 150}},
		}},
	}
	s := &server{store: store}
	for _, tc := range []struct {
		gaps          []string
		want          string
		sharedMinutes int64
	}{
		{gaps: []string{"telemetry_ingestion_pending", "telemetry_coverage_unknown"}, want: api.RouteReleaseWindowOpen},
		{gaps: []string{"telemetry_ingestion_pending", "telemetry_window_incomplete"}, want: api.RouteReleaseWindowUnavailable},
		{want: api.RouteReleaseWindowMissingBaseline},
		{sharedMinutes: 1, want: api.RouteReleaseWindowReady},
		{sharedMinutes: 2, want: api.RouteReleaseWindowReady},
	} {
		store.gaps = tc.gaps
		store.windowRows = nil
		store.args = nil
		if tc.sharedMinutes != 0 {
			store.windowRows = []sqlc.ReadRouteReleaseWindowRow{{BaselineID: testRouteBaseline, SharedMinutes: tc.sharedMinutes,
				WindowFrom: pgtype.Timestamptz{Time: from.Add(time.Minute), Valid: true}, WindowUntil: pgtype.Timestamptz{Time: from.Add(time.Duration(tc.sharedMinutes+1) * time.Minute), Valid: true}}}
		}
		out, problem := s.readRouteReleaseReviewWindow(t.Context(), state.Account{}, target, now, 24*time.Hour)
		if problem != nil || out.Status != tc.want {
			t.Fatalf("gaps %v produced %q (%v), want %q", tc.gaps, out.Status, problem, tc.want)
		}
		if len(store.args) != 0 {
			t.Fatalf("preparation should not read per-route evidence under a budget that can change: %+v", store.args)
		}
		if want := [3]time.Time{from, until, until.Add(api.CustomerRequestEnvelopeTimeout)}; store.coverageTimes != want {
			t.Fatalf("preparation checked coverage for %v, want %v", store.coverageTimes, want)
		}
		if out.Status == api.RouteReleaseWindowReady {
			if out.BaselineDeployment != testRouteBaseline || out.From == nil || out.Until == nil ||
				!out.From.Equal(from) || !out.Until.Equal(until) {
				t.Fatalf("ready review did not return the full bounds %s through %s: %+v", from, until, out)
			}
		}
	}
}

func TestRouteReviewWindowRejectsUnconfiguredBudgetsBeforeWaiting(t *testing.T) {
	target := routeReleaseReviewTarget{
		app: state.App{ID: testRouteBaseline}, scope: api.DefaultEnvScope,
		candidate: state.Deployment{ID: testRouteCandidate, Scope: api.DefaultEnvScope, Status: state.DeployPending},
	}
	store := &routeReleaseTestStore{}
	s := &server{store: store}
	out, problem := s.readRouteReleaseReviewWindow(t.Context(), state.Account{}, target, time.Now(), 24*time.Hour)
	if problem != nil || out.Status != api.RouteReleaseWindowBudgetsUnconfigured ||
		out.BaselineDeployment != "" || out.From != nil || out.Until != nil || len(store.windowReads) != 0 {
		t.Fatalf("preparation should stop immediately when budgets are missing: %+v (%v)", out, problem)
	}
}

func TestRouteReviewWindowKeepsCanaryForQuietBudgetedRoutes(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	started := now.Add(-time.Hour)
	completed := started.Add(3 * time.Minute)
	target := routeReleaseReviewTarget{
		app: state.App{ID: testRouteEnvID}, scope: api.DefaultEnvScope,
		candidate: state.Deployment{ID: testRouteCandidate, Scope: api.DefaultEnvScope, RolloutStartedAt: &started, RolloutCompletedAt: &completed},
	}
	store := &routeReviewTestStore{
		routeReleaseTestStore: routeReleaseTestStore{windowRows: []sqlc.ReadRouteReleaseWindowRow{{
			BaselineID: testRouteBaseline, SharedMinutes: 2,
			WindowFrom: pgtype.Timestamptz{Time: started, Valid: true}, WindowUntil: pgtype.Timestamptz{Time: started.Add(2 * time.Minute), Valid: true},
		}}},
		policy: api.EnvironmentRouteBudgets{AppID: target.app.ID, Scope: target.scope, Config: api.RouteMonitorConfig{
			AppID: target.app.ID, Enabled: true, Routes: []api.RouteMonitorRoute{{Method: "GET", Path: "/checkout", MaxP95MS: 150}},
		}},
	}
	s := &server{store: store}
	out, problem := s.readRouteReleaseReviewWindow(t.Context(), state.Account{}, target, now, 24*time.Hour)
	if problem != nil || out.Status != api.RouteReleaseWindowReady || out.BaselineDeployment != testRouteBaseline ||
		out.From == nil || out.Until == nil || !out.From.Equal(started) || !out.Until.Equal(completed) || len(store.args) != 0 {
		t.Fatalf("quiet budgeted route lost the prepared canary: %+v (%v), overlap reads %+v", out, problem, store.args)
	}
}

type routeProjectReviewTestStore struct {
	*routeReviewTestStore
	window state.ProjectCanaryTrafficWindow
}

func (s *routeProjectReviewTestStore) ReadProjectCanaryTrafficWindow(context.Context, state.App, string) (state.ProjectCanaryTrafficWindow, error) {
	return s.window, nil
}

func TestRouteReviewWindowUsesProjectCanaryBounds(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	started := now.Add(-time.Hour)
	sharedEnd := started.Add(2 * time.Minute)
	completed := sharedEnd.Add(time.Minute)
	target := routeReleaseReviewTarget{
		app: state.App{ID: testRouteEnvID, ProjectID: testRouteBaseline}, scope: "production",
		candidate: state.Deployment{ID: testRouteCandidate, Scope: api.DefaultEnvScope, Status: state.DeployLive},
	}
	store := &routeProjectReviewTestStore{
		routeReviewTestStore: &routeReviewTestStore{
			routeReleaseTestStore: routeReleaseTestStore{windowRows: []sqlc.ReadRouteReleaseWindowRow{{
				BaselineID: testRouteBaseline, SharedMinutes: 2,
				WindowFrom: pgtype.Timestamptz{Time: started, Valid: true}, WindowUntil: pgtype.Timestamptz{Time: sharedEnd, Valid: true},
			}}},
			policy: api.EnvironmentRouteBudgets{AppID: target.app.ID, Scope: target.scope, Config: api.RouteMonitorConfig{
				AppID: target.app.ID, Enabled: true, Routes: []api.RouteMonitorRoute{{Method: "GET", Path: "/checkout", MaxP95MS: 150}},
			}},
		},
		window: state.ProjectCanaryTrafficWindow{BaselineDeploymentID: testRouteBaseline, StartedAt: started, EndedAt: &completed},
	}
	s := &server{store: store}
	out, problem := s.readRouteReleaseReviewWindow(t.Context(), state.Account{}, target, now, 24*time.Hour)
	if problem != nil || out.Status != api.RouteReleaseWindowReady || out.BaselineDeployment != testRouteBaseline ||
		out.From == nil || out.Until == nil || !out.From.Equal(started) || !out.Until.Equal(completed) {
		t.Fatalf("graph canary window without deployment milestones: %+v (%v)", out, problem)
	}

	if len(store.windowReads) != 1 || store.windowReads[0].BaselineID != stringToPgUUID(testRouteBaseline) {
		t.Fatalf("prepared window searched outside the recorded project baseline: %+v", store.windowReads)
	}
	target.projectCanary = &store.window
	baseline, problem := s.routeReviewTrafficBaseline(t.Context(), state.Account{}, target,
		requestAnalyticsWindow{From: started, Until: completed, AsOf: now})
	if problem != nil || baseline != testRouteBaseline || len(store.windowReads) != 2 ||
		store.windowReads[1].BaselineID != stringToPgUUID(testRouteBaseline) {
		t.Fatalf("direct review did not use the same recorded baseline: %q (%v), reads %+v", baseline, problem, store.windowReads)
	}
}

type namedRouteReviewTestStore struct {
	*routeReleaseTestStore
	candidateRead sqlc.RouteReleaseCandidateInEnvironmentParams
	eligible      bool
}

func (s *namedRouteReviewTestStore) RouteReleaseCandidateInEnvironment(_ context.Context, arg sqlc.RouteReleaseCandidateInEnvironmentParams) (bool, error) {
	s.candidateRead = arg
	return s.eligible, nil
}

func TestRouteReviewWindowUsesNamedEnvironmentAttribution(t *testing.T) {
	target := routeReleaseReviewTarget{
		app: state.App{ID: testRouteBaseline}, env: state.ProjectEnvironment{ID: testRouteEnvID}, scope: "staging",
		candidate: state.Deployment{ID: testRouteCandidate, Scope: "staging", Status: state.DeployPending},
	}
	store := &namedRouteReviewTestStore{routeReleaseTestStore: &routeReleaseTestStore{environmentID: target.env.ID}, eligible: true}
	s := &server{store: store}
	out, problem := s.readRouteReleaseReviewWindow(t.Context(), state.Account{}, target, time.Now(), 24*time.Hour)
	want := sqlc.RouteReleaseCandidateInEnvironmentParams{
		AppID: stringToPgUUID(target.app.ID), EnvironmentID: stringToPgUUID(target.env.ID),
		DeploymentID: stringToPgUUID(target.candidate.ID), Scope: target.scope,
	}
	if problem != nil || out.Status != api.RouteReleaseWindowBudgetsUnconfigured || store.candidateRead != want {
		t.Fatalf("attributed candidate was not accepted: %+v (%v), read %+v", out, problem, store.candidateRead)
	}
	store.eligible = false
	_, problem = s.readRouteReleaseReviewWindow(t.Context(), state.Account{}, target, time.Now(), 24*time.Hour)
	if problem == nil || problem.Status != http.StatusNotFound {
		t.Fatalf("unattributed candidate was not rejected: %v", problem)
	}
}
