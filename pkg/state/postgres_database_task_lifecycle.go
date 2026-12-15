// adr: 20261204214006 — schedd owns a database task's status from 'queued'
// on: it claims the task, starts its VM under a lease, fences the run and
// records the outcome.
package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	taskdb "github.com/onebox-faas/faas/pkg/state/postgresdatabasetaskdb"
)

// ErrPostgresDatabaseTaskLeaseLost reports a lease that expired, was swept or
// belongs to another claim, or a task whose cancellation was requested.
var ErrPostgresDatabaseTaskLeaseLost = errors.New("state: database task lease lost")

// PostgresDatabaseTaskLifecycleStore is schedd's half of database tasks.
type PostgresDatabaseTaskLifecycleStore interface {
	// ClaimNextPostgresDatabaseTask moves the oldest queued task that has a
	// login to 'starting' under a new lease. It returns ErrNotFound when no
	// task is ready.
	ClaimNextPostgresDatabaseTask(ctx context.Context, owner string, claimedAt time.Time, leaseDuration time.Duration) (PostgresDatabaseTaskClaim, error)
	// RenewPostgresDatabaseTaskLease extends a live lease, or returns
	// ErrPostgresDatabaseTaskLeaseLost.
	RenewPostgresDatabaseTaskLease(ctx context.Context, id, leaseToken string, renewedAt time.Time, leaseDuration time.Duration) error
	// MarkPostgresDatabaseTaskRunning is the fence before the script can
	// run: once it wins, the task is never started again.
	MarkPostgresDatabaseTaskRunning(ctx context.Context, id, leaseToken string, startedAt time.Time) (PostgresDatabaseTask, error)
	// CompletePostgresDatabaseTask records the outcome and ends the lease.
	CompletePostgresDatabaseTask(ctx context.Context, p CompletePostgresDatabaseTaskParams) (PostgresDatabaseTask, error)
	// SweepExpiredPostgresDatabaseTasks recovers tasks whose lease expired
	// and fails queued tasks that can never run.
	SweepExpiredPostgresDatabaseTasks(ctx context.Context, at time.Time) (PostgresDatabaseTaskSweepResult, error)
}

// PostgresDatabaseTaskClaim is a claimed task with its one credential,
// still sealed to the runtime domain: schedd hands it to vmmd unopened.
type PostgresDatabaseTaskClaim struct {
	Task        PostgresDatabaseTask
	SealedLogin []byte
}

// CompletePostgresDatabaseTaskParams is a task's outcome. Only a failed or
// timed-out task carries a failure, as the table's checks require.
type CompletePostgresDatabaseTaskParams struct {
	ID             string
	LeaseToken     string
	Status         PostgresDatabaseTaskStatus
	ExitCode       *int
	FailureCode    string
	FailureMessage string
	FinishedAt     time.Time
}

// PostgresDatabaseTaskFailureCodeMaxBytes and
// PostgresDatabaseTaskFailureMessageMaxBytes bound a recorded failure, as
// the table's failure CHECK does.
const (
	PostgresDatabaseTaskFailureCodeMaxBytes    = 64
	PostgresDatabaseTaskFailureMessageMaxBytes = 4096
)

func (p CompletePostgresDatabaseTaskParams) validate() error {
	switch {
	case p.ID == "" || p.LeaseToken == "" || p.FinishedAt.IsZero():
		return fmt.Errorf("%w: task, lease and finish time are required", ErrPostgresDatabaseTaskInvalid)
	case p.Status == "" || p.Status.Active():
		return fmt.Errorf("%w: status %q is not terminal", ErrPostgresDatabaseTaskInvalid, p.Status)
	case p.ExitCode != nil && (*p.ExitCode < 0 || *p.ExitCode > 255):
		return fmt.Errorf("%w: exit code", ErrPostgresDatabaseTaskInvalid)
	case (p.FailureCode == "") != (p.FailureMessage == ""):
		return fmt.Errorf("%w: a failure needs a code and a message", ErrPostgresDatabaseTaskInvalid)
	case p.FailureCode != "" && p.Status != PostgresDatabaseTaskFailed && p.Status != PostgresDatabaseTaskTimedOut:
		return fmt.Errorf("%w: only a failed or timed-out task carries a failure", ErrPostgresDatabaseTaskInvalid)
	case len(p.FailureCode) > PostgresDatabaseTaskFailureCodeMaxBytes || len(p.FailureMessage) > PostgresDatabaseTaskFailureMessageMaxBytes:
		return fmt.Errorf("%w: failure too long", ErrPostgresDatabaseTaskInvalid)
	}
	return nil
}

