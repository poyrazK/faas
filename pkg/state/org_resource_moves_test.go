package state_test

// adr: 20261129140000

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemOrgResourceMoves(t *testing.T) {
	exerciseOrgResourceMoves(t, state.NewMemStore(), func(string) {})
}

func TestPgOrgResourceMoves(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	exerciseOrgResourceMoves(t, store, func(orgID string) {
		if _, err := pool.Exec(t.Context(), `UPDATE orgs SET resource_ownership_enabled = true WHERE id = $1`, orgID); err != nil {
			t.Fatal(err)
		}
	})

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
	// Alice administers the company, so moves out of it are hers to make.
	if err := store.AddOrgMember(ctx, company.ID, alice.Account.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	return orgResourceMoveFixture{alice: alice.Account, bob: bob.Account, alicePersonal: alice.PersonalOrg.ID, company: company}
}

// adopt makes an organization created with ResourceOwnershipEnabled its apps'
// billing subject.
func exerciseOrgResourceMoves(t *testing.T, store state.Store, adopt func(orgID string)) {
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
	// A deleted app moves with its project but is not listed.
	gone, err := store.CreateApp(ctx, state.App{AccountID: f.alice.ID, OrgID: f.alicePersonal, ProjectID: project.ID, Slug: "shop-old", WorkloadName: "old", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteApp(ctx, gone.ID); err != nil {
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

	t.Run("only an admin of the target moves into it", func(t *testing.T) {
		bobPersonal, err := store.OrgByPersonalAccount(ctx, f.bob.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.AddOrgMember(ctx, f.company.ID, f.bob.ID, state.OrgRoleDeveloper, nil); err != nil {
			t.Fatal(err)
		}
		bobs, err := store.CreateProject(ctx, state.Project{AccountID: f.bob.ID, OrgID: bobPersonal.ID, Slug: "bob-side"})
		if err != nil {
			t.Fatal(err)
		}
		for _, dryRun := range []bool{true, false} {
			_, err = moves.MoveOrgResources(ctx, state.OrgResourceMoveRequest{
				Kind: state.OrgResourceMoveProject, SubjectID: bobs.ID, FromOrgID: bobPersonal.ID, ToOrgID: f.company.ID,
				ActorAccountID: f.bob.ID, PersonalLimits: pro, DryRun: dryRun,
			})
			if !errors.Is(err, state.ErrOrgResourceMoveNotAdmin) {
				t.Fatalf("dry run %v: a developer of the target moved into it: err = %v", dryRun, err)
			}
		}
	})

	t.Run("a dry run lists what moves and moves nothing", func(t *testing.T) {
		got, err := moves.MoveOrgResources(ctx, state.OrgResourceMoveRequest{
			Kind: state.OrgResourceMoveProject, SubjectID: project.ID, FromOrgID: f.alicePersonal, ToOrgID: f.company.ID,
			ActorAccountID: f.alice.ID, PersonalLimits: pro, DryRun: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !got.DryRun || got.ID != "" || !got.CreatedAt.IsZero() || len(got.AppSlugs) != 1 || got.AppSlugs[0] != "shop-api" {
			t.Fatalf("dry run = %+v", got)
		}
		if org := appOrg("shop-api"); org != f.alicePersonal {
			t.Fatalf("a dry run moved the app to %s", org)
		}
		listed, err := moves.ListOrgResourceMoves(ctx, f.company.ID, 10)
		if err != nil || len(listed) != 0 {
			t.Fatalf("a dry run recorded a move: %v %v", listed, err)
		}
	})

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
		if org := appOrg("shop-old"); org != f.company.ID {
			t.Fatalf("deleted app org = %s, want it to follow its project", org)
		}
		listed, err := moves.ListOrgResourceMoves(ctx, f.company.ID, 10)
		if err != nil || len(listed) != 1 || listed[0].FromOrgID != f.alicePersonal {
			t.Fatalf("moves = %+v, %v", listed, err)
		}
	})

	t.Run("only an admin of the source moves out of it", func(t *testing.T) {
		_, err := moves.MoveOrgResources(ctx, state.OrgResourceMoveRequest{
			Kind: state.OrgResourceMoveProject, SubjectID: project.ID, FromOrgID: f.company.ID, ToOrgID: f.alicePersonal,
			ActorAccountID: f.bob.ID, PersonalLimits: pro,
		})
		if !errors.Is(err, state.ErrOrgResourceMoveNotAdmin) {
			t.Fatalf("err = %v", err)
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

	t.Run("crons, domains and alert rules move with their app", func(t *testing.T) {
		if _, err := store.CreateCron(ctx, api1.ID, "*/5 * * * *", "/tick", true); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateCustomDomain(ctx, "shop.example.com", api1.ID, "token"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateAlertRule(ctx, memSampleRule(f.alice.ID, api1.ID)); err != nil {
			t.Fatal(err)
		}
		if _, err := move(state.OrgResourceMoveProject, project.ID, f.alicePersonal, f.company.ID); err != nil {
			t.Fatal(err)
		}
		if org := appOrg("shop-api"); org != f.company.ID {
			t.Fatalf("app org = %s", org)
		}
		if _, err := move(state.OrgResourceMoveProject, project.ID, f.company.ID, f.alicePersonal); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a bound resource blocks the move", func(t *testing.T) {
		if _, err := store.CreateProject(ctx, state.Project{AccountID: f.bob.ID, OrgID: f.company.ID, Slug: "shop"}); err != nil {
			t.Fatal(err)
		}
		_, err := move(state.OrgResourceMoveProject, project.ID, f.alicePersonal, f.company.ID)
		var blocked *state.OrgResourceMoveBlockedError
		if !errors.As(err, &blocked) || len(blocked.Blockers) != 1 || blocked.Blockers[0].Kind != "project_slug" {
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
		if err := store.AddOrgMember(ctx, free.ID, f.alice.ID, state.OrgRoleOwner, nil); err != nil {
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
		// An organization that pays for its apps counts their crons on its
		// own plan: Free runs a cron at most hourly (ADR-20261130160000).
		empty, err := store.CreateOrg(ctx, state.Org{Slug: "moves-free-empty", Name: "Free", Plan: api.PlanFree, ResourceOwnershipEnabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.AddOrgMember(ctx, empty.ID, f.alice.ID, state.OrgRoleOwner, nil); err != nil {
			t.Fatal(err)
		}
		adopt(empty.ID)
		if _, err := store.CreateCron(ctx, small.ID, "*/5 * * * *", "/often", true); err != nil {
			t.Fatal(err)
		}
		_, err = move(state.OrgResourceMoveApp, small.ID, f.alicePersonal, empty.ID)
		var crons *state.CronQuotaError
		var subject *state.OrgResourceMovePlanError
		if !errors.As(err, &crons) || crons.Scope != state.CronQuotaScopeFrequency || crons.Limit != 1 || crons.Observed != 12 || !errors.As(err, &subject) || subject.Plan != api.PlanFree {
			t.Fatalf("err = %v", err)
		}
		if org := appOrg("small-worker"); org != f.alicePersonal {
			t.Fatalf("a refused move changed the app's org to %s", org)
		}
		// One that does not still bills its apps' namespace: the crons keep
		// counting on alice's Pro plan, so the move goes through.
		legacy, err := store.CreateOrg(ctx, state.Org{Slug: "moves-free-legacy", Name: "Free", Plan: api.PlanFree})
		if err != nil {
			t.Fatal(err)
		}
		// (The MemStore adopts every organization it creates.)
		if !legacy.ResourceOwnershipEnabled {
			if _, err := move(state.OrgResourceMoveApp, small.ID, f.alicePersonal, legacy.ID); err != nil {
				t.Fatalf("move into a legacy-billed org = %v", err)
			}
		}
	})
}

// Every row bound to a moving app takes the target organization, and the
// bucket and queue binding fences refuse an org change outside a move.
func TestPgOrgResourceMovesBoundRows(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	ctx := t.Context()
	f := newOrgResourceMoveFixture(t, store, "boundmoves")
	pro, _ := api.LimitsFor(api.PlanPro)
	app, err := store.CreateApp(ctx, state.App{AccountID: f.alice.ID, OrgID: f.alicePersonal, Slug: "bound-worker", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateCron(ctx, app.ID, "*/5 * * * *", "/tick", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateCustomDomain(ctx, "bound.example.com", app.ID, "token"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAlertRule(ctx, memSampleRule(f.alice.ID, app.ID)); err != nil {
		t.Fatal(err)
	}
	bucketID := uuid.NewString()
	if _, err := store.ReserveObjectBucket(ctx, state.ObjectBucket{
		ID: bucketID, AccountID: f.alice.ID, AppID: app.ID, Name: "assets", Scope: "default", Region: "us-east-1",
		BackendID: "test", BackendFingerprint: strings.Repeat("a", 64), PhysicalName: "gregale-" + strings.ReplaceAll(bucketID, "-", ""),
	}, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateQueueBinding(ctx, state.QueueBinding{AccountID: f.alice.ID, AppID: app.ID, Name: "orders", QueueName: "orders",
		Mode: "push", WorkloadClass: state.WorkloadClassWorker, Enabled: true, MaxConcurrency: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE object_buckets SET org_id = $1 WHERE id = $2`, f.company.ID, bucketID); err == nil {
		t.Fatal("a direct bucket org change was accepted")
	}
	if _, err := store.MoveOrgResources(ctx, state.OrgResourceMoveRequest{
		Kind: state.OrgResourceMoveApp, SubjectID: app.ID, FromOrgID: f.alicePersonal, ToOrgID: f.company.ID,
		ActorAccountID: f.alice.ID, PersonalLimits: pro,
	}); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"crons", "custom_domains", "alert_rules", "object_buckets", "queue_bindings", "app_secrets", "app_envs"} {
		var stale int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE app_id = $1 AND org_id IS DISTINCT FROM $2`, app.ID, f.company.ID).Scan(&stale); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if stale != 0 {
			t.Fatalf("%s: %d rows kept the old organization", table, stale)
		}
	}
}

func TestPgOrgResourceMovesDatabases(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	ctx := t.Context()
	f := newOrgResourceMoveFixture(t, store, "dbmoves")
	pro, _ := api.LimitsFor(api.PlanPro)
	project, err := store.CreateProject(ctx, state.Project{AccountID: f.alice.ID, OrgID: f.alicePersonal, Slug: "data"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: f.alice.ID, OrgID: f.alicePersonal, ProjectID: project.ID, Slug: "data-api", WorkloadName: "api", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	database := func(name string) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_databases(id,account_id,name,region,postgres_major,service_class,availability,backend_id,backend_fingerprint)
VALUES($1,$2,$3,'eu',17,'development','single_zone','test',$4)`, id, f.alice.ID, name, strings.Repeat("a", 64)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	bind := func(databaseID, appID, key string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_bindings(id,account_id,database_id,app_id,scope,environment_key) VALUES($1,$2,$3,$4,'default',$5)`,
			uuid.NewString(), f.alice.ID, databaseID, appID, key); err != nil {
			t.Fatal(err)
		}
	}
	databaseOrg := func(id string) string {
		t.Helper()
		var org string
		if err := pool.QueryRow(ctx, `SELECT org_id::text FROM managed_postgres_databases WHERE id = $1`, id).Scan(&org); err != nil {
			t.Fatal(err)
		}
		return org
	}
	orders := database("orders")
	bind(orders, app.ID, "DATABASE_URL")
	req := state.OrgResourceMoveRequest{
		Kind: state.OrgResourceMoveProject, SubjectID: project.ID, FromOrgID: f.alicePersonal, ToOrgID: f.company.ID,
		ActorAccountID: f.alice.ID, PersonalLimits: pro,
	}

	// An organization that pays for its resources (a Free one always does)
	// counts the database on its own plan, as creation counts it. Between two
	// organizations that do not, no count changes and the fit is skipped.
	free, err := store.CreateOrg(ctx, state.Org{Slug: "dbmoves-free", Name: "Free", Plan: api.PlanFree})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, free.ID, f.alice.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("plan does not fit")
	var seenPlan api.Plan
	var seenHeld, seenMoving int
	fit := func(plan api.Plan, held int, moving []state.OrgResourceMoveDatabase) error {
		seenPlan, seenHeld, seenMoving = plan, held, len(moving)
		return refused
	}
	intoFree := req
	intoFree.ToOrgID, intoFree.DatabaseFit = free.ID, fit
	if _, err := store.MoveOrgResources(ctx, intoFree); !errors.Is(err, refused) || seenPlan != api.PlanFree || seenHeld != 1 || seenMoving != 1 {
		t.Fatalf("fit refusal = %v (plan %s, held %d, moving %d)", err, seenPlan, seenHeld, seenMoving)
	}
	seenMoving = 0
	req.DatabaseFit = fit
	if _, err := store.MoveOrgResources(ctx, req); err != nil || seenMoving != 0 {
		t.Fatalf("a move that changes no subject checked the fit: %v (moving %d)", err, seenMoving)
	}
	back0 := req
	back0.FromOrgID, back0.ToOrgID, back0.DatabaseFit = f.company.ID, f.alicePersonal, nil
	if _, err := store.MoveOrgResources(ctx, back0); err != nil {
		t.Fatal(err)
	}
	if org := databaseOrg(orders); org != f.alicePersonal {
		t.Fatalf("a refused move changed the database's org to %s", org)
	}

	req.DatabaseFit = nil
	move, err := store.MoveOrgResources(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(move.DatabaseIDs) != 1 || move.DatabaseIDs[0] != orders || databaseOrg(orders) != f.company.ID {
		t.Fatalf("database did not move: %+v, org %s", move.DatabaseIDs, databaseOrg(orders))
	}
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_databases SET org_id = $1 WHERE id = $2`, f.alicePersonal, orders); err == nil {
		t.Fatal("a direct database org change was accepted")
	}

	// Moving back takes the database home again; a database shared with an
	// app outside the project then blocks the next move.
	back := req
	back.FromOrgID, back.ToOrgID = f.company.ID, f.alicePersonal
	if _, err := store.MoveOrgResources(ctx, back); err != nil || databaseOrg(orders) != f.alicePersonal {
		t.Fatalf("move back = %v, org %s", err, databaseOrg(orders))
	}
	solo, err := store.CreateApp(ctx, state.App{AccountID: f.alice.ID, OrgID: f.alicePersonal, Slug: "data-solo", RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	bind(orders, solo.ID, "ORDERS_URL")
	_, err = store.MoveOrgResources(ctx, req)
	var blocked *state.OrgResourceMoveBlockedError
	if !errors.As(err, &blocked) || blocked.Blockers[0].Kind != "shared_database" || blocked.Blockers[0].Name != "orders" {
		t.Fatalf("err = %v", err)
	}

	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_bindings SET state = 'deleted', deleted_at = now() WHERE app_id = $1`, solo.ID); err != nil {
		t.Fatal(err)
	}

	// A source being deleted, kept only for its restore copy, moves with
	// the copy rather than blocking it.
	source := database("orders-old")
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_databases SET restore_source_database_id = $1::uuid, restore_source_resource_id = $3,
restore_point_in_time = now() WHERE id = $2`, source, orders, source); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_databases SET state = 'deleting' WHERE id = $1`, source); err != nil {
		t.Fatal(err)
	}
	move, err = store.MoveOrgResources(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if databaseOrg(source) != f.company.ID || databaseOrg(orders) != f.company.ID || !slices.Contains(move.DatabaseIDs, source) {
		t.Fatalf("held source org %s, copy org %s, moved %v", databaseOrg(source), databaseOrg(orders), move.DatabaseIDs)
	}

	// A finished export follows its database; one still running blocks.
	export := func(state string) string {
		t.Helper()
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO native_postgres_exports(id,database_id,owner_id,org_id,generation,state,expires_at,manifest,artifact_token)
VALUES($1,$2,$3,$4,1,$5,now()+interval '1 hour',
 CASE WHEN $5='ready' THEN '{}'::jsonb END, CASE WHEN $5='ready' THEN gen_random_uuid() END)`,
			id, orders, f.alice.ID, databaseOrg(orders), state); err != nil {
			t.Fatal(err)
		}
		return id
	}
	exportOrg := func(id string) string {
		t.Helper()
		var org string
		if err := pool.QueryRow(ctx, `SELECT org_id FROM native_postgres_exports WHERE id = $1`, id).Scan(&org); err != nil {
			t.Fatal(err)
		}
		return org
	}
	if _, err := store.MoveOrgResources(ctx, back); err != nil {
		t.Fatal(err)
	}
	ready := export("ready")
	running := export("queued")
	_, err = store.MoveOrgResources(ctx, req)
	if !errors.As(err, &blocked) || blocked.Blockers[0].Kind != "database_export" {
		t.Fatalf("move with a queued export = %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE native_postgres_exports SET state = 'failed' WHERE id = $1`, running); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveOrgResources(ctx, req); err != nil {
		t.Fatal(err)
	}
	if exportOrg(ready) != f.company.ID {
		t.Fatalf("ready export org = %s, want %s", exportOrg(ready), f.company.ID)
	}

	// A suspended organization keeps what it holds.
	if _, err := pool.Exec(ctx, `UPDATE orgs SET status = 'suspended' WHERE id = $1`, f.company.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveOrgResources(ctx, back); !errors.Is(err, state.ErrOrgResourceMoveSourceUnavailable) {
		t.Fatalf("move out of a suspended org = %v", err)
	}
}
