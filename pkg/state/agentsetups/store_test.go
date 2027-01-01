package agentsetups_test

import (
	"context"
	_ "embed"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/agentsetups"
)

//go:embed schema.sql
var schema string

const acct = "11111111-1111-1111-1111-111111111111"

func open(t *testing.T) (*agentsetups.Store, *pgxpool.Pool) {
	t.Helper()
	pool := pgtest.Open(t)
	if _, err := pool.Exec(context.Background(), schema+`INSERT INTO accounts (id, plan) VALUES ('`+acct+`', 'hobby')`); err != nil {
		t.Fatal(err)
	}
	return agentsetups.New(pool), pool
}

// startRun adds the nth starting run.
func startRun(t *testing.T, pool *pgxpool.Pool, n string) agentsetups.Run {
	t.Helper()
	id := strings.Repeat(n, 8) + "-0000-0000-0000-000000000000"
	if _, err := pool.Exec(context.Background(), `INSERT INTO agent_runs (id, account_id, state, lease_token) VALUES ($1, $2, 'starting', 'lease')`, id, acct); err != nil {
		t.Fatal(err)
	}
	return agentsetups.Run{AccountID: acct, ID: id, LeaseToken: "lease"}
}

func ask(key string) agentsetups.Ask {
	return agentsetups.Ask{Key: strings.Repeat(key, 64), Scope: agentsetups.ScopeTrusted, Spec: agentsetups.Spec{Command: "npm ci"}}
}

