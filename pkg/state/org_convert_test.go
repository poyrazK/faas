package state_test

// adr: 20261204061753

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemOrgConvertToPersonal(t *testing.T) {
	exerciseOrgConvertToPersonal(t, func() state.Store { return state.NewMemStore() })
}

func TestPgOrgConvertToPersonal(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	exerciseOrgConvertToPersonal(t, func() state.Store { return state.NewPgStore(pool) })
}

func exerciseOrgConvertToPersonal(t *testing.T, newStore func() state.Store) {
	t.Helper()
	pro, _ := api.LimitsFor(api.PlanPro)

	// setup gives Alice a company she alone is in, holding a project with an
	// app, a standalone app, an organization key and a pending invitation.
	setup := func(t *testing.T, prefix string) (state.Store, orgResourceMoveFixture, state.APIKey) {
		t.Helper()
		ctx := t.Context()
		store := newStore()
		f := newOrgResourceMoveFixture(t, store, prefix)
		project, err := store.CreateProject(ctx, state.Project{AccountID: f.alice.ID, OrgID: f.company.ID, Slug: prefix + "-shop"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateApp(ctx, state.App{AccountID: f.alice.ID, OrgID: f.company.ID, ProjectID: project.ID, Slug: prefix + "-api", WorkloadName: "api", RAMMB: 256, Status: state.AppActive}); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateApp(ctx, state.App{AccountID: f.alice.ID, OrgID: f.company.ID, Slug: prefix + "-solo", RAMMB: 256, Status: state.AppActive}); err != nil {
			t.Fatal(err)
		}
		key, err := store.CreateOrgAPIKey(ctx, f.company.ID, f.alice.ID, []byte(prefix+"-key-hash-000000000000000000"), "ci", []string{"admin"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateOrgInvitation(ctx, state.OrgInvitation{
			OrgID: f.company.ID, Email: prefix + "-carol@example.com", Role: state.OrgRoleDeveloper,
			TokenHash: []byte(prefix + "-invite-hash-00000000000000"), InvitedByAccountID: &f.alice.ID,
			ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
		return store, f, key
	}
	convert := func(t *testing.T, store state.Store, f orgResourceMoveFixture, limits api.Limits, dry bool) (state.OrgConversion, error) {
		t.Helper()
		return store.(state.OrgConvertStore).ConvertOrgToPersonal(t.Context(), state.OrgConvertRequest{
			OrgID: f.company.ID, PersonalOrgID: f.alicePersonal, ActorAccountID: f.alice.ID, PersonalLimits: limits, DryRun: dry,
		})
	}
	orgOf := func(t *testing.T, store state.Store, slug string) string {
		t.Helper()
		app, err := store.AppBySlugIncludingDeleted(t.Context(), slug)
		if err != nil {
			t.Fatal(err)
		}
		return app.OrgID
	}
	keyStatus := func(t *testing.T, store state.Store, f orgResourceMoveFixture, id string) string {
		t.Helper()
		keys, err := store.ListOrgAPIKeys(t.Context(), f.company.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			if k.ID == id {
				return k.Status
			}
		}
		// The list shows live keys only: a key it leaves out is revoked.
		return string(state.APIKeyStatusRevoked)
	}

	t.Run("a dry run lists every move and changes nothing", func(t *testing.T) {
		store, f, key := setup(t, "cdry")
		got, err := convert(t, store, f, pro, true)
		if err != nil {
			t.Fatal(err)
		}
		if !got.DryRun || len(got.Moves) != 2 || got.Moves[0].Kind != state.OrgResourceMoveProject || got.Moves[1].Kind != state.OrgResourceMoveApp {
			t.Fatalf("dry run = %+v", got)
		}
		if got.Moves[0].ID != "" || len(got.RevokedKeys) != 1 {
			t.Fatalf("dry run moves %+v keys %+v", got.Moves, got.RevokedKeys)
		}
		if org := orgOf(t, store, "cdry-api"); org != f.company.ID {
			t.Fatalf("a dry run moved the app to %s", org)
		}
		if status := keyStatus(t, store, f, key.ID); status == string(state.APIKeyStatusRevoked) {
			t.Fatal("a dry run revoked the organization key")
		}
	})

	t.Run("converting moves everything home and revokes keys and invitations", func(t *testing.T) {
		store, f, key := setup(t, "cdo")
		got, err := convert(t, store, f, pro, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Moves) != 2 || got.Moves[0].ID == "" || len(got.RevokedKeys) != 1 || got.RevokedKeys[0].ID != key.ID {
			t.Fatalf("conversion = %+v", got)
		}
		for _, slug := range []string{"cdo-api", "cdo-solo"} {
			if org := orgOf(t, store, slug); org != f.alicePersonal {
				t.Fatalf("%s is in %s, want the personal organization", slug, org)
			}
		}
		if status := keyStatus(t, store, f, key.ID); status != string(state.APIKeyStatusRevoked) {
			t.Fatalf("organization key status = %q, want revoked", status)
		}
		invitations, err := store.ListOrgInvitationsForOrg(t.Context(), f.company.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, inv := range invitations {
			if inv.RevokedAt == nil {
				t.Fatalf("invitation %s still pending", inv.Email)
			}
		}
		// Converting again finds nothing to move.
		again, err := convert(t, store, f, pro, false)
		if err != nil || len(again.Moves) != 0 || len(again.RevokedKeys) != 0 {
			t.Fatalf("second conversion = %+v, %v", again, err)
		}
	})

	t.Run("another member refuses", func(t *testing.T) {
		store, f, _ := setup(t, "cmem")
		if err := store.AddOrgMember(t.Context(), f.company.ID, f.bob.ID, state.OrgRoleDeveloper, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := convert(t, store, f, pro, false); !errors.Is(err, state.ErrOrgConvertOtherMembers) {
			t.Fatalf("convert with another member = %v", err)
		}
	})

	t.Run("an app in another namespace refuses and names it", func(t *testing.T) {
		store, f, _ := setup(t, "cns")
		if _, err := store.CreateApp(t.Context(), state.App{AccountID: f.bob.ID, OrgID: f.company.ID, Slug: "cns-bobs", RAMMB: 256}); err != nil {
			t.Fatal(err)
		}
		_, err := convert(t, store, f, pro, false)
		var blocked *state.OrgResourceMoveBlockedError
		if !errors.As(err, &blocked) || len(blocked.Blockers) != 1 ||
			blocked.Blockers[0].Kind != state.OrgConvertBlockerNamespace || blocked.Blockers[0].Name != "app cns-bobs" {
			t.Fatalf("convert with another account's app = %v", err)
		}
		if org := orgOf(t, store, "cns-api"); org != f.company.ID {
			t.Fatalf("a refused conversion moved the app to %s", org)
		}
	})

	// Deleting an app with a live bucket is refused, so a bucket always moves
	// with its app; the leftover check must not refuse it.
	t.Run("a bucket moves with its app", func(t *testing.T) {
		store, f, _ := setup(t, "cbkt")
		app, err := store.AppBySlugIncludingDeleted(t.Context(), "cbkt-solo")
		if err != nil {
			t.Fatal(err)
		}
		buckets := store.(state.ObjectBucketStore)
		bucketID := uuid.NewString()
		if _, err := buckets.ReserveObjectBucket(t.Context(), state.ObjectBucket{
			ID: bucketID, AppID: app.ID, AccountID: f.alice.ID, Name: "cbkt-files", Scope: "default", Region: "us-east-1",
			BackendID: "test", BackendFingerprint: strings.Repeat("a", 64), PhysicalName: "gregale-" + strings.ReplaceAll(bucketID, "-", ""),
		}, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := convert(t, store, f, pro, false); err != nil {
			t.Fatalf("convert with a bound bucket = %v", err)
		}
		got, err := buckets.GetObjectBucket(t.Context(), f.alice.ID, app.ID, bucketID)
		if err != nil {
			t.Fatal(err)
		}
		if got.OrgID != f.alicePersonal {
			t.Fatalf("the bucket stayed in %s", got.OrgID)
		}
	})

	t.Run("the personal plan must fit everything at once", func(t *testing.T) {
		store, f, key := setup(t, "cfit")
		one := pro
		one.DeployedApps = 1
		_, err := convert(t, store, f, one, false)
		var moveErr *state.OrgConvertMoveError
		var quota *state.QuotaError
		if !errors.As(err, &moveErr) || !errors.As(err, &quota) {
			t.Fatalf("convert over the personal app limit = %v", err)
		}
		if org := orgOf(t, store, "cfit-api"); org != f.company.ID {
			t.Fatalf("a refused conversion left the first app in %s", org)
		}
		if status := keyStatus(t, store, f, key.ID); status == string(state.APIKeyStatusRevoked) {
			t.Fatal("a refused conversion revoked the organization key")
		}
	})
}
