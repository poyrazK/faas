//go:build !no_pg

package state_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgAppWakeTransitionRecoveryAndDedupes(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	accountID, appID := seedConsumerKeyAccountApp(t, ctx, store)
	parked := state.AppEvictedCold
	if _, err := store.UpdateApp(ctx, appID, state.UpdateAppParams{Status: &parked}); err != nil {
		t.Fatal(err)
	}
	hookInput := pgSampleWebhook(accountID, appID)
	hookInput.EventFilter = []string{string(state.AppWebhookEventAppWoken)}
	hook, err := store.CreateAppWebhook(ctx, hookInput)
	if err != nil {
		t.Fatal(err)
	}
	transition, changed, err := store.BeginAppWakeTransition(ctx, appID)
	if err != nil || !changed || transition.ID == "" {
		t.Fatalf("begin wake transition = %+v changed=%v err=%v", transition, changed, err)
	}
	duplicate, changed, err := store.BeginAppWakeTransition(ctx, appID)
	if err != nil || changed || duplicate.ID != transition.ID {
		t.Fatalf("duplicate wake transition = %+v changed=%v err=%v", duplicate, changed, err)
	}
	restarted := state.NewPgStore(pool)
	if n, err := restarted.DrainReadyAppWakeTransitions(ctx, 16); err != nil || n != 0 {
		t.Fatalf("recovered transition before instance readiness = %d, %v", n, err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: appID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:wake-outbox", Status: state.DeployLive,
	})
	if err != nil {
		t.Fatal(err)
	}
	var nodeID string
	if err := pool.QueryRow(ctx, `select id from compute_nodes where name = 'default-local' limit 1`).Scan(&nodeID); err != nil {
		t.Fatalf("lookup default-local node: %v", err)
	}
	wakeID := uuid.NewString()
	instance, err := store.CreateInstance(ctx, appID, dep.ID, string(state.StateRunning), 128, nodeID, wakeID)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := restarted.DrainReadyAppWakeTransitions(ctx, 16); err != nil || n != 1 {
		t.Fatalf("recovered ready transition = %d, %v", n, err)
	}
	if n, err := restarted.DrainReadyAppWakeTransitions(ctx, 16); err != nil || n != 0 {
		t.Fatalf("duplicate recovery = %d, %v", n, err)
	}
	if n, err := restarted.DrainAppWebhookEventOutbox(ctx, 16); err != nil || n != 1 {
		t.Fatalf("relayed app.woken event = %d, %v", n, err)
	}
	if complete, err := store.CompleteReadyAppWakeTransition(ctx, transition.ID, instance.ID, wakeID); err != nil || complete {
		t.Fatalf("completed transition retry = %v, %v", complete, err)
	}
	if rolledBack, err := store.AbortAppWakeTransition(ctx, transition.ID); err != nil || rolledBack {
		t.Fatalf("abort completed transition = %v, %v", rolledBack, err)
	}
	if app, err := store.AppByID(ctx, appID); err != nil || app.Status != state.AppActive {
		t.Fatalf("app after completed wake abort = %q, %v; want active", app.Status, err)
	}
	deliveries, _, err := store.ListAppWebhookDeliveries(ctx, appID, hook.ID, 10, "")
	if err != nil || len(deliveries) != 1 || deliveries[0].Event != state.AppWebhookEventAppWoken {
		t.Fatalf("deliveries = %+v, %v; want one app.woken", deliveries, err)
	}
}

type wakeBatchTrace struct {
	sizes []int
}

func (tr *wakeBatchTrace) TraceBatchStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchStartData) context.Context {
	tr.sizes = append(tr.sizes, data.Batch.Len())
	return ctx
}

