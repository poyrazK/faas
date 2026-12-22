package state_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// An organization with apps cannot be deleted, and a deleted organization
// takes no new apps, so an app created while the organization is deleted
// cannot be left in it (org review 2026-12-19).
func TestPgOrgDeleteGuardsApps(t *testing.T) {
	orgDeleteGuardsApps(t, migratedOrgGuardStore(t))
}

// The guards resolve orgs and apps in the schema of the table that fired
// them, so a schema migrated outside public (pgtest.Open's per-test schema)
// takes apps too; they named public.orgs and refused every app insert there
// with 42P01 (migration 20261221160149071).
func TestPgOrgDeleteGuardsAppsOutsidePublic(t *testing.T) {
	t.Setenv(pgtest.UseTemplateDatabase, "")
	orgDeleteGuardsApps(t, migratedOrgGuardStore(t))
}

func migratedOrgGuardStore(t *testing.T) state.Store {
	t.Helper()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatalf("db.MigrateUp: %v", err)
	}
	return state.NewPgStore(pool)
}

// MemStore mirrors the triggers, so apid tests on it see the same refusals.
func TestMemOrgDeleteGuardsApps(t *testing.T) {
	orgDeleteGuardsApps(t, state.NewMemStore())
}

func orgDeleteGuardsApps(t *testing.T, store state.Store) {
	t.Helper()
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
	if _, err := store.CreateApp(ctx, state.App{AccountID: owner.Account.ID, OrgID: empty.ID, Slug: "delete-guard-late", RAMMB: 256}); !errors.Is(err, state.ErrOrgAppAdmissionUnavailable) {
		t.Fatalf("creating an app in a deleted organization = %v, want ErrOrgAppAdmissionUnavailable (not a taken slug)", err)
	}
	// The guard is on the transition: a deleted organization still updates.
	if err := store.SoftDeleteOrg(ctx, empty.ID); err != nil {
		t.Fatalf("repeating the soft delete: %v", err)
	}
	// Restoring a deleted app is the same as creating one: a deleted
	// organization refuses it.
	closing, err := store.CreateOrg(ctx, state.Org{Slug: "delete-guard-restore", Name: "Restore", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	gone, err := store.CreateApp(ctx, state.App{AccountID: owner.Account.ID, OrgID: closing.ID, Slug: "delete-guard-gone", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteApp(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.SoftDeleteOrg(ctx, closing.ID); err != nil {
		t.Fatalf("deleting an organization whose only app is deleted: %v", err)
	}
	if _, err := store.RestoreApp(ctx, gone.ID, api.MustLimitsFor(api.PlanPro)); !errors.Is(err, state.ErrOrgAppAdmissionUnavailable) {
		t.Fatalf("restoring an app into a deleted organization = %v, want ErrOrgAppAdmissionUnavailable", err)
	}
}
