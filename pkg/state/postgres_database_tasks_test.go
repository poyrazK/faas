package state_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261204214006 §7: one database task per database at a time, the
// script kept only as its SHA-256 and size.

func TestPostgresDatabaseTasksMem(t *testing.T) {
	store := state.NewMemStore()
	postgresDatabaseTasksSuite(t, store, func(string) string { return uuid.NewString() })
}

func TestPostgresDatabaseTasksPG(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	postgresDatabaseTasksSuite(t, s, func(accountID string) string {
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_databases(id,account_id,name,region,postgres_major,service_class,availability,backend_id,backend_fingerprint)
VALUES($1,$2,$3,'eu',17,'development','single_zone','test',$4)`, id, accountID, "tasks-"+id[:8], strings.Repeat("a", 64)); err != nil {
			t.Fatal(err)
		}
		return id
	})
}

type postgresDatabaseTaskTestStore interface {
	state.PostgresDatabaseTaskStore
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
}

func postgresDatabaseTasksSuite(t *testing.T, store postgresDatabaseTaskTestStore, newDatabase func(accountID string) string) {
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, "db-tasks-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	database, other := newDatabase(account.ID), newDatabase(account.ID)
	script := []byte("CREATE TABLE notes (id serial PRIMARY KEY, body text);")
	params := func(databaseID string) state.CreatePostgresDatabaseTaskParams {
		return state.CreatePostgresDatabaseTaskParams{
			AccountID: account.ID, DatabaseID: databaseID, Mode: api.PostgresTaskSQLWrite,
			ScriptSHA256: sha256.Sum256(script), ScriptBytes: len(script), MaxRows: 500, TimeoutSeconds: 600,
			AttachTokenSHA256: sha256.Sum256([]byte("attach-token")),
		}
	}

	task, err := store.CreatePostgresDatabaseTask(ctx, params(database))
	if err != nil {
		t.Fatalf("CreatePostgresDatabaseTask: %v", err)
	}
	if task.Status != state.PostgresDatabaseTaskQueued || task.ScriptSHA256 != sha256.Sum256(script) || task.ScriptBytes != len(script) ||
		task.Mode != api.PostgresTaskSQLWrite || task.StartedAt != nil || task.FinishedAt != nil {
		t.Fatalf("created task = %+v", task)
	}
	if got, ok := api.ParsePostgresTaskSQLCommand(task.Command()); !ok || got.EnvKey != api.PostgresDatabaseTaskEnvKey || got.SHA256 != task.ScriptSHA256 {
		t.Fatalf("task.Command() = %q does not parse to the task's script", task.Command())
	}
	read, err := store.PostgresDatabaseTaskByID(ctx, account.ID, database, task.ID)
	if err != nil || read.ID != task.ID || read.ScriptSHA256 != task.ScriptSHA256 || read.Status != state.PostgresDatabaseTaskQueued {
		t.Fatalf("PostgresDatabaseTaskByID = %+v, %v", read, err)
	}

	if _, err := store.CreatePostgresDatabaseTask(ctx, params(database)); !errors.Is(err, state.ErrPostgresDatabaseTaskActive) {
		t.Fatalf("second task of one database: err = %v, want ErrPostgresDatabaseTaskActive", err)
	}
	if _, err := store.CreatePostgresDatabaseTask(ctx, params(other)); err != nil {
		t.Fatalf("a task of another database must not wait: %v", err)
	}

	for name, lookup := range map[string][3]string{
		"another account":  {uuid.NewString(), database, task.ID},
		"another database": {account.ID, other, task.ID},
		"unknown task":     {account.ID, database, uuid.NewString()},
		"malformed id":     {account.ID, database, "not-a-uuid"},
	} {
		if _, err := store.PostgresDatabaseTaskByID(ctx, lookup[0], lookup[1], lookup[2]); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("%s: err = %v, want ErrNotFound", name, err)
		}
	}

	for name, mutate := range map[string]func(*state.CreatePostgresDatabaseTaskParams){
		"unknown mode":     func(p *state.CreatePostgresDatabaseTaskParams) { p.Mode = "admin" },
		"empty script":     func(p *state.CreatePostgresDatabaseTaskParams) { p.ScriptBytes = 0 },
		"script too large": func(p *state.CreatePostgresDatabaseTaskParams) { p.ScriptBytes = api.PostgresSchemaRunMaxBytes + 1 },
		"too many rows":    func(p *state.CreatePostgresDatabaseTaskParams) { p.MaxRows = api.PostgresDatabaseTaskMaxRows + 1 },
		"timeout too long": func(p *state.CreatePostgresDatabaseTaskParams) {
			p.TimeoutSeconds = api.PostgresSchemaRunMaxTimeoutSeconds + 1
		},
		"no attach token":   func(p *state.CreatePostgresDatabaseTaskParams) { p.AttachTokenSHA256 = [sha256.Size]byte{} },
		"malformed account": func(p *state.CreatePostgresDatabaseTaskParams) { p.AccountID = "nope" },
	} {
		p := params(newDatabase(account.ID))
		mutate(&p)
		if _, err := store.CreatePostgresDatabaseTask(ctx, p); !errors.Is(err, state.ErrPostgresDatabaseTaskInvalid) {
			t.Fatalf("%s: err = %v, want ErrPostgresDatabaseTaskInvalid", name, err)
		}
	}
}