func (*wakeBatchTrace) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (*wakeBatchTrace) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}
func (*wakeBatchTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}
func (*wakeBatchTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPgAppWakeTransitionBatchesWrites(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	_, appID := seedConsumerKeyAccountApp(t, ctx, store)
	if _, changed, err := store.BeginAppParkTransition(ctx, appID, state.AppActive); err != nil || !changed {
		t.Fatalf("park: changed=%v err=%v", changed, err)
	}

	// Trace just the claim and its replay in the same isolated database.
	// Use the unnamed statements configured for transaction pooling.
	trace := &wakeBatchTrace{}
	cfg := pool.Config()
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheDescribe
	cfg.ConnConfig.Tracer = trace
	traced, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer traced.Close()
	claims := state.NewPgStore(traced)
	wake, changed, err := claims.BeginAppWakeTransition(ctx, appID)
	if err != nil || !changed || wake.ID == "" || !slices.Equal(trace.sizes, []int{3}) {
		t.Fatalf("claim = %+v changed=%v err=%v batches=%v, want one three-statement batch", wake, changed, err, trace.sizes)
	}
	replay, changed, err := claims.BeginAppWakeTransition(ctx, appID)
	if err != nil || changed || replay.ID != wake.ID || !slices.Equal(trace.sizes, []int{3}) {
		t.Fatalf("replay = %+v changed=%v err=%v batches=%v, want the same wake and no new batch", replay, changed, err, trace.sizes)
	}
}

// pgx can report failure to prepare the second statement on the first Exec.
func TestPgAppWakeTransitionPrepareError(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	_, appID := seedConsumerKeyAccountApp(t, ctx, store)
	if _, changed, err := store.BeginAppParkTransition(ctx, appID, state.AppActive); err != nil || !changed {
		t.Fatalf("park: changed=%v err=%v", changed, err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE app_wake_transitions RENAME COLUMN app_id TO unavailable_app_id`); err != nil {
		t.Fatal(err)
	}
	_, changed, err := store.BeginAppWakeTransition(ctx, appID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42703" || changed ||
		!strings.HasPrefix(err.Error(), "state: record app wake transition:") {
		t.Fatalf("expected missing column on wake insert, changed=%v err=%v", changed, err)
	}
}

// A failure at any position must leave the original park available for retry.
func TestPgAppWakeTransitionActivationRollsBack(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	_, appID := seedConsumerKeyAccountApp(t, ctx, store)
	park, changed, err := store.BeginAppParkTransition(ctx, appID, state.AppActive)
	if err != nil || !changed {
		t.Fatalf("park = %+v, changed=%v, err=%v", park, changed, err)
	}
	check := func(status state.AppStatus, wakeID string, superseded bool, count int) {
		t.Helper()
		var ok bool
		if err := pool.QueryRow(ctx, `
			SELECT a.status = $3 AND coalesce(a.wake_transition_id::text, '') = $4
			       AND a.park_transition_id IS NOT DISTINCT FROM (CASE WHEN $5 THEN NULL ELSE p.id END)
			       AND (p.superseded_at IS NOT NULL) = $5 AND p.completed_at IS NULL
			       AND (SELECT count(*) FROM app_wake_transitions WHERE app_id=a.id) = $6
			FROM apps a JOIN app_park_transitions p ON p.app_id=a.id
			WHERE a.id=$1 AND p.id=$2`, appID, park.ID, string(status), wakeID, superseded, count).Scan(&ok); err != nil || !ok {
			t.Fatalf("want status=%s wake=%q superseded=%v count=%d, ok=%v err=%v", status, wakeID, superseded, count, ok, err)
		}
	}
	for _, tc := range []struct{ operation, reject, restore string }{
		{
			"supersede app park transition for wake",
			`ALTER TABLE app_park_transitions ADD CONSTRAINT reject_wake_test CHECK (superseded_at IS NULL) NOT VALID`,
			`ALTER TABLE app_park_transitions DROP CONSTRAINT reject_wake_test`,
		},
		{
			"record app wake transition",
			`ALTER TABLE app_wake_transitions ADD CONSTRAINT reject_wake_test CHECK (false) NOT VALID`,
			`ALTER TABLE app_wake_transitions DROP CONSTRAINT reject_wake_test`,
		},
		{
			"activate app for wake transition",
			`ALTER TABLE apps ADD CONSTRAINT reject_wake_test CHECK (wake_transition_id IS NULL) NOT VALID`,
			`ALTER TABLE apps DROP CONSTRAINT reject_wake_test`,
		},
	} {
		if _, err := pool.Exec(ctx, tc.reject); err != nil {
			t.Fatal(err)
		}
		wake, changed, err := store.BeginAppWakeTransition(ctx, appID)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.ConstraintName != "reject_wake_test" ||
			!strings.HasPrefix(err.Error(), "state: "+tc.operation+":") || changed || wake.ID != "" {
			t.Fatalf("%s: wake=%+v changed=%v err=%v", tc.operation, wake, changed, err)
		}
		check(state.AppEvictedCold, "", false, 0)
		if _, err := pool.Exec(ctx, tc.restore); err != nil {
			t.Fatal(err)
		}
	}
	wake, changed, err := store.BeginAppWakeTransition(ctx, appID)
	if err != nil || !changed || wake.ID == "" {
		t.Fatalf("retry = %+v, changed=%v, err=%v", wake, changed, err)
	}
	check(state.AppActive, wake.ID, true, 1)
}

func TestPgAppWakeTransitionFailureAndParkSupersede(t *testing.T) {
	store, _, ctx := pgStoreWithPool(t)
	_, appID := seedConsumerKeyAccountApp(t, ctx, store)
	parked := state.AppEvictedCold
	if _, err := store.UpdateApp(ctx, appID, state.UpdateAppParams{Status: &parked}); err != nil {
		t.Fatal(err)
	}
	failed, changed, err := store.BeginAppWakeTransition(ctx, appID)
	if err != nil || !changed {
		t.Fatalf("begin failed wake transition = %+v changed=%v err=%v", failed, changed, err)
	}
	if rolledBack, err := store.AbortAppWakeTransition(ctx, failed.ID); err != nil || !rolledBack {
		t.Fatalf("abort failed wake transition = %v, %v", rolledBack, err)
	}
	if app, err := store.AppByID(ctx, appID); err != nil || app.Status != state.AppEvictedCold {
		t.Fatalf("app after failed wake = %q, %v; want evicted_cold", app.Status, err)
	}
	wake, changed, err := store.BeginAppWakeTransition(ctx, appID)
	if err != nil || !changed {
		t.Fatalf("begin wake before park = %+v changed=%v err=%v", wake, changed, err)
	}
	if _, changed, err := store.BeginAppParkTransition(ctx, appID, state.AppActive); err != nil || !changed {
		t.Fatalf("park superseding wake changed=%v err=%v", changed, err)
	}
	if n, err := store.DrainReadyAppWakeTransitions(ctx, 16); err != nil || n != 0 {
		t.Fatalf("parked wake recovery = %d, %v", n, err)
	}
	if app, err := store.AppByID(ctx, appID); err != nil || app.Status != state.AppEvictedCold {
		t.Fatalf("app after park wins = %q, %v; want evicted_cold", app.Status, err)
	}
}

func seedReadyAppWake(t *testing.T, ctx context.Context, store *state.PgStore, suffix string, filter []string) (state.AppWakeTransition, state.Instance, state.AppWebhook) {
	t.Helper()
	accountID, appID, depID := seedLiveDeploy(t, store, ctx, suffix, suffix)
	parked := state.AppEvictedCold
	if _, err := store.UpdateApp(ctx, appID, state.UpdateAppParams{Status: &parked}); err != nil {
		t.Fatal(err)
	}
	hook := pgSampleWebhook(accountID, appID)
	hook.EventFilter = filter
	hook, err := store.CreateAppWebhook(ctx, hook)
	if err != nil {
		t.Fatal(err)
	}
	transition, changed, err := store.BeginAppWakeTransition(ctx, appID)
	if err != nil || !changed {
		t.Fatalf("begin wake: changed=%v, err=%v", changed, err)
	}
	wakeID := uuid.NewString()
	instance, err := store.CreateInstance(ctx, appID, depID, string(state.StateRunning), 128, resolveDefaultLocal(t, ctx, store), wakeID)
	if err != nil {
		t.Fatal(err)
	}
	return transition, instance, hook
}

// adr: 343 — completion is independent of the recipient snapshot.
func TestPgAppWakeTransitionRelayResult(t *testing.T) {
	store, ctx := pgStore(t)
	for _, tc := range []struct {
		name      string
		filter    []string
		wantRelay bool
	}{
		{"filtered", []string{string(state.AppWebhookEventAppParked)}, false},
		{"matching", []string{string(state.AppWebhookEventAppWoken)}, true},
		{"all", []string{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transition, instance, _ := seedReadyAppWake(t, ctx, store, tc.name, tc.filter)
			complete := func(id string) state.AppWakeCompletion {
				t.Helper()
				result, err := state.CompleteReadyAppWake(ctx, store, transition.ID, instance.ID, id)
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			if got := complete(uuid.NewString()); got != (state.AppWakeCompletion{}) {
				t.Fatalf("wrong wake completed: %+v", got)
			}
			want := state.AppWakeCompletion{Completed: true, WebhookQueued: tc.wantRelay}
			if got := complete(instance.WakeID); got != want {
				t.Fatalf("completion = %+v, want %+v", got, want)
			}
			if got := complete(instance.WakeID); got != (state.AppWakeCompletion{}) {
				t.Fatalf("duplicate completion: %+v", got)
			}
			relayed, err := store.RelayAppWebhookEventOutboxSource(ctx, state.AppWebhookEventAppWoken, transition.ID)
			if err != nil || relayed != tc.wantRelay {
				t.Fatalf("relay = %v, err=%v, want %v", relayed, err, tc.wantRelay)
			}
		})
	}
}

// adr: 343 — an outbox failure leaves the same wake pending for retry.
func TestPgAppWakeTransitionOutboxFailureRollsBack(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	transition, instance, _ := seedReadyAppWake(t, ctx, store, "rollback", []string{string(state.AppWebhookEventAppWoken)})
	if _, err := pool.Exec(ctx, `ALTER TABLE app_webhook_event_outbox
        ADD CONSTRAINT reject_wake_test CHECK (event <> 'app.woken') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	complete := func() (state.AppWakeCompletion, error) {
		return state.CompleteReadyAppWake(ctx, store, transition.ID, instance.ID, instance.WakeID)
	}
	got, err := complete()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.ConstraintName != "reject_wake_test" || got != (state.AppWakeCompletion{}) {
		t.Fatalf("expected injected outbox failure and no completion, got %+v, %v", got, err)
	}
	var pending, queued bool
	if err := pool.QueryRow(ctx, `
        SELECT completed_at IS NULL AND superseded_at IS NULL AND instance_id IS NULL AND wake_id IS NULL,
               EXISTS (SELECT 1 FROM app_webhook_event_outbox WHERE event='app.woken' AND source_id=$1)
          FROM app_wake_transitions WHERE id=$1`, transition.ID).Scan(&pending, &queued); err != nil {
		t.Fatal(err)
	}
	if !pending || queued {
		t.Fatalf("failed wake escaped rollback: pending=%v queued=%v", pending, queued)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT reject_wake_test`); err != nil {
		t.Fatal(err)
	}
	if retry, err := complete(); err != nil || !retry.Completed || !retry.WebhookQueued {
		t.Fatalf("retry after removing constraint = %+v, %v", retry, err)
	}
}

// adr: 343 — concurrent completions must agree on one winner and one delivery.
func TestPgAppWakeTransitionConcurrentCompletion(t *testing.T) {
	store, pool, _ := pgStoreWithPool(t)
	transition, instance, hook := seedReadyAppWake(t, t.Context(), store, "concurrent", []string{string(state.AppWebhookEventAppWoken)})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	gate, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = gate.Rollback(t.Context()) }()
	// The first caller will hold the app lock while it waits for this instance.
	if _, err := gate.Exec(ctx, `SELECT id FROM instances WHERE id=$1 FOR UPDATE`, instance.ID); err != nil {
		t.Fatal(err)
	}
	type outcome struct {
		result state.AppWakeCompletion
		err    error
	}
	done := make(chan outcome, 2)
	for range 2 {
		go func() {
			result, err := state.CompleteReadyAppWake(ctx, store, transition.ID, instance.ID, instance.WakeID)
			done <- outcome{result, err}
		}()
	}
	// Observe both waits before releasing the instance. A sequential replay
	// would also return one success but would not exercise lock contention.
	for {
		var contended bool
		if err := gate.QueryRow(ctx, `
            SELECT EXISTS (
                SELECT 1 FROM pg_locks a, pg_locks b
                 WHERE NOT a.granted AND NOT b.granted
                   AND pg_backend_pid() = ANY(pg_blocking_pids(a.pid))
                   AND a.pid = ANY(pg_blocking_pids(b.pid))
            )`).Scan(&contended); err != nil {
			t.Fatalf("waiting for competing wake completions: %v", err)
		}
		if contended {
			break
		}
		select {
		case early := <-done:
			t.Fatalf("completion returned before instance was unlocked: %+v, %v", early.result, early.err)
		case <-ctx.Done():
			t.Fatal("wake completions never contended")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := gate.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	winners := 0
	for range 2 {
		got := <-done
		if got.err != nil || got.result.Completed != got.result.WebhookQueued {
			t.Fatalf("inconsistent completion: %+v, %v", got.result, got.err)
		}
		if got.result.Completed {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("wake completion winners = %d, want one", winners)
	}
	if n, err := store.DrainAppWebhookEventOutbox(ctx, 16); err != nil || n != 1 {
		t.Fatalf("relayed events = %d, %v, want one", n, err)
	}
	deliveries, _, err := store.ListAppWebhookDeliveries(ctx, transition.AppID, hook.ID, 10, "")
	if err != nil || len(deliveries) != 1 || deliveries[0].Event != state.AppWebhookEventAppWoken {
		t.Fatalf("deliveries = %+v, %v, want one app.woken", deliveries, err)
	}
}