// PostgresDatabaseTaskSweepResult counts what one sweep did.
type PostgresDatabaseTaskSweepResult struct {
	// RequeuedStarts lost their lease before the running fence; the script
	// never ran, so they are queued again.
	RequeuedStarts int
	// FailedRuns lost their lease after the fence and are never replayed.
	FailedRuns int
	// Cancelled had a cancellation requested while queued, or when their
	// lease expired.
	Cancelled int
	// FailedWithoutLogin were recorded before apid issued logins.
	FailedWithoutLogin int
}

func (s *PgStore) ClaimNextPostgresDatabaseTask(ctx context.Context, owner string, claimedAt time.Time, leaseDuration time.Duration) (PostgresDatabaseTaskClaim, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" || claimedAt.IsZero() || leaseDuration <= 0 {
		return PostgresDatabaseTaskClaim{}, ErrPostgresDatabaseTaskInvalid
	}
	claimedAt = claimedAt.UTC()
	row, err := taskdb.New().ClaimNextPostgresDatabaseTask(ctx, s.pool, taskdb.ClaimNextPostgresDatabaseTaskParams{
		Owner: owner, ClaimedAt: pgtype.Timestamptz{Time: claimedAt, Valid: true},
		ExpiresAt: pgtype.Timestamptz{Time: claimedAt.Add(leaseDuration), Valid: true},
	})
	if err != nil {
		return PostgresDatabaseTaskClaim{}, mapErr(err)
	}
	return PostgresDatabaseTaskClaim{Task: pgPostgresDatabaseTask(row), SealedLogin: slices.Clone(row.CredentialCiphertext)}, nil
}

func (s *PgStore) RenewPostgresDatabaseTaskLease(ctx context.Context, id, leaseToken string, renewedAt time.Time, leaseDuration time.Duration) error {
	task, token, err := parsePostgresDatabaseTaskLease(id, leaseToken)
	if err != nil || renewedAt.IsZero() || leaseDuration <= 0 {
		return ErrPostgresDatabaseTaskInvalid
	}
	renewedAt = renewedAt.UTC()
	n, err := taskdb.New().RenewPostgresDatabaseTaskLease(ctx, s.pool, taskdb.RenewPostgresDatabaseTaskLeaseParams{
		ID: task, LeaseToken: token, RenewedAt: pgtype.Timestamptz{Time: renewedAt, Valid: true},
		ExpiresAt: pgtype.Timestamptz{Time: renewedAt.Add(leaseDuration), Valid: true},
	})
	if err != nil {
		return fmt.Errorf("renew database task lease: %w", err)
	}
	if n != 1 {
		return ErrPostgresDatabaseTaskLeaseLost
	}
	return nil
}

func (s *PgStore) MarkPostgresDatabaseTaskRunning(ctx context.Context, id, leaseToken string, startedAt time.Time) (PostgresDatabaseTask, error) {
	task, token, err := parsePostgresDatabaseTaskLease(id, leaseToken)
	if err != nil || startedAt.IsZero() {
		return PostgresDatabaseTask{}, ErrPostgresDatabaseTaskInvalid
	}
	row, err := taskdb.New().MarkPostgresDatabaseTaskRunning(ctx, s.pool, taskdb.MarkPostgresDatabaseTaskRunningParams{
		ID: task, LeaseToken: token, StartedAt: pgtype.Timestamptz{Time: startedAt.UTC(), Valid: true},
	})
	if errors.Is(mapErr(err), ErrNotFound) {
		return PostgresDatabaseTask{}, ErrPostgresDatabaseTaskLeaseLost
	}
	if err != nil {
		return PostgresDatabaseTask{}, fmt.Errorf("mark database task running: %w", err)
	}
	return pgPostgresDatabaseTask(row), nil
}

