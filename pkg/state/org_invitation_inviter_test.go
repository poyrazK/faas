package state_test

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// An invitation stops working when its inviter leaves the organization or
// loses a role that may invite (ADR 20261111130000), and an admin
// invitation when its inviter is no longer an owner.
func invitationFollowsInviter(t *testing.T, store state.Store) {
	t.Helper()
	f := setupOffboarding(t, store)
	setRole := func(role state.OrgRole) {
		t.Helper()
		if err := store.UpdateOrgMemberRole(t.Context(), f.org.ID, f.actor.ID, role); err != nil {
			t.Fatal(err)
		}
	}
	invite := func(label, email string, role state.OrgRole) [32]byte {
		t.Helper()
		hash := sha256.Sum256([]byte(label))
		if _, err := store.CreateOrgInvitation(t.Context(), state.OrgInvitation{
			OrgID: f.org.ID, Email: email, Role: role, TokenHash: hash[:],
			InvitedByAccountID: &f.actor.ID, ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		return hash
	}
	accept := func(hash [32]byte, email string) error {
		t.Helper()
		res, err := store.CreateAccountWithPersonalOrg(t.Context(), state.CreateAccountWithPersonalOrgParams{Email: email, Plan: api.PlanFree})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = store.ConsumeOrgInvitation(t.Context(), hash[:], res.Account)
		return err
	}

	setRole(state.OrgRoleOwner)
	fromOwner := invite("owner-admin", "alt-zero@example.com", state.OrgRoleAdmin)
	if err := accept(fromOwner, "alt-zero@example.com"); err != nil {
		t.Fatalf("admin invitation from a current owner: %v", err)
	}
	ownerDemoted := invite("owner-admin-demoted", "alt-four@example.com", state.OrgRoleAdmin)
	setRole(state.OrgRoleAdmin)
	if err := accept(ownerDemoted, "alt-four@example.com"); !errors.Is(err, state.ErrOrgInvitationInvalid) {
		t.Fatalf("admin invitation from an owner demoted to admin = %v, want invalid", err)
	}

	live := invite("while-admin", "alt-one@example.com", state.OrgRoleDeveloper)
	if err := accept(live, "alt-one@example.com"); err != nil {
		t.Fatalf("invitation from a current admin: %v", err)
	}
	afterDemotion := invite("before-demotion", "alt-two@example.com", state.OrgRoleDeveloper)
	setRole(state.OrgRoleDeveloper)
	if err := accept(afterDemotion, "alt-two@example.com"); !errors.Is(err, state.ErrOrgInvitationInvalid) {
		t.Fatalf("invitation from a demoted admin = %v, want invalid", err)
	}
	setRole(state.OrgRoleAdmin)
	afterRemoval := invite("before-removal", "alt-three@example.com", state.OrgRoleDeveloper)
	if err := store.RemoveOrgMember(t.Context(), f.org.ID, f.actor.ID); err != nil {
		t.Fatal(err)
	}
	if err := accept(afterRemoval, "alt-three@example.com"); !errors.Is(err, state.ErrOrgInvitationInvalid) {
		t.Fatalf("invitation from a removed admin = %v, want invalid", err)
	}
}

func TestMemStoreInvitationFollowsInviter(t *testing.T) {
	invitationFollowsInviter(t, state.NewMemStore())
}
