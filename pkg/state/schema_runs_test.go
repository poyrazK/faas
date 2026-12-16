// adr: 20261201151132 — on-demand schema runs are app tasks of kind schema
// that serialize with release commands and count in the rollback guard.
package state_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSchemaRunsMem(t *testing.T) { schemaRunsSuite(t, state.NewMemStore()) }

func TestSchemaRunsPG(t *testing.T) {
	s, _, _ := pgStoreWithPool(t)
	schemaRunsSuite(t, s)
}

func schemaRunsSuite(t *testing.T, store releaseRunTestStore) {
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, "schema-runs-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "schema-runs-" + uuid.NewString()[:8], RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	deploy := func() state.Deployment {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + uuid.NewString()})
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []state.DeploymentStatus{state.DeployBuilding, state.DeployImaging, state.DeploySnapshotting} {
			if err := store.UpdateDeploymentStatus(ctx, d.ID, s, ""); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.SetDeploymentRootfs(ctx, d.ID, "/tmp/r.ext4", "apps/schema/"+d.ID+".ext4", 4096); err != nil {
			t.Fatal(err)
		}
		return d
	}
	target, current := deploy(), deploy()
	base := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	digest := sha256.Sum256([]byte("attach-token"))
	sql := api.AppTaskSQLCommandFor("DATABASE_MIGRATION_URL", []byte("CREATE TABLE t (id int);\n"))
	databaseTaskSQL := api.PostgresTaskSQLCommandFor("DATABASE_URL", api.PostgresTaskSQLWrite, []byte("SELECT 1;"), 500, 30)
	params := func(kind state.AppTaskKind, command []string, interactive *state.AppTaskInteractive, at time.Duration) state.CreateAppTaskParams {
		return state.CreateAppTaskParams{AccountID: account.ID, AppID: app.ID, DeploymentID: current.ID, Kind: kind,
			Command: command, Interactive: interactive, CreatedAt: base.Add(at)}
	}
	session := &state.AppTaskInteractive{TokenSHA256: digest[:]}

	for name, p := range map[string]state.CreateAppTaskParams{
		"schema kind with another command": params(state.AppTaskKindSchema, []string{"psql"}, session, 0),
		"SQL built-in as a manual task":    params(state.AppTaskKindManual, sql, session, 0),
		"schema run without a session":     params(state.AppTaskKindSchema, sql, nil, 0),
		"schema run with a tty":            params(state.AppTaskKindSchema, sql, &state.AppTaskInteractive{TTY: true, TokenSHA256: digest[:]}, 0),
		// ADR-20261204214006: the database task built-in is never an app task.
		"database task SQL as a manual task": params(state.AppTaskKindManual, databaseTaskSQL, session, 0),
		"database task SQL as a schema task": params(state.AppTaskKindSchema, databaseTaskSQL, session, 0),
		// Amendment 1: the migration tunnel is a schema built-in too.
		"tunnel as a manual task":      params(state.AppTaskKindManual, api.AppTaskPgTunnelCommandFor("DATABASE_MIGRATION_URL"), session, 0),
		"tunnel without a session":     params(state.AppTaskKindSchema, api.AppTaskPgTunnelCommandFor("DATABASE_MIGRATION_URL"), nil, 0),
		"tunnel with a tty":            params(state.AppTaskKindSchema, api.AppTaskPgTunnelCommandFor("DATABASE_MIGRATION_URL"), &state.AppTaskInteractive{TTY: true, TokenSHA256: digest[:]}, 0),
		"tunnel with a malformed argv": params(state.AppTaskKindSchema, []string{api.AppTaskPgTunnelCommand}, session, 0),
	} {
		if _, err := store.CreateAppTask(ctx, p); !errors.Is(err, state.ErrAppTaskInvalid) {
			t.Fatalf("%s: err = %v, want ErrAppTaskInvalid", name, err)
		}
	}

	schemaRun, err := store.CreateAppTask(ctx, params(state.AppTaskKindSchema, sql, session, 0))
	if err != nil {
		t.Fatalf("CreateAppTask(schema): %v", err)
	}
	release, err := store.CreateAppTask(ctx, params(state.AppTaskKindRelease, []string{"bin/migrate"}, nil, time.Second))
	if err != nil {
		t.Fatalf("CreateAppTask(release): %v", err)
	}
	claimed, err := store.ClaimNextAppTask(ctx, "schedd", base.Add(2*time.Second), time.Minute)
	if err != nil || claimed.ID != schemaRun.ID {
		t.Fatalf("first claim = %s (err=%v), want the older schema run %s", claimed.ID, err, schemaRun.ID)
	}
	if got, err := store.ClaimNextAppTask(ctx, "schedd", base.Add(2*time.Second), time.Minute); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second claim = %s (err=%v), want the release command to wait behind the schema run", got.ID, err)
	}
	running, err := store.MarkAppTaskRunning(ctx, schemaRun.ID, *claimed.LeaseToken, base.Add(3*time.Second))
	if err != nil || running.StartedAt == nil {
		t.Fatalf("MarkAppTaskRunning(schema) = %+v, %v", running, err)
	}
	exit := 0
	finished := running.StartedAt.Add(time.Second)
	if _, err := store.CompleteAppTask(ctx, state.CompleteAppTaskParams{
		ID: schemaRun.ID, LeaseToken: *claimed.LeaseToken, Status: state.AppTaskSucceeded, ExitCode: &exit, FinishedAt: finished,
	}); err != nil {
		t.Fatalf("CompleteAppTask(schema): %v", err)
	}
	if got, err := store.ClaimNextAppTask(ctx, "schedd", finished.Add(time.Second), time.Minute); err != nil || got.ID != release.ID {
		t.Fatalf("claim after the schema run = %s (err=%v), want the release command %s", got.ID, err, release.ID)
	}

	runs, err := store.ReleaseRunsCrossedBy(ctx, app.ID, target.ID)
	if err != nil || len(runs) != 1 || runs[0].DeploymentID != current.ID || !runs[0].StartedAt.Equal(*running.StartedAt) {
		t.Fatalf("runs crossed by a rollback to %s = %+v, %v; want the schema run", target.ID, runs, err)
	}
	tunnel, err := store.CreateAppTask(ctx, params(state.AppTaskKindSchema, api.AppTaskPgTunnelCommandFor("DATABASE_MIGRATION_URL"), session, 10*time.Second))
	if err != nil || tunnel.Kind != state.AppTaskKindSchema {
		t.Fatalf("CreateAppTask(tunnel) = %+v, %v", tunnel, err)
	}
}
