// adr: 20261204214006 — SQL on a database no app is bound to runs as a
// database task.
package state

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
	taskdb "github.com/onebox-faas/faas/pkg/state/postgresdatabasetaskdb"
)

// ErrPostgresDatabaseTaskActive refuses a database task while another task of
// the same database is queued, starting or running: one at a time per
// database (ADR-20261204214006 §7).
var ErrPostgresDatabaseTaskActive = errors.New("state: another task of this database is in progress")

// ErrPostgresDatabaseTaskBound refuses a database task on a database an app
// is bound to (ADR-20261204214006 §2). The PG store checks it under the
// database row lock, so it holds against a binding reserved concurrently.
var ErrPostgresDatabaseTaskBound = errors.New("state: an app is bound to this database")

// PostgresDatabaseTaskNotReadyError refuses a database task on a database that
// is not ready: one being provisioned, failed or deleted cannot run SQL.
type PostgresDatabaseTaskNotReadyError struct{ State string }

func (e PostgresDatabaseTaskNotReadyError) Error() string {
	return "state: database is " + e.State + ", not ready"
}

// ErrPostgresDatabaseTaskInvalid reports a database task whose fields break
// the table's checks; apid validates first, so this is a programming error.
var ErrPostgresDatabaseTaskInvalid = errors.New("state: invalid postgres database task")

// PostgresDatabaseTaskStatus is a database task's lifecycle state. apid
// creates a task as queued; schedd owns every later state.
type PostgresDatabaseTaskStatus string

const (
	PostgresDatabaseTaskQueued    PostgresDatabaseTaskStatus = "queued"
	PostgresDatabaseTaskStarting  PostgresDatabaseTaskStatus = "starting"
	PostgresDatabaseTaskRunning   PostgresDatabaseTaskStatus = "running"
	PostgresDatabaseTaskSucceeded PostgresDatabaseTaskStatus = "succeeded"
	PostgresDatabaseTaskFailed    PostgresDatabaseTaskStatus = "failed"
	PostgresDatabaseTaskTimedOut  PostgresDatabaseTaskStatus = "timed_out"
	PostgresDatabaseTaskCancelled PostgresDatabaseTaskStatus = "cancelled"
)

// Active reports whether the status holds the database's one task slot.
func (s PostgresDatabaseTaskStatus) Active() bool {
	return s == PostgresDatabaseTaskQueued || s == PostgresDatabaseTaskStarting || s == PostgresDatabaseTaskRunning
}

