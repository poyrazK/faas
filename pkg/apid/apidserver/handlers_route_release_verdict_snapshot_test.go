package apidserver

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type routeVerdictTestStore struct {
	routeReleaseTestStore
	saved          api.RouteReleaseVerdictSnapshot
	writes         int
	currentSaveErr error
	traffic        *state.RouteReleaseTrafficMeasurement
}

func (s *routeVerdictTestStore) GetRouteReleaseVerdictSnapshot(_ context.Context, _, _, digest string) (api.RouteReleaseVerdictSnapshot, error) {
	if s.saved.EvidenceSHA256 != digest {
		return api.RouteReleaseVerdictSnapshot{}, state.ErrNotFound
	}
	return s.saved, nil
}

func (s *routeVerdictTestStore) SaveRouteReleaseVerdictSnapshot(_ context.Context, _, digest string, evidence api.RouteReleaseVerdictEvidence, requireCurrent bool, measurements state.RouteReleaseMeasurements) (api.RouteReleaseVerdictSnapshot, error) {
	s.traffic = measurements.Traffic
	if requireCurrent && s.currentSaveErr != nil {
		return api.RouteReleaseVerdictSnapshot{}, s.currentSaveErr
	}
	if s.saved.EvidenceSHA256 == digest {
		return s.saved, nil
	}
	s.writes++
	s.saved = api.RouteReleaseVerdictSnapshot{EvidenceSHA256: digest, Evidence: evidence, SavedAt: evidence.Until.Add(time.Hour)}
	return s.saved, nil
}

func (s *routeVerdictTestStore) ListRouteReleaseVerdictSnapshots(context.Context, string, string, string, string, int32) ([]api.RouteReleaseVerdictSnapshot, error) {
	return nil, nil
}

func TestRouteVerdictSnapshotSavesReviewedEvidenceOnce(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	window := requestAnalyticsWindow{From: now.Add(-2 * time.Hour), Until: now.Add(-time.Hour), AsOf: now}
	acct, app := state.Account{ID: testRouteBaseline}, state.App{ID: testRouteEnvID}
	selection := routeTrafficSelection{method: "GET", path: "/orders"}
	scope := api.DefaultEnvScope
	env := state.ProjectEnvironment{}
	store := &routeVerdictTestStore{routeReleaseTestStore: routeReleaseTestStore{markers: []sqlc.ListRouteTrafficReleasesRow{
		{ID: testRouteBaseline, Scope: scope, Status: "live", TrafficPercent: 90},
		{ID: testRouteCandidate, Scope: scope, Status: "live", TrafficPercent: 10},
	}}}
	s := &server{store: store}
	report, problem := s.readAppRouteReleases(t.Context(), acct.ID, app.ID, "", scope, selection, window, testRouteBaseline, testRouteCandidate, nil)
	if problem != nil {
		t.Fatal(problem)
	}
	evidence, digest, err := routeVerdictEvidence(report)
	if err != nil || !validRouteVerdictDigest(digest) || evidence.Comparison.Candidate.Requests == nil || *evidence.Comparison.Candidate.Requests != 10 {
		t.Fatalf("invalid evidence: %+v %q %v", evidence, digest, err)
	}
	store.markers[1].TrafficPercent = 50
	const retention = 24 * time.Hour
	save := func(digest string, requireCurrent bool) (api.RouteReleaseVerdictSnapshot, *api.Problem) {
		request := api.SaveRouteReleaseVerdictRequest{EvidenceSHA256: digest, RequireCurrent: requireCurrent}
		return s.saveRouteVerdictSnapshot(t.Context(), acct, app, env, scope, selection, window, retention, testRouteBaseline, testRouteCandidate, request)
	}
	window.From = window.From.Add(time.Second)
	partial, problem := s.readAppRouteReleases(t.Context(), acct.ID, app.ID, "", scope, selection, window, testRouteBaseline, testRouteCandidate, nil)
	if problem != nil {
		t.Fatal(problem)
	}
	_, partialDigest, err := routeVerdictEvidence(partial)
	if err != nil {
		t.Fatal(err)
	}
	if _, problem := save(partialDigest, false); problem == nil || problem.Status != http.StatusConflict || store.writes != 0 {
		t.Fatalf("partial-minute evidence was accepted: %v, writes %d", problem, store.writes)
	}
	window.From = window.From.Add(-time.Second)
	if _, problem := save(strings.Repeat("a", 64), false); problem == nil || problem.Status != http.StatusConflict || store.writes != 0 {
		t.Fatalf("unreviewed evidence was accepted: %v, writes %d", problem, store.writes)
	}
	saved, problem := save(digest, false)
	if problem != nil || saved.EvidenceSHA256 != digest || store.writes != 1 {
		t.Fatalf("reviewed evidence did not save after a traffic weight change: %+v %v", saved, problem)
	}
	for _, changed := range []error{state.ErrRouteHealthRevision, state.ErrRouteReleaseCoverageChanged, state.ErrRouteReleaseMeasurementsChanged} {
		store.currentSaveErr = changed
		if _, problem := save(digest, true); problem == nil || problem.Status != http.StatusConflict || store.writes != 1 {
			t.Fatalf("gate reused a saved verdict after %v: %v, writes %d", changed, problem, store.writes)
		}
	}
	wantTraffic := state.RouteReleaseTrafficMeasurement{Method: "GET", Path: "/orders", Baseline: "baseline", Candidate: "candidate"}
	if store.traffic == nil || *store.traffic != wantTraffic {
		t.Fatalf("save did not carry the measured traffic: %+v", store.traffic)
	}
	store.currentSaveErr = nil
	window.AsOf = window.From.Add(retention + time.Minute)
	if _, problem := save(digest, true); problem == nil || problem.Status != http.StatusConflict || store.writes != 1 {
		t.Fatalf("gate revalidated a verdict with a partially expired window: %v, writes %d", problem, store.writes)
	}
	window.AsOf = now
	store.gaps = []string{"telemetry_window_incomplete"}
	if _, problem := save(digest, true); problem == nil || problem.Status != http.StatusConflict || store.writes != 1 {
		t.Fatalf("gate reused a saved verdict after the telemetry changed: %v, writes %d", problem, store.writes)
	}
	window.AsOf = window.AsOf.Add(2 * retention)
	store.markers = nil
	read, problem := save(digest, false)
	if problem != nil || !read.SavedAt.Equal(saved.SavedAt) || store.writes != 1 {
		t.Fatalf("retry did not return the original save after expiration: %+v %v", read, problem)
	}
	selection.path = "/other"
	if _, problem := save(digest, false); problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("digest accepted for another route: %v", problem)
	}
}

func TestRouteVerdictEvidenceDigestIncludesBudgetAndMeasurements(t *testing.T) {
	revision, requests := int64(8), int64(121)
	report := api.RouteReleaseTraffic{Scope: "staging", Comparison: &api.RouteReleaseComparison{
		Candidate: api.RouteTrafficWindow{Requests: &requests},
		Verdict:   &api.RouteReleaseVerdict{Status: routeVerdictWithin, BudgetRevision: &revision},
	}}
	_, first, err := routeVerdictEvidence(report)
	if err != nil {
		t.Fatal(err)
	}
	revision++
	_, policyChanged, _ := routeVerdictEvidence(report)
	requests++
	_, sampleChanged, _ := routeVerdictEvidence(report)
	report.Scope = "production"
	_, scopeChanged, _ := routeVerdictEvidence(report)
	if first == policyChanged || policyChanged == sampleChanged || sampleChanged == scopeChanged {
		t.Fatal("digest did not include the budget revision, measurement and scope")
	}
}
