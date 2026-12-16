package state_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261204214006 §7: one database task per database at a time, the
// script kept only as its SHA-256 and size.

func TestPostgresDatabaseTasksMem(t *testing.T) {
	store := state.NewMemStore()
	postgresDatabaseTasksSuite(t, store, func(string) string { return uuid.NewString() })
	postgresDatabaseTaskLoginsSuite(t, store, func(string) string { return uuid.NewString() }, func(id string, status state.PostgresDatabaseTaskStatus) {
		if err := store.EndPostgresDatabaseTaskForTest(id, status); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPostgresDatabaseTasksPG(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	insertDatabase := func(accountID, databaseState string) string {
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_databases(id,account_id,name,region,postgres_major,service_class,availability,backend_id,backend_fingerprint,state,provider_resource_id,observed_generation)
VALUES($1,$2,$3,'eu',17,'development','single_zone','test',$4,$5,$6,1)`, id, accountID, "tasks-"+id[:8], strings.Repeat("a", 64), databaseState, "prov-"+id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	postgresDatabaseTasksSuite(t, s, func(accountID string) string { return insertDatabase(accountID, "ready") })
	postgresDatabaseTaskLoginsSuite(t, s, func(accountID string) string { return insertDatabase(accountID, "ready") }, func(id string, status state.PostgresDatabaseTaskStatus) {
		// As schedd will end a task; its lifecycle queries come with the VM.
		if _, err := pool.Exec(ctx, `UPDATE postgres_database_tasks SET status = $2, finished_at = clock_timestamp() WHERE id = $1`, id, string(status)); err != nil {
			t.Fatal(err)
		}
	})

	// The PG store repeats apid's ready and bound checks under the database
	// row lock, so a binding reserved after apid looked still refuses the task.
	account, err := s.CreateAccount(ctx, "db-tasks-guards-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	script := []byte("select 1")
	params := func(databaseID string) state.CreatePostgresDatabaseTaskParams {
		return state.CreatePostgresDatabaseTaskParams{
			AccountID: account.ID, DatabaseID: databaseID, Mode: api.PostgresTaskSQLRead,
			ScriptSHA256: sha256.Sum256(script), ScriptBytes: len(script), MaxRows: 500, TimeoutSeconds: 30,
			AttachTokenSHA256: sha256.Sum256([]byte("attach-token")),
			ID:                uuid.NewString(), CredentialCiphertext: []byte("sealed-login"),
		}
	}
	var notReady state.PostgresDatabaseTaskNotReadyError
	if _, err := s.CreatePostgresDatabaseTask(ctx, params(insertDatabase(account.ID, "provisioning"))); !errors.As(err, &notReady) || notReady.State != "provisioning" {
		t.Fatalf("provisioning database: err = %v, want PostgresDatabaseTaskNotReadyError", err)
	}
	if _, err := s.CreatePostgresDatabaseTask(ctx, params(uuid.NewString())); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unknown database: err = %v, want ErrNotFound", err)
	}
	stranger, err := s.CreateAccount(ctx, "db-tasks-stranger-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePostgresDatabaseTask(ctx, params(insertDatabase(stranger.ID, "ready"))); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another account's database: err = %v, want ErrNotFound", err)
	}
	app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "tasks-" + uuid.NewString()[:8], Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	for bindingState, refused := range map[string]bool{"provisioning": true, "ready": true, "retiring": true, "deleting": true, "failed": false} {
		database := insertDatabase(account.ID, "ready")
		// Inserted in its state, as app_purge_retained_pg_test does: no CHECK
		// constrains retiring or deleting, and ready needs an identity and a
		// credential reference. Each binding gets its own env key: one app's
		// live bindings are unique per scope and key.
		if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_bindings(id,account_id,database_id,app_id,scope,environment_key,access,state,provider_identity_id,credential_ref)
VALUES($1,$2,$3,$4,'default',$6,'read_write',$5,'identity','credential')`,
			uuid.NewString(), account.ID, database, app.ID, bindingState, strings.ToUpper(bindingState)+"_DATABASE_URL"); err != nil {
			t.Fatalf("binding state %s: %v", bindingState, err)
		}
		_, err := s.CreatePostgresDatabaseTask(ctx, params(database))
		if refused != errors.Is(err, state.ErrPostgresDatabaseTaskBound) || (!refused && err != nil) {
			t.Fatalf("binding %s: err = %v, refused = %v", bindingState, err, refused)
		}
	}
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
			ID:                uuid.NewString(), CredentialCiphertext: []byte("sealed-login"),
		}
	}

	task, err := store.CreatePostgresDatabaseTask(ctx, params(database))
	if err != nil {
		t.Fatalf("CreatePostgresDatabaseTask: %v", err)
	}
	if task.Status != state.PostgresDatabaseTaskQueued || task.ScriptSHA256 != sha256.Sum256(script) || task.ScriptBytes != len(script) ||
		task.Mode != api.PostgresTaskSQLWrite || task.StartedAt != nil || task.FinishedAt != nil ||
		task.LoginIssuedAt == nil || task.LoginDisabledAt != nil {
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
		"no task id":        func(p *state.CreatePostgresDatabaseTaskParams) { p.ID = "" },
		"no sealed login":   func(p *state.CreatePostgresDatabaseTaskParams) { p.CredentialCiphertext = nil },
		"sealed login too large": func(p *state.CreatePostgresDatabaseTaskParams) {
			p.CredentialCiphertext = make([]byte, state.PostgresDatabaseTaskCredentialMaxBytes+1)
		},
		"task id in use": func(p *state.CreatePostgresDatabaseTaskParams) { p.ID = task.ID },
	} {
		p := params(newDatabase(account.ID))
		mutate(&p)
		if _, err := store.CreatePostgresDatabaseTask(ctx, p); !errors.Is(err, state.ErrPostgresDatabaseTaskInvalid) {
			t.Fatalf("%s: err = %v, want ErrPostgresDatabaseTaskInvalid", name, err)
		}
	}
}

