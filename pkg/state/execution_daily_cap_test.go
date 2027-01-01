//go:build !no_pg

package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261224120000 — amendment 1: a Free account admits its daily number of
// Runs, finished ones included, and gets a slot back as the oldest leaves the
// window. A paid plan has no daily count.
func TestFreeExecutionsHaveADailyCap(t *testing.T) {
	for _, driver := range []string{"mem", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			var store state.Store = state.NewMemStore()
			if driver == "postgres" {
				pg, _, _ := pgStoreWithPool(t)
				store = pg
			}
			ctx := context.Background()
			start := time.Now().UTC().Truncate(time.Millisecond)
			account := func(plan api.Plan) string {
				t.Helper()
				row, err := store.CreateAccount(ctx, uuid.NewString()+"@example.test", plan)
				if err != nil {
					t.Fatal(err)
				}
				return row.ID
			}
			// admit submits a Run at the given time and cancels it while queued,
			// so the account's one concurrent slot is free again.
			admit := func(accountID string, plan api.Plan, at time.Time) error {
				t.Helper()
				req := api.CreateExecutionRequest{Runtime: api.ExecutionRuntimeNode22, Source: "return 1"}
				resolved, problem := req.Resolve(plan)
				if problem != nil {
					t.Fatal(problem)
				}
				row, err := store.CreateExecution(ctx, state.CreateExecutionParams{AccountID: accountID, Request: resolved, SourceBytes: len(req.Source),
					AdmittedAt: at, DeadlineAt: at.Add(time.Duration(resolved.Limits.TimeoutMS) * time.Millisecond), SealedPayload: []byte("sealed"), PayloadKID: "test"})
				if err != nil {
					return err
				}
				if _, err := store.RequestExecutionCancellation(ctx, accountID, row.ID, at); err != nil {
					t.Fatal(err)
				}
				return nil
			}

			limit := api.ExecutionRunsPerDay[api.PlanFree.PlanIndex()]
			free := account(api.PlanFree)
			for i := range limit {
				if err := admit(free, api.PlanFree, start.Add(time.Duration(i)*time.Second)); err != nil {
					t.Fatalf("run %d: %v", i+1, err)
				}
			}
			last := start.Add(api.ExecutionRunsWindow - time.Second)
			var quota *state.ExecutionDailyQuotaError
			if err := admit(free, api.PlanFree, last); !errors.As(err, &quota) || quota.Limit != limit || quota.Observed != limit+1 {
				t.Fatalf("run %d inside the window = %v, want the daily limit", limit+1, err)
			}
			if err := admit(free, api.PlanFree, start.Add(api.ExecutionRunsWindow)); err != nil {
				t.Fatalf("run once the oldest left the window: %v", err)
			}

			paid := account(api.PlanHobby)
			for i := range limit + 1 {
				if err := admit(paid, api.PlanHobby, start.Add(time.Duration(i)*time.Second)); err != nil {
					t.Fatalf("Hobby run %d: %v", i+1, err)
				}
			}
		})
	}
}
