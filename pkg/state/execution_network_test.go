//go:build !no_pg

package state_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261224160000 — the names a Run was admitted with reach its readers
// and the scheduler's claim unchanged, and no row holds names without the mode.
func TestExecutionKeepsItsNetworkNames(t *testing.T) {
	for _, driver := range []string{"mem", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			var store state.Store = state.NewMemStore()
			ctx := context.Background()
			var exec func(string, ...any) error
			if driver == "postgres" {
				pg, pool, _ := pgStoreWithPool(t)
				store = pg
				exec = func(sql string, args ...any) error { _, err := pool.Exec(ctx, sql, args...); return err }
			}
			account, err := store.CreateAccount(ctx, uuid.NewString()+"@example.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			create := func(network api.ExecutionNetworkPolicy) (state.Execution, error) {
				req := api.CreateExecutionRequest{Runtime: api.ExecutionRuntimeNode24, Source: "export default () => 1", Limits: &api.ExecutionLimitRequest{TimeoutMS: 10_000}}
				resolved, problem := req.Resolve(api.PlanPro)
				if problem != nil {
					t.Fatal(problem)
				}
				resolved.Network = network
				now := time.Now().UTC()
				return store.CreateExecution(ctx, state.CreateExecutionParams{AccountID: account.ID, Request: resolved, SourceBytes: len(req.Source),
					AdmittedAt: now, DeadlineAt: now.Add(time.Duration(resolved.Limits.TimeoutMS) * time.Millisecond), SealedPayload: []byte("sealed"), PayloadKID: "test"})
			}
			names := []string{"api.example.com", "pypi.org"}
			created, err := create(api.ExecutionNetworkPolicy{Mode: api.ExecutionNetworkAllowlist, Allow: names})
			if err != nil {
				t.Fatal(err)
			}
			read, err := store.ExecutionByID(ctx, account.ID, created.ID)
			if err != nil {
				t.Fatal(err)
			}
			claim, err := store.ClaimExecution(ctx, "schedd", time.Now(), time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			for from, row := range map[string]state.Execution{"create": created, "read": read, "claim": claim.Execution} {
				if row.NetworkMode != api.ExecutionNetworkAllowlist || !slices.Equal(row.NetworkAllow, names) {
					t.Errorf("%s: network = %q %v, want the admitted names", from, row.NetworkMode, row.NetworkAllow)
				}
			}
			for _, bad := range []api.ExecutionNetworkPolicy{
				{Mode: api.ExecutionNetworkNone, Allow: names}, {Mode: api.ExecutionNetworkAllowlist}, {Mode: "public"},
				{Mode: api.ExecutionNetworkAllowlist, Allow: []string{"10.0.0.1"}},
			} {
				if _, err := create(bad); err == nil {
					t.Errorf("policy %+v was stored", bad)
				}
			}
			if exec == nil {
				return
			}
			if exec("UPDATE executions SET network_mode='none' WHERE id=$1::uuid", created.ID) == nil {
				t.Error("the table holds names without the allowlist mode")
			}
			if exec("UPDATE executions SET network_allow='{}' WHERE id=$1::uuid", created.ID) == nil {
				t.Error("the table holds an allowlist without names")
			}
		})
	}
}
