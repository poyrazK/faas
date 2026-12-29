package apidserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// traceRunStore is an agent store that only knows the runs of traces.
type traceRunStore struct {
	agents.Store
	runs map[string][]agentstore.TraceRun
	err  error
}

func (f *traceRunStore) RunsOfTrace(_ context.Context, accountID, traceID string, _ int) ([]agentstore.TraceRun, error) {
	return f.runs[accountID+"/"+traceID], f.err
}

// adr: 20261222121500 amendment 6 — a trace lookup names the run a trace
// belongs to and the runs its requests started, for the caller's account
// alone, and stays readable without them.
func TestAccountTraceAgentRuns(t *testing.T) {
	const traceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	runs := map[string][]agentstore.TraceRun{"acct/" + traceID: {
		{ID: "own", Agent: "triage", Version: 3, State: "succeeded"},
		{ID: "started", Agent: "review", Version: 1, State: "running", Started: true},
	}}
	for _, tc := range []struct {
		name, account string
		store         agents.Store
		want          []string
		partial       bool
	}{
		{name: "runs", account: "acct", store: &traceRunStore{runs: runs}, want: []string{"own:" + api.AccountTraceAgentRunOwn, "started:" + api.AccountTraceAgentRunStarted}},
		{name: "another account", account: "other", store: &traceRunStore{runs: runs}},
		{name: "store error", account: "acct", store: &traceRunStore{err: errors.New("down")}, partial: true},
		{name: "no hosted agents", account: "acct"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &server{log: slog.New(slog.NewTextHandler(io.Discard, nil)), agentAPI: &agents.Handler{Store: tc.store}}
			got := api.AccountTraceLookupResponse{TraceID: traceID}
			s.addAccountTraceAgentRuns(t.Context(), tc.account, &got)
			if len(got.AgentRuns) != len(tc.want) || got.Partial != tc.partial || (len(got.Errors) > 0) != tc.partial {
				t.Fatalf("got %+v, want runs %v, partial %v", got, tc.want, tc.partial)
			}
			for i, run := range got.AgentRuns {
				if id := run.ID + ":" + run.Relation; id != tc.want[i] {
					t.Errorf("run %d = %s, want %s", i, id, tc.want[i])
				}
			}
		})
	}
}
