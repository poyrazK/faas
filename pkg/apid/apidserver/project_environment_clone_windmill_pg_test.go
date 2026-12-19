//go:build !no_pg

// adr: 590
package apidserver_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

// A data clone of a source shaped like a real Compose project: no revision
// pins, a worker service, a release command that reads a migration binding,
// values in the legacy default scope and an app serving with two live
// deployments (one at 0% traffic) publishes a stage that binds the restored
// copy (ADR-590, ADR-20261024224230).
func TestPGDatabaseFullCloneOfComposeShapedProjectPublishes(t *testing.T) {
	d := newDatabaseCloneFixture(t)
	ctx := t.Context()
	store := *d.f.Store()
	pool := *d.f.Pool()
	apps := *d.f.Apps()
	web, worker := apps[0], apps[1]
	database := d.stageDatabase(web.ID, "production")
	if _, err := (*(*d.f.Srv()).ManagedPostgresBindings()).Create(ctx, managedpostgres.CreateBindingRequest{AccountID: d.acct.ID, DatabaseID: database,
		AppID: web.ID, Scope: "production", EnvironmentKey: "MIGRATION_DATABASE_URL", Access: managedpostgres.CredentialMigration}); err != nil {
		t.Fatal("migration binding: ", err)
	}
	second, err := store.CreateDeployment(ctx, state.Deployment{AppID: web.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:second",
		ReleaseCommand: []string{"/bin/sh", "-c", "psql \"$MIGRATION_DATABASE_URL\" -c 'select 1'"}, ReleaseCommandShell: false})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeploymentRootfs(ctx, second.ID, "/second.ext4", "layers/"+second.ID, 4096); err != nil {
		t.Fatal(err)
	}
	both := []string{worker.ID, web.ID}
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`update apps set manifest = manifest - 'revision_pin_ttl_seconds' where project_id = $1`, []any{d.project.ID}},
		{`update apps set manifest = manifest || '{"execution_mode":"worker","worker_replicas":{"min":1,"max":1}}'::jsonb where id = $1`, []any{worker.ID}},
		{`update apps set manifest = manifest || '{"project_release_command":["/bin/sh","-c","psql \"$MIGRATION_DATABASE_URL\" -c ''select 1''"]}'::jsonb where id = $1`, []any{web.ID}},
		{`update deployments set release_command = array['/bin/sh','-c','true'] where app_id = any($1::uuid[]) and release_command = '{}'`, []any{both}},
		// The second web deployment serves beside the first at 0%.
		{`update deployments set status = 'live', traffic_percent = 0 where id = $1`, []any{second.ID}},
		{`update deployments set scope = 'default' where app_id = any($1::uuid[]) and scope = 'production'`, []any{both}},
		{`update app_envs set scope = 'default' where app_id = any($1::uuid[]) and scope = 'production'`, []any{both}},
		// A managed secret must name its binding's scope, so bindings move first.
		{`update managed_postgres_bindings set scope = 'default' where app_id = any($1::uuid[]) and scope = 'production'`, []any{both}},
		{`update app_secrets set scope = 'default' where app_id = any($1::uuid[]) and scope = 'production'`, []any{both}},
	} {
		if _, err := pool.Exec(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("%s: %v", stmt.sql, err)
		}
	}

	op := d.admitted("stage", "compose-shaped")
	current := d.step(op.OperationID)
	for range 8 {
		if current.Status == state.CloneOperationReady || current.Status == state.CloneOperationCompensated || current.ErrorCode != "" {
			break
		}
		current = d.step(op.OperationID)
		t.Logf("clone %s status=%s error=%s", op.OperationID, current.Status, current.ErrorCode)
	}
	if current.Status != state.CloneOperationReady || current.TargetReleaseSetID == "" {
		t.Fatalf("a Compose-shaped data clone must publish: %+v", current)
	}
	target := databaseResources(current)[0].TargetID
	for _, app := range apps {
		if got := d.stageDatabase(app.ID, "stage"); got != target {
			t.Fatalf("stage workload %s binds %s, want the restored copy %s", app.Slug, got, target)
		}
	}
	// The release command's migration login follows the copy too.
	var migrationDatabase, access string
	if err := pool.QueryRow(ctx, `SELECT b.database_id::text, b.access FROM app_secrets s
		JOIN managed_postgres_bindings b ON b.id = s.managed_postgres_binding_id
		WHERE s.app_id = $1 AND s.scope = 'stage' AND s.key = 'MIGRATION_DATABASE_URL' AND b.state <> 'deleted'`, web.ID).Scan(&migrationDatabase, &access); err != nil {
		t.Fatal("stage MIGRATION_DATABASE_URL: ", err)
	}
	if migrationDatabase != target || access != string(managedpostgres.CredentialMigration) {
		t.Fatalf("stage migration login binds %s with %s access, want the restored copy %s with migration access", migrationDatabase, access, target)
	}
}