// PostgresDatabaseTask is one database task. The script is never stored:
// only its SHA-256 and size, which the task's argv carries to guest-init.
type PostgresDatabaseTask struct {
	ID             string
	AccountID      string
	DatabaseID     string
	Mode           api.PostgresTaskSQLMode
	ScriptSHA256   [sha256.Size]byte
	ScriptBytes    int
	MaxRows        int
	TimeoutSeconds int
	Status         PostgresDatabaseTaskStatus
	// AttachTokenSHA256 is the digest of the task's one-time attach token;
	// schedd hands it to vmmd so only that client reaches the task VM.
	AttachTokenSHA256 [sha256.Size]byte
	// LeaseToken, LeaseOwner and LeaseExpiresAt are schedd's lease while the
	// task is starting or running.
	LeaseToken        string
	LeaseOwner        string
	LeaseExpiresAt    *time.Time
	CancelRequestedAt *time.Time
	ExitCode          *int
	FailureCode       string
	FailureMessage    string
	StartedAt         *time.Time
	FinishedAt        *time.Time
	// LoginIssuedAt is when apid issued the task's console login; a task
	// recorded before logins were issued has none. LoginDisabledAt is when
	// apid's sweep turned the login off after the task ended. The sealed
	// login itself is never part of the task (ADR-20261204214006 §4).
	LoginIssuedAt   *time.Time
	LoginDisabledAt *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Command is the argv the task VM runs: the database task SQL built-in with
// the credential schedd delivers under api.PostgresDatabaseTaskEnvKey.
func (t PostgresDatabaseTask) Command() []string {
	return api.PostgresTaskSQLCommandForDigest(api.PostgresDatabaseTaskEnvKey, t.Mode, t.ScriptSHA256, t.ScriptBytes, t.MaxRows, t.TimeoutSeconds)
}

// CreatePostgresDatabaseTaskParams is an admitted database task request.
// apid issues the task's console login before it records the task, under
// the database's login lock, so the task's ID is chosen first and the login
// arrives sealed (ADR-20261204214006 §4).
type CreatePostgresDatabaseTaskParams struct {
	ID                string
	AccountID         string
	DatabaseID        string
	Mode              api.PostgresTaskSQLMode
	ScriptSHA256      [sha256.Size]byte
	ScriptBytes       int
	MaxRows           int
	TimeoutSeconds    int
	AttachTokenSHA256 [sha256.Size]byte
	// CredentialCiphertext is the task's console login, sealed to the
	// runtime domain.
	CredentialCiphertext []byte
}

// PostgresDatabaseTaskCredentialMaxBytes bounds a sealed console login, as
// the table's login CHECK does, with room for hybrid stanzas
// (ADR-20261203090749 §4).
const PostgresDatabaseTaskCredentialMaxBytes = 16<<10 + api.SealedHybridOverheadBytes

func (p CreatePostgresDatabaseTaskParams) validate() error {
	if _, err := uuid.Parse(p.ID); err != nil {
		return fmt.Errorf("%w: task id", ErrPostgresDatabaseTaskInvalid)
	}
	if n := len(p.CredentialCiphertext); n == 0 || n > PostgresDatabaseTaskCredentialMaxBytes {
		return fmt.Errorf("%w: sealed login", ErrPostgresDatabaseTaskInvalid)
	}
	if _, err := uuid.Parse(p.AccountID); err != nil {
		return fmt.Errorf("%w: account id", ErrPostgresDatabaseTaskInvalid)
	}
	if _, err := uuid.Parse(p.DatabaseID); err != nil {
		return fmt.Errorf("%w: database id", ErrPostgresDatabaseTaskInvalid)
	}
	command := api.PostgresTaskSQLCommandForDigest(api.PostgresDatabaseTaskEnvKey, p.Mode, p.ScriptSHA256, p.ScriptBytes, p.MaxRows, p.TimeoutSeconds)
	if _, ok := api.ParsePostgresTaskSQLCommand(command); !ok {
		return fmt.Errorf("%w: mode, script, rows or timeout out of range", ErrPostgresDatabaseTaskInvalid)
	}
	if p.AttachTokenSHA256 == ([sha256.Size]byte{}) {
		return fmt.Errorf("%w: attach token", ErrPostgresDatabaseTaskInvalid)
	}
	return nil
}

// PostgresDatabaseTaskStore records database tasks. apid creates them; the
// claim and lifecycle methods schedd needs come with the task VM.
type PostgresDatabaseTaskStore interface {
	CreatePostgresDatabaseTask(context.Context, CreatePostgresDatabaseTaskParams) (PostgresDatabaseTask, error)
	PostgresDatabaseTaskByID(ctx context.Context, accountID, databaseID, id string) (PostgresDatabaseTask, error)
}

const postgresDatabaseTaskOneActiveIndex = "postgres_database_tasks_one_active_idx"

// CreatePostgresDatabaseTask locks the account and then the account's
// database row, refuses a database that is not ready or that an app is bound
// to, and inserts the task, all in one transaction. The database row lock
// conflicts with the one a binding reservation takes, so the binding check
// cannot race a new binding; taking the account first keeps the lock order
// of the environment-clone path, so the two cannot deadlock.
func (s *PgStore) CreatePostgresDatabaseTask(ctx context.Context, p CreatePostgresDatabaseTaskParams) (PostgresDatabaseTask, error) {
	if err := p.validate(); err != nil {
		return PostgresDatabaseTask{}, err
	}
	taskID, _ := parsePgUUID(p.ID)
	accountID, _ := parsePgUUID(p.AccountID)
	databaseID, _ := parsePgUUID(p.DatabaseID)
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return PostgresDatabaseTask{}, fmt.Errorf("create postgres database task: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := taskdb.New()
	if _, err := q.LockPostgresDatabaseTaskAccount(ctx, tx, accountID); err != nil {
		return PostgresDatabaseTask{}, mapErr(err)
	}
	databaseState, err := q.LockPostgresDatabaseTaskDatabase(ctx, tx, taskdb.LockPostgresDatabaseTaskDatabaseParams{
		DatabaseID: databaseID, AccountID: accountID,
	})
	if err != nil {
		return PostgresDatabaseTask{}, mapErr(err)
	}
	if databaseState != "ready" {
		return PostgresDatabaseTask{}, PostgresDatabaseTaskNotReadyError{State: databaseState}
	}
	bindings, err := q.CountPostgresDatabaseTaskHoldingBindings(ctx, tx, databaseID)
	if err != nil {
		return PostgresDatabaseTask{}, fmt.Errorf("create postgres database task: bindings: %w", err)
	}
	if bindings > 0 {
		return PostgresDatabaseTask{}, ErrPostgresDatabaseTaskBound
	}
	row, err := q.InsertPostgresDatabaseTask(ctx, tx, taskdb.InsertPostgresDatabaseTaskParams{
		ID: taskID, AccountID: accountID, DatabaseID: databaseID, Mode: string(p.Mode),
		ScriptSha256: p.ScriptSHA256[:], ScriptBytes: int32(p.ScriptBytes), MaxRows: int32(p.MaxRows),
		TimeoutSeconds: int32(p.TimeoutSeconds), AttachTokenSha256: p.AttachTokenSHA256[:],
		CredentialCiphertext: p.CredentialCiphertext,
	})
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == postgresDatabaseTaskOneActiveIndex:
		return PostgresDatabaseTask{}, ErrPostgresDatabaseTaskActive
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return PostgresDatabaseTask{}, fmt.Errorf("%w: task id in use", ErrPostgresDatabaseTaskInvalid)
	case errors.As(err, &pgErr) && pgErr.Code == "23503":
		return PostgresDatabaseTask{}, ErrNotFound
	case err != nil:
		return PostgresDatabaseTask{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return PostgresDatabaseTask{}, fmt.Errorf("create postgres database task: commit: %w", err)
	}
	return pgPostgresDatabaseTask(row), nil
}

func (s *PgStore) PostgresDatabaseTaskByID(ctx context.Context, accountID, databaseID, id string) (PostgresDatabaseTask, error) {
	account, accountErr := parsePgUUID(accountID)
	database, databaseErr := parsePgUUID(databaseID)
	task, taskErr := parsePgUUID(id)
	if accountErr != nil || databaseErr != nil || taskErr != nil {
		return PostgresDatabaseTask{}, ErrNotFound
	}
	row, err := taskdb.New().GetPostgresDatabaseTask(ctx, s.pool, taskdb.GetPostgresDatabaseTaskParams{
		AccountID: account, DatabaseID: database, ID: task,
	})
	if err != nil {
		return PostgresDatabaseTask{}, mapErr(err)
	}
	return pgPostgresDatabaseTask(row), nil
}

func pgPostgresDatabaseTask(row taskdb.PostgresDatabaseTask) PostgresDatabaseTask {
	task := PostgresDatabaseTask{
		ID: uuidString(row.ID), AccountID: uuidString(row.AccountID), DatabaseID: uuidString(row.DatabaseID),
		Mode: api.PostgresTaskSQLMode(row.Mode), ScriptBytes: int(row.ScriptBytes), MaxRows: int(row.MaxRows),
		TimeoutSeconds: int(row.TimeoutSeconds), Status: PostgresDatabaseTaskStatus(row.Status),
		CancelRequestedAt: pgTimePtr(row.CancelRequestedAt), FailureCode: row.FailureCode.String,
		FailureMessage: row.FailureMessage.String, StartedAt: pgTimePtr(row.StartedAt),
		FinishedAt: pgTimePtr(row.FinishedAt), LoginIssuedAt: pgTimePtr(row.LoginIssuedAt), LoginDisabledAt: pgTimePtr(row.LoginDisabledAt),
		CreatedAt: timeFromPgtype(row.CreatedAt), UpdatedAt: timeFromPgtype(row.UpdatedAt),
	}
	copy(task.ScriptSHA256[:], row.ScriptSha256)
	copy(task.AttachTokenSHA256[:], row.AttachTokenSha256)
	if row.LeaseToken.Valid {
		task.LeaseToken = uuidString(row.LeaseToken)
	}
	task.LeaseOwner, task.LeaseExpiresAt = row.LeaseOwner.String, pgTimePtr(row.LeaseExpiresAt)
	if row.ExitCode.Valid {
		code := int(row.ExitCode.Int32)
		task.ExitCode = &code
	}
	return task
}

// CreatePostgresDatabaseTask in memory checks the account and the one
// active task only: managed Postgres databases and bindings live in another
// store here, so the database's existence, readiness and bindings are the
// caller's checks (apid makes them before calling). The PG store enforces
// all three under the database row lock.
func (m *MemStore) CreatePostgresDatabaseTask(_ context.Context, p CreatePostgresDatabaseTaskParams) (PostgresDatabaseTask, error) {
	if err := p.validate(); err != nil {
		return PostgresDatabaseTask{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[p.AccountID]; !ok {
		return PostgresDatabaseTask{}, ErrNotFound
	}
	for _, task := range m.postgresDatabaseTasks {
		if task.DatabaseID == p.DatabaseID && task.Status.Active() {
			return PostgresDatabaseTask{}, ErrPostgresDatabaseTaskActive
		}
	}
	if _, taken := m.postgresDatabaseTasks[p.ID]; taken {
		return PostgresDatabaseTask{}, fmt.Errorf("%w: task id in use", ErrPostgresDatabaseTaskInvalid)
	}
	now := m.postgresDatabaseTaskNow()
	task := PostgresDatabaseTask{
		ID: p.ID, AccountID: p.AccountID, DatabaseID: p.DatabaseID, Mode: p.Mode,
		ScriptSHA256: p.ScriptSHA256, ScriptBytes: p.ScriptBytes, MaxRows: p.MaxRows, TimeoutSeconds: p.TimeoutSeconds,
		AttachTokenSHA256: p.AttachTokenSHA256, Status: PostgresDatabaseTaskQueued, LoginIssuedAt: &now, CreatedAt: now, UpdatedAt: now,
	}
	if m.postgresDatabaseTasks == nil {
		m.postgresDatabaseTasks = make(map[string]PostgresDatabaseTask)
		m.postgresDatabaseTaskLogins = make(map[string][]byte)
	}
	m.postgresDatabaseTasks[task.ID] = task
	m.postgresDatabaseTaskLogins[task.ID] = append([]byte(nil), p.CredentialCiphertext...)
	return task, nil
}

func (m *MemStore) PostgresDatabaseTaskByID(_ context.Context, accountID, databaseID, id string) (PostgresDatabaseTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.postgresDatabaseTasks[id]
	if !ok || task.AccountID != accountID || task.DatabaseID != databaseID {
		return PostgresDatabaseTask{}, ErrNotFound
	}
	return task, nil
}

// postgresDatabaseTaskNow is the time now, after any time given to a task
// before. The caller holds m.mu.
func (m *MemStore) postgresDatabaseTaskNow() time.Time {
	now := time.Now().UTC()
	if !now.After(m.postgresDatabaseTaskClock) {
		now = m.postgresDatabaseTaskClock.Add(time.Microsecond)
	}
	m.postgresDatabaseTaskClock = now
	return now
}