func (s *PgStore) CompletePostgresDatabaseTask(ctx context.Context, p CompletePostgresDatabaseTaskParams) (PostgresDatabaseTask, error) {
	if err := p.validate(); err != nil {
		return PostgresDatabaseTask{}, err
	}
	task, token, err := parsePostgresDatabaseTaskLease(p.ID, p.LeaseToken)
	if err != nil {
		return PostgresDatabaseTask{}, ErrPostgresDatabaseTaskInvalid
	}
	params := taskdb.CompletePostgresDatabaseTaskParams{
		ID: task, LeaseToken: token, Status: string(p.Status),
		FinishedAt: pgtype.Timestamptz{Time: p.FinishedAt.UTC(), Valid: true},
	}
	if p.ExitCode != nil {
		params.ExitCode = pgtype.Int4{Int32: int32(*p.ExitCode), Valid: true}
	}
	if p.FailureCode != "" {
		params.FailureCode = pgtype.Text{String: p.FailureCode, Valid: true}
		params.FailureMessage = pgtype.Text{String: p.FailureMessage, Valid: true}
	}
	row, err := taskdb.New().CompletePostgresDatabaseTask(ctx, s.pool, params)
	if errors.Is(mapErr(err), ErrNotFound) {
		return PostgresDatabaseTask{}, ErrPostgresDatabaseTaskLeaseLost
	}
	if err != nil {
		return PostgresDatabaseTask{}, fmt.Errorf("complete database task: %w", err)
	}
	return pgPostgresDatabaseTask(row), nil
}

// SweepExpiredPostgresDatabaseTasks runs its four recoveries in one
// transaction. Each UPDATE re-checks its row once it holds the row's lock,
// so a lease renewed meanwhile is left alone.
func (s *PgStore) SweepExpiredPostgresDatabaseTasks(ctx context.Context, at time.Time) (PostgresDatabaseTaskSweepResult, error) {
	if at.IsZero() {
		return PostgresDatabaseTaskSweepResult{}, ErrPostgresDatabaseTaskInvalid
	}
	stamp := pgtype.Timestamptz{Time: at.UTC(), Valid: true}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return PostgresDatabaseTaskSweepResult{}, fmt.Errorf("sweep database tasks: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := taskdb.New()
	var result PostgresDatabaseTaskSweepResult
	for _, step := range []struct {
		count *int
		run   func(context.Context, taskdb.DBTX, pgtype.Timestamptz) (int64, error)
	}{
		{&result.Cancelled, q.CancelRequestedPostgresDatabaseTasks},
		{&result.RequeuedStarts, q.RequeueExpiredPostgresDatabaseTaskStarts},
		{&result.FailedRuns, q.FailExpiredPostgresDatabaseTaskRuns},
		{&result.FailedWithoutLogin, q.FailPostgresDatabaseTasksWithoutLogin},
	} {
		n, err := step.run(ctx, tx, stamp)
		if err != nil {
			return PostgresDatabaseTaskSweepResult{}, fmt.Errorf("sweep database tasks: %w", err)
		}
		*step.count = int(n)
	}
	if err := tx.Commit(ctx); err != nil {
		return PostgresDatabaseTaskSweepResult{}, fmt.Errorf("sweep database tasks: commit: %w", err)
	}
	return result, nil
}

func parsePostgresDatabaseTaskLease(id, leaseToken string) (pgtype.UUID, pgtype.UUID, error) {
	task, err := parsePgUUID(id)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, err
	}
	token, err := parsePgUUID(leaseToken)
	if err != nil {
		return pgtype.UUID{}, pgtype.UUID{}, err
	}
	return task, token, nil
}