// ready asks for a setup and builds it.
func ready(t *testing.T, s *agentsetups.Store, run agentsetups.Run, key string) agentsetups.Setup {
	t.Helper()
	ctx := context.Background()
	if got, err := s.Ask(ctx, run, ask(key)); err != nil || got.State != agentsetups.Building {
		t.Fatalf("Ask = %+v, %v", got, err)
	}
	c, ok, err := s.ClaimBuild(ctx, "b")
	if err != nil || !ok {
		t.Fatalf("ClaimBuild = %v, %v", ok, err)
	}
	if err := s.FinishBuild(ctx, c, "b", agentsetups.Built{StorageKey: "image-" + key, Bytes: 1}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ForRun(ctx, run)
	if err != nil || got.State != agentsetups.Ready || got.StorageKey != "image-"+key {
		t.Fatalf("ForRun = %+v, %v", got, err)
	}
	return got
}

func TestBuildLeases(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	a, b := startRun(t, pool, "a"), startRun(t, pool, "b")
	for run, key := range map[agentsetups.Run]string{a: "1", b: "2"} {
		if _, err := s.Ask(ctx, run, ask(key)); err != nil {
			t.Fatal(err)
		}
	}
	claim, ok, err := s.ClaimBuild(ctx, "one")
	if err != nil || !ok || claim.Plan != api.PlanHobby || claim.Spec.Command != "npm ci" {
		t.Fatalf("ClaimBuild = %+v, %v, %v", claim, ok, err)
	}
	if _, ok, err := s.ClaimBuild(ctx, "two"); ok || err != nil {
		t.Fatalf("a Hobby account built two at once: %v, %v", ok, err)
	}
	if err := s.ExtendBuild(ctx, claim, "two"); !errors.Is(err, agentsetups.ErrLeaseLost) {
		t.Errorf("another builder extended the lease: %v", err)
	}
	if err := s.FinishBuild(ctx, claim, "two", agentsetups.Built{StorageKey: "x", Bytes: 1}); !errors.Is(err, agentsetups.ErrLeaseLost) {
		t.Errorf("another builder finished the build: %v", err)
	}
	// Builders that keep dying end it as Gregale's fault, and a later run asks
	// again.
	for range api.AgentSetupBuildAttempts {
		if _, err := pool.Exec(ctx, `UPDATE agent_setups SET lease_expires_at=now()-interval '1 second' WHERE lease_owner IS NOT NULL`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE agent_setups SET requested_at=now()-interval '1 minute' WHERE id=$1`, claim.ID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.ClaimBuild(ctx, "one"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_setups SET lease_expires_at=now()-interval '1 second' WHERE id=$1`, claim.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Sweep(ctx, 10, nil); err != nil {
		t.Fatal(err)
	}
	waited := a
	if claim.Key == ask("2").Key {
		waited = b
	}
	if got, err := s.ForRun(ctx, waited); err != nil || got.State != agentsetups.Failed || got.ErrorCode != agentsetups.CodeInterrupted {
		t.Fatalf("after lost builders: %+v, %v", got, err)
	}
	if got, err := s.Ask(ctx, startRun(t, pool, "c"), agentsetups.Ask{Key: claim.Key, Scope: agentsetups.ScopeTrusted}); err != nil || got.State != agentsetups.Building {
		t.Fatalf("asked again: %+v, %v", got, err)
	}
}

func TestSetupStaysWithItsRuns(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	first := startRun(t, pool, "a")
	ready(t, s, first, "1")
	next := startRun(t, pool, "b")
	if got, err := s.Inherit(ctx, next, first.ID); err != nil || got.StorageKey != "image-1" {
		t.Fatalf("Inherit = %+v, %v", got, err)
	}
	plain := startRun(t, pool, "c")
	if _, err := s.Inherit(ctx, startRun(t, pool, "d"), plain.ID); !errors.Is(err, agentsetups.ErrNone) {
		t.Fatalf("a run without a setup gave one: %v", err)
	}
	if _, err := s.ForRun(ctx, agentsetups.Run{AccountID: acct, ID: first.ID, LeaseToken: "old"}); !errors.Is(err, agentsetups.ErrLeaseLost) {
		t.Fatalf("an old lease: %v", err)
	}
	var deleted []string
	sweep := func() []string {
		t.Helper()
		deleted = nil
		if _, err := s.Sweep(ctx, 100, func(_ context.Context, key string) error { deleted = append(deleted, key); return nil }); err != nil {
			t.Fatal(err)
		}
		return deleted
	}
	for _, key := range []string{"2", "3", "4", "5", "6", "7"} {
		ready(t, s, startRun(t, pool, key), key)
	}
	// Seven setups; Hobby keeps five. The two oldest go once no run needs them.
	if got := sweep(); len(got) != 0 {
		t.Fatalf("deleted %v under live runs", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET state='succeeded'; INSERT INTO agent_run_workspaces VALUES ('`+next.ID+`', 'kept', now()+interval '1 day')`); err != nil {
		t.Fatal(err)
	}
	if got := sweep(); !slices.Equal(got, []string{"image-2"}) {
		t.Fatalf("deleted %v; the kept workspace needs image-1", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_run_workspaces SET expires_at=now()`); err != nil {
		t.Fatal(err)
	}
	if got := sweep(); !slices.Equal(got, []string{"image-1"}) {
		t.Fatalf("deleted %v", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_run_setups SET setup_id=NULL WHERE run_id=$1`, first.ID); err != nil { // ON DELETE SET NULL
		t.Fatal(err)
	}
	if _, err := s.Inherit(ctx, startRun(t, pool, "e"), first.ID); !errors.Is(err, agentsetups.ErrGone) {
		t.Fatalf("a deleted setup: %v", err)
	}
	if view, err := s.View(ctx, acct, first.ID); err != nil || view.State != api.AgentRunSetupDeleted {
		t.Fatalf("view %+v, %v", view, err)
	}
}

// Runs that start at once, as the members of a fan-out do, take one setup
// without waiting for each other for ever.
func TestRunsTakeASetupAtOnce(t *testing.T) {
	s, pool := open(t)
	first := startRun(t, pool, "a")
	ready(t, s, first, "1")
	var wg sync.WaitGroup
	for _, n := range []string{"2", "3", "4", "5", "6", "7", "8", "9"} {
		run := startRun(t, pool, n)
		wg.Go(func() {
			got, err := s.Ask(context.Background(), run, ask("1"))
			for range 20 {
				if err != nil || got.State != agentsetups.Ready {
					t.Errorf("run %s: %+v, %v", run.ID, got, err)
					return
				}
				got, err = s.ForRun(context.Background(), run)
			}
		})
	}
	wg.Wait()
}
