package state_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAppTaskConcurrencyCapMem(t *testing.T) {
	appTaskConcurrencySuite(t, state.NewMemStore())
}

func TestAppTaskConcurrencyCapPG(t *testing.T) {
	store, _ := pgStore(t)
	appTaskConcurrencySuite(t, store)
}

// appTaskCapFixture creates a Hobby account with one app and a live
// deployment to run tasks on.
func appTaskCapFixture(t *testing.T, store state.Store, slug string) (state.Account, state.App, state.Deployment) {
	t.Helper()
	ctx := context.Background()
	account, err := store.CreateAccount(ctx, slug+"@example.com", api.PlanHobby)
	if err != nil {
		t.Fatal(err)
	}
	limits := api.MustLimitsFor(api.PlanHobby)
	app, err := store.CreateAppIfUnderQuota(ctx, state.App{
		AccountID: account.ID, Slug: slug, Type: state.AppTypeApp,
		Runtime: "node22", RAMMB: limits.RAMMB, MaxConcurrency: limits.MaxConcurrency, IdleTimeoutS: limits.IdleTimeoutS,
	}, limits)
	if err != nil {
		t.Fatal(err)
	}
	deployment, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending, Scope: "default", ImageDigest: "sha256:" + strings.Repeat("2", 64), CreatedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeploymentRootfs(ctx, deployment.ID, "/tmp/"+slug+".ext4", "apps/"+slug+"/rootfs.ext4", 4096); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, deployment.ID); err != nil {
		t.Fatal(err)
	}
	return account, app, deployment
}

