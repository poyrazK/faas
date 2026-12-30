package agents_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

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
		running[kind] = readySandbox(t, pool, s, kind)
	}
	stop := func(id string, want bool) {
		t.Helper()
		// Three stops here, so the hold of a fourth is never reached.
		got, err := s.StopSandboxForAbuse(ctx, id, abuseSignal(repeat, 4))
		if err != nil || got.Stopped != want || got.Held || want && got.AccountID != account {
			t.Fatalf("stop %s = %+v, %v; want stopped %v", id, got, err, want)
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

func abuseSignal(repeat time.Duration, strikes int) agents.SandboxAbuse {
	return agents.SandboxAbuse{Code: "egress_fanout", Message: "too many addresses", Repeat: repeat, HoldReason: "egress_fanout",
		HoldStrikes: strikes, Window: time.Hour}
}

// readySandbox admits a session of kind and boots it under "tok-<id>".
func readySandbox(t *testing.T, pool *pgxpool.Pool, s *agents.Store, kind string) string {
	t.Helper()
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{})
	if claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok-"+sb.ID, ttl, maxLive(5)); err != nil || !found || claim.ID != sb.ID {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	if err := s.MarkSandboxReady(ctx, sb.ID, "tok-"+sb.ID, "node-a", "vm"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET kind=$2 WHERE id=$1`, sb.ID, kind); err != nil {
		t.Fatal(err)
	}
	return sb.ID
}

// The stop, its strike and the hold it reaches land together: a failed write
// leaves the session running with no strike, so the next signal does all of
// it, and the second strike in the window places the hold.
func TestStopSandboxForAbuseIsAllOrNothing(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	strikes := func(want int) {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM account_abuse_strikes WHERE account_id=$1`, account).Scan(&n); err != nil || n != want {
			t.Fatalf("%d strikes, %v; want %d", n, err, want)
		}
	}
	first, second := readySandbox(t, pool, s, "ephemeral"), readySandbox(t, pool, s, "ephemeral")
	exec(`ALTER TABLE account_abuse_strikes ADD CONSTRAINT down CHECK (reason='') NOT VALID`)
	if got, err := s.StopSandboxForAbuse(ctx, first, abuseSignal(time.Minute, 2)); err == nil || got.Stopped {
		t.Fatalf("stop with no strike = %+v, %v; want it to fail whole", got, err)
	}
	exec(`ALTER TABLE account_abuse_strikes DROP CONSTRAINT down`)
	strikes(0)
	// A strike past the window neither counts nor stays.
	exec(`INSERT INTO account_abuse_strikes (account_id, reason, struck_at) VALUES ('` + account + `', 'egress_fanout', now()-interval '2 hours')`)
	if got, err := s.StopSandboxForAbuse(ctx, first, abuseSignal(time.Minute, 2)); err != nil || !got.Stopped || got.Held {
		t.Fatalf("first stop = %+v, %v; want a strike and no hold", got, err)
	}
	strikes(1)

	exec(`ALTER TABLE accounts ADD CONSTRAINT down CHECK (abuse_hold_at IS NULL)`)
	if got, err := s.StopSandboxForAbuse(ctx, second, abuseSignal(time.Minute, 2)); err == nil || got.Stopped {
		t.Fatalf("stop with no hold = %+v, %v; want it to fail whole", got, err)
	}
	exec(`ALTER TABLE accounts DROP CONSTRAINT down`)
	strikes(1)
	if got, err := s.StopSandboxForAbuse(ctx, second, abuseSignal(time.Minute, 2)); err != nil || !got.Stopped || !got.Held {
		t.Fatalf("second stop = %+v, %v; want the hold", got, err)
	}
	var reason string
	if err := pool.QueryRow(ctx, `SELECT abuse_hold_reason FROM accounts WHERE id=$1 AND abuse_hold_at IS NOT NULL`, account).Scan(&reason); err != nil || reason != "egress_fanout" {
		t.Fatalf("hold reason %q, %v", reason, err)
	}
}

// adr: 20261224160500 — the pause of a session whose account may run nothing
// ends its calls in flight; any other pause, a used-up Free allowance's among
// them, waits for them.
func TestPauseCutsCallsOfABlockedAccount(t *testing.T) {
	for _, tc := range []struct {
		name, block string
		cuts        bool
	}{
		{"active", ``, false},
		{"held", `UPDATE accounts SET abuse_hold_at=now()`, true},
		{"suspended", `UPDATE accounts SET status='suspended'`, true},
		{"deleted", `UPDATE accounts SET status='deleted_pending'`, true},
		{"allowance", `UPDATE accounts SET status='suspended', suspended_reason='free_quota'`, false},
		{"held organization", `INSERT INTO orgs (id, abuse_hold_at) SELECT id, now() FROM accounts`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, s := agentdFixture(t)
			ctx := context.Background()
			id := readySandbox(t, pool, s, "persistent")
			if tc.block != "" {
				if _, err := pool.Exec(ctx, tc.block); err != nil {
					t.Fatal(err)
				}
			}
			if lease, err := s.RenewSandbox(ctx, id, "tok-"+id, ttl, time.Now()); err != nil || lease.PauseCutsCalls {
				t.Fatalf("renew = %+v, %v; no pause was asked for", lease, err)
			}
			if _, err := s.PauseSandbox(ctx, account, id); err != nil {
				t.Fatal(err)
			}
			if lease, err := s.RenewSandbox(ctx, id, "tok-"+id, ttl, time.Now()); err != nil || !lease.PauseRequested || lease.PauseCutsCalls != tc.cuts {
				t.Fatalf("renew = %+v, %v; want cuts %v", lease, err, tc.cuts)
			}
		})
	}
}
