package state_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// Production PostgreSQL stamps personal browser-login credentials with the
// personal org ID. MemStore's legacy key creation helpers do not; create the
// same kind of key explicitly so both stores exercise the same eligibility rule.
func hostedConnectionFixture(t *testing.T, st contractTestStore, scopes []string) (state.Account, state.APIKey, []byte) {
	t.Helper()
	ctx := t.Context()
	owner, err := st.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{
		Email: uuid.NewString() + "@example.com",
		Plan:  api.PlanPro,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().Add(time.Hour)
	key, err := st.CreateOrgAPIKey(ctx, owner.PersonalOrg.ID, owner.Account.ID, hash, api.MCPLoginKeyLabel, scopes, &expiry)
	if err != nil {
		t.Fatal(err)
	}
	return owner.Account, key, hash
}

func exerciseHostedConnectionAccess(t *testing.T, st contractTestStore) {
	t.Helper()
	ctx := t.Context()
	scopes := []string{api.ScopeAppsRead, api.ScopeDeployWrite, api.ScopeEnvWrite}
	acct, key, hash := hostedConnectionFixture(t, st, scopes)
	reducer := st.(state.HostedConnectionAccessStore)
	a, b := uuid.NewString(), uuid.NewString()
	if _, err := reducer.ReduceHostedConnectionAccess(ctx, acct.ID, key.ID, state.HostedConnectionReduction{KeepProjects: []string{a}}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("unrestricted grant unexpectedly editable: %v", err)
	}
	if err := st.SetAPIKeyProjectLimit(ctx, key.ID, []string{a, b}); err != nil {
		t.Fatal(err)
	}
	req := state.HostedConnectionReduction{InspectOnly: true, KeepProjects: []string{a}}
	if _, err := reducer.ReduceHostedConnectionAccess(ctx, uuid.NewString(), key.ID, req); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("foreign account: %v", err)
	}
	got, err := reducer.ReduceHostedConnectionAccess(ctx, acct.ID, key.ID, req)
	if err != nil || !got.Changed || !got.Limited || !slices.Equal(got.Projects, []string{a}) || !slices.Equal(got.Scopes, []string{api.ScopeAppsRead}) {
		t.Fatalf("reduction: %+v / %v", got, err)
	}
	_, active, err := st.AuthenticateKey(ctx, hash)
	if err != nil || active.ID != key.ID || !slices.Equal(active.Scopes, got.Scopes) {
		t.Fatalf("same credential must remain usable with reduced scopes: %v", err)
	}
	if ids, limited, err := st.APIKeyProjectLimit(ctx, key.ID); err != nil || !limited || !slices.Equal(ids, []string{a}) {
		t.Fatalf("project boundary: %v, %v, %v", ids, limited, err)
	}
	if again, err := reducer.ReduceHostedConnectionAccess(ctx, acct.ID, key.ID, req); err != nil || again.Changed {
		t.Fatalf("same reduction must be idempotent: %+v / %v", again, err)
	}
	for _, invalid := range [][]string{{}, {b}, {a, b}, {a, a}} {
		if _, err := reducer.ReduceHostedConnectionAccess(ctx, acct.ID, key.ID, state.HostedConnectionReduction{KeepProjects: invalid}); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("invalid boundary %v: %v", invalid, err)
		}
	}
}

func TestMemHostedConnectionReduction(t *testing.T) {
	exerciseHostedConnectionAccess(t, state.NewMemStore())
}

func TestMemHostedConnectionReductionSerializesCompetingChanges(t *testing.T) {
	st, ctx := state.NewMemStore(), t.Context()
	acct, key, _ := hostedConnectionFixture(t, st, []string{api.ScopeAppsRead})
	a, b := uuid.NewString(), uuid.NewString()
	if err := st.SetAPIKeyProjectLimit(ctx, key.ID, []string{a, b}); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	errs := make(chan error, 2)
	for _, keep := range []string{a, b} {
		group.Go(func() {
			_, err := st.ReduceHostedConnectionAccess(context.Background(), acct.ID, key.ID, state.HostedConnectionReduction{KeepProjects: []string{keep}})
			errs <- err
		})
	}
	group.Wait()
	first, second := <-errs, <-errs
	if !(first == nil && errors.Is(second, state.ErrConflict) || second == nil && errors.Is(first, state.ErrConflict)) {
		t.Fatalf("one change must win without widening: %v / %v", first, second)
	}
}

func TestPgHostedConnectionReduction(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	exerciseHostedConnectionAccess(t, state.NewPgStore(pool))
}
