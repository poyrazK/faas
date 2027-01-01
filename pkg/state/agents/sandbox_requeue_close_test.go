package agents_test

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// A session asked to close while it starts has no VM for agentd to tear
// down. A requeue closes it: back in the queue it would start again.
func TestRequeueClosesASessionAskedToClose(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	state := func(id string) (st, outcome string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT state, coalesce(outcome_code, '') FROM sandbox_sessions WHERE id=$1`, id).Scan(&st, &outcome); err != nil {
			t.Fatal(err)
		}
		return st, outcome
	}
	kept := admitSandbox(t, s, agents.SandboxAdmission{IdleTimeoutSec: 120})
	if _, _, err := s.ClaimSandbox(ctx, "agentd", "tok-a", ttl, maxLive(5)); err != nil {
		t.Fatal(err)
	}
	if err := s.RequeueSandbox(ctx, kept.ID, "tok-a"); err != nil {
		t.Fatal(err)
	}
	if st, _ := state(kept.ID); st != "queued" {
		t.Fatalf("a requeued session is %s, want queued", st)
	}
	if _, _, err := s.ClaimSandbox(ctx, "agentd", "tok-b", ttl, maxLive(5)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseSandbox(ctx, account, kept.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RequeueSandbox(ctx, kept.ID, "tok-b"); err != nil {
		t.Fatal(err)
	}
	if st, outcome := state(kept.ID); st != "closed" || outcome != "closed" {
		t.Fatalf("a requeued session asked to close is %s (%s), want closed", st, outcome)
	}
	if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok-c", ttl, maxLive(5)); err != nil || found {
		t.Fatalf("claim after the close = %v %v, want nothing to claim", found, err)
	}

	// The sweep that requeues a starting session whose lease lapsed does the same.
	lapsed := admitSandbox(t, s, agents.SandboxAdmission{IdleTimeoutSec: 120})
	if _, _, err := s.ClaimSandbox(ctx, "agentd", "tok-d", ttl, maxLive(5)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseSandbox(ctx, account, lapsed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET lease_expires_at=now()-interval '1 minute' WHERE id=$1`, lapsed.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.ExpireSandboxLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := state(lapsed.ID); st != "closed" {
		t.Fatalf("a lapsed starting session asked to close is %s, want closed", st)
	}
}

// A session being paused still has its VM and one being resumed is getting
// one: both hold the account's concurrency against the next claim.
func TestPausingAndResumingSessionsCountAsLive(t *testing.T) {
	for _, held := range []string{"pausing", "resuming"} {
		t.Run(held, func(t *testing.T) {
			pool, s := agentdFixture(t)
			ctx := context.Background()
			first := admitSandbox(t, s, agents.SandboxAdmission{IdleTimeoutSec: 120})
			admitSandbox(t, s, agents.SandboxAdmission{IdleTimeoutSec: 120})
			if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok-a", ttl, maxLive(1)); err != nil || !found {
				t.Fatalf("first claim = %v %v", found, err)
			}
			if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state=$2 WHERE id=$1`, first.ID, held); err != nil {
				t.Fatal(err)
			}
			if _, found, err := s.ClaimSandbox(ctx, "agentd", "tok-b", ttl, maxLive(1)); err != nil || found {
				t.Fatalf("claim beside a %s session = %v %v, want none: the account is at its concurrency", held, found, err)
			}
		})
	}
}
