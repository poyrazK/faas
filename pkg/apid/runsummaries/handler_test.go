package runsummaries_test

// adr: 20270101112000

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/runsummaries"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeStore struct {
	account string
	filter  agentstore.RunSummaryFilter
	items   []api.RunSummary
	err     error
}

func (f *fakeStore) RunSummaries(_ context.Context, account string, filter agentstore.RunSummaryFilter) ([]api.RunSummary, error) {
	f.account, f.filter = account, filter
	return f.items[:min(len(f.items), filter.Limit)], f.err
}

func list(t *testing.T, h *runsummaries.Handler, query string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.List(w, httptest.NewRequest(http.MethodGet, "/v1/run-summaries"+query, nil), state.Account{ID: "acct", Plan: api.PlanPro})
	return w
}

func TestListPages(t *testing.T) {
	at := time.UnixMicro(1_800_000_000_123_456).UTC()
	store := &fakeStore{items: []api.RunSummary{
		{ID: "00000000-0000-4000-8000-000000000003", EndedAt: at.Add(time.Second)},
		{ID: "00000000-0000-4000-8000-000000000002", EndedAt: at},
		{ID: "00000000-0000-4000-8000-000000000001", EndedAt: at}}}
	h := &runsummaries.Handler{Store: store, Enabled: func(state.Account) bool { return true }}
	w := list(t, h, "?limit=2&kind=sandbox&result=failed&failure_reason=timeout&name=web")
	var page api.RunSummaryList
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK || len(page.Items) != 2 || page.NextBefore == "" {
		t.Fatalf("%d %s %v", w.Code, w.Body, err)
	}
	want := agentstore.RunSummaryFilter{Kind: "sandbox", Result: "failed", FailureReason: "timeout", Name: "web", Limit: 3, KeepDays: 30}
	if store.account != "acct" || store.filter != want {
		t.Fatalf("store read %q %+v", store.account, store.filter)
	}
	if w = list(t, h, "?before="+page.NextBefore); w.Code != http.StatusOK || !store.filter.BeforeEnded.Equal(at) || store.filter.BeforeID != page.Items[1].ID {
		t.Fatalf("%d %+v", w.Code, store.filter)
	}
}

func TestListRefuses(t *testing.T) {
	on := func(state.Account) bool { return true }
	h := &runsummaries.Handler{Store: &fakeStore{}, Enabled: on}
	for _, query := range []string{"?kind=app", "?result=ok", "?failure_reason=bad", "?limit=0", "?limit=1000", "?before=x", "?before=1_x", "?before=-1_00000000-0000-4000-8000-000000000001"} {
		if w := list(t, h, query); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", query, w.Code)
		}
	}
	if w := list(t, &runsummaries.Handler{Store: &fakeStore{}, Enabled: func(state.Account) bool { return false }}, ""); w.Code != http.StatusNotFound {
		t.Errorf("off: %d", w.Code)
	}
	h = &runsummaries.Handler{Store: &fakeStore{err: errors.New("down")}, Enabled: on,
		Failed: func(context.Context, string, error) *api.Problem { return api.ErrInternal("") }}
	if w := list(t, h, ""); w.Code != http.StatusInternalServerError {
		t.Errorf("store down: %d", w.Code)
	}
}
