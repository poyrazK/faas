package sched

// adr: 20261204214006 — schedd claims a database task, starts its VM with
// only the sealed login, fences the run, and records the outcome only after
// the VM is gone.

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type databaseTaskBackendFunc func(context.Context, PostgresDatabaseTaskStartRequest) (PostgresDatabaseTaskSession, error)

func (f databaseTaskBackendFunc) Start(ctx context.Context, request PostgresDatabaseTaskStartRequest) (PostgresDatabaseTaskSession, error) {
	return f(ctx, request)
}

type databaseTaskSessionFuncs struct {
	execute func(context.Context, PostgresDatabaseTaskExecuteRequest) (PostgresDatabaseTaskOutcome, error)
	destroy func(context.Context) error
}

func (s databaseTaskSessionFuncs) Execute(ctx context.Context, request PostgresDatabaseTaskExecuteRequest) (PostgresDatabaseTaskOutcome, error) {
	return s.execute(ctx, request)
}

func (s databaseTaskSessionFuncs) Destroy(ctx context.Context) error {
	if s.destroy == nil {
		return nil
	}
	return s.destroy(ctx)
}

// teardownCheckingDatabaseTaskStore fails a completion recorded while the VM
// may still be alive.
type teardownCheckingDatabaseTaskStore struct {
	PostgresDatabaseTaskStore
	destroyed *atomic.Bool
	complete  atomic.Int32
}

func (s *teardownCheckingDatabaseTaskStore) CompletePostgresDatabaseTask(ctx context.Context, params state.CompletePostgresDatabaseTaskParams) (state.PostgresDatabaseTask, error) {
	s.complete.Add(1)
	if s.destroyed != nil && !s.destroyed.Load() && params.Status != state.PostgresDatabaseTaskFailed {
		return state.PostgresDatabaseTask{}, errors.New("completed before the task VM was destroyed")
	}
	return s.PostgresDatabaseTaskStore.CompletePostgresDatabaseTask(ctx, params)
}

type databaseTaskFixture struct {
	store *state.MemStore
	task  state.PostgresDatabaseTask
}

