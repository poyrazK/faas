package state_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// An organization with apps cannot be deleted, and a deleted organization
// takes no new apps, so an app created while the organization is deleted
// cannot be left in it (org review 2026-12-19).
func TestPgOrgDeleteGuardsApps(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	ctx := t.Context()
	owner, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "delete-guard@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	busy, err := store.CreateOrg(ctx, state.Org{Slug: "delete-guard-busy", Name: "Busy", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateApp(ctx, state.App{AccountID: owner.Account.ID, OrgID: busy.ID, Slug: "delete-guard-app", RAMMB: 256}); err != nil {
		t.Fatal(err)
	}
	if err := store.SoftDeleteOrg(ctx, busy.ID); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("deleting an organization with an app = %v, want ErrConflict", err)
	}
	empty, err := store.CreateOrg(ctx, state.Org{Slug: "delete-guard-empty", Name: "Empty", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SoftDeleteOrg(ctx, empty.ID); err != nil {
		t.Fatalf("deleting an empty organization: %v", err)
	}
	if _, err := store.CreateApp(ctx, state.App{AccountID: owner.Account.ID, OrgID: empty.ID, Slug: "delete-guard-late", RAMMB: 256}); err == nil {
		t.Fatal("an app was created in a deleted organization")
	}
	// The guard is on the transition: a deleted organization still updates.
	if err := store.SoftDeleteOrg(ctx, empty.ID); err != nil {
		t.Fatalf("repeating the soft delete: %v", err)
	}
}
