// adr: 20261204214006 — a database task runs as its database's console
// login; apid issues it per task and turns it off when the task ends.
package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	taskdb "github.com/onebox-faas/faas/pkg/state/postgresdatabasetaskdb"
)

// PostgresDatabaseTaskLoginStore is what apid needs to issue and turn off
// database task logins (ADR-20261204214006 §4). apid is the only writer of a
// task's login; schedd owns its status.
type PostgresDatabaseTaskLoginStore interface {
	// AcquirePostgresDatabaseTaskLoginLock waits for the database's login
	// lock and returns its release. Issuing a login and turning one off hold
	// it, so a sweep never turns off a login a new task was just given.
	AcquirePostgresDatabaseTaskLoginLock(ctx context.Context, databaseID string) (func(context.Context), error)
	// PostgresDatabaseTaskInProgress reports whether a task of the database
	// is queued, starting or running, and so holds the database's login.
	PostgresDatabaseTaskInProgress(ctx context.Context, databaseID string) (bool, error)
	// PostgresDatabaseTaskLoginsToTurnOff lists ended tasks whose login is
	// not yet off, oldest first, after the cursor.
	PostgresDatabaseTaskLoginsToTurnOff(ctx context.Context, after PostgresDatabaseTaskLoginCursor, limit int) ([]PostgresDatabaseTaskLoginRef, error)
	// PostgresDatabaseTaskLogin reads one task's login state.
	PostgresDatabaseTaskLogin(ctx context.Context, id string) (PostgresDatabaseTaskLogin, error)
	// MarkPostgresDatabaseTaskLoginOff records that an ended task's login is
	// off and drops the sealed login. It reports false when the task is not
	// ended or was already marked.
	MarkPostgresDatabaseTaskLoginOff(ctx context.Context, id string) (bool, error)
}

// PostgresDatabaseTaskLoginCursor pages PostgresDatabaseTaskLoginsToTurnOff.
// The zero cursor starts at the oldest task.
type PostgresDatabaseTaskLoginCursor struct {
	FinishedAt time.Time
	ID         string
}

// PostgresDatabaseTaskLoginRef is an ended task whose login is not yet off.
type PostgresDatabaseTaskLoginRef struct {
	ID         string
	AccountID  string
	DatabaseID string
	FinishedAt time.Time
}

// Cursor is the cursor of the page that continues after this task.
func (r PostgresDatabaseTaskLoginRef) Cursor() PostgresDatabaseTaskLoginCursor {
	return PostgresDatabaseTaskLoginCursor{FinishedAt: r.FinishedAt, ID: r.ID}
}

// PostgresDatabaseTaskLogin is one task's login state. Superseded means a
// later task of the same database and mode was issued the login since: its
// new password already replaced this task's, and turning the login off is
// that task's to do.
type PostgresDatabaseTaskLogin struct {
	ID         string
	AccountID  string
	DatabaseID string
	Mode       api.PostgresTaskSQLMode
	Status     PostgresDatabaseTaskStatus
	IssuedAt   *time.Time
	DisabledAt *time.Time
	Superseded bool
}

// Ended reports whether the task reached a terminal status.
func (l PostgresDatabaseTaskLogin) Ended() bool {
	return l.Status != "" && !l.Status.Active()
}

// PostgresDatabaseTaskLoginPageMax bounds one page of logins to turn off.
const PostgresDatabaseTaskLoginPageMax = 500

// AcquirePostgresDatabaseTaskLoginLock takes the database's login lock on a
// pinned direct-pool connection; see acquireSessionAdvisoryLock.
func (s *PgStore) AcquirePostgresDatabaseTaskLoginLock(ctx context.Context, databaseID string) (func(context.Context), error) {
	if _, err := uuid.Parse(databaseID); err != nil {
		return nil, fmt.Errorf("%w: database id", ErrPostgresDatabaseTaskInvalid)
	}
	return s.acquireSessionAdvisoryLock(ctx, sessionAdvisoryLock{
		what:      "database task login lock",
		tryLock:   `select pg_try_advisory_lock(hashtextextended('postgres-database-task-login:' || $1, 0))`,
		unlock:    `select pg_advisory_unlock(hashtextextended('postgres-database-task-login:' || $1, 0))`,
		keyArg:    databaseID,
		retryWait: 50 * time.Millisecond,
	})
}

