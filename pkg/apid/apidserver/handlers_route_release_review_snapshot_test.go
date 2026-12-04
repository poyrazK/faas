package apidserver

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routeReviewSnapshotTestStore struct {
	routeReviewTestStore
	saved     api.RouteReleaseReviewSnapshot
	writes    int
	onOverlap func()
	overlap   *state.RouteReleaseOverlapMeasurement
}

func (s *routeReviewSnapshotTestStore) ReadRouteReleaseOverlap(ctx context.Context, arg sqlc.ReadRouteReleaseOverlapParams) ([]sqlc.ReadRouteReleaseOverlapRow, error) {
	if s.onOverlap != nil {
		s.onOverlap()
	}
	return s.routeReviewTestStore.ReadRouteReleaseOverlap(ctx, arg)
}

func (s *routeReviewSnapshotTestStore) GetRouteReleaseReviewSnapshot(_ context.Context, _, _, digest string) (api.RouteReleaseReviewSnapshot, error) {
	if s.saved.EvidenceSHA256 != digest {
		return api.RouteReleaseReviewSnapshot{}, state.ErrNotFound
	}
	return s.saved, nil
}

func (s *routeReviewSnapshotTestStore) SaveRouteReleaseReviewSnapshot(_ context.Context, _, digest string, evidence api.RouteReleaseReviewEvidence, requireCurrent bool, measurements state.RouteReleaseMeasurements) (api.RouteReleaseReviewSnapshot, error) {
	s.overlap = measurements.Overlap
	if requireCurrent {
		verdict := evidence.Routes[0].Verdict
		if verdict.BudgetSource != s.policy.BudgetSource || verdict.BudgetRevision == nil || *verdict.BudgetRevision != s.policy.Config.Revision {
			return api.RouteReleaseReviewSnapshot{}, state.ErrRouteHealthRevision
		}
		if !slices.Equal(verdict.TelemetryGaps, s.gaps) {
			return api.RouteReleaseReviewSnapshot{}, state.ErrRouteReleaseCoverageChanged
		}
	}
	if s.saved.EvidenceSHA256 == digest {
		return s.saved, nil
	}
	s.writes++
	s.saved = api.RouteReleaseReviewSnapshot{EvidenceSHA256: digest, SavedAt: evidence.Until.Add(time.Minute), Evidence: evidence}
	return s.saved, nil
}

func (s *routeReviewSnapshotTestStore) ListRouteReleaseReviewSnapshots(context.Context, string, string, string, string, string, string, int32) ([]api.RouteReleaseReviewSnapshot, error) {
	return []api.RouteReleaseReviewSnapshot{s.saved}, nil
}

