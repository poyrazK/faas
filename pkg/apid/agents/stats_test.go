package agents_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
)

type statsStore struct {
	*fakeStore
	since time.Time
	below float64
}

func (s *statsStore) DailyStats(context.Context, string, string, time.Time) ([]api.AgentDayStats, error) {
	return []api.AgentDayStats{{Day: "2026-12-31", Runs: 2}}, s.err
}

func (s *statsStore) TestSuggestions(_ context.Context, _, name string, since time.Time, below float64) (api.AgentTestSuggestions, error) {
	s.since, s.below = since, below
	return api.AgentTestSuggestions{Agent: name, Items: []api.AgentTestSuggestion{}, NotTestable: 3}, s.err
}

func (s *statsStore) Stats(_ context.Context, _, name string, since time.Time) (api.AgentStats, error) {
	s.since = since
	return api.AgentStats{Agent: name}, s.err
}

func statsHandler(store agents.Store) *agents.Handler {
	h := newHandler(&fakeStore{})
	h.Store = store
	return h
}

func TestGetStats(t *testing.T) {
	path := map[string]string{"agent": "triage"}
	for query, days := range map[string]int{"": api.AgentStatsDaysDefault, "?days=90": 90, "?days=0": 0, "?days=91": 0, "?days=x": 0} {
		store := &statsStore{fakeStore: &fakeStore{}}
		rec := serve(statsHandler(store).GetStats, api.PlanPro, http.MethodGet, "/v1/agents/triage/stats"+query, "", path)
		if days == 0 {
			if rec.Code != http.StatusBadRequest || !store.since.IsZero() {
				t.Errorf("%q answered %d", query, rec.Code)
			}
			continue
		}
		if ago := time.Since(store.since); rec.Code != http.StatusOK || ago < time.Duration(days)*24*time.Hour-2*time.Hour || ago > time.Duration(days)*24*time.Hour+2*time.Hour {
			t.Errorf("%q answered %d with runs of the last %s", query, rec.Code, ago)
		}
	}
	if rec := serve(statsHandler(&fakeStore{}).GetStats, api.PlanPro, http.MethodGet, "/v1/agents/triage/stats", "", path); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a store without statistics answered %d", rec.Code)
	}
}

func TestGetDailyStats(t *testing.T) {
	path := map[string]string{"agent": "triage"}
	for query, want := range map[string]bool{"": false, "?daily=true": true, "?daily=false": false} {
		rec := serve(statsHandler(&statsStore{fakeStore: &fakeStore{}}).GetStats, api.PlanPro, http.MethodGet, "/v1/agents/triage/stats"+query, "", path)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"daily":[{"day":"2026-12-31"`) != want {
			t.Errorf("%q: %d %s", query, rec.Code, rec.Body)
		}
	}
}

// adr: 20261223120000
func TestGetTestSuggestions(t *testing.T) {
	path := map[string]string{"agent": "triage"}
	for query, below := range map[string]float64{"": api.AgentTestSuggestionScoreBelow, "?days=30&score_below=0.7": 0.7, "?score_below=0": 0,
		"?score_below=1.1": -1, "?score_below=NaN": -1, "?days=91": -1} {
		store := &statsStore{fakeStore: &fakeStore{}, below: -1}
		rec := serve(statsHandler(store).GetTestSuggestions, api.PlanPro, http.MethodGet, "/v1/agents/triage/test-suggestions"+query, "", path)
		if want := http.StatusOK; below < 0 && rec.Code != http.StatusBadRequest || below >= 0 && rec.Code != want || store.below != below {
			t.Errorf("%q: %d, scores below %v: %s", query, rec.Code, store.below, rec.Body)
		}
		if below >= 0 && !strings.Contains(rec.Body.String(), `"items":[],"not_testable":3`) {
			t.Errorf("%q: %s", query, rec.Body)
		}
	}
	if rec := serve(statsHandler(&fakeStore{}).GetTestSuggestions, api.PlanPro, http.MethodGet, "/v1/agents/triage/test-suggestions", "", path); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a store without statistics answered %d", rec.Code)
	}
}
