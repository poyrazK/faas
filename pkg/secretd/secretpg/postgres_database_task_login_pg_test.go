//go:build !no_pg

package secretpg_test

import (
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/secretd"
	"github.com/onebox-faas/faas/pkg/secretd/secretpg"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261204214006 — amendment 2: secretd reads a database task's lease
// and login from the task row, and records each open under the task.
func TestPostgresDatabaseTaskLoginStoreOnPostgres(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	st := state.NewPgStore(pool)
	store := secretpg.New(pool, st)
	ctx := t.Context()

	node, err := st.CreateComputeNode(ctx, state.ComputeNode{
		Name: "secretd-task-" + uuid.NewString()[:8], TargetURL: "unix:///run/faas/vmmd.sock",
		VPCPUs: 4, VCPUBudget: 160, MemMB: 8192, AdmissionCeilingMB: 8192, MaxConcurrency: 16, Active: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	account, err := st.CreateAccount(ctx, uuid.NewString()+"@secretd.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	database := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO managed_postgres_databases(id,account_id,name,region,postgres_major,service_class,availability,backend_id,backend_fingerprint,state,provider_resource_id,observed_generation)
VALUES($1,$2,$3,'eu',17,'development','single_zone','test',$4,'ready',$5,1)`, database, account.ID, "tasks-"+database[:8], strings.Repeat("a", 64), "prov-"+database); err != nil {
		t.Fatal(err)
	}
	script := []byte("select 1")
	task, err := st.CreatePostgresDatabaseTask(ctx, state.CreatePostgresDatabaseTaskParams{
		AccountID: account.ID, DatabaseID: database, Mode: api.PostgresTaskSQLRead,
		ScriptSHA256: sha256.Sum256(script), ScriptBytes: len(script), MaxRows: 500, TimeoutSeconds: 30,
		AttachTokenSHA256: sha256.Sum256([]byte("attach-token")),
		ID:                uuid.NewString(), CredentialCiphertext: []byte("sealed-login"),
	})
	if err != nil {
		t.Fatal(err)
	}

	// A queued task holds no lease.
	login, err := store.PostgresDatabaseTaskLogin(ctx, task.ID)
	if err != nil || login.Status != "queued" || login.LeaseToken != "" || login.LeaseOwner != "" || !login.LeaseExpiresAt.IsZero() {
		t.Fatalf("queued task = %+v, %v", login, err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := st.ClaimNextPostgresDatabaseTask(ctx, node.ID, now, time.Minute)
	if err != nil || claim.Task.ID != task.ID {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	login, err = store.PostgresDatabaseTaskLogin(ctx, task.ID)
	if err != nil || login.AccountID != account.ID || login.Status != "starting" || login.LeaseOwner != node.ID ||
		login.LeaseToken != claim.Task.LeaseToken || !login.LeaseExpiresAt.Equal(*claim.Task.LeaseExpiresAt) ||
		login.CancelRequested || login.LoginDisabled || string(login.Ciphertext) != "sealed-login" {
		t.Fatalf("claimed task = %+v, %v", login, err)
	}

	for _, id := range []string{uuid.NewString(), "not-a-uuid"} {
		if _, err := store.PostgresDatabaseTaskLogin(ctx, id); !errors.Is(err, secretd.ErrUnknownPostgresDatabaseTask) {
			t.Fatalf("task %q = %v, want ErrUnknownPostgresDatabaseTask", id, err)
		}
	}

	// Each open is one audit row under the task, and none under an app.
	if err := store.RecordPostgresDatabaseTaskLoginOpen(ctx, node.ID, task.ID); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM secret_open_audit WHERE postgres_database_task_id = $1 AND node_id = $2 AND app_id IS NULL AND job_id IS NULL AND via = 'grant' AND entries = 1`, task.ID, node.ID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("audit rows = %d, %v", rows, err)
	}
	if err := store.RecordPostgresDatabaseTaskLoginOpen(ctx, "not-a-uuid", task.ID); err == nil {
		t.Fatal("recorded an open for a malformed node id")
	}
	// An audit row names exactly one subject.
	if _, err := pool.Exec(ctx, `INSERT INTO secret_open_audit(node_id, app_id, postgres_database_task_id, via, entries) VALUES($1, $2, $2, 'grant', 1)`, node.ID, task.ID); err == nil {
		t.Fatal("audit row with two subjects was accepted")
	}

	// A running task is past its open; a cancel request shows.
	if _, err := st.MarkPostgresDatabaseTaskRunning(ctx, task.ID, claim.Task.LeaseToken, now); err != nil {
		t.Fatal(err)
	}
	if login, err := store.PostgresDatabaseTaskLogin(ctx, task.ID); err != nil || login.Status != "running" || login.CancelRequested {
		t.Fatalf("running task = %+v, %v", login, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE postgres_database_tasks SET cancel_requested_at = clock_timestamp() WHERE id = $1`, task.ID); err != nil {
		t.Fatal(err)
	}
	if login, err := store.PostgresDatabaseTaskLogin(ctx, task.ID); err != nil || !login.CancelRequested {
		t.Fatalf("cancelled task = %+v, %v", login, err)
	}
}