func TestRouteReleaseReviewSnapshotPinsBudgetAndWindow(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	until := now.Add(-api.RouteReleaseEvidenceSettleLag).Truncate(time.Minute)
	window := requestAnalyticsWindow{From: until.Add(-30 * time.Minute), Until: until, AsOf: now}
	acct := state.Account{ID: testRouteBaseline}
	target := routeReleaseReviewTarget{
		app: state.App{ID: testRouteEnvID}, scope: api.DefaultEnvScope,
		candidate: state.Deployment{ID: testRouteCandidate, AppID: testRouteEnvID},
	}
	store := &routeReviewSnapshotTestStore{routeReviewTestStore: routeReviewTestStore{
		routeReleaseTestStore: routeReleaseTestStore{markers: []sqlc.ListRouteTrafficReleasesRow{
			{ID: testRouteBaseline, Scope: target.scope, Status: "live", TrafficPercent: 90},
			{ID: testRouteCandidate, Scope: target.scope, Status: "live", TrafficPercent: 10},
		}},
		policy: api.EnvironmentRouteBudgets{AppID: target.app.ID, Scope: target.scope,
			BudgetSource: "app_policy", Config: api.RouteMonitorConfig{AppID: target.app.ID, Enabled: true, Revision: 1,
				Routes: []api.RouteMonitorRoute{
					{Method: "GET", Path: "/quiet", MaxP95MS: 150},
					{Method: "GET", Path: "/orders", Max5xxRateBPS: new(int64(100))},
				}}},
	}}
	s := &server{store: store}
	review, problem := s.readAppRouteReleaseReview(t.Context(), acct, target, testRouteBaseline, window, nil)
	if problem != nil || len(review.Routes) != 2 {
		t.Fatalf("missing review: %+v %v", review, problem)
	}
	digest, err := routeReviewEvidenceDigest(review.Evidence())
	if err != nil || !validRouteVerdictDigest(digest) {
		t.Fatalf("invalid review digest %q: %v", digest, err)
	}
	save := func(digest string, requireCurrent bool) (api.RouteReleaseReviewSnapshot, *api.Problem) {
		request := api.SaveRouteReleaseReviewRequest{EvidenceSHA256: digest, RequireCurrent: requireCurrent}
		return s.saveRouteReviewSnapshot(t.Context(), acct, target, window, 24*time.Hour, testRouteBaseline, request)
	}
	oldEvidence := review.Evidence()
	oldEvidence.Until = oldEvidence.Until.Add(time.Second)
	oldDigest, err := routeReviewEvidenceDigest(oldEvidence)
	if err != nil {
		t.Fatal(err)
	}
	window.Until = oldEvidence.Until
	if _, problem := save(oldDigest, false); problem == nil || problem.Status != http.StatusBadRequest || store.writes != 0 {
		t.Fatalf("saved evidence with a partial admission minute: %v, writes %d", problem, store.writes)
	}
	window.Until = review.Until
	store.policy.Config.Revision++
	if _, problem := save(digest, false); problem == nil || problem.Status != http.StatusConflict || store.writes != 0 {
		t.Fatalf("saved stale review after the budget revision changed: %v, writes %d", problem, store.writes)
	}
	store.policy.Config.Revision--
	changeBudgetDuringOverlap := func() { store.policy.Config.Revision++ }
	store.onOverlap = changeBudgetDuringOverlap
	if _, problem := save(digest, true); problem == nil || problem.Status != http.StatusConflict || store.writes != 0 {
		t.Fatalf("gate saved a review after its budget changed during the overlap read: %v, writes %d", problem, store.writes)
	}
	store.onOverlap = nil
	store.policy.Config.Revision--
	store.onOverlap = func() { store.gaps = []string{"telemetry_window_incomplete"} }
	if _, problem := save(digest, true); problem == nil || problem.Status != http.StatusConflict ||
		problem.Title != "Route review evidence changed" || store.writes != 0 {
		t.Fatalf("gate saved a review after coverage changed during the overlap read: %v, writes %d", problem, store.writes)
	}
	store.onOverlap = nil
	store.gaps = nil
	store.markers[1].TrafficPercent = 50
	saved, problem := save(digest, false)
	if problem != nil || saved.EvidenceSHA256 != digest || store.writes != 1 ||
		!reflect.DeepEqual(saved.Evidence, review.Evidence()) {
		t.Fatalf("save did not retain the exact reviewed evidence: %+v %v", saved, problem)
	}
	if again, problem := save(digest, true); problem != nil || !reflect.DeepEqual(again, saved) || store.writes != 1 {
		t.Fatalf("current saved review was not reusable: %+v %v", again, problem)
	}
	if store.overlap == nil || !slices.Equal(store.overlap.Methods, []string{"GET", "GET"}) ||
		!slices.Equal(store.overlap.Paths, []string{"/quiet", "/orders"}) || store.overlap.Fingerprint != "" {
		t.Fatalf("save did not carry the measured empty overlap: %+v", store.overlap)
	}
	store.onOverlap = changeBudgetDuringOverlap
	if _, problem := save(digest, true); problem == nil || problem.Status != http.StatusConflict || store.writes != 1 {
		t.Fatalf("gate reused a review after its budget changed during the overlap read: %v, writes %d", problem, store.writes)
	}
	store.onOverlap = nil
	store.policy.Config.Revision--
	window.AsOf = window.From.Add(24*time.Hour + time.Minute)
	if _, problem := save(digest, true); problem == nil || problem.Status != http.StatusConflict || store.writes != 1 {
		t.Fatalf("gate revalidated a review with a partially expired window: %v, writes %d", problem, store.writes)
	}
	window.AsOf = now
	store.policy.Config.Revision++
	if _, problem := save(digest, true); problem == nil || problem.Status != http.StatusConflict || store.writes != 1 {
		t.Fatalf("gate reused a saved review after the budget revision changed: %v, writes %d", problem, store.writes)
	}
	window.AsOf = window.AsOf.Add(48 * time.Hour)
	retry, problem := save(digest, false)
	if problem != nil || !reflect.DeepEqual(retry, saved) || store.writes != 1 {
		t.Fatalf("retry did not return original saved review: %+v %v", retry, problem)
	}
	window.From = window.From.Add(time.Minute)
	if _, problem := save(digest, false); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("reused digest against another window: %v", problem)
	}
}