func (s *PgStore) PostgresDatabaseTaskInProgress(ctx context.Context, databaseID string) (bool, error) {
	database, err := parsePgUUID(databaseID)
	if err != nil {
		return false, fmt.Errorf("%w: database id", ErrPostgresDatabaseTaskInvalid)
	}
	busy, err := taskdb.New().PostgresDatabaseTaskInProgress(ctx, s.pool, database)
	if err != nil {
		return false, fmt.Errorf("database task in progress: %w", err)
	}
	return busy, nil
}

func (s *PgStore) PostgresDatabaseTaskLoginsToTurnOff(ctx context.Context, after PostgresDatabaseTaskLoginCursor, limit int) ([]PostgresDatabaseTaskLoginRef, error) {
	afterID := pgtype.UUID{Valid: true}
	if after.ID != "" {
		var err error
		if afterID, err = parsePgUUID(after.ID); err != nil {
			return nil, fmt.Errorf("%w: cursor id", ErrPostgresDatabaseTaskInvalid)
		}
	}
	afterFinished := pgtype.Timestamptz{InfinityModifier: pgtype.NegativeInfinity, Valid: true}
	if !after.FinishedAt.IsZero() {
		afterFinished = pgtype.Timestamptz{Time: after.FinishedAt, Valid: true}
	}
	rows, err := taskdb.New().ListPostgresDatabaseTaskLoginsToTurnOff(ctx, s.pool, taskdb.ListPostgresDatabaseTaskLoginsToTurnOffParams{
		AfterFinishedAt: afterFinished, AfterID: afterID, PageSize: int32(postgresDatabaseTaskLoginPage(limit)),
	})
	if err != nil {
		return nil, fmt.Errorf("list database task logins to turn off: %w", err)
	}
	out := make([]PostgresDatabaseTaskLoginRef, 0, len(rows))
	for _, row := range rows {
		out = append(out, PostgresDatabaseTaskLoginRef{
			ID: uuidString(row.ID), AccountID: uuidString(row.AccountID), DatabaseID: uuidString(row.DatabaseID),
			FinishedAt: timeFromPgtype(row.FinishedAt),
		})
	}
	return out, nil
}

func (s *PgStore) PostgresDatabaseTaskLogin(ctx context.Context, id string) (PostgresDatabaseTaskLogin, error) {
	task, err := parsePgUUID(id)
	if err != nil {
		return PostgresDatabaseTaskLogin{}, ErrNotFound
	}
	row, err := taskdb.New().GetPostgresDatabaseTaskLogin(ctx, s.pool, task)
	if err != nil {
		return PostgresDatabaseTaskLogin{}, mapErr(err)
	}
	return PostgresDatabaseTaskLogin{
		ID: uuidString(row.ID), AccountID: uuidString(row.AccountID), DatabaseID: uuidString(row.DatabaseID),
		Mode: api.PostgresTaskSQLMode(row.Mode), Status: PostgresDatabaseTaskStatus(row.Status),
		IssuedAt: pgTimePtr(row.LoginIssuedAt), DisabledAt: pgTimePtr(row.LoginDisabledAt), Superseded: row.Superseded,
	}, nil
}

func (s *PgStore) MarkPostgresDatabaseTaskLoginOff(ctx context.Context, id string) (bool, error) {
	task, err := parsePgUUID(id)
	if err != nil {
		return false, ErrNotFound
	}
	n, err := taskdb.New().MarkPostgresDatabaseTaskLoginOff(ctx, s.pool, task)
	if err != nil {
		return false, fmt.Errorf("mark database task login off: %w", err)
	}
	return n == 1, nil
}

func postgresDatabaseTaskLoginPage(limit int) int {
	if limit <= 0 || limit > PostgresDatabaseTaskLoginPageMax {
		return PostgresDatabaseTaskLoginPageMax
	}
	return limit
}