type postgresDatabaseTaskLoginTestStore interface {
	postgresDatabaseTaskTestStore
	state.PostgresDatabaseTaskLoginStore
}

// ADR-20261204214006 §4: the login lock is per database, a task in
// progress holds the login, ended tasks are listed until their login is
// recorded off, and a later task of the same database and mode supersedes
// an earlier one's login.
func postgresDatabaseTaskLoginsSuite(t *testing.T, store postgresDatabaseTaskLoginTestStore, newDatabase func(accountID string) string, end func(string, state.PostgresDatabaseTaskStatus)) {
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, "db-task-logins-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	database, other := newDatabase(account.ID), newDatabase(account.ID)

	release, err := store.AcquirePostgresDatabaseTaskLoginLock(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	if _, err := store.AcquirePostgresDatabaseTaskLoginLock(waitCtx, database); err == nil {
		t.Fatal("a second holder took a held login lock")
	}
	cancel()
	releaseOther, err := store.AcquirePostgresDatabaseTaskLoginLock(ctx, other)
	if err != nil {
		t.Fatalf("another database's lock must not wait: %v", err)
	}
	releaseOther(ctx)
	release(ctx)
	if release, err = store.AcquirePostgresDatabaseTaskLoginLock(ctx, database); err != nil {
		t.Fatalf("released lock: %v", err)
	}
	release(ctx)
	if _, err := store.AcquirePostgresDatabaseTaskLoginLock(ctx, "not-a-uuid"); !errors.Is(err, state.ErrPostgresDatabaseTaskInvalid) {
		t.Fatalf("malformed database id: %v", err)
	}

	script := []byte("select 1")
	create := func(mode api.PostgresTaskSQLMode) state.PostgresDatabaseTask {
		t.Helper()
		task, err := store.CreatePostgresDatabaseTask(ctx, state.CreatePostgresDatabaseTaskParams{
			ID: uuid.NewString(), AccountID: account.ID, DatabaseID: database, Mode: mode,
			ScriptSHA256: sha256.Sum256(script), ScriptBytes: len(script), MaxRows: 500, TimeoutSeconds: 30,
			AttachTokenSHA256: sha256.Sum256([]byte("attach-token")), CredentialCiphertext: []byte("sealed-login"),
		})
		if err != nil {
			t.Fatalf("create %s: %v", mode, err)
		}
		return task
	}
	busy := func() bool {
		t.Helper()
		busy, err := store.PostgresDatabaseTaskInProgress(ctx, database)
		if err != nil {
			t.Fatal(err)
		}
		return busy
	}
	listed := func(after state.PostgresDatabaseTaskLoginCursor, limit int) []string {
		t.Helper()
		refs, err := store.PostgresDatabaseTaskLoginsToTurnOff(ctx, after, limit)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, ref := range refs {
			if ref.DatabaseID == database {
				ids = append(ids, ref.ID)
			}
		}
		return ids
	}
	login := func(id string) state.PostgresDatabaseTaskLogin {
		t.Helper()
		login, err := store.PostgresDatabaseTaskLogin(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return login
	}
	mark := func(id string) bool {
		t.Helper()
		marked, err := store.MarkPostgresDatabaseTaskLoginOff(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return marked
	}

	if busy() {
		t.Fatal("a database with no task is busy")
	}
	first := create(api.PostgresTaskSQLWrite)
	if !busy() || len(listed(state.PostgresDatabaseTaskLoginCursor{}, 0)) != 0 || mark(first.ID) {
		t.Fatal("a queued task must hold the login and stay unlisted")
	}
	end(first.ID, state.PostgresDatabaseTaskFailed)
	if busy() {
		t.Fatal("an ended task still holds the login")
	}
	if got := listed(state.PostgresDatabaseTaskLoginCursor{}, 0); len(got) != 1 || got[0] != first.ID {
		t.Fatalf("listed = %v, want the ended task", got)
	}
	if got := login(first.ID); got.IssuedAt == nil || got.Superseded || !got.Ended() || got.Mode != api.PostgresTaskSQLWrite || got.AccountID != account.ID {
		t.Fatalf("login = %+v", got)
	}

	second := create(api.PostgresTaskSQLWrite)
	if !login(first.ID).Superseded || login(second.ID).Superseded {
		t.Fatal("a later task's login must supersede the earlier one, and only that way round")
	}
	if !mark(first.ID) || mark(first.ID) {
		t.Fatal("an ended task is marked off exactly once")
	}
	if got := login(first.ID); got.DisabledAt == nil {
		t.Fatalf("marked login = %+v", got)
	}
	if got := listed(state.PostgresDatabaseTaskLoginCursor{}, 0); len(got) != 0 {
		t.Fatalf("listed = %v, want none once marked", got)
	}

	// Another mode's login is another login: a read task supersedes no
	// write task.
	end(second.ID, state.PostgresDatabaseTaskSucceeded)
	var reads []string
	for range 3 {
		task := create(api.PostgresTaskSQLRead)
		end(task.ID, state.PostgresDatabaseTaskCancelled)
		reads = append(reads, task.ID)
	}
	if login(second.ID).Superseded {
		t.Fatal("a read task superseded a write task's login")
	}
	all := listed(state.PostgresDatabaseTaskLoginCursor{}, 0)
	if want := append([]string{second.ID}, reads...); strings.Join(all, ",") != strings.Join(want, ",") {
		t.Fatalf("listed = %v, want %v oldest first", all, want)
	}
	refs, err := store.PostgresDatabaseTaskLoginsToTurnOff(ctx, state.PostgresDatabaseTaskLoginCursor{}, 2)
	if err != nil || len(refs) != 2 {
		t.Fatalf("first page = %v, %v", refs, err)
	}
	if rest := listed(refs[1].Cursor(), 0); strings.Join(rest, ",") != strings.Join(all[2:], ",") {
		t.Fatalf("next page = %v, want %v", rest, all[2:])
	}
	if _, err := store.PostgresDatabaseTaskLogin(ctx, uuid.NewString()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unknown task: %v", err)
	}
}
