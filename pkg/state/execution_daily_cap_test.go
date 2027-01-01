//go:build !no_pg

package state_test

import (
	"context"
	"errors"
	"strings"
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

// adr: 20261224120000 — amendment 2: a Run that timed out or failed before its
// code started gives its place in the daily number back, up to
// ExecutionUnstartedRunsPerDay times. One that started, or that the customer
// cancelled, does not.
func TestRunsThatNeverStartedDoNotCountTowardTheDailyCap(t *testing.T) {
	for name, pastAllowance := range map[string]bool{
		"mem/started": false, "postgres/started": false, "mem/past_allowance": true, "postgres/past_allowance": true,
	} {
		t.Run(name, func(t *testing.T) {
			var store state.Store = state.NewMemStore()
			if strings.HasPrefix(name, "postgres") {
				pg, _, _ := pgStoreWithPool(t)
				store = pg
			}
			ctx := context.Background()
			start := time.Now().UTC().Truncate(time.Millisecond)
			account, err := store.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanFree)
			if err != nil {
				t.Fatal(err)
			}
			req := api.CreateExecutionRequest{Runtime: api.ExecutionRuntimeNode22, Source: "return 1"}
			resolved, problem := req.Resolve(api.PlanFree)
			if problem != nil {
				t.Fatal(problem)
			}
			timeout := time.Duration(resolved.Limits.TimeoutMS) * time.Millisecond
			admit := func(at time.Time) (state.Execution, error) {
				return store.CreateExecution(ctx, state.CreateExecutionParams{AccountID: account.ID, Request: resolved, SourceBytes: len(req.Source),
					AdmittedAt: at, DeadlineAt: at.Add(timeout), SealedPayload: []byte("sealed"), PayloadKID: "test"})
			}
			mustAdmit := func(at time.Time) state.Execution {
				t.Helper()
				row, err := admit(at)
				if err != nil {
					t.Fatal(err)
				}
				return row
			}
			end := func(row state.Execution, want api.ExecutionStatus, started bool) {
				t.Helper()
				got, err := store.ExecutionByID(ctx, account.ID, row.ID)
				if err != nil || got.Status != want || (got.StartedAt != nil) != started {
					t.Fatalf("run = %s started=%v, %v; want %s started=%v", got.Status, got.StartedAt != nil, err, want, started)
				}
			}
			claim := func(at time.Time) string {
				t.Helper()
				claimed, err := store.ClaimExecution(ctx, "test", at, timeout)
				if err != nil || claimed.LeaseToken == nil {
					t.Fatalf("claim: %v", err)
				}
				return *claimed.LeaseToken
			}
			fail := func(row state.Execution, token string, at time.Time) {
				t.Helper()
				code, message := "execution_transport_failed", "test"
				if _, err := store.CompleteExecution(ctx, state.CompleteExecutionParams{ID: row.ID, LeaseToken: token, Status: api.ExecutionStatusFailed,
					FailureCode: &code, FailureMessage: &message, FinishedAt: at}); err != nil {
					t.Fatal(err)
				}
			}

			// One place short of the limit, all by cancelled Runs.
			limit := api.ExecutionRunsPerDay[api.PlanFree.PlanIndex()]
			at := start
			for range limit - 1 {
				row := mustAdmit(at)
				if _, err := store.RequestExecutionCancellation(ctx, account.ID, row.ID, at); err != nil {
					t.Fatal(err)
				}
				at = at.Add(time.Second)
			}

			// The last place survives a Run that times out in the queue and one
			// that fails while its VM starts.
			expired := mustAdmit(at)
			at = at.Add(timeout + time.Second)
			if _, err := store.SweepExecutions(ctx, at, 10); err != nil {
				t.Fatal(err)
			}
			end(expired, api.ExecutionStatusTimedOut, false)
			unstarted := mustAdmit(at)
			fail(unstarted, claim(at), at.Add(time.Millisecond))
			end(unstarted, api.ExecutionStatusFailed, false)

			if pastAllowance {
				// Runs too short to start must not be free all day.
				expire := func() {
					t.Helper()
					at = at.Add(time.Second)
					mustAdmit(at)
					at = at.Add(timeout + time.Second)
					if _, err := store.SweepExecutions(ctx, at, 10); err != nil {
						t.Fatal(err)
					}
				}
				for range api.ExecutionUnstartedRunsPerDay - 2 { // the two above
					expire()
				}
				expire() // the first one past the allowance takes the last place
			} else {
				// A Run whose code started takes the last place.
				at = at.Add(time.Second)
				started := mustAdmit(at)
				token := claim(at)
				if _, err := store.MarkExecutionRunning(ctx, started.ID, token, at.Add(time.Millisecond)); err != nil {
					t.Fatal(err)
				}
				fail(started, token, at.Add(2*time.Millisecond))
				end(started, api.ExecutionStatusFailed, true)
			}
			var quota *state.ExecutionDailyQuotaError
			if _, err := admit(at.Add(time.Second)); !errors.As(err, &quota) || quota.Limit != limit || quota.Observed != limit+1 {
				t.Fatalf("run %d = %v, want the daily limit", limit+1, err)
			}
		})
	}
}
