package state_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// orgEqualOwners pins ADR-20261201201442: an owner adds another owner
// without stepping down, owners are equal, and only the last owner cannot
// step down, be removed or leave.
func orgEqualOwners(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	f := setupOffboarding(t, store)
	owners, ok := store.(state.OrgOwnerAddStore)
	if !ok {
		t.Fatal("store cannot add org owners")
	}
	activity := func(source string) state.OrgActivity {
		actor := uuid.MustParse(f.owner.ID)
		return state.OrgActivity{
			OrgID: uuid.MustParse(f.org.ID), Kind: "org.owner.added", ActorType: state.OrgActivityActorUser,
			ActorAccountID: &actor, ActorLabel: f.owner.Email, ResourceType: "member", ResourceLabel: "member",
			SourceType: "org.owner.added", SourceID: source, Data: []byte(`{}`),
		}
	}
	role := func(id string) state.OrgRole {
		t.Helper()
		member, err := store.OrgMemberByAccount(ctx, f.org.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		return member.Role
	}

	// The last owner keeps the organization.
	if err := store.UpdateOrgMemberRole(ctx, f.org.ID, f.owner.ID, state.OrgRoleAdmin); !errors.Is(err, state.ErrOrgLastOwner) {
		t.Fatalf("demote the only owner = %v, want ErrOrgLastOwner", err)
	}

	// An inactive member cannot become an owner, and neither can a stranger.
	if err := store.UpdateAccountStatus(ctx, f.actor.ID, state.AccountSuspended); err != nil {
		t.Fatal(err)
	}
	if _, _, err := owners.AddOrgOwnerWithActivity(ctx, f.org.ID, f.actor.ID, activity("suspended")); !errors.Is(err, state.ErrOrgOwnerInactive) {
		t.Fatalf("add a suspended owner = %v, want ErrOrgOwnerInactive", err)
	}
	if err := store.UpdateAccountStatus(ctx, f.actor.ID, state.AccountActive); err != nil {
		t.Fatal(err)
	}
	if _, _, err := owners.AddOrgOwnerWithActivity(ctx, f.org.ID, uuid.NewString(), activity("stranger")); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("add a non-member = %v, want ErrNotFound", err)
	}

	added, outboxID, err := owners.AddOrgOwnerWithActivity(ctx, f.org.ID, f.actor.ID, activity("add"))
	if err != nil || added.Role != state.OrgRoleOwner || outboxID == 0 {
		t.Fatalf("add owner = %+v, %d, %v", added, outboxID, err)
	}
	if role(f.owner.ID) != state.OrgRoleOwner || role(f.actor.ID) != state.OrgRoleOwner {
		t.Fatalf("roles = %s, %s; want two owners", role(f.owner.ID), role(f.actor.ID))
	}
	if _, _, err := owners.AddOrgOwnerWithActivity(ctx, f.org.ID, f.actor.ID, activity("again")); !errors.Is(err, state.ErrOrgAlreadyOwner) {
		t.Fatalf("add an owner twice = %v, want ErrOrgAlreadyOwner", err)
	}

	// With two owners either may step down; then the other is the last.
	if err := store.UpdateOrgMemberRole(ctx, f.org.ID, f.owner.ID, state.OrgRoleAdmin); err != nil {
		t.Fatalf("demote one of two owners: %v", err)
	}
	if err := store.RemoveOrgMember(ctx, f.org.ID, f.actor.ID); !errors.Is(err, state.ErrOrgLastOwner) {
		t.Fatalf("remove the last owner = %v, want ErrOrgLastOwner", err)
	}
	if _, _, err := owners.AddOrgOwnerWithActivity(ctx, f.org.ID, f.owner.ID, activity("back")); err != nil {
		t.Fatal(err)
	}
	if mutations, ok := store.(state.OrgActivityAccessMutationStore); ok {
		removed, _, err := mutations.RemoveOrgMemberWithActivity(ctx, f.org.ID, f.owner.ID, activity("leave"))
		if err != nil || removed.RemovedAt == nil {
			t.Fatalf("an owner leaves while another remains = %+v, %v", removed, err)
		}
		if _, _, err := mutations.UpdateOrgMemberRoleWithActivity(ctx, f.org.ID, f.actor.ID, state.OrgRoleAdmin, activity("last")); !errors.Is(err, state.ErrOrgLastOwner) {
			t.Fatalf("demote the last owner with activity = %v, want ErrOrgLastOwner", err)
		}
	}

	// AddOrgMember still seeds only the first owner.
	third, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: "offboard-third@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, f.org.ID, third.Account.ID, state.OrgRoleOwner, nil); !errors.Is(err, state.ErrOrgLastOwner) {
		t.Fatalf("add a member as a second owner = %v, want ErrOrgLastOwner", err)
	}
}

func TestMemOrgEqualOwners(t *testing.T) {
	orgEqualOwners(t, state.NewMemStore())
}

// A Free organization's new owner must have Free-organization ownership
// room, as for a transfer.
func TestMemOrgOwnerAddFreeLimit(t *testing.T) {
	store := state.NewMemStore()
	ctx := t.Context()
	f := setupOffboarding(t, store)
	free, err := store.CreateOrg(ctx, state.Org{Slug: "owner-add-free", Name: "Free", Plan: api.PlanFree})
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []struct {
		id   string
		role state.OrgRole
	}{{f.owner.ID, state.OrgRoleOwner}, {f.actor.ID, state.OrgRoleDeveloper}} {
		if err := store.AddOrgMember(ctx, free.ID, member.id, member.role, nil); err != nil {
			t.Fatal(err)
		}
	}
	owned, err := store.CreateOrg(ctx, state.Org{Slug: "owner-add-owned", Name: "Owned", Plan: api.PlanFree})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, owned.ID, f.actor.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	actor := uuid.MustParse(f.owner.ID)
	_, _, err = store.AddOrgOwnerWithActivity(ctx, free.ID, f.actor.ID, state.OrgActivity{
		OrgID: uuid.MustParse(free.ID), Kind: "org.owner.added", ActorType: state.OrgActivityActorUser,
		ActorAccountID: &actor, ActorLabel: f.owner.Email, ResourceType: "member", ResourceLabel: "member",
		SourceType: "org.owner.added", SourceID: "free", Data: []byte(`{}`),
	})
	var limit *state.OrgFreeLimitError
	if !errors.As(err, &limit) {
		t.Fatalf("add an owner who owns a Free org = %v, want OrgFreeLimitError", err)
	}
}