// The checkpoint path hands each stage login the one endpoint the provider
// assigned, with no direct-endpoint guarantee, so it refuses a migration or
// session login before capturing anything (ADR-590 amendments 2026-12-15,
// 2026-12-17).
func TestPGCheckpointCloneRefusesMigrationLogins(t *testing.T) {
	for _, access := range []managedpostgres.CredentialAccess{"", managedpostgres.CredentialMigration, managedpostgres.CredentialSession} {
		d := newDatabaseCloneFixture(t)
		ctx := t.Context()
		web := (*d.f.Apps())[0]
		if access != "" {
			if _, err := (*(*d.f.Srv()).ManagedPostgresBindings()).Create(ctx, managedpostgres.CreateBindingRequest{AccountID: d.acct.ID, DatabaseID: d.stageDatabase(web.ID, "production"),
				AppID: web.ID, Scope: "production", EnvironmentKey: "DIRECT_DATABASE_URL", Access: access}); err != nil {
				t.Fatal(access, err)
			}
		}
		admitted := d.admitted("stage", "checkpoint")
		op, err := (*d.f.Store()).ProjectEnvironmentCloneOperationByID(ctx, d.acct.ID, d.project.ID, admitted.OperationID)
		if err != nil {
			t.Fatal(err)
		}
		err = (*d.f.Srv()).RefuseCheckpointDirectOnlyPostgresLoginsForTest(ctx, op)
		if access != "" && !errors.Is(err, apidserver.ErrCloneCheckpointUnavailable) {
			t.Fatalf("a %s login must keep the clone off the checkpoint path: %v", access, err)
		}
		if access == "" && err != nil {
			t.Fatalf("read-write logins must not be refused: %v", err)
		}
	}
}

// A session login is a read_write login that bypasses the pooler. The stage
// gets its own session login on its restored copy, as it does a migration
// login (ADR-590 amendment 2026-12-17).
func TestPGDatabaseFullCloneCopiesSessionLogins(t *testing.T) {
	d := newDatabaseCloneFixture(t)
	ctx := t.Context()
	pool := *d.f.Pool()
	web := (*d.f.Apps())[0]
	if _, err := (*(*d.f.Srv()).ManagedPostgresBindings()).Create(ctx, managedpostgres.CreateBindingRequest{AccountID: d.acct.ID, DatabaseID: d.stageDatabase(web.ID, "production"),
		AppID: web.ID, Scope: "production", EnvironmentKey: "SESSION_DATABASE_URL", Access: managedpostgres.CredentialSession}); err != nil {
		t.Fatal("session binding: ", err)
	}
	op := d.admitted("stage", "session-login")
	current := d.step(op.OperationID)
	for range 8 {
		if current.Status == state.CloneOperationReady || current.Status == state.CloneOperationCompensated || current.ErrorCode != "" {
			break
		}
		current = d.step(op.OperationID)
	}
	if current.Status != state.CloneOperationReady {
		t.Fatalf("a clone with a session login must publish: %+v", current)
	}
	target := databaseResources(current)[0].TargetID
	var database, access string
	if err := pool.QueryRow(ctx, `SELECT b.database_id::text, b.access FROM app_secrets s
		JOIN managed_postgres_bindings b ON b.id = s.managed_postgres_binding_id
		WHERE s.app_id = $1 AND s.scope = 'stage' AND s.key = 'SESSION_DATABASE_URL' AND b.state <> 'deleted'`, web.ID).Scan(&database, &access); err != nil {
		t.Fatal("stage SESSION_DATABASE_URL: ", err)
	}
	if database != target || access != string(managedpostgres.CredentialSession) {
		t.Fatalf("stage session login binds %s with %s access, want the restored copy %s with session access", database, access, target)
	}
}

// Data API and Auth logins copy as session logins do: the stage gets its own
// login of the same access on its restored copy (ADR-590 amendment
// 2026-12-18). The value transform keeps the stage's keys and URLs its own.
func TestPGDatabaseFullCloneCopiesDataAPIAndAuthLogins(t *testing.T) {
	d := newDatabaseCloneFixture(t)
	ctx := t.Context()
	pool := *d.f.Pool()
	web := (*d.f.Apps())[0]
	if _, err := pool.Exec(ctx, `UPDATE managed_postgres_bindings SET access = 'data_api' WHERE app_id = $1 AND environment_key = 'DATABASE_URL'`, web.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := (*(*d.f.Srv()).ManagedPostgresBindings()).Create(ctx, managedpostgres.CreateBindingRequest{AccountID: d.acct.ID, DatabaseID: d.stageDatabase(web.ID, "production"),
		AppID: web.ID, Scope: "production", EnvironmentKey: "AUTH_DATABASE_URL", Access: managedpostgres.CredentialAuth}); err != nil {
		t.Fatal("auth binding: ", err)
	}
	op := d.admitted("stage", "data-api-auth")
	current := d.step(op.OperationID)
	for range 8 {
		if current.Status == state.CloneOperationReady || current.Status == state.CloneOperationCompensated || current.ErrorCode != "" {
			break
		}
		current = d.step(op.OperationID)
	}
	if current.Status != state.CloneOperationReady {
		t.Fatalf("a clone with Data API and Auth logins must publish: %+v", current)
	}
	target := databaseResources(current)[0].TargetID
	for key, want := range map[string]managedpostgres.CredentialAccess{"DATABASE_URL": managedpostgres.CredentialDataAPI, "AUTH_DATABASE_URL": managedpostgres.CredentialAuth} {
		var database, access string
		if err := pool.QueryRow(ctx, `SELECT b.database_id::text, b.access FROM app_secrets s
			JOIN managed_postgres_bindings b ON b.id = s.managed_postgres_binding_id
			WHERE s.app_id = $1 AND s.scope = 'stage' AND s.key = $2 AND b.state <> 'deleted'`, web.ID, key).Scan(&database, &access); err != nil {
			t.Fatal("stage ", key, ": ", err)
		}
		if database != target || access != string(want) {
			t.Fatalf("stage %s binds %s with %s access, want the restored copy %s with %s access", key, database, access, target, want)
		}
	}
}
