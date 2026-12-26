package agents_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeRolloutStore struct {
	fakeStore
	action string
}

func (f *fakeRolloutStore) Rollout(context.Context, string, string) (api.AgentRollout, error) {
	return api.AgentRollout{Agent: "triage", State: api.AgentRolloutRunning}, f.err
}

func (f *fakeRolloutStore) ChangeRollout(_ context.Context, _, _, action string) (api.AgentRollout, error) {
	f.action = action
	return api.AgentRollout{Agent: "triage", State: api.AgentRolloutCompleted}, f.err
}

func (f *fakeRolloutStore) JudgeRollouts(context.Context, time.Duration, int) ([]agentstore.DecidedRollout, error) {
	return nil, nil
}

func TestAgentRolloutRoutes(t *testing.T) {
	path := map[string]string{"agent": "triage"}
	for name, tc := range map[string]struct {
		method, body string
		err          error
		status       int
		want, action string
	}{
		"get":      {method: http.MethodGet, status: http.StatusOK, want: "running"},
		"none":     {method: http.MethodGet, err: agentstore.ErrNoRollout, status: http.StatusNotFound, want: api.CodeAgentRolloutNotFound},
		"promote":  {method: http.MethodPost, body: `{"action":"promote"}`, status: http.StatusOK, want: "completed", action: "promote"},
		"rollback": {method: http.MethodPost, body: `{"action":"rollback"}`, status: http.StatusOK, action: "rollback"},
		"ended":    {method: http.MethodPost, body: `{"action":"rollback"}`, err: agentstore.ErrNoRollout, status: http.StatusNotFound, want: "has ended", action: "rollback"},
		"unknown":  {method: http.MethodPost, body: `{"action":"pause"}`, status: http.StatusBadRequest, want: "action must be"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeRolloutStore{fakeStore: fakeStore{err: tc.err}}
			h := newHandler(&f.fakeStore)
			h.Store = f
			handle := h.GetRollout
			if tc.method == http.MethodPost {
				handle = h.ChangeRollout
			}
			w := serve(handle, api.PlanPro, tc.method, "/v1/agents/triage/rollout", tc.body, path)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.want) || f.action != tc.action {
				t.Fatalf("status %d, action %q: %s", w.Code, f.action, w.Body)
			}
		})
	}
}
