//go:build !no_pg

package state_test

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func configLockApp(t *testing.T, s *state.PgStore, name string) state.App {
	t.Helper()
	acct, err := s.CreateAccount(t.Context(), name+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := s.CreateApp(t.Context(), state.App{AccountID: acct.ID, Slug: name, Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func awaitAdvisoryWaiter(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for waiting := false; !waiting; {
		if err := pool.QueryRow(t.Context(), `select exists(select 1 from pg_stat_activity
			where datname = current_database() and wait_event_type = 'Lock' and wait_event = 'advisory')`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("the secret write never waited for the config scope")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A platform write of a secret (rekey, managed credentials) waits for the
// config scope before it locks the secret's row, which a delivery receipt
// locks under the apps row.
func TestPgPlatformSecretWriteWaitsForConfigBeforeRow(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	app := configLockApp(t, s, "platform-secret-lock-order")
	if err := s.UpsertAppSecretInScope(ctx, app.AccountID, app.ID, state.DefaultEnvScope, "TOKEN", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended('app_config:'||$1::text||':default',0))`, app.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- s.ResealAppSecretWithKidAndValueHashInScope(ctx, app.AccountID, app.ID, state.DefaultEnvScope, "TOKEN", "kid-2", "", []byte("resealed"))
	}()
	awaitAdvisoryWaiter(t, pool)
	if _, err := holder.Exec(ctx, `select 1 from app_secrets where app_id = $1 for update nowait`, app.ID); err != nil {
		t.Fatalf("the waiting reseal holds the secret row: %v", err)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("reseal = %v", err)
	}
}

// Prod hunt r199 and r209: a secret write locked the app row and then the
// config scope, every other config writer the other way round. A write waiting
// for the scope must leave the app row free.
func TestPgSecretWriteWaitsForConfigBeforeApp(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	app := configLockApp(t, s, "secret-lock-order")
	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended('app_config:'||$1::text||':default',0))`, app.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- s.UpsertAppSecretInScope(ctx, app.AccountID, app.ID, state.DefaultEnvScope, "TOKEN", []byte("sealed"))
	}()
	awaitAdvisoryWaiter(t, pool)
	if _, err := holder.Exec(ctx, `select 1 from apps where id = $1 for update nowait`, app.ID); err != nil {
		t.Fatalf("the waiting secret write holds the app row: %v", err)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("secret write = %v", err)
	}
}

func TestPgConcurrentEnvAndSecretWritesAllSucceed(t *testing.T) {
	s, _, ctx := pgStoreWithPool(t)
	app := configLockApp(t, s, "config-write-storm")
	change := func(source, key, secret string, write func() error) error {
		now := time.Now()
		ticket, err := s.BeginConfigChange(ctx, state.ConfigChangeStart{AccountID: app.AccountID, AppID: app.ID,
			Scope: state.DefaultEnvScope, Actor: "user:test", Guard: true, SecretKey: secret, Now: now})
		if err != nil {
			return fmt.Errorf("begin: %w", err)
		}
		if err := write(); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		if _, err := s.FinishConfigChange(ctx, state.ConfigChangeFinish{AccountID: app.AccountID, AppID: app.ID,
			Scope: state.DefaultEnvScope, Actor: "user:test", Source: source, Key: key, GuardID: ticket.GuardID, Now: now}); err != nil {
			return fmt.Errorf("finish: %w", err)
		}
		return nil
	}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for worker := range 6 {
		wg.Go(func() {
			for i := range 5 {
				key := fmt.Sprintf("KEY_%d_%d", worker, i)
				if worker%2 == 0 {
					errs <- change(state.ConfigSourceEnvSet, key, "", func() error {
						return s.UpsertAppEnvInScope(ctx, app.AccountID, app.ID, state.DefaultEnvScope, key, "v")
					})
					continue
				}
				errs <- change(state.ConfigSourceSecretSet, key, key, func() error {
					return s.UpsertAppSecretInScope(ctx, app.AccountID, app.ID, state.DefaultEnvScope, key, []byte("sealed"))
				})
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

// A delivery receipt is written under the app row, so it must not wait for
// the config scope; a value change still must.
func TestPgSecretDeliveryReceiptTakesNoConfigLock(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	app := configLockApp(t, s, "secret-receipt-lock")
	if err := s.UpsertAppSecretInScope(ctx, app.AccountID, app.ID, state.DefaultEnvScope, "TOKEN", []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	holder, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended('app_config:'||$1::text||':default',0))`, app.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, set string
		blocked   bool
	}{
		{"receipt", "delivery_status='failed', last_delivery_attempt_at=now(), last_delivery_error_code='x'", false},
		{"value", "ciphertext='\\x01'", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, `set local lock_timeout = '300ms'`); err != nil {
				t.Fatal(err)
			}
			_, err = tx.Exec(ctx, `update app_secrets set `+tc.set+` where app_id = $1`, app.ID)
			if (err != nil) != tc.blocked {
				t.Fatalf("update = %v, want blocked %v", err, tc.blocked)
			}
		})
	}
}

func TestPgPutIdempotentKeepsAnEmptyBody(t *testing.T) {
	s, _, ctx := pgStoreWithPool(t)
	app := configLockApp(t, s, "idempotent-204")
	if _, err := s.ReserveIdempotent(ctx, app.AccountID, "delete-1", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.PutIdempotent(ctx, app.AccountID, "delete-1", 204, nil); err != nil {
		t.Fatalf("store a 204 = %v", err)
	}
	got, err := s.ReserveIdempotent(ctx, app.AccountID, "delete-1", time.Minute)
	if err != nil || got.InFlight || got.Reserved || got.Status != 204 {
		t.Fatalf("retry = %+v, %v; want the stored 204", got, err)
	}
}
