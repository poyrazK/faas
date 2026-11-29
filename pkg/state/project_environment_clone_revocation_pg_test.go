//go:build !no_pg

package state

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

// adr: 20261104120000 — the revocation cascade follows a copy's recorded
// source, not its name (amendment 2026-11-28): it reaches a copy after the
// source is renamed in the revoking update (an identity link), reaches a
// copy of a copy (a stage-to-stage clone), and leaves alone a stage consumer
// that merely reuses the source's external reference. A consumer revoked
// between capture and copy is not copied.
func TestPgCloneRevocationCascadeFollowsSources(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	ctx := context.Background()
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	s := NewPgStore(pool)
	suffix := uuid.NewString()[:8]
	account, err := s.CreateAccount(ctx, "clone-revocation-"+suffix+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := s.CreateProject(ctx, Project{AccountID: account.ID, Slug: "clone-revocation-" + suffix})
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(ctx, App{AccountID: account.ID, ProjectID: project.ID, Slug: "clone-revocation-" + suffix,
		Type: AppTypeApp, Status: AppActive, RAMMB: 128, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	stageA, err := s.CreateProjectEnvironment(ctx, ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	stageB, err := s.CreateProjectEnvironment(ctx, ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "preview"})
	if err != nil {
		t.Fatal(err)
	}
	newKey := func(consumerID, name string) ConsumerKey {
		t.Helper()
		_, prefix, hash, err := api.GenerateConsumerKey()
		if err != nil {
			t.Fatal(err)
		}
		k, err := s.CreateConsumerKeyForConsumer(ctx, account.ID, consumerID, name, prefix, hash, []string{"read"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	clone := func(fromEnvironment pgtype.UUID, to ProjectEnvironment, mutate func()) ProjectEnvironmentCloneResult {
		t.Helper()
		captured, err := captureCloneConsumersDB(ctx, pool, app.ID, fromEnvironment)
		if err != nil {
			t.Fatal(err)
		}
		if mutate != nil {
			mutate()
		}
		record := projectCloneWorkloadRecord{snapshot: projectCloneWorkloadSnapshot{Consumers: &captured}}
		record.AppID, record.WorkloadSlug = app.ID, "web"
		records := []projectCloneWorkloadRecord{record}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		var result ProjectEnvironmentCloneResult
		if err := copyCapturedConsumersTx(ctx, tx, ProjectEnvironmentClone{AccountID: account.ID, ProjectID: project.ID,
			capturedConsumers: capturedCloneConsumers(records)}, to, &result); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := verifyCloneConsumerRecordDB(ctx, pool, record, mustPgUUID(to.ID)); err != nil {
			t.Fatalf("publication into %s: %v", to.Slug, err)
		}
		return result
	}
	activeIn := func(env ProjectEnvironment, ref string) (consumer, key bool) {
		t.Helper()
		if err := pool.QueryRow(ctx, `select bool_or(c.revoked_at is null), coalesce(bool_or(k.revoked_at is null), false)
			from api_consumers c left join consumer_keys k on k.consumer_id = c.id
			where c.app_id = $1 and c.environment_id = $2 and c.external_ref = $3`, app.ID, env.ID, ref).Scan(&consumer, &key); err != nil {
			t.Fatal(err)
		}
		return consumer, key
	}

	source, err := s.CreateAPIConsumer(ctx, account.ID, app.ID, "oauth:iss|sub", "Linked")
	if err != nil {
		t.Fatal(err)
	}
	sourceKey := newKey(source.ID, "primary")
	// A consumer revoked after capture is never copied, and publication holds.
	late, err := s.CreateAPIConsumer(ctx, account.ID, app.ID, "cust-late", "Late")
	if err != nil {
		t.Fatal(err)
	}
	newKey(late.ID, "late")
	result := clone(pgtype.UUID{}, stageA, func() {
		if _, err := s.RevokeAPIConsumer(ctx, account.ID, late.ID); err != nil {
			t.Fatal(err)
		}
	})
	if result.ConsumersCopied != 1 || result.ConsumerKeysCopied != 1 {
		t.Fatalf("production -> staging = %+v; want the linked consumer only", result)
	}
	// Stage to stage: preview copies staging's copy.
	if result := clone(mustPgUUID(stageA.ID), stageB, nil); result.ConsumersCopied != 1 || result.ConsumerKeysCopied != 1 {
		t.Fatalf("staging -> preview = %+v", result)
	}
	// A preview consumer of its own under another production reference.
	lookalike, err := s.CreateAPIConsumer(ctx, account.ID, app.ID, "cust-2", "Production")
	if err != nil {
		t.Fatal(err)
	}
	own, err := s.CreateAPIConsumerInEnvironment(ctx, account.ID, app.ID, stageB.Slug, "cust-2", "Preview's own")
	if err != nil {
		t.Fatal(err)
	}
	newKey(own.ID, "own")

	// A key revocation reaches the copy and the copy's copy.
	if _, err := s.RevokeConsumerKey(ctx, account.ID, sourceKey.ID); err != nil {
		t.Fatal(err)
	}
	for _, env := range []ProjectEnvironment{stageA, stageB} {
		if consumer, key := activeIn(env, "oauth:iss|sub"); !consumer || key {
			t.Fatalf("%s after the key's revocation: consumer %v key %v; want the consumer active, its key revoked", env.Slug, consumer, key)
		}
	}
	// An identity link revokes and renames production's consumer in one
	// update; the copies still go.
	if _, err := pool.Exec(ctx, `update api_consumers set status = 'revoked', revoked_at = now(), external_ref = 'linked:' || id::text, updated_at = now()
		where id = $1`, source.ID); err != nil {
		t.Fatal(err)
	}
	for _, env := range []ProjectEnvironment{stageA, stageB} {
		if consumer, _ := activeIn(env, "oauth:iss|sub"); consumer {
			t.Fatalf("%s's copy outlived the renamed source", env.Slug)
		}
	}
	// Revoking production's cust-2 leaves preview's own cust-2 alone.
	if _, err := s.RevokeAPIConsumer(ctx, account.ID, lookalike.ID); err != nil {
		t.Fatal(err)
	}
	if consumer, key := activeIn(stageB, "cust-2"); !consumer || !key {
		t.Fatalf("preview's own consumer after production's revocation: consumer %v key %v; want both active", consumer, key)
	}
}
