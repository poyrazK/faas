// adr: 20261225143614
package state_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// exerciseAgentPlanMandates checks a mandate round-trips and is replaced and
// deleted by key, that a bad one is refused, and that clearing an account
// leaves another account's mandate alone.
func exerciseAgentPlanMandates(t *testing.T, store interface {
	contractTestStore
	state.AgentPlanMandateStore
}) {
	t.Helper()
	ctx := context.Background()
	newKey := func() (state.Account, state.APIKey) {
		t.Helper()
		acct, err := store.CreateAccount(ctx, "plan-mandate-"+uuid.NewString()+"@example.com", api.PlanFree)
		if err != nil {
			t.Fatal(err)
		}
		_, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		key, err := store.CreateAPIKey(ctx, acct.ID, hash, "buyer", []string{api.ScopeAgent, api.ScopeAppsRead})
		if err != nil {
			t.Fatal(err)
		}
		return acct, key
	}
	acct, key := newKey()
	other, otherKey := newKey()
	if _, err := store.AgentPlanMandate(ctx, key.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("mandate of a fresh key: %v; want ErrNotFound", err)
	}
	expires := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	for _, bad := range []state.AgentPlanMandate{
		{KeyID: key.ID, MaxPlan: api.PlanFree, ExpiresAt: expires},
		{KeyID: key.ID, MaxPlan: "enterprise", ExpiresAt: expires},
		{KeyID: key.ID, MaxPlan: api.PlanPro, ExpiresAt: time.Now().Add(-time.Hour)},
	} {
		if _, err := store.SetAgentPlanMandate(ctx, bad); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("SetAgentPlanMandate(%+v) = %v; want ErrConflict", bad, err)
		}
	}
	for _, plan := range []api.Plan{api.PlanHobby, api.PlanScale} {
		if _, err := store.SetAgentPlanMandate(ctx, state.AgentPlanMandate{KeyID: key.ID, MaxPlan: plan, ExpiresAt: expires, CreatedBy: acct.ID}); err != nil {
			t.Fatal(err)
		}
		got, err := store.AgentPlanMandate(ctx, key.ID)
		if err != nil || got.KeyID != key.ID || got.MaxPlan != plan || !got.ExpiresAt.Equal(expires) || got.CreatedBy != acct.ID || got.CreatedAt.IsZero() {
			t.Fatalf("mandate = %+v, %v; want %s until %s", got, err, plan, expires)
		}
	}
	if err := store.DeleteAgentPlanMandate(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AgentPlanMandate(ctx, key.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("deleted mandate: %v; want ErrNotFound", err)
	}
	for _, m := range []state.AgentPlanMandate{
		{KeyID: key.ID, MaxPlan: api.PlanPro, ExpiresAt: expires, CreatedBy: acct.ID},
		{KeyID: otherKey.ID, MaxPlan: api.PlanPro, ExpiresAt: expires, CreatedBy: other.ID},
	} {
		if _, err := store.SetAgentPlanMandate(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := store.ClearAgentPlanMandates(ctx, acct.ID); err != nil || n != 1 {
		t.Fatalf("cleared %d, %v; want 1", n, err)
	}
	if _, err := store.AgentPlanMandate(ctx, key.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cleared mandate: %v; want ErrNotFound", err)
	}
	if _, err := store.AgentPlanMandate(ctx, otherKey.ID); err != nil {
		t.Fatalf("another account's mandate: %v; want kept", err)
	}
}

func TestMemStoreAgentPlanMandates(t *testing.T) {
	exerciseAgentPlanMandates(t, state.NewMemStore())
}

func TestPgStoreAgentPlanMandates(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(context.Background(), pool); err != nil {
		t.Fatalf("db.MigrateUp: %v", err)
	}
	exerciseAgentPlanMandates(t, state.NewPgStore(pool))
}

// A mandate covers only a live upgrade at or below its ceiling, for every
// pair of plans.
func TestAgentPlanMandateCovers(t *testing.T) {
	now := time.Now()
	rank := map[api.Plan]int{api.PlanFree: 0, api.PlanHobby: 1, api.PlanPro: 2, api.PlanScale: 3}
	for ceiling := range rank {
		for current := range rank {
			for target := range rank {
				want := rank[target] > rank[current] && rank[target] <= rank[ceiling]
				live := state.AgentPlanMandate{MaxPlan: ceiling, ExpiresAt: now.Add(time.Minute)}
				if got := live.Covers(current, target, now); got != want {
					t.Errorf("ceiling %s covers %s to %s = %v; want %v", ceiling, current, target, got, want)
				}
				if (state.AgentPlanMandate{MaxPlan: ceiling, ExpiresAt: now}).Covers(current, target, now) {
					t.Errorf("an expired %s mandate covers %s to %s", ceiling, current, target)
				}
			}
		}
	}
	if (state.AgentPlanMandate{}).Covers(api.PlanFree, api.PlanHobby, now) {
		t.Error("no mandate covers an upgrade")
	}
}
