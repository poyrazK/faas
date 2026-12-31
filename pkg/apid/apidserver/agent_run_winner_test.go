package apidserver_test

// adr: 20261224162000

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeWinnerChoices struct {
	agents.Store
	chosen int
}

func (f *fakeWinnerChoices) ChooseFanoutWinner(_ context.Context, _, id, _ string, _ bool) (agentstore.Run, error) {
	f.chosen++
	return agentstore.Run{ID: id}, nil
}

// A choice repeated with its Idempotency-Key does not deliver again.
func TestChooseAgentRunWinnerOnce(t *testing.T) {
	e := entityAPISetup(t)
	store := &fakeWinnerChoices{}
	e.s.ConfigureAgentStoreForTest(store)
	choose := func(key string, want int) {
		t.Helper()
		res := e.do(t, http.MethodPost, "/v1/agent-runs/run-1/winner", api.ChooseAgentRunWinnerRequest{RunID: "c-2", Deliver: true}, map[string]string{"Idempotency-Key": key})
		if res.Code != http.StatusOK || store.chosen != want {
			t.Fatalf("%d %s after %d choices, want %d", res.Code, res.Body, store.chosen, want)
		}
	}
	choose("a", 1)
	choose("a", 1)
	choose("b", 2)
}
