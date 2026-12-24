package agents_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261112121456 amendment 2 — a session over an egress abuse ceiling is
// asked to stop once: an ephemeral one closes with the reason, a persistent
// one pauses, and a persistent one that still runs a minute later counts
// again.
func TestStopSandboxForAbuse(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const code, repeat = "egress_fanout", time.Minute
	running := map[string]string{}
	for _, kind := range []string{"ephemeral", "persistent"} {
		sb := admitSandbox(t, s, agents.SandboxAdmission{})
		tok := "tok-" + sb.ID
		if claim, found, err := s.ClaimSandbox(ctx, "agentd", tok, ttl, maxLive(5)); err != nil || !found || claim.ID != sb.ID {
			t.Fatalf("claim = %+v, %v, %v", claim, found, err)
		}
		if err := s.MarkSandboxReady(ctx, sb.ID, tok, "node-a", "vm"); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET kind=$2 WHERE id=$1`, sb.ID, kind); err != nil {
			t.Fatal(err)
		}
		running[kind] = sb.ID
	}
	stop := func(id string, want bool) {
		t.Helper()
		got, stopped, err := s.StopSandboxForAbuse(ctx, id, code, "too many addresses", repeat)
		if err != nil || stopped != want || want && got != account {
			t.Fatalf("stop %s = %q, %v, %v; want stopped %v", id, got, stopped, err, want)
		}
	}

	live, kept := running["ephemeral"], running["persistent"]
	stop(live, true)
	if lease, err := s.RenewSandbox(ctx, live, "tok-"+live, ttl, time.Now()); err != nil || !lease.CloseRequested ||
		lease.CloseCode != code || lease.CloseMessage != "too many addresses" {
		t.Fatalf("renew = %+v, %v; want the close requested with the reason", lease, err)
	}
	stop(live, false)

	stop(kept, true)
	if lease, err := s.RenewSandbox(ctx, kept, "tok-"+kept, ttl, time.Now()); err != nil || lease.CloseRequested || !lease.PauseRequested {
		t.Fatalf("renew = %+v, %v; want the persistent session asked to pause and not to close", lease, err)
	}
	stop(kept, false)
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET pause_requested_at=now()-interval '61 seconds' WHERE id=$1`, kept); err != nil {
		t.Fatal(err)
	}
	stop(kept, true)

	queued := admitSandbox(t, s, agents.SandboxAdmission{}).ID
	stop(queued, false)
	stop(uuid.NewString(), false)
	stop("not-a-uuid", false)
}
