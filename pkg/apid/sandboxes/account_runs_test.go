// adr: 20261215080439 — the account's runs, in every session.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type accountRunsStore struct {
	*runFakeStore
	account string
	filter  agentstore.SandboxRunFilter
	runs    []agentstore.SandboxDesktopRun
	err     error
}

func (s *accountRunsStore) ListAccountSandboxRuns(_ context.Context, account string, f agentstore.SandboxRunFilter) ([]agentstore.SandboxDesktopRun, error) {
	s.account, s.filter = account, f
	return s.runs[:min(len(s.runs), f.Limit)], s.err
}

func TestListAccountRuns(t *testing.T) {
	f, fake := runsFixture(t)
	store := &accountRunsStore{runFakeStore: fake}
	for _, id := range []string{"run-3", "run-2", "run-1"} {
		store.runs = append(store.runs, agentstore.SandboxDesktopRun{ID: id, SessionID: "sbx-" + id, State: api.SandboxDesktopRunSucceeded,
			Goal: "find the price", View: "text", CreatedAt: time.UnixMicro(7)})
	}
	f.h.Store = store
	list := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		f.h.ListAccountRuns(w, httptest.NewRequest(http.MethodGet, "/v1/desktop-runs"+query, nil), pro())
		return w
	}

	w := list("?kind=browser&limit=2&state=succeeded&before=9_x")
	var out api.SandboxRunList
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("list = %d %s (%v)", w.Code, w.Body, err)
	}
	if len(out.Runs) != 2 || out.Runs[1].ID != "run-2" || out.NextBefore != "7_run-2" ||
		out.Runs[0].ResultURL != "/v1/sandboxes/sbx-run-3/runs/run-3" {
		t.Fatalf("page = %+v", out)
	}
	// A request without a principal may not see sessions linked to an app.
	if want := (agentstore.SandboxRunFilter{Kind: "browser", State: "succeeded", Before: "9_x", Limit: 3}); store.filter != want || store.account != pro().ID {
		t.Errorf("read %+v for %q, want %+v", store.filter, store.account, want)
	}

	// Runs already made stay readable with runs switched off.
	f.h.DesktopRuns, f.h.BrowserRuns = false, false
	w = list("")
	if w.Code != http.StatusOK || store.filter.Kind != "" || store.filter.Limit != 51 || strings.Contains(w.Body.String(), "next_before") {
		t.Errorf("list of both kinds = %d %s with %+v", w.Code, w.Body, store.filter)
	}
	for _, query := range []string{"?limit=0", "?limit=101", "?limit=x", "?state=done", "?kind=phone"} {
		if w := list(query); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", query, w.Code)
		}
	}
	store.err = agentstore.ErrSandboxRunCursor
	if w := list("?before=nope"); !strings.Contains(w.Body.String(), api.CodeValidation) {
		t.Errorf("a bad cursor = %d %s", w.Code, w.Body)
	}
}