// AcquirePostgresDatabaseTaskLoginLock implements the login lock in memory.
func (m *MemStore) AcquirePostgresDatabaseTaskLoginLock(ctx context.Context, databaseID string) (func(context.Context), error) {
	if _, err := uuid.Parse(databaseID); err != nil {
		return nil, fmt.Errorf("%w: database id", ErrPostgresDatabaseTaskInvalid)
	}
	value, _ := m.postgresDatabaseTaskLoginLocks.LoadOrStore(databaseID, &sync.Mutex{})
	mu := value.(*sync.Mutex)
	for !mu.TryLock() {
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("state: acquire database task login lock for %q: %w", databaseID, ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	var once sync.Once
	return func(context.Context) { once.Do(mu.Unlock) }, nil
}

func (m *MemStore) PostgresDatabaseTaskInProgress(_ context.Context, databaseID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, task := range m.postgresDatabaseTasks {
		if task.DatabaseID == databaseID && task.Status.Active() {
			return true, nil
		}
	}
	return false, nil
}

func (m *MemStore) PostgresDatabaseTaskLoginsToTurnOff(_ context.Context, after PostgresDatabaseTaskLoginCursor, limit int) ([]PostgresDatabaseTaskLoginRef, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []PostgresDatabaseTaskLoginRef
	for _, task := range m.postgresDatabaseTasks {
		if task.Status.Active() || task.LoginDisabledAt != nil || task.FinishedAt == nil {
			continue
		}
		ref := PostgresDatabaseTaskLoginRef{ID: task.ID, AccountID: task.AccountID, DatabaseID: task.DatabaseID, FinishedAt: *task.FinishedAt}
		if compareLoginCursor(ref.Cursor(), after) > 0 {
			out = append(out, ref)
		}
	}
	slices.SortFunc(out, func(a, b PostgresDatabaseTaskLoginRef) int { return compareLoginCursor(a.Cursor(), b.Cursor()) })
	if page := postgresDatabaseTaskLoginPage(limit); len(out) > page {
		out = out[:page]
	}
	return out, nil
}

// compareLoginCursor orders cursors as the PG query does: by finish time,
// then by id. The zero cursor sorts first.
func compareLoginCursor(a, b PostgresDatabaseTaskLoginCursor) int {
	if c := a.FinishedAt.Compare(b.FinishedAt); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

func (m *MemStore) PostgresDatabaseTaskLogin(_ context.Context, id string) (PostgresDatabaseTaskLogin, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.postgresDatabaseTasks[id]
	if !ok {
		return PostgresDatabaseTaskLogin{}, ErrNotFound
	}
	login := PostgresDatabaseTaskLogin{
		ID: task.ID, AccountID: task.AccountID, DatabaseID: task.DatabaseID, Mode: task.Mode, Status: task.Status,
		IssuedAt: task.LoginIssuedAt, DisabledAt: task.LoginDisabledAt,
	}
	for _, later := range m.postgresDatabaseTasks {
		if later.ID != task.ID && later.DatabaseID == task.DatabaseID && later.Mode == task.Mode &&
			later.LoginIssuedAt != nil && task.LoginIssuedAt != nil && later.LoginIssuedAt.After(*task.LoginIssuedAt) {
			login.Superseded = true
		}
	}
	return login, nil
}

func (m *MemStore) MarkPostgresDatabaseTaskLoginOff(_ context.Context, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.postgresDatabaseTasks[id]
	if !ok || task.Status.Active() || task.LoginDisabledAt != nil {
		return false, nil
	}
	now := m.postgresDatabaseTaskNow()
	task.LoginDisabledAt, task.UpdatedAt = &now, now
	m.postgresDatabaseTasks[id] = task
	delete(m.postgresDatabaseTaskLogins, id)
	return true, nil
}

// PostgresDatabaseTaskSealedLoginForTest returns a task's sealed login, as
// schedd will read it to start the task VM.
func (m *MemStore) PostgresDatabaseTaskSealedLoginForTest(id string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sealed, ok := m.postgresDatabaseTaskLogins[id]
	return slices.Clone(sealed), ok
}

// EndPostgresDatabaseTaskForTest moves a task to a terminal status, as
// schedd will; schedd's lifecycle methods arrive with the task VM.
func (m *MemStore) EndPostgresDatabaseTaskForTest(id string, status PostgresDatabaseTaskStatus) error {
	if status.Active() {
		return errors.New("state: not a terminal status")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.postgresDatabaseTasks[id]
	if !ok {
		return ErrNotFound
	}
	now := m.postgresDatabaseTaskNow()
	task.Status, task.FinishedAt, task.UpdatedAt = status, &now, now
	m.postgresDatabaseTasks[id] = task
	return nil
}
