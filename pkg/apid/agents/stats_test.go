package agents_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
)

type statsStore struct {
	*fakeStore
	since time.Time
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
