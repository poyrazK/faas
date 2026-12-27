// adr: 20261224200000 §1-§2 — a name is held by one open session of an
// account and free again once that session is asked to close or ends; the
// expiry warning is fenced by the lease and recorded once per end.
package agents_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxNameIsHeldWhileOpen(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	named := agents.SandboxAdmission{Name: "reviewer"}
	first := admitSandbox(t, s, named)
	if first.Name != "reviewer" {
		t.Fatalf("name = %q", first.Name)
	}
	got, err := s.OpenSandboxNamed(ctx, account, "reviewer")
	if err != nil || got.ID != first.ID {
		t.Fatalf("open session = %+v, %v; want %s", got, err, first.ID)
	}
	if _, err := s.OpenSandboxNamed(ctx, "00000000-0000-4000-8000-00000000dead", "reviewer"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account found the name: %v", err)
	}
	// Even a writer that skipped the admission check meets the index.
	other := admitSandbox(t, s, agents.SandboxAdmission{})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET name='reviewer' WHERE id=$1`, other.ID); err == nil {
		t.Fatal("two open sessions hold one name")
	}

	if _, err := s.CloseSandbox(ctx, account, first.ID); err != nil {
		t.Fatal(err)
	}
	second := admitSandbox(t, s, named)
	if got, err := s.OpenSandboxNamed(ctx, account, "reviewer"); err != nil || got.ID != second.ID {
		t.Fatalf("open session = %+v, %v; want %s", got, err, second.ID)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='expired', closed_at=now(), outcome_code='ttl_elapsed' WHERE id=$1`, second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.OpenSandboxNamed(ctx, account, "reviewer"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("an ended session still holds its name: %v", err)
	}
}

func TestSandboxNameTakenByOneOfManyCreates(t *testing.T) {
	_, s := agentdFixture(t)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = s.CreateSandbox(context.Background(), sandboxAdmission(agents.SandboxAdmission{Name: "race"}))
		})
	}
	wg.Wait()
	won := 0
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, agents.ErrSandboxNameTaken):
			t.Errorf("a losing create failed with %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("%d creates won the name, want 1", won)
	}
}

func TestWarnSandboxExpiringIsFencedAndOncePerEnd(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{})
	if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok-a", ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim: %v %v", found, err)
	}
	if err := s.MarkSandboxReady(ctx, sb.ID, "tok-a", "node-a", "sandbox-vm"); err != nil {
		t.Fatal(err)
	}
	// The fixture has no event bus; count what the trigger publishes, in place
	// of the real function.
	if _, err := pool.Exec(ctx, `CREATE TABLE published (kind text, data jsonb);
		DROP FUNCTION IF EXISTS publish_sandbox_event(uuid, text, jsonb);
		CREATE FUNCTION publish_sandbox_event(uuid, text, jsonb) RETURNS void LANGUAGE sql AS $$ INSERT INTO published VALUES ($2, $3) $$`); err != nil {
		t.Fatal(err)
	}
	warned := func() (at *time.Time, published int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT expiring_at, (SELECT count(*) FROM published WHERE kind='sandbox.expiring' AND data->>'reason'='lifetime')
			FROM sandbox_sessions WHERE id=$1`, sb.ID).Scan(&at, &published); err != nil {
			t.Fatal(err)
		}
		return at, published
	}
	end := time.Now().Add(time.Minute).UTC().Truncate(time.Microsecond)
	if err := s.WarnSandboxExpiring(ctx, sb.ID, "tok-other", "lifetime", end); err != nil {
		t.Fatal(err)
	}
	if at, n := warned(); at != nil || n != 0 {
		t.Fatalf("another token warned: %v, %d events", at, n)
	}
	if err := s.WarnSandboxExpiring(ctx, sb.ID, "tok-a", "lifetime", end); err != nil {
		t.Fatal(err)
	}
	if err := s.WarnSandboxExpiring(ctx, sb.ID, "tok-a", "lifetime", end); err != nil {
		t.Fatal(err)
	}
	if at, n := warned(); at == nil || !at.Equal(end) || n != 1 {
		t.Fatalf("expiring_at = %v with %d events, want %v once", at, n, end)
	}
}
