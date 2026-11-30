package state_test

// adr: 20261129140000

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemOrgResourceMoves(t *testing.T) {
	exerciseOrgResourceMoves(t, state.NewMemStore())
}

func TestPgOrgResourceMoves(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	exerciseOrgResourceMoves(t, store)

	// Only a recorded move may change a project's organization.
	ctx := t.Context()
	f := newOrgResourceMoveFixture(t, store, "fence")
	project, err := store.CreateProject(ctx, state.Project{AccountID: f.alice.ID, OrgID: f.alicePersonal, Slug: "fenced"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE projects SET org_id = $1 WHERE id = $2`, f.company.ID, project.ID); err == nil {
		t.Fatal("a direct project org change was accepted")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('gregale.org_resource_move', gen_random_uuid()::text, true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE projects SET org_id = $1 WHERE id = $2`, f.company.ID, project.ID); err == nil {
		t.Fatal("setting the move variable alone changed a project's org")
	}
}

type orgResourceMoveFixture struct {
	alice, bob    state.Account
	alicePersonal string
	company       state.Org
}

func newOrgResourceMoveFixture(t *testing.T, store state.Store, prefix string) orgResourceMoveFixture {
	t.Helper()
	ctx := t.Context()
	alice, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: prefix + "-alice@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	bob, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{Email: prefix + "-bob@example.com", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	company, err := store.CreateOrg(ctx, state.Org{Slug: prefix + "-company", Name: "Company", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	return orgResourceMoveFixture{alice: alice.Account, bob: bob.Account, alicePersonal: alice.PersonalOrg.ID, company: company}
}

func exerciseOrgResourceMoves(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	moves, ok := store.(state.OrgResourceMoveStore)
	if !ok {
		t.Fatal("store does not move org resources")
	}
	f := newOrgResourceMoveFixture(t, store, "moves")
	pro, _ := api.LimitsFor(api.PlanPro)
	project, err := store.CreateProject(ctx, state.Project{AccountID: f.alice.ID, OrgID: f.alicePersonal, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	api1, err := store.CreateApp(ctx, state.App{AccountID: f.alice.ID, OrgID: f.alicePersonal, ProjectID: project.ID, Slug: "shop-api", WorkloadName: "api", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertAppSecretInScope(ctx, api1.AccountID, api1.ID, "production", "TOKEN", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	move := func(kind state.OrgResourceMoveKind, subject, from, to string) (state.OrgResourceMove, error) {
		return moves.MoveOrgResources(ctx, state.OrgResourceMoveRequest{
			Kind: kind, SubjectID: subject, FromOrgID: from, ToOrgID: to, ActorAccountID: f.alice.ID, PersonalLimits: pro,
		})
	}
	appOrg := func(slug string) string {
		t.Helper()
		app, err := store.AppBySlugIncludingDeleted(ctx, slug)
		if err != nil {
			t.Fatal(err)
		}
		return app.OrgID
	}

	t.Run("project moves into a shared org with its apps", func(t *testing.T) {
		got, err := move(state.OrgResourceMoveProject, project.ID, f.alicePersonal, f.company.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.AppIDs) != 1 || got.AppIDs[0] != api1.ID {
			t.Fatalf("moved apps = %v", got.AppIDs)
		}
		p, err := store.ProjectByID(ctx, project.ID)
		if err != nil || p.OrgID != f.company.ID || p.AccountID != f.alice.ID {
			t.Fatalf("project after move = %+v, %v", p, err)
		}
		if org := appOrg("shop-api"); org != f.company.ID {
			t.Fatalf("app org = %s", org)
		}
		listed, err := moves.ListOrgResourceMoves(ctx, f.company.ID, 10)
		if err != nil || len(listed) != 1 || listed[0].FromOrgID != f.alicePersonal {
			t.Fatalf("moves = %+v, %v", listed, err)
		}
	})

	t.Run("a move into the same org is refused", func(t *testing.T) {
		if _, err := move(state.OrgResourceMoveProject, project.ID, f.company.ID, f.company.ID); !errors.Is(err, state.ErrOrgResourceMoveSameOrg) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("moving back is the undo", func(t *testing.T) {
		if _, err := move(state.OrgResourceMoveProject, project.ID, f.company.ID, f.alicePersonal); err != nil {
			t.Fatal(err)
		}
		if org := appOrg("shop-api"); org != f.alicePersonal {
			t.Fatalf("app org after moving back = %s", org)
		}
	})

	t.Run("a bound resource blocks the move", func(t *testing.T) {
		if _, err := store.CreateCron(ctx, api1.ID, "*/5 * * * *", "/tick", true); err != nil {
			t.Fatal(err)
		}
		_, err := move(state.OrgResourceMoveProject, project.ID, f.alicePersonal, f.company.ID)
		var blocked *state.OrgResourceMoveBlockedError
		if !errors.As(err, &blocked) || len(blocked.Blockers) != 1 || blocked.Blockers[0].Kind != "cron" {
			t.Fatalf("err = %v", err)
		}
		if org := appOrg("shop-api"); org != f.alicePersonal {
			t.Fatalf("a blocked move changed the app's org to %s", org)
		}
	})

	t.Run("a standalone app moves on its own", func(t *testing.T) {
		solo, err := store.CreateApp(ctx, state.App{AccountID: f.alice.ID, OrgID: f.alicePersonal, Slug: "solo-worker", RAMMB: 256})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := move(state.OrgResourceMoveApp, solo.ID, f.alicePersonal, f.company.ID); err != nil {
			t.Fatal(err)
		}
		if org := appOrg("solo-worker"); org != f.company.ID {
			t.Fatalf("solo app org = %s", org)
		}
	})

	t.Run("a personal target holds only its owner's namespace", func(t *testing.T) {
		bobs, err := store.CreateApp(ctx, state.App{AccountID: f.bob.ID, OrgID: f.company.ID, Slug: "bob-made-this", RAMMB: 256})
		if err != nil {
			t.Fatal(err)
		}
		_, err = move(state.OrgResourceMoveApp, bobs.ID, f.company.ID, f.alicePersonal)
		var blocked *state.OrgResourceMoveBlockedError
		if !errors.As(err, &blocked) || blocked.Blockers[0].Kind != "namespace" || blocked.Blockers[0].Name != f.bob.ID {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("the target plan must fit", func(t *testing.T) {
		free, err := store.CreateOrg(ctx, state.Org{Slug: "moves-free-company", Name: "Free", Plan: api.PlanFree})
		if err != nil {
			t.Fatal(err)
		}
		big, err := store.CreateApp(ctx, state.App{AccountID: f.alice.ID, OrgID: f.alicePersonal, Slug: "big-worker", RAMMB: 1024})
		if err != nil {
			t.Fatal(err)
		}
		_, err = move(state.OrgResourceMoveApp, big.ID, f.alicePersonal, free.ID)
		var ram *state.OrgResourceMoveRAMError
		if !errors.As(err, &ram) || ram.AppSlug != "big-worker" {
			t.Fatalf("err = %v", err)
		}
		if org := appOrg("big-worker"); org != f.alicePersonal {
			t.Fatalf("a refused move changed the app's org to %s", org)
		}
		if _, err := store.CreateApp(ctx, state.App{AccountID: f.bob.ID, OrgID: free.ID, Slug: "free-first", RAMMB: 128}); err != nil {
			t.Fatal(err)
		}
		small, err := store.CreateApp(ctx, state.App{AccountID: f.alice.ID, OrgID: f.alicePersonal, Slug: "small-worker", RAMMB: 128})
		if err != nil {
			t.Fatal(err)
		}
		_, err = move(state.OrgResourceMoveApp, small.ID, f.alicePersonal, free.ID)
		var quota *state.QuotaError
		if !errors.As(err, &quota) || quota.Limit != 1 || quota.Observed != 2 {
			t.Fatalf("err = %v", err)
		}
		if org := appOrg("small-worker"); org != f.alicePersonal {
			t.Fatalf("a refused move changed the app's org to %s", org)
		}
	})
}