// ClaimNextPostgresDatabaseTask claims in memory, oldest first.
func (m *MemStore) ClaimNextPostgresDatabaseTask(_ context.Context, owner string, claimedAt time.Time, leaseDuration time.Duration) (PostgresDatabaseTaskClaim, error) {
	owner = strings.TrimSpace(owner)
	if owner == "" || claimedAt.IsZero() || leaseDuration <= 0 {
		return PostgresDatabaseTaskClaim{}, ErrPostgresDatabaseTaskInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var next *PostgresDatabaseTask
	for _, task := range m.postgresDatabaseTasks {
		if task.Status != PostgresDatabaseTaskQueued || task.LoginIssuedAt == nil || task.CancelRequestedAt != nil ||
			len(m.postgresDatabaseTaskLogins[task.ID]) == 0 || task.CreatedAt.After(claimedAt) {
			continue
		}
		if next == nil || task.CreatedAt.Before(next.CreatedAt) || (task.CreatedAt.Equal(next.CreatedAt) && task.ID < next.ID) {
			candidate := task
			next = &candidate
		}
	}
	if next == nil {
		return PostgresDatabaseTaskClaim{}, ErrNotFound
	}
	expires := claimedAt.UTC().Add(leaseDuration)
	next.Status, next.LeaseToken, next.LeaseOwner, next.LeaseExpiresAt = PostgresDatabaseTaskStarting, uuid.NewString(), owner, &expires
	next.UpdatedAt = claimedAt.UTC()
	m.postgresDatabaseTasks[next.ID] = *next
	return PostgresDatabaseTaskClaim{Task: *next, SealedLogin: slices.Clone(m.postgresDatabaseTaskLogins[next.ID])}, nil
}

func (m *MemStore) RenewPostgresDatabaseTaskLease(_ context.Context, id, leaseToken string, renewedAt time.Time, leaseDuration time.Duration) error {
	if id == "" || leaseToken == "" || renewedAt.IsZero() || leaseDuration <= 0 {
		return ErrPostgresDatabaseTaskInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.memPostgresDatabaseTaskLease(id, leaseToken, renewedAt)
	if !ok || !task.Status.Active() || task.Status == PostgresDatabaseTaskQueued {
		return ErrPostgresDatabaseTaskLeaseLost
	}
	expires := renewedAt.UTC().Add(leaseDuration)
	task.LeaseExpiresAt, task.UpdatedAt = &expires, renewedAt.UTC()
	m.postgresDatabaseTasks[id] = task
	return nil
}

func (m *MemStore) MarkPostgresDatabaseTaskRunning(_ context.Context, id, leaseToken string, startedAt time.Time) (PostgresDatabaseTask, error) {
	if id == "" || leaseToken == "" || startedAt.IsZero() {
		return PostgresDatabaseTask{}, ErrPostgresDatabaseTaskInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.memPostgresDatabaseTaskLease(id, leaseToken, startedAt)
	if !ok || task.Status != PostgresDatabaseTaskStarting {
		return PostgresDatabaseTask{}, ErrPostgresDatabaseTaskLeaseLost
	}
	started := startedAt.UTC()
	task.Status, task.StartedAt, task.UpdatedAt = PostgresDatabaseTaskRunning, &started, started
	m.postgresDatabaseTasks[id] = task
	return task, nil
}

// memPostgresDatabaseTaskLease returns the task while the lease is live and
// no cancellation is requested. The caller holds m.mu.
func (m *MemStore) memPostgresDatabaseTaskLease(id, leaseToken string, at time.Time) (PostgresDatabaseTask, bool) {
	task, ok := m.postgresDatabaseTasks[id]
	if !ok || task.LeaseToken != leaseToken || task.CancelRequestedAt != nil || task.LeaseExpiresAt == nil || !task.LeaseExpiresAt.After(at) {
		return PostgresDatabaseTask{}, false
	}
	return task, true
}

func (m *MemStore) CompletePostgresDatabaseTask(_ context.Context, p CompletePostgresDatabaseTaskParams) (PostgresDatabaseTask, error) {
	if err := p.validate(); err != nil {
		return PostgresDatabaseTask{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.postgresDatabaseTasks[p.ID]
	if !ok || task.LeaseToken != p.LeaseToken || (task.Status != PostgresDatabaseTaskStarting && task.Status != PostgresDatabaseTaskRunning) {
		return PostgresDatabaseTask{}, ErrPostgresDatabaseTaskLeaseLost
	}
	finished := p.FinishedAt.UTC()
	task.Status, task.FinishedAt, task.UpdatedAt = p.Status, &finished, finished
	task.LeaseToken, task.LeaseOwner, task.LeaseExpiresAt = "", "", nil
	task.FailureCode, task.FailureMessage, task.ExitCode = p.FailureCode, p.FailureMessage, nil
	if p.ExitCode != nil {
		code := *p.ExitCode
		task.ExitCode = &code
	}
	m.postgresDatabaseTasks[p.ID] = task
	return task, nil
}

func (m *MemStore) SweepExpiredPostgresDatabaseTasks(_ context.Context, at time.Time) (PostgresDatabaseTaskSweepResult, error) {
	if at.IsZero() {
		return PostgresDatabaseTaskSweepResult{}, ErrPostgresDatabaseTaskInvalid
	}
	at = at.UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	var result PostgresDatabaseTaskSweepResult
	for id, task := range m.postgresDatabaseTasks {
		leased := task.Status == PostgresDatabaseTaskStarting || task.Status == PostgresDatabaseTaskRunning
		expired := leased && task.LeaseExpiresAt != nil && !task.LeaseExpiresAt.After(at)
		switch {
		case task.CancelRequestedAt != nil && (expired || task.Status == PostgresDatabaseTaskQueued):
			task.Status, task.FinishedAt = PostgresDatabaseTaskCancelled, &at
			result.Cancelled++
		case expired && task.Status == PostgresDatabaseTaskStarting:
			task.Status = PostgresDatabaseTaskQueued
			result.RequeuedStarts++
		case expired:
			task.Status, task.FinishedAt = PostgresDatabaseTaskFailed, &at
			task.FailureCode = "lease_expired"
			task.FailureMessage = "the database task worker stopped after the script started; it was not run again"
			result.FailedRuns++
		case task.Status == PostgresDatabaseTaskQueued && task.LoginIssuedAt == nil:
			task.Status, task.FinishedAt = PostgresDatabaseTaskFailed, &at
			task.FailureCode, task.FailureMessage = "console_login_unavailable", "the task was recorded without a login; run it again"
			result.FailedWithoutLogin++
			task.UpdatedAt = at
			m.postgresDatabaseTasks[id] = task
			continue
		default:
			continue
		}
		task.LeaseToken, task.LeaseOwner, task.LeaseExpiresAt, task.UpdatedAt = "", "", nil, at
		m.postgresDatabaseTasks[id] = task
	}
	return result, nil
}

// SeedPostgresDatabaseTaskWithoutLoginForTest records a queued task as the
// store did before apid issued logins.
func (m *MemStore) SeedPostgresDatabaseTaskWithoutLoginForTest(task PostgresDatabaseTask) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.postgresDatabaseTasks == nil {
		m.postgresDatabaseTasks = make(map[string]PostgresDatabaseTask)
		m.postgresDatabaseTaskLogins = make(map[string][]byte)
	}
	task.Status, task.LoginIssuedAt = PostgresDatabaseTaskQueued, nil
	m.postgresDatabaseTasks[task.ID] = task
}

// RequestPostgresDatabaseTaskCancellationForTest records a cancellation
// request, as the cancel route will.
func (m *MemStore) RequestPostgresDatabaseTaskCancellationForTest(id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	task, ok := m.postgresDatabaseTasks[id]
	if !ok {
		return ErrNotFound
	}
	at = at.UTC()
	task.CancelRequestedAt = &at
	m.postgresDatabaseTasks[id] = task
	return nil
}
