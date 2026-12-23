package state_test

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemCountAPIKeysLeavesCompanyKeysOut(t *testing.T) {
	countAPIKeysLeavesCompanyKeysOut(t, state.NewMemStore())
}

func TestPostgresCountAPIKeysLeavesCompanyKeysOut(t *testing.T) {
	countAPIKeysLeavesCompanyKeysOut(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}

// A key minted into an organization that owns its resources counts against
// that organization's plan, not the minter's personal key cap; keys bound to
// the personal org or to an organization that does not own its resources
// still count (org review 2026-12-20).
func countAPIKeysLeavesCompanyKeysOut(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	res, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "key-count@example.com", Plan: api.PlanFree})
	if err != nil {
		t.Fatal(err)
	}
	owning, err := store.CreateOrg(ctx, state.Org{Slug: "key-count-owning", Name: "Owning", Plan: api.PlanFree, ResourceOwnershipEnabled: true})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := store.CreateOrg(ctx, state.Org{Slug: "key-count-legacy", Name: "Legacy", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	for _, orgID := range []string{owning.ID, legacy.ID} {
		if err := store.AddOrgMember(ctx, orgID, res.Account.ID, state.OrgRoleOwner, nil); err != nil {
			t.Fatal(err)
		}
	}
	mint := func(orgID, label string) {
		t.Helper()
		hash := sha256.Sum256([]byte(label))
		if _, err := store.CreateOrgAPIKey(ctx, orgID, res.Account.ID, hash[:], label, api.ScopesAdminOnly, nil); err != nil {
			t.Fatal(err)
		}
	}
	mint(res.PersonalOrg.ID, "key-count-personal")
	mint(owning.ID, "key-count-owning-1")
	mint(owning.ID, "key-count-owning-2")
	mint(legacy.ID, "key-count-legacy")
	got, err := store.CountAPIKeys(ctx, res.Account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != 2 {
		t.Fatalf("CountAPIKeys = %d, want 2 (personal + legacy org; the owning org's keys are capped by its plan)", got)
	}
}

func TestMemCountAPIKeysLeavesExpiredKeysOut(t *testing.T) {
	countAPIKeysLeavesExpiredKeysOut(t, state.NewMemStore())
}

func TestPostgresCountAPIKeysLeavesExpiredKeysOut(t *testing.T) {
	countAPIKeysLeavesExpiredKeysOut(t, state.NewPgStore(pgtest.OpenMigrated(t)))
}

// A key past its expires_at keeps status active until something presents it.
// It can neither sign in nor be rotated, so it must not use up the plan's
// keys: a CI that mints short-lived keys would lock its account out.
func countAPIKeysLeavesExpiredKeysOut(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	res, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "key-expiry@example.com", Plan: api.PlanFree})
	if err != nil {
		t.Fatal(err)
	}
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	for label, expiresAt := range map[string]*time.Time{"key-expiry-past": &past, "key-expiry-future": &future, "key-expiry-never": nil} {
		hash := sha256.Sum256([]byte(label))
		if _, err := store.CreateOrgAPIKey(ctx, res.PersonalOrg.ID, res.Account.ID, hash[:], label, api.ScopesAdminOnly, expiresAt); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.CountAPIKeys(ctx, res.Account.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != 2 {
		t.Fatalf("CountAPIKeys = %d, want 2 (the expired key is left out)", got)
	}
}