func appTaskConcurrencySuite(t *testing.T, store state.Store) {
	t.Helper()
	ctx := context.Background()
	account, app, deployment := appTaskCapFixture(t, store, "app-task-cap")
	now := time.Now().UTC()
	create := func(command []string, limit int) (state.AppTask, error) {
		return store.CreateAppTask(ctx, state.CreateAppTaskParams{
			AccountID: account.ID, AppID: app.ID, DeploymentID: deployment.ID,
			Kind: state.AppTaskKindManual, Command: command, TimeoutSeconds: 30, CreatedAt: now,
			CapActiveTasks: true, MaxActiveTasks: limit,
		})
	}

	// Concurrent submissions never overshoot the cap.
	const limit = 2
	var wg sync.WaitGroup
	results := make(chan error, 5)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := create([]string{"bin/work"}, limit)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	admitted, refused := 0, 0
	for err := range results {
		var limitErr *state.AppTaskConcurrencyError
		switch {
		case err == nil:
			admitted++
		case errors.As(err, &limitErr) && errors.Is(err, state.ErrAppTaskConcurrencyLimit):
			if limitErr.Limit != limit || limitErr.Active != limit {
				t.Fatalf("limit error = %+v", limitErr)
			}
			refused++
		default:
			t.Fatalf("CreateAppTask: %v", err)
		}
	}
	if admitted != limit || refused != 3 {
		t.Fatalf("admitted %d refused %d, want %d and 3", admitted, refused, limit)
	}

	// Probes are neither capped nor counted, and an uncapped call is admitted.
	if _, err := create([]string{api.AppTaskMigrationDependenciesCommand}, limit); err != nil {
		t.Fatalf("probe at the cap: %v", err)
	}
	if _, err := store.CreateAppTask(ctx, state.CreateAppTaskParams{
		AccountID: account.ID, AppID: app.ID, DeploymentID: deployment.ID,
		Kind: state.AppTaskKindManual, Command: []string{"bin/work"}, TimeoutSeconds: 30, CreatedAt: now,
	}); err != nil {
		t.Fatalf("uncapped create: %v", err)
	}

	// Cancelling a queued task frees its slot; a cap of 0 refuses everything.
	tasks, err := store.ListAppTasks(ctx, account.ID, app.ID, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	var cancelled int
	for _, task := range tasks {
		if task.Command[0] == "bin/work" && cancelled < 2 {
			if _, err := store.RequestAppTaskCancellation(ctx, account.ID, app.ID, task.ID, now); err != nil {
				t.Fatal(err)
			}
			cancelled++
		}
	}
	if _, err := create([]string{"bin/work"}, limit); err != nil {
		t.Fatalf("create after cancel: %v", err)
	}
	if _, err := create([]string{"bin/work"}, 0); !errors.Is(err, state.ErrAppTaskConcurrencyLimit) {
		t.Fatalf("cap 0: err = %v, want a concurrency refusal", err)
	}
}

func TestAppTaskQueuePastCapMem(t *testing.T) {
	appTaskQueueSuite(t, state.NewMemStore())
}

func TestAppTaskQueuePastCapPG(t *testing.T) {
	store, _ := pgStore(t)
	appTaskQueueSuite(t, store)
}

// Past the cap batch commands wait queued up to the queue depth while
// sessions are refused, and the claim starts a waiting task only when one of
// the account's run slots frees; tasks without a run limit are not gated.
func appTaskQueueSuite(t *testing.T, store state.Store) {
	t.Helper()
	ctx := context.Background()
	account, app, deployment := appTaskCapFixture(t, store, "app-task-queue")
	base := time.Now().UTC().Add(-time.Hour)
	created := 0
	create := func(command []string, capped bool) (state.AppTask, error) {
		created++
		params := state.CreateAppTaskParams{
			AccountID: account.ID, AppID: app.ID, DeploymentID: deployment.ID,
			Kind: state.AppTaskKindManual, Command: command, TimeoutSeconds: 30,
			CreatedAt: base.Add(time.Duration(created) * time.Second),
		}
		if capped {
			params.CapActiveTasks, params.MaxActiveTasks, params.MaxQueuedTasks = true, 1, 2
		}
		return store.CreateAppTask(ctx, params)
	}

	var batch []state.AppTask
	for range 3 {
		task, err := create([]string{"bin/shard"}, true)
		if err != nil {
			t.Fatalf("batch command within cap + queue: %v", err)
		}
		if task.RunLimit == nil || *task.RunLimit != 1 {
			t.Fatalf("run limit = %v, want 1", task.RunLimit)
		}
		batch = append(batch, task)
	}
	var limitErr *state.AppTaskConcurrencyError
	if _, err := create([]string{"bin/shard"}, true); !errors.As(err, &limitErr) || limitErr.Limit != 3 || limitErr.Active != 3 || limitErr.Session {
		t.Fatalf("batch past the queue: err = %v (%+v), want limit 3 active 3", err, limitErr)
	}
	if _, err := create([]string{api.AppTaskCopyOutCommand, "/data"}, true); !errors.As(err, &limitErr) || limitErr.Limit != 1 || !limitErr.Session {
		t.Fatalf("session at the cap: err = %v (%+v), want a session refusal at 1", err, limitErr)
	}
	uncapped, err := create([]string{"bin/uncapped"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if uncapped.RunLimit != nil {
		t.Fatalf("uncapped run limit = %v, want nil", *uncapped.RunLimit)
	}

	claimAt := time.Now().UTC()
	claim := func() (state.AppTask, error) {
		return store.ClaimNextAppTask(ctx, "schedd-test", claimAt, time.Minute)
	}
	first, err := claim()
	if err != nil || first.ID != batch[0].ID {
		t.Fatalf("first claim = %s, %v; want the oldest batch task %s", first.ID, err, batch[0].ID)
	}
	// The account's one run slot is taken: the next batch tasks wait, but
	// the uncapped task behind them is not gated.
	next, err := claim()
	if err != nil || next.ID != uncapped.ID {
		t.Fatalf("claim at the cap = %s, %v; want the uncapped task %s", next.ID, err, uncapped.ID)
	}
	if _, err := claim(); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("claim at the cap = %v, want ErrNotFound", err)
	}

	running, err := store.MarkAppTaskRunning(ctx, first.ID, *first.LeaseToken, claimAt.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	if _, err := store.CompleteAppTask(ctx, state.CompleteAppTaskParams{
		ID: running.ID, LeaseToken: *running.LeaseToken, Status: state.AppTaskSucceeded, ExitCode: &zero,
		FinishedAt: claimAt.Add(2 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	claimAt = claimAt.Add(3 * time.Second)
	second, err := claim()
	if err != nil || second.ID != batch[1].ID {
		t.Fatalf("claim after a slot freed = %s, %v; want %s", second.ID, err, batch[1].ID)
	}
	if _, err := claim(); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("claim with the slot retaken = %v, want ErrNotFound", err)
	}
}

// Workers claiming at once start no more of an account's capped tasks than
// its run limit.
func TestAppTaskClaimRunLimitRacePG(t *testing.T) {
	store, _ := pgStore(t)
	ctx := context.Background()
	account, app, deployment := appTaskCapFixture(t, store, "app-task-race")
	base := time.Now().UTC().Add(-time.Hour)
	const tasks, runLimit = 6, 2
	for i := range tasks {
		if _, err := store.CreateAppTask(ctx, state.CreateAppTaskParams{
			AccountID: account.ID, AppID: app.ID, DeploymentID: deployment.ID,
			Kind: state.AppTaskKindManual, Command: []string{"bin/shard"}, TimeoutSeconds: 30,
			CreatedAt: base.Add(time.Duration(i) * time.Second), CapActiveTasks: true, MaxActiveTasks: runLimit, MaxQueuedTasks: tasks,
		}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	claimed := make(chan error, tasks)
	for range tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.ClaimNextAppTask(ctx, "schedd-race", time.Now().UTC(), time.Minute)
			claimed <- err
		}()
	}
	wg.Wait()
	close(claimed)
	won := 0
	for err := range claimed {
		switch {
		case err == nil:
			won++
		case errors.Is(err, state.ErrNotFound):
		default:
			t.Fatalf("claim: %v", err)
		}
	}
	if won != runLimit {
		t.Fatalf("%d claims won, want the run limit %d", won, runLimit)
	}
}
