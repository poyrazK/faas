package apidserver_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261224120000 — amendment 1: past the daily number of Runs a Free
// account gets a 429 that names the limit.
func TestFreeRunsPastTheDailyLimitAreRefused(t *testing.T) {
	e := apidserver.Setup(t, api.PlanFree)
	_, restore := apidserver.WithTestIdentities(t)
	defer restore()
	s := *e.S()
	s.WithExecutionAPIEnabled(true).WithFreePlanExecutionsEnabled(true)
	ctx, store, account := t.Context(), *e.Store(), e.Acct().ID
	request := api.CreateExecutionRequest{Runtime: api.ExecutionRuntimeNode24, Source: "export default () => 1"}
	resolved, problem := request.Resolve(api.PlanFree)
	if problem != nil {
		t.Fatal(problem)
	}
	at := time.Now().UTC()
	for range api.ExecutionRunsPerDay[api.PlanFree.PlanIndex()] {
		row, err := store.CreateExecution(ctx, state.CreateExecutionParams{AccountID: account, Request: resolved, SourceBytes: len(request.Source),
			AdmittedAt: at, DeadlineAt: at.Add(5 * time.Second), SealedPayload: []byte("sealed"), PayloadKID: "test"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.RequestExecutionCancellation(ctx, account, row.ID, at); err != nil {
			t.Fatal(err)
		}
	}
	rec := e.Do(t, http.MethodPost, "/v1/executions", request, nil)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), api.CodePlanLimitRunsPerDay) {
		t.Fatalf("run past the daily limit = %d %s", rec.Code, rec.Body.String())
	}
}
