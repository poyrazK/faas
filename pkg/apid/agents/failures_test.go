package agents_test

// adr: 20261224201600

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestListFailures(t *testing.T) {
	store := &fakeStore{failures: agentstore.RunFailures{Finished: 9, Failed: 5, Groups: []agentstore.RunFailureGroup{
		{ID: "a", State: "failed", Runs: 3}, {ID: "b", State: "timed_out", Runs: 1, Resolved: true}}}}
	h, path := newHandler(store), map[string]string{"agent": "triage"}
	rec := serve(h.ListFailures, api.PlanPro, http.MethodGet, "/", "", path)
	var got api.AgentRunFailures
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, err)
	}
	if store.failureDays != api.AgentInsightDaysDefault || got.FailedRuns != 5 || got.GroupedRuns != 4 || len(got.Groups) != 2 ||
		got.Groups[0].Status != api.AgentFailureOpen || got.Groups[1].Status != api.AgentFailureResolved {
		t.Fatalf("%+v", got)
	}
	for query, ok := range map[string]bool{"/?days=30": true, "/?days=31": false, "/?days=0": false, "/?days=x": false} {
		if rec := serve(h.ListFailures, api.PlanPro, http.MethodGet, query, "", path); (rec.Code == http.StatusOK) != ok {
			t.Errorf("%s: %d", query, rec.Code)
		}
	}
	store.err = agentstore.ErrNotFound
	if rec := serve(h.ListFailures, api.PlanPro, http.MethodGet, "/", "", path); rec.Code != http.StatusNotFound {
		t.Errorf("missing agent: %d", rec.Code)
	}
}
