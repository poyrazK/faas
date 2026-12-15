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

// adr: 20261204214006 — schedd claims a database task under a lease, fences
// it before the script runs, and never replays a task that passed the fence.

func TestPostgresDatabaseTaskLifecycleMem(t *testing.T) {
	store := state.NewMemStore()
	postgresDatabaseTaskLifecycleSuite(t, store, postgresDatabaseTaskLifecycleHooks{
		newDatabase: func(string) string { return uuid.NewString() },
		seedWithoutLogin: func(accountID, databaseID string) string {
			id := uuid.NewString()
			store.SeedPostgresDatabaseTaskWithoutLoginForTest(state.PostgresDatabaseTask{
				ID: id, AccountID: accountID, DatabaseID: databaseID, Mode: api.PostgresTaskSQLRead,
				MaxRows: 500, TimeoutSeconds: 30, CreatedAt: time.Now().UTC(),
			})
			return id
		},
		requestCancel: func(id string) {
			if err := store.RequestPostgresDatabaseTaskCancellationForTest(id, time.Now()); err != nil {
				t.Fatal(err)
			}
		},
	})
}

func TestPostgresDatabaseTaskLifecyclePG(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	postgresDatabaseTaskLifecycleSuite(t, s, postgresDatabaseTaskLifecycleHooks{
		newDatabase: func(accountID string) string {
			id := uuid.NewString()
			if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_databases(id,account_id,name,region,postgres_major,service_class,availability,backend_id,backend_fingerprint,state,provider_resource_id,observed_generation)
VALUES($1,$2,$3,'eu',17,'development','single_zone','test',$4,'ready',$5,1)`, id, accountID, "lifecycle-"+id[:8], strings.Repeat("a", 64), "prov-"+id); err != nil {
				t.Fatal(err)
			}
			return id
		},
		// As the store did before apid issued logins (migration 4a).
		seedWithoutLogin: func(accountID, databaseID string) string {
			id := uuid.NewString()
			script := sha256.Sum256([]byte("select 1"))
			token := sha256.Sum256([]byte("attach-token"))
			if _, err := pool.Exec(ctx, `INSERT INTO postgres_database_tasks(id,account_id,database_id,mode,script_sha256,script_bytes,max_rows,timeout_seconds,attach_token_sha256)
VALUES($1,$2,$3,'read',$4,8,500,30,$5)`, id, accountID, databaseID, script[:], token[:]); err != nil {
				t.Fatal(err)
			}
			return id
		},
		// As the cancel route will.
		requestCancel: func(id string) {
			if _, err := pool.Exec(ctx, `UPDATE postgres_database_tasks SET cancel_requested_at = clock_timestamp() WHERE id = $1`, id); err != nil {
				t.Fatal(err)
			}
		},
	})
}

type postgresDatabaseTaskLifecycleStore interface {
	postgresDatabaseTaskTestStore
	state.PostgresDatabaseTaskLifecycleStore
}

type postgresDatabaseTaskLifecycleHooks struct {
	newDatabase      func(accountID string) string
	seedWithoutLogin func(accountID, databaseID string) string
	requestCancel    func(id string)
}

func postgresDatabaseTaskLifecycleSuite(t *testing.T, store postgresDatabaseTaskLifecycleStore, hooks postgresDatabaseTaskLifecycleHooks) {
	ctx := context.Background()
	const lease = time.Minute
	account, err := store.CreateAccount(ctx, "db-task-lifecycle-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	script := []byte("select 1")
	create := func(login string) state.PostgresDatabaseTask {
		t.Helper()
		task, err := store.CreatePostgresDatabaseTask(ctx, state.CreatePostgresDatabaseTaskParams{
			ID: uuid.NewString(), AccountID: account.ID, DatabaseID: hooks.newDatabase(account.ID), Mode: api.PostgresTaskSQLRead,
			ScriptSHA256: sha256.Sum256(script), ScriptBytes: len(script), MaxRows: 500, TimeoutSeconds: 30,
			AttachTokenSHA256: sha256.Sum256([]byte("attach-" + login)), CredentialCiphertext: []byte(login),
		})
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	row := func(task state.PostgresDatabaseTask) state.PostgresDatabaseTask {
		t.Helper()
		got, err := store.PostgresDatabaseTaskByID(ctx, task.AccountID, task.DatabaseID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// Times are the caller's: schedd's clock against the row's lease. The
	// claim time also bounds created_at, which the database stamps.
	now := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	claim := func(at time.Time) state.PostgresDatabaseTaskClaim {
		t.Helper()
		claim, err := store.ClaimNextPostgresDatabaseTask(ctx, "schedd-a", at, lease)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		return claim
	}
	noClaim := func(at time.Time) {
		t.Helper()
		if claim, err := store.ClaimNextPostgresDatabaseTask(ctx, "schedd-a", at, lease); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("claim = %+v, %v; want ErrNotFound", claim.Task, err)
		}
	}
	sweep := func(at time.Time, want state.PostgresDatabaseTaskSweepResult) {
		t.Helper()
		got, err := store.SweepExpiredPostgresDatabaseTasks(ctx, at)
		if err != nil || got != want {
			t.Fatalf("sweep at %s = %+v, %v; want %+v", at, got, err, want)
		}
	}

	noClaim(now)
	if _, err := store.ClaimNextPostgresDatabaseTask(ctx, " ", now, lease); !errors.Is(err, state.ErrPostgresDatabaseTaskInvalid) {
		t.Fatalf("claim without an owner: %v", err)
	}

	// Oldest first; the claim hands over the task's sealed login.
	first, second := create("login-first"), create("login-second")
	now = time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	noClaim(first.CreatedAt.Add(-time.Second))
	a := claim(now)
	if a.Task.ID != first.ID || a.Task.Status != state.PostgresDatabaseTaskStarting || a.Task.LeaseToken == "" ||
		a.Task.LeaseOwner != "schedd-a" || a.Task.LeaseExpiresAt == nil || !a.Task.LeaseExpiresAt.Equal(now.Add(lease)) ||
		string(a.SealedLogin) != "login-first" || a.Task.AttachTokenSHA256 != sha256.Sum256([]byte("attach-login-first")) {
		t.Fatalf("first claim = %+v, login %q", a.Task, a.SealedLogin)
	}
	token := a.Task.LeaseToken

	// Renewal needs this claim's token and a live lease.
	if err := store.RenewPostgresDatabaseTaskLease(ctx, first.ID, uuid.NewString(), now, lease); !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
		t.Fatalf("renew with another token: %v", err)
	}
	if err := store.RenewPostgresDatabaseTaskLease(ctx, first.ID, token, now.Add(lease+time.Second), lease); !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
		t.Fatalf("renew an expired lease: %v", err)
	}
	if err := store.RenewPostgresDatabaseTaskLease(ctx, first.ID, token, now.Add(30*time.Second), lease); err != nil {
		t.Fatalf("renew: %v", err)
	}
	if got := row(first); got.LeaseExpiresAt == nil || !got.LeaseExpiresAt.Equal(now.Add(30*time.Second+lease)) {
		t.Fatalf("renewed lease expires %v", got.LeaseExpiresAt)
	}

	// The running fence passes once.
	if _, err := store.MarkPostgresDatabaseTaskRunning(ctx, first.ID, uuid.NewString(), now); !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
		t.Fatalf("fence with another token: %v", err)
	}
	running, err := store.MarkPostgresDatabaseTaskRunning(ctx, first.ID, token, now.Add(time.Second))
	if err != nil || running.Status != state.PostgresDatabaseTaskRunning || running.StartedAt == nil {
		t.Fatalf("fence = %+v, %v", running, err)
	}
	if _, err := store.MarkPostgresDatabaseTaskRunning(ctx, first.ID, token, now.Add(2*time.Second)); !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
		t.Fatalf("second fence: %v", err)
	}

	// Completion is checked before it reaches the row, then needs the token.
	exit := func(code int) *int { return &code }
	complete := func(status state.PostgresDatabaseTaskStatus, exitCode *int, code, message string) state.CompletePostgresDatabaseTaskParams {
		return state.CompletePostgresDatabaseTaskParams{ID: first.ID, LeaseToken: token, Status: status, ExitCode: exitCode,
			FailureCode: code, FailureMessage: message, FinishedAt: now.Add(3 * time.Second)}
	}
	for name, params := range map[string]state.CompletePostgresDatabaseTaskParams{
		"active status":          complete(state.PostgresDatabaseTaskRunning, nil, "", ""),
		"exit code out of range": complete(state.PostgresDatabaseTaskFailed, exit(256), "", ""),
		"code without message":   complete(state.PostgresDatabaseTaskFailed, exit(1), "sql_error", ""),
		"failure on success":     complete(state.PostgresDatabaseTaskSucceeded, exit(0), "sql_error", "boom"),
		"code too long":          complete(state.PostgresDatabaseTaskFailed, exit(1), strings.Repeat("c", 65), "boom"),
	} {
		if _, err := store.CompletePostgresDatabaseTask(ctx, params); !errors.Is(err, state.ErrPostgresDatabaseTaskInvalid) {
			t.Fatalf("%s: err = %v, want ErrPostgresDatabaseTaskInvalid", name, err)
		}
	}
	wrongToken := complete(state.PostgresDatabaseTaskSucceeded, exit(0), "", "")
	wrongToken.LeaseToken = uuid.NewString()
	if _, err := store.CompletePostgresDatabaseTask(ctx, wrongToken); !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
		t.Fatalf("complete with another token: %v", err)
	}
	done, err := store.CompletePostgresDatabaseTask(ctx, complete(state.PostgresDatabaseTaskFailed, exit(3), "sql_error", "relation does not exist"))
	if err != nil || done.Status != state.PostgresDatabaseTaskFailed || done.ExitCode == nil || *done.ExitCode != 3 ||
		done.FailureCode != "sql_error" || done.LeaseToken != "" || done.LeaseExpiresAt != nil || done.FinishedAt == nil {
		t.Fatalf("complete = %+v, %v", done, err)
	}
	if _, err := store.CompletePostgresDatabaseTask(ctx, complete(state.PostgresDatabaseTaskSucceeded, exit(0), "", "")); !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
		t.Fatalf("second completion: %v", err)
	}

	// A start whose lease expired is queued again; the script never ran.
	b := claim(now)
	if b.Task.ID != second.ID {
		t.Fatalf("second claim = %s, want %s", b.Task.ID, second.ID)
	}
	sweep(now.Add(time.Second), state.PostgresDatabaseTaskSweepResult{})
	sweep(now.Add(lease), state.PostgresDatabaseTaskSweepResult{RequeuedStarts: 1})
	if got := row(second); got.Status != state.PostgresDatabaseTaskQueued || got.LeaseToken != "" || got.StartedAt != nil {
		t.Fatalf("requeued task = %+v", got)
	}
	later := now.Add(2 * lease)
	b2 := claim(later)
	if b2.Task.ID != second.ID || b2.Task.LeaseToken == b.Task.LeaseToken {
		t.Fatalf("reclaim = %+v, first token %s", b2.Task, b.Task.LeaseToken)
	}
	if _, err := store.MarkPostgresDatabaseTaskRunning(ctx, second.ID, b.Task.LeaseToken, later); !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
		t.Fatalf("fence with the requeued claim's token: %v", err)
	}
	if _, err := store.MarkPostgresDatabaseTaskRunning(ctx, second.ID, b2.Task.LeaseToken, later); err != nil {
		t.Fatal(err)
	}
	// A run whose lease expired fails; it is never replayed.
	sweep(later.Add(lease), state.PostgresDatabaseTaskSweepResult{FailedRuns: 1})
	if got := row(second); got.Status != state.PostgresDatabaseTaskFailed || got.FailureCode != "lease_expired" || got.LeaseToken != "" {
		t.Fatalf("expired run = %+v", got)
	}
	noClaim(later.Add(lease))

	// A cancellation ends the lease: the worker records it, or the sweep
	// does once the lease expires. A queued task is never claimed again.
	cancelledByWorker := create("login-cancel-worker")
	later = time.Now().UTC().Add(3 * lease)
	c := claim(later)
	hooks.requestCancel(cancelledByWorker.ID)
	if err := store.RenewPostgresDatabaseTaskLease(ctx, c.Task.ID, c.Task.LeaseToken, later, lease); !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
		t.Fatalf("renew a cancelled task: %v", err)
	}
	if _, err := store.MarkPostgresDatabaseTaskRunning(ctx, c.Task.ID, c.Task.LeaseToken, later); !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
		t.Fatalf("fence a cancelled task: %v", err)
	}
	if got, err := store.CompletePostgresDatabaseTask(ctx, state.CompletePostgresDatabaseTaskParams{
		ID: c.Task.ID, LeaseToken: c.Task.LeaseToken, Status: state.PostgresDatabaseTaskCancelled, FinishedAt: later,
	}); err != nil || got.Status != state.PostgresDatabaseTaskCancelled {
		t.Fatalf("worker cancel = %+v, %v", got, err)
	}

	cancelledLeased := create("login-cancel-sweep")
	later = time.Now().UTC().Add(4 * lease)
	claim(later)
	hooks.requestCancel(cancelledLeased.ID)
	cancelledQueued := create("login-cancel-queued")
	hooks.requestCancel(cancelledQueued.ID)
	later = time.Now().UTC().Add(4 * lease)
	noClaim(later)
	sweep(later, state.PostgresDatabaseTaskSweepResult{Cancelled: 1})
	if got := row(cancelledQueued); got.Status != state.PostgresDatabaseTaskCancelled || got.StartedAt != nil || got.FinishedAt == nil {
		t.Fatalf("cancelled queued task = %+v", got)
	}
	sweep(later.Add(lease), state.PostgresDatabaseTaskSweepResult{Cancelled: 1})
	if got := row(cancelledLeased); got.Status != state.PostgresDatabaseTaskCancelled || got.LeaseToken != "" {
		t.Fatalf("cancelled leased task = %+v", got)
	}

	// A task recorded before logins existed can never run; failing it frees
	// its database.
	database := hooks.newDatabase(account.ID)
	legacy := hooks.seedWithoutLogin(account.ID, database)
	noClaim(later.Add(lease))
	sweep(later.Add(lease), state.PostgresDatabaseTaskSweepResult{FailedWithoutLogin: 1})
	got, err := store.PostgresDatabaseTaskByID(ctx, account.ID, database, legacy)
	if err != nil || got.Status != state.PostgresDatabaseTaskFailed || got.FailureCode != "console_login_unavailable" {
		t.Fatalf("legacy task = %+v, %v", got, err)
	}
}
