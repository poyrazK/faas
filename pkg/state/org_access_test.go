package state_test

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type offboardingFixture struct {
	store        state.Store
	org          state.Org
	owner, actor state.Account
	app          state.App
}

func setupOffboarding(t *testing.T, store state.Store) offboardingFixture {
	t.Helper()
	ownerResult, err := store.CreateAccountWithPersonalOrg(t.Context(), state.CreateAccountWithPersonalOrgParams{Email: "offboard-owner@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	actorResult, err := store.CreateAccountWithPersonalOrg(t.Context(), state.CreateAccountWithPersonalOrgParams{Email: "offboard-actor@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	owner, actor := ownerResult.Account, actorResult.Account
	org, err := store.CreateOrg(t.Context(), state.Org{Slug: "offboard-team", Name: "Offboard Team", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []struct {
		id   string
		role state.OrgRole
	}{{owner.ID, state.OrgRoleOwner}, {actor.ID, state.OrgRoleDeveloper}} {
		if err := store.AddOrgMember(t.Context(), org.ID, member.id, member.role, nil); err != nil {
			t.Fatal(err)
		}
	}
	app, err := store.CreateApp(t.Context(), state.App{AccountID: actor.ID, OrgID: org.ID, Slug: "offboard-api"})
	if err != nil {
		t.Fatal(err)
	}
	return offboardingFixture{store: store, org: org, owner: owner, actor: actor, app: app}
}

func offboardingKey(t *testing.T, store state.Store, orgID, accountID, label string) state.APIKey {
	t.Helper()
	hash := sha256.Sum256([]byte(label))
	key, err := store.CreateOrgAPIKey(t.Context(), orgID, accountID, hash[:], label, api.ScopesAdminOnly, nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func offboardingCredentials(t *testing.T, store state.Store) {
	t.Helper()
	f := setupOffboarding(t, store)
	key := offboardingKey(t, store, f.org.ID, f.actor.ID, "team")
	newHash := sha256.Sum256([]byte("team-rotated"))
	newKey, oldKey, err := store.RotateOrgAPIKey(t.Context(), f.org.ID, key.ID, newHash[:], "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	personalOrg, err := store.OrgByPersonalAccount(t.Context(), f.actor.ID)
	if err != nil {
		t.Fatal(err)
	}
	personal := offboardingKey(t, store, personalOrg.ID, f.actor.ID, "personal")
	teammate := offboardingKey(t, store, f.org.ID, f.owner.ID, "teammate")
	// An agent's sign-in key stays the person's (ADR-20261129100000).
	agentSignIn := offboardingKey(t, store, f.org.ID, f.actor.ID, api.MCPLoginKeyLabel)
	otherOrg, err := store.CreateOrg(t.Context(), state.Org{Slug: "other-company", Name: "Other Company", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(t.Context(), otherOrg.ID, f.actor.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	other := offboardingKey(t, store, otherOrg.ID, f.actor.ID, "other")
	personalApp, err := store.CreateApp(t.Context(), state.App{AccountID: f.actor.ID, OrgID: personalOrg.ID, Slug: "personal-api"})
	if err != nil {
		t.Fatal(err)
	}
	tokens := store.(state.DeployTokenStore)
	teamTokenHash := sha256.Sum256([]byte("team-token"))
	personalTokenHash := sha256.Sum256([]byte("personal-token"))
	for appID, hash := range map[string][32]byte{f.app.ID: teamTokenHash, personalApp.ID: personalTokenHash} {
		if _, err := tokens.CreateDeployToken(t.Context(), f.actor.ID, appID, hash[:], "CI", []string{api.ScopeDeployWrite}, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := store.OrgAccessSnapshot(t.Context(), f.org.ID, f.actor.ID)
	if err != nil {
		t.Fatal(err)
	}
	invitationHash := sha256.Sum256([]byte("outstanding-invitation"))
	if _, err := store.CreateOrgInvitation(t.Context(), state.OrgInvitation{OrgID: f.org.ID, Email: f.actor.Email, Role: state.OrgRoleDeveloper, TokenHash: invitationHash[:], ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := state.WithOrgAccessFence(t.Context(), state.OrgAccessFence{OrgID: f.org.ID, AccountID: f.actor.ID, Revision: snapshot.Revision})
	defer cancel(nil)
	if err := store.RemoveOrgMember(t.Context(), f.org.ID, f.actor.ID); err != nil {
		t.Fatal(err)
	}
	if invitation, err := store.OrgInvitationByTokenHash(t.Context(), invitationHash[:]); err != nil || invitation.RevokedAt == nil {
		t.Errorf("outstanding invitation survives removal: %+v %v", invitation, err)
	}
	if _, _, err := store.AuthenticateKey(t.Context(), agentSignIn.Hash); !errors.Is(err, state.ErrAPIKeyRevoked) {
		t.Errorf("removed member's agent sign-in key: %v", err)
	}
	// The organization's keys outlive the member who minted them.
	for _, retained := range []state.APIKey{personal, teammate, other, oldKey, newKey} {
		if _, _, err := store.AuthenticateKey(t.Context(), retained.Hash); err != nil {
			t.Errorf("unrelated credential revoked: %v", err)
		}
	}
	if _, _, err := tokens.AuthenticateDeployToken(t.Context(), teamTokenHash[:]); !errors.Is(err, state.ErrAPIKeyRevoked) {
		t.Errorf("removed member deploy token: %v", err)
	}
	if _, _, err := tokens.AuthenticateDeployToken(t.Context(), personalTokenHash[:]); err != nil {
		t.Errorf("personal deploy token revoked: %v", err)
	}
	if err := store.UpsertAppEnvInScope(ctx, f.actor.ID, f.app.ID, "default", "AFTER_REMOVAL", "forbidden"); !errors.Is(err, state.ErrOrgAccessRevoked) {
		t.Errorf("stale mutation: %v", err)
	}
	rows, err := store.ListAppEnvInScope(t.Context(), f.actor.ID, f.app.ID, "default")
	if err != nil || len(rows) != 0 {
		t.Fatalf("stale mutation persisted: %+v, %v", rows, err)
	}
	freshHash := sha256.Sum256([]byte("after-removal"))
	if _, err := store.CreateOrgAPIKey(t.Context(), f.org.ID, f.actor.ID, freshHash[:], "after removal", api.ScopesAdminOnly, nil); err == nil {
		t.Error("removed member minted an org key")
	}
	if app, err := store.AppByID(t.Context(), f.app.ID); err != nil || app.Status != f.app.Status {
		t.Errorf("removal changed application: %+v %v", app, err)
	}
}

func TestMemStoreOrgOffboardingCredentialsAndFence(t *testing.T) {
	offboardingCredentials(t, state.NewMemStore())
}

func offboardingOIDCCredential(t *testing.T, store state.Store) {
	t.Helper()
	f := setupOffboarding(t, store)
	hash := sha256.Sum256([]byte("oidc-bearer"))
	token := state.OIDCExchangedToken{AccountID: f.actor.ID, TokenHash: hash[:], ExpiresAt: time.Now().Add(time.Minute), IssuerURL: "https://token.actions.githubusercontent.com", Subject: "repo:acme/team:ref:refs/heads/main", Audience: []string{"gregale"}}
	if _, err := store.InsertOIDCExchangedToken(t.Context(), &token); err != nil {
		t.Fatal(err)
	}
	_, key, err := store.AuthenticateOIDCBearer(t.Context(), hash[:])
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.OrgAccessSnapshot(t.Context(), f.org.ID, f.actor.ID)
	if err != nil {
		t.Fatal(err)
	}
	fence := state.OrgAccessFence{OrgID: f.org.ID, AccountID: f.actor.ID, Revision: snapshot.Revision, CredentialID: key.ID}
	ctx, cancel := state.WithOrgAccessFence(t.Context(), fence)
	defer cancel(nil)
	if err := store.CheckOrgAccess(ctx); err != nil {
		t.Fatalf("active CI bearer rejected as an API key: %v", err)
	}
	if err := store.DeleteOIDCExchangedToken(t.Context(), key.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.CheckOrgAccess(ctx); !errors.Is(err, state.ErrOrgAccessRevoked) {
		t.Fatalf("removed CI bearer retained company authority: %v", err)
	}
}

func TestMemStoreOrgOffboardingOIDCCredential(t *testing.T) {
	offboardingOIDCCredential(t, state.NewMemStore())
}

// orgOwnedKeyRoles pins how an organization key's role follows its minter
// (ADR-20261129100000): a default key takes the minter's role, a chosen role
// only narrows, and removing the minter caps keys at admin.
func orgOwnedKeyRoles(t *testing.T, store state.Store) {
	t.Helper()
	f := setupOffboarding(t, store)
	role := func(key state.APIKey) (state.OrgRole, bool) {
		t.Helper()
		_, got, err := store.AuthenticateKey(t.Context(), key.Hash)
		if err != nil {
			t.Fatalf("authenticate %s: %v", key.Label, err)
		}
		return got.OrgRole, got.OrgRoleChosen
	}
	follows := offboardingKey(t, store, f.org.ID, f.actor.ID, "follows")
	if got, chosen := role(follows); got != state.OrgRoleDeveloper || chosen {
		t.Fatalf("new key role = %q chosen=%v, want developer, not chosen", got, chosen)
	}
	personalOrg, err := store.OrgByPersonalAccount(t.Context(), f.actor.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := role(offboardingKey(t, store, personalOrg.ID, f.actor.ID, "personal")); got != "" {
		t.Fatalf("personal key role = %q, want none", got)
	}
	if err := store.UpdateOrgMemberRole(t.Context(), f.org.ID, f.actor.ID, state.OrgRoleAdmin); err != nil {
		t.Fatal(err)
	}
	if got, _ := role(follows); got != state.OrgRoleAdmin {
		t.Fatalf("after promotion role = %q, want admin", got)
	}
	if err := store.TransferOrgOwnership(t.Context(), f.org.ID, f.owner.ID, f.actor.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := role(follows); got != state.OrgRoleOwner {
		t.Fatalf("after becoming owner role = %q, want owner", got)
	}
	if err := store.TransferOrgOwnership(t.Context(), f.org.ID, f.actor.ID, f.owner.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := role(follows); got != state.OrgRoleAdmin {
		t.Fatalf("after handing ownership back role = %q, want admin", got)
	}
	if err := store.RemoveOrgMember(t.Context(), f.org.ID, f.actor.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := role(follows); got != state.OrgRoleAdmin {
		t.Fatalf("after removal role = %q, want admin", got)
	}
	snapshot, err := store.OrgAccessSnapshot(state.WithOrgKeyPrincipal(t.Context(), mustKey(t, store, follows)), f.org.ID, f.actor.ID)
	if err != nil || snapshot.Role != state.OrgRoleAdmin || snapshot.Revision != 0 {
		t.Fatalf("snapshot through the key after removal = %+v %v, want admin on the key's own fence", snapshot, err)
	}
	if _, err := store.OrgAccessSnapshot(t.Context(), f.org.ID, f.actor.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("removed member's own snapshot = %v, want ErrNotFound", err)
	}
}

func mustKey(t *testing.T, store state.Store, key state.APIKey) state.APIKey {
	t.Helper()
	_, got, err := store.AuthenticateKey(t.Context(), key.Hash)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestMemStoreOrgOwnedKeyRoles(t *testing.T) {
	orgOwnedKeyRoles(t, state.NewMemStore())
}