func newDatabaseTaskFixture(t *testing.T, timeoutSeconds int) databaseTaskFixture {
	t.Helper()
	store := state.NewMemStore()
	account, err := store.CreateAccount(context.Background(), "db-task-coordinator-"+uuid.NewString()[:8]+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	script := []byte("select 1")
	task, err := store.CreatePostgresDatabaseTask(context.Background(), state.CreatePostgresDatabaseTaskParams{
		ID: uuid.NewString(), AccountID: account.ID, DatabaseID: uuid.NewString(), Mode: api.PostgresTaskSQLRead,
		ScriptSHA256: sha256.Sum256(script), ScriptBytes: len(script), MaxRows: 500, TimeoutSeconds: timeoutSeconds,
		AttachTokenSHA256: sha256.Sum256([]byte("attach-token")), CredentialCiphertext: []byte("sealed-login"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return databaseTaskFixture{store: store, task: task}
}

func (f databaseTaskFixture) row(ctx context.Context, t *testing.T) state.PostgresDatabaseTask {
	t.Helper()
	row, err := f.store.PostgresDatabaseTaskByID(ctx, f.task.AccountID, f.task.DatabaseID, f.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func databaseTaskCoordinatorTestConfig() PostgresDatabaseTaskCoordinatorConfig {
	return PostgresDatabaseTaskCoordinatorConfig{
		Owner: "schedd-test", MaxConcurrent: 1,
		LeaseDuration: 100 * time.Millisecond, LeaseRenewInterval: 10 * time.Millisecond,
		PollInterval: 5 * time.Millisecond, SweepInterval: 10 * time.Millisecond,
		StartTimeout: time.Second, DestroyTimeout: time.Second, FinalizeTimeout: time.Second, AttachTimeout: time.Second,
	}
}

func TestPostgresDatabaseTaskCoordinatorRunsFencedAndDestroysBeforeCompletion(t *testing.T) {
	f := newDatabaseTaskFixture(t, 10)
	destroyed := &atomic.Bool{}
	store := &teardownCheckingDatabaseTaskStore{PostgresDatabaseTaskStore: f.store, destroyed: destroyed}
	backend := databaseTaskBackendFunc(func(_ context.Context, request PostgresDatabaseTaskStartRequest) (PostgresDatabaseTaskSession, error) {
		if request.ID != f.task.ID || request.AccountID != f.task.AccountID || request.DatabaseID != f.task.DatabaseID ||
			string(request.SealedLogin) != "sealed-login" || request.LeaseToken == "" {
			t.Errorf("start request = %+v", request)
		}
		return databaseTaskSessionFuncs{
			execute: func(ctx context.Context, request PostgresDatabaseTaskExecuteRequest) (PostgresDatabaseTaskOutcome, error) {
				if row := f.row(ctx, t); row.Status != state.PostgresDatabaseTaskRunning || row.StartedAt == nil {
					t.Errorf("script reached the VM before the running fence: %s", row.Status)
				}
				want := sha256.Sum256([]byte("attach-token"))
				if strings.Join(request.Command, " ") != strings.Join(f.task.Command(), " ") || request.Timeout != 10*time.Second ||
					string(request.Attach.TokenSHA256) != string(want[:]) || request.Attach.AttachTimeoutSeconds != 1 || request.Attach.TTY {
					t.Errorf("execute request = %+v", request)
				}
				// Outlive the first lease, so success proves the monitor renewed it.
				time.Sleep(140 * time.Millisecond)
				exitCode := 0
				return PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskSucceeded, ExitCode: &exitCode, FailureCode: "ignored"}, nil
			},
			destroy: func(context.Context) error {
				destroyed.Store(true)
				return nil
			},
		}, nil
	})
	coordinator := NewPostgresDatabaseTaskCoordinator(store, backend, databaseTaskCoordinatorTestConfig(), nil)

	processed, err := coordinator.ProcessNext(context.Background())
	if err != nil || !processed {
		t.Fatalf("ProcessNext = %v, %v", processed, err)
	}
	row := f.row(context.Background(), t)
	if row.Status != state.PostgresDatabaseTaskSucceeded || row.ExitCode == nil || *row.ExitCode != 0 || row.FailureCode != "" ||
		row.LeaseToken != "" || row.FinishedAt == nil || !destroyed.Load() || store.complete.Load() != 1 {
		t.Fatalf("completed task = %+v, destroyed=%v, completes=%d", row, destroyed.Load(), store.complete.Load())
	}
	if processed, err := coordinator.ProcessNext(context.Background()); processed || err != nil {
		t.Fatalf("second ProcessNext = %v, %v; want nothing to claim", processed, err)
	}
}

func TestPostgresDatabaseTaskCoordinatorStartFailures(t *testing.T) {
	cases := []struct {
		name     string
		start    func(context.Context) (PostgresDatabaseTaskSession, error)
		wantCode string
	}{
		{"error", func(context.Context) (PostgresDatabaseTaskSession, error) { return nil, errors.New("jailer exploded") }, "start_failed"},
		{"capacity", func(context.Context) (PostgresDatabaseTaskSession, error) { return nil, ErrNoCapacity }, appTaskCapacityFailureCode},
		{"timeout", func(ctx context.Context) (PostgresDatabaseTaskSession, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}, "start_timeout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newDatabaseTaskFixture(t, 10)
			backend := databaseTaskBackendFunc(func(ctx context.Context, _ PostgresDatabaseTaskStartRequest) (PostgresDatabaseTaskSession, error) {
				return tc.start(ctx)
			})
			config := databaseTaskCoordinatorTestConfig()
			config.StartTimeout = 50 * time.Millisecond
			coordinator := NewPostgresDatabaseTaskCoordinator(f.store, backend, config, nil)
			if processed, err := coordinator.ProcessNext(context.Background()); err != nil || !processed {
				t.Fatalf("ProcessNext = %v, %v", processed, err)
			}
			row := f.row(context.Background(), t)
			if row.Status != state.PostgresDatabaseTaskFailed || row.FailureCode != tc.wantCode || row.FailureMessage == "" || row.StartedAt != nil {
				t.Fatalf("task = %+v, want failed %s before it started", row, tc.wantCode)
			}
		})
	}
}

func TestPostgresDatabaseTaskCoordinatorCancellationStopsAndAcknowledgesAfterTeardown(t *testing.T) {
	f := newDatabaseTaskFixture(t, 10)
	destroyed := &atomic.Bool{}
	store := &teardownCheckingDatabaseTaskStore{PostgresDatabaseTaskStore: f.store, destroyed: destroyed}
	started := make(chan struct{})
	backend := databaseTaskBackendFunc(func(context.Context, PostgresDatabaseTaskStartRequest) (PostgresDatabaseTaskSession, error) {
		return databaseTaskSessionFuncs{
			execute: func(ctx context.Context, _ PostgresDatabaseTaskExecuteRequest) (PostgresDatabaseTaskOutcome, error) {
				close(started)
				<-ctx.Done()
				return PostgresDatabaseTaskOutcome{}, ctx.Err()
			},
			destroy: func(context.Context) error {
				destroyed.Store(true)
				return nil
			},
		}, nil
	})
	config := databaseTaskCoordinatorTestConfig()
	config.LeaseRenewInterval = 5 * time.Millisecond
	coordinator := NewPostgresDatabaseTaskCoordinator(store, backend, config, nil)
	done := make(chan error, 1)
	go func() {
		_, err := coordinator.ProcessNext(context.Background())
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("database task did not start")
	}
	if err := f.store.RequestPostgresDatabaseTaskCancellationForTest(f.task.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ProcessNext: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled database task did not stop")
	}
	if row := f.row(context.Background(), t); row.Status != state.PostgresDatabaseTaskCancelled || row.FailureCode != "" || !destroyed.Load() || store.complete.Load() != 1 {
		t.Fatalf("cancelled task = %+v, destroyed=%v, completes=%d", row, destroyed.Load(), store.complete.Load())
	}
}

func TestPostgresDatabaseTaskCoordinatorTimeoutDestroysBeforeCompletion(t *testing.T) {
	f := newDatabaseTaskFixture(t, 1)
	destroyed := &atomic.Bool{}
	backend := databaseTaskBackendFunc(func(context.Context, PostgresDatabaseTaskStartRequest) (PostgresDatabaseTaskSession, error) {
		return databaseTaskSessionFuncs{
			execute: func(ctx context.Context, _ PostgresDatabaseTaskExecuteRequest) (PostgresDatabaseTaskOutcome, error) {
				<-ctx.Done()
				return PostgresDatabaseTaskOutcome{}, ctx.Err()
			},
			destroy: func(context.Context) error {
				destroyed.Store(true)
				return nil
			},
		}, nil
	})
	config := databaseTaskCoordinatorTestConfig()
	config.AttachTimeout = 10 * time.Millisecond
	coordinator := NewPostgresDatabaseTaskCoordinator(f.store, backend, config, nil)
	coordinator.executeSlack = 0
	start := time.Now()
	if processed, err := coordinator.ProcessNext(context.Background()); err != nil || !processed {
		t.Fatalf("ProcessNext = %v, %v", processed, err)
	}
	if elapsed := time.Since(start); elapsed < time.Second {
		t.Fatalf("execution ended after %s, before the task's own timeout", elapsed)
	}
	if row := f.row(context.Background(), t); row.Status != state.PostgresDatabaseTaskTimedOut || row.FailureCode != "timeout" || !destroyed.Load() {
		t.Fatalf("timed-out task = %+v, destroyed=%v", row, destroyed.Load())
	}
}

func TestPostgresDatabaseTaskCoordinatorWithholdsOutcomeWhenTeardownFails(t *testing.T) {
	f := newDatabaseTaskFixture(t, 10)
	backend := databaseTaskBackendFunc(func(context.Context, PostgresDatabaseTaskStartRequest) (PostgresDatabaseTaskSession, error) {
		return databaseTaskSessionFuncs{
			execute: func(context.Context, PostgresDatabaseTaskExecuteRequest) (PostgresDatabaseTaskOutcome, error) {
				return PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskSucceeded}, nil
			},
			destroy: func(context.Context) error { return errors.New("vmmd unreachable") },
		}, nil
	})
	coordinator := NewPostgresDatabaseTaskCoordinator(f.store, backend, databaseTaskCoordinatorTestConfig(), nil)
	if _, err := coordinator.ProcessNext(context.Background()); err == nil {
		t.Fatal("ProcessNext succeeded although the VM was not destroyed")
	}
	row := f.row(context.Background(), t)
	if row.Status != state.PostgresDatabaseTaskRunning || row.LeaseToken == "" {
		t.Fatalf("task = %+v, want still running under its lease", row)
	}
	// Once the lease runs out the sweep records it; the script is never run again.
	coordinator.now = func() time.Time { return time.Now().Add(time.Second) }
	if result, err := coordinator.SweepOnce(context.Background()); err != nil || result.FailedRuns != 1 {
		t.Fatalf("sweep after expiry = %+v, %v", result, err)
	}
	if row := f.row(context.Background(), t); row.Status != state.PostgresDatabaseTaskFailed || row.FailureCode != "lease_expired" {
		t.Fatalf("swept task = %+v", row)
	}
}

func TestPostgresDatabaseTaskCoordinatorLostLeaseRecordsNothing(t *testing.T) {
	f := newDatabaseTaskFixture(t, 10)
	destroyed := &atomic.Bool{}
	store := &teardownCheckingDatabaseTaskStore{PostgresDatabaseTaskStore: f.store}
	backend := databaseTaskBackendFunc(func(ctx context.Context, _ PostgresDatabaseTaskStartRequest) (PostgresDatabaseTaskSession, error) {
		// Another schedd's sweep took the start back before the fence.
		if _, err := f.store.SweepExpiredPostgresDatabaseTasks(ctx, time.Now().Add(time.Second)); err != nil {
			t.Error(err)
		}
		return databaseTaskSessionFuncs{
			execute: func(context.Context, PostgresDatabaseTaskExecuteRequest) (PostgresDatabaseTaskOutcome, error) {
				t.Error("the script reached a VM whose task was taken back")
				return PostgresDatabaseTaskOutcome{}, nil
			},
			destroy: func(context.Context) error {
				destroyed.Store(true)
				return nil
			},
		}, nil
	})
	coordinator := NewPostgresDatabaseTaskCoordinator(store, backend, databaseTaskCoordinatorTestConfig(), nil)
	if _, err := coordinator.ProcessNext(context.Background()); !errors.Is(err, state.ErrPostgresDatabaseTaskLeaseLost) {
		t.Fatalf("ProcessNext err = %v, want lease lost", err)
	}
	if row := f.row(context.Background(), t); row.Status != state.PostgresDatabaseTaskQueued || !destroyed.Load() || store.complete.Load() != 0 {
		t.Fatalf("task = %+v, destroyed=%v, completes=%d", row, destroyed.Load(), store.complete.Load())
	}
}

func TestPostgresDatabaseTaskCoordinatorSweepsTasksWithoutLogin(t *testing.T) {
	store := state.NewMemStore()
	id := uuid.NewString()
	store.SeedPostgresDatabaseTaskWithoutLoginForTest(state.PostgresDatabaseTask{
		ID: id, AccountID: uuid.NewString(), DatabaseID: uuid.NewString(), Mode: api.PostgresTaskSQLRead,
		TimeoutSeconds: 30, MaxRows: 500, CreatedAt: time.Now().Add(-time.Minute),
	})
	backend := databaseTaskBackendFunc(func(context.Context, PostgresDatabaseTaskStartRequest) (PostgresDatabaseTaskSession, error) {
		t.Error("a task without a login was started")
		return nil, errors.New("unreachable")
	})
	coordinator := NewPostgresDatabaseTaskCoordinator(store, backend, databaseTaskCoordinatorTestConfig(), nil)
	if processed, err := coordinator.ProcessNext(context.Background()); processed || err != nil {
		t.Fatalf("ProcessNext = %v, %v; a task without a login is never claimed", processed, err)
	}
	if result, err := coordinator.SweepOnce(context.Background()); err != nil || result.FailedWithoutLogin != 1 {
		t.Fatalf("sweep = %+v, %v", result, err)
	}
}

func TestPostgresDatabaseTaskCoordinatorRunIsOptIn(t *testing.T) {
	coordinator := NewPostgresDatabaseTaskCoordinator(nil, nil, PostgresDatabaseTaskCoordinatorConfig{}, nil)
	if err := coordinator.Run(context.Background()); err != nil {
		t.Fatalf("disabled Run = %v, want nil", err)
	}
	coordinator = NewPostgresDatabaseTaskCoordinator(nil, nil, PostgresDatabaseTaskCoordinatorConfig{Enabled: true}, nil)
	if err := coordinator.Run(context.Background()); !errors.Is(err, ErrPostgresDatabaseTaskCoordinatorNotWired) {
		t.Fatalf("unwired Run = %v, want ErrPostgresDatabaseTaskCoordinatorNotWired", err)
	}
}

func TestNormalizeDatabaseTaskOutcome(t *testing.T) {
	exit := func(code int) *int { return &code }
	long := strings.Repeat("é", state.PostgresDatabaseTaskFailureMessageMaxBytes)
	cases := []struct {
		name string
		in   PostgresDatabaseTaskOutcome
		want PostgresDatabaseTaskOutcome
	}{
		{"cancelled is schedd's", PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskCancelled},
			databaseTaskFailure(state.PostgresDatabaseTaskFailed, "invalid_outcome", "the database task's runtime reported an invalid outcome")},
		{"active is invalid", PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskRunning},
			databaseTaskFailure(state.PostgresDatabaseTaskFailed, "invalid_outcome", "the database task's runtime reported an invalid outcome")},
		{"success drops failure", PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskSucceeded, ExitCode: exit(0), FailureCode: "x", FailureMessage: "y"},
			PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskSucceeded, ExitCode: exit(0)}},
		{"exit code out of range", PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskFailed, ExitCode: exit(256)},
			PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskFailed}},
		{"code without message", PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskFailed, ExitCode: exit(3), FailureCode: "sql_error"},
			PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskFailed, ExitCode: exit(3), FailureCode: "sql_error", FailureMessage: "the database task failed"}},
		{"message without code", PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskTimedOut, FailureMessage: "slow"},
			PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskTimedOut, FailureCode: "task_failed", FailureMessage: "slow"}},
		{"long message is cut on a rune", PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskFailed, FailureCode: strings.Repeat("c", 80), FailureMessage: long},
			PostgresDatabaseTaskOutcome{Status: state.PostgresDatabaseTaskFailed, FailureCode: strings.Repeat("c", 64), FailureMessage: long[:state.PostgresDatabaseTaskFailureMessageMaxBytes]}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeDatabaseTaskOutcome(tc.in)
			if got.Status != tc.want.Status || got.FailureCode != tc.want.FailureCode || got.FailureMessage != tc.want.FailureMessage ||
				(got.ExitCode == nil) != (tc.want.ExitCode == nil) || (got.ExitCode != nil && *got.ExitCode != *tc.want.ExitCode) {
				t.Fatalf("normalize(%+v) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}
