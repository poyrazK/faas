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

	"github.com/jackc/pgx/v5/pgxpool"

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

// startSource gives an account a running session and a ready checkpoint of it.
func startSource(t *testing.T, pool *pgxpool.Pool, s *agents.Store) (sb agents.Sandbox, checkpoint string) {
	t.Helper()
	ctx := context.Background()
	sb = admitSandbox(t, s, agents.SandboxAdmission{})
	if _, err := pool.Exec(ctx, "UPDATE sandbox_sessions SET state='ready', node_id='node', instance_id='i' WHERE id=$1", sb.ID); err != nil {
		t.Fatal(err)
	}
	var capture string
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_session_captures (id, session_id, account_id, node_id, storage_key, vmstate_storage_key, fc_version, mem_bytes, vmstate_bytes, purpose, uploaded_at)
		VALUES (gen_random_uuid(), $1, $2, 'node', 'snap/sandbox-session-x/captures/c/v2/mem', 'snap/sandbox-session-x/captures/c/v2/vmstate', '1.10.0', 1, 1, 'checkpoint', now()) RETURNING id::text`, sb.ID, account).Scan(&capture); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_checkpoints (account_id, name, source_session_id, capture_id, state, ready_at, kind, preset, ram_mb, network_mode)
		VALUES ($1, 'warm', $2, $3, 'ready', now(), 'ephemeral', 'codex', 1024, 'registries') RETURNING id::text`, account, sb.ID, capture).Scan(&checkpoint); err != nil {
		t.Fatal(err)
	}
	return sb, checkpoint
}

// adr: 20261224200000 amendment 2 — forks, checkpoint starts and batches
// are named, numbered when there are several, and one taken name starts none.
func TestSandboxNamesOfForksStartsAndBatches(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	src, checkpoint := startSource(t, pool, s)
	expires := time.Now().Add(time.Hour)
	for how, start := range map[string]func(name string, n int) ([]agents.Sandbox, error){
		"fork": func(name string, n int) ([]agents.Sandbox, error) {
			return s.ForkSandbox(ctx, agents.SandboxForkAdmission{AccountID: account, SourceID: src.ID, Name: name, Count: n,
				Kind: agents.SandboxEphemeral, ExpiresAt: expires, QueuedMax: 100})
		},
		"checkpoint": func(name string, n int) ([]agents.Sandbox, error) {
			return s.StartSandboxCheckpoint(ctx, agents.SandboxCheckpointStart{AccountID: account, Ref: checkpoint, Name: name, Count: n,
				Kind: agents.SandboxEphemeral, ExpiresAt: expires, QueuedMax: 100})
		},
		"batch": func(name string, n int) ([]agents.Sandbox, error) {
			return s.CreateSandboxes(ctx, sandboxAdmission(agents.SandboxAdmission{Name: name, QueuedMax: 100}), n)
		},
	} {
		t.Run(how, func(t *testing.T) {
			one, err := start(how, 1)
			if err != nil || len(one) != 1 || one[0].Name != how {
				t.Fatalf("one = %+v, %v", one, err)
			}
			two, err := start(how, 2)
			if err != nil || len(two) != 2 || two[0].Name != how+"-1" || two[1].Name != how+"-2" {
				t.Fatalf("two = %+v, %v", two, err)
			}
			if none, err := start("", 2); err != nil || none[0].Name != "" || none[1].Name != "" {
				t.Fatalf("unnamed = %+v, %v", none, err)
			}
			// The first name is free again, the second is not.
			if _, err := s.CloseSandbox(ctx, account, two[0].ID); err != nil {
				t.Fatal(err)
			}
			count := func() (n int) {
				if err := pool.QueryRow(ctx, "SELECT count(*) FROM sandbox_sessions").Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			before := count()
			_, err = start(how, 2)
			var taken *agents.SandboxNameTakenError
			if !errors.As(err, &taken) || taken.Name != how+"-2" || !errors.Is(err, agents.ErrSandboxNameTaken) {
				t.Fatalf("a taken name = %v", err)
			}
			if after := count(); after != before {
				t.Fatalf("a refused request left %d sessions", after-before)
			}
		})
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

// adr: 20261224200000 amendment 2 — a checkpoint reports its source's tenant,
// which is the tenant of the sessions started from it.
func TestSandboxCheckpointTenant(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	src, checkpoint := startSource(t, pool, s)
	if k, err := s.SandboxCheckpoint(ctx, account, checkpoint); err != nil || k.TenantID != "" {
		t.Fatalf("checkpoint = %+v, %v, want no tenant", k, err)
	}
	const tenant = "00000000-0000-4000-8000-00000000d00d"
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants (id, account_id, status) VALUES ($1, $2, 'active')`, tenant, account); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE sandbox_sessions SET tenant_id=$2 WHERE id=$1", src.ID, tenant); err != nil {
		t.Fatal(err)
	}
	k, err := s.SandboxCheckpoint(ctx, account, checkpoint)
	if err != nil || k.TenantID != tenant {
		t.Fatalf("checkpoint = %+v, %v, want its source's tenant", k, err)
	}
	got, err := s.StartSandboxCheckpoint(ctx, agents.SandboxCheckpointStart{AccountID: account, Ref: checkpoint, Count: 1,
		Kind: agents.SandboxEphemeral, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100})
	if err != nil || len(got) != 1 || got[0].TenantID != k.TenantID {
		t.Fatalf("started = %+v, %v", got, err)
	}
}
