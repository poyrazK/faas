//go:build !no_pg

package state_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261224120000 — the queue offers a Free account only while no paid
// standard Run waits and Free is under its share of live Runs.
func TestExecutionQueueKeepsFreeBehindPaid(t *testing.T) {
	for _, driver := range []string{"mem", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			var store state.Store = state.NewMemStore()
			if driver == "postgres" {
				pg, _, _ := pgStoreWithPool(t)
				store = pg
			}
			ctx := context.Background()
			enqueue := func(plan api.Plan) string {
				t.Helper()
				req := api.CreateExecutionRequest{Runtime: api.ExecutionRuntimeNode22, Source: "return 1", Limits: &api.ExecutionLimitRequest{TimeoutMS: 10_000}}
				resolved, problem := req.Resolve(plan)
				if problem != nil {
					t.Fatal(problem)
				}
				account, err := store.CreateAccount(ctx, uuid.NewString()+"@example.test", plan)
				if err != nil {
					t.Fatal(err)
				}
				now := time.Now().UTC()
				if _, err := store.CreateExecution(ctx, state.CreateExecutionParams{AccountID: account.ID, Request: resolved, SourceBytes: len(req.Source),
					AdmittedAt: now, DeadlineAt: now.Add(time.Duration(resolved.Limits.TimeoutMS) * time.Millisecond), SealedPayload: []byte("sealed"), PayloadKID: "test"}); err != nil {
					t.Fatal(err)
				}
				return account.ID
			}
			queue := store.(state.ExecutionQueueStore)
			offered := func() map[string]bool {
				t.Helper()
				rows, err := queue.ListExecutionQueueAccounts(ctx, time.Now(), 100)
				if err != nil {
					t.Fatal(err)
				}
				out := map[string]bool{}
				for _, row := range rows {
					out[row.AccountID] = true
				}
				return out
			}
			claim := func(account string) {
				t.Helper()
				if _, err := queue.ClaimExecutionForAccount(ctx, account, "schedd", time.Now(), time.Minute); err != nil {
					t.Fatal(err)
				}
			}

			free, paid := enqueue(api.PlanFree), enqueue(api.PlanHobby)
			if got := offered(); !got[paid] || got[free] {
				t.Fatalf("offered %v, want only the paid account %s", got, paid)
			}
			claim(paid)
			if got := offered(); !got[free] {
				t.Fatalf("offered %v, want the free account once no paid run waits", got)
			}
			claim(free)
			for range api.ExecutionFreeLiveMax - 1 {
				claim(enqueue(api.PlanFree))
			}
			waiting := enqueue(api.PlanFree)
			if got := offered(); len(got) != 0 {
				t.Fatalf("offered %v with %d free runs live, want none", got, api.ExecutionFreeLiveMax)
			}
			if paid := enqueue(api.PlanPro); !offered()[paid] || offered()[waiting] {
				t.Fatal("a full free share must not hold back a paid run")
			}
		})
	}
}
