package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type pinnedExecutionPathStore struct {
	*state.MemStore   // teststorecheck:allow implements the optional execution path history reader the handler type-asserts
	arg               sqlc.RequestAnalyticsExecutionPathHoursParams
	previous, current time.Time
	calls             int
}

func (s *pinnedExecutionPathStore) ReadExecutionPathHistory(_ context.Context, arg sqlc.RequestAnalyticsExecutionPathHoursParams, previous, current time.Time) (state.ExecutionPathHistoryRead, error) {
	s.arg, s.previous, s.current = arg, previous, current
	s.calls++
	return state.ExecutionPathHistoryRead{}, nil
}

func TestExecutionPathHistoryPreservesRankingEndHour(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "impact-api")
	store := &pinnedExecutionPathStore{MemStore: e.store}
	e.s.store = store
	e.h = e.s.handler()
	until := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
	params := url.Values{"route": {"/checkout"}, "method": {"POST"}, "budget_ms": {"550"}, "until": {until.Format(time.RFC3339)}}
	path := "/v1/apps/impact-api/analytics/execution-path-history?"
	resp := e.do(t, http.MethodGet, path+params.Encode(), nil, nil)
	var out api.ExecutionPathHistoryResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil || resp.Code != http.StatusOK {
		t.Fatalf("path history = %d %s (decode %v)", resp.Code, resp.Body, err)
	}
	if store.calls != 1 || store.arg.AppID != stringToPgUUID(app.ID) || store.arg.Route != "/checkout" || store.arg.Method != "POST" ||
		!store.arg.WindowUntil.Time.Equal(until) || !store.previous.Equal(until.Add(-48*time.Hour)) ||
		!store.current.Equal(until.Add(-24*time.Hour)) || !out.Until.Equal(until) || out.BudgetMS != 550 {
		t.Fatalf("wrong scope or end hour: %+v, coverage [%s, %s), until=%s", store.arg, store.previous, store.current, out.Until)
	}
	params.Set("until", until.Add(time.Minute).Format(time.RFC3339))
	resp = e.do(t, http.MethodGet, path+params.Encode(), nil, nil)
	if resp.Code != http.StatusBadRequest || store.calls != 1 {
		t.Fatalf("unsettled end should fail before the read: %d %s", resp.Code, resp.Body)
	}
}
