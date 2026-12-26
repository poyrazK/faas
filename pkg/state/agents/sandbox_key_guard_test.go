// adr: 20261209153953 §1–§3 — a session records its creator key and lists by
// it; closing a key's sessions closes queued ones and asks agentd to close
// live ones; dead keys with open sessions are listed; measured use of agent
// keys' sessions is charged once per change, by month. Amendment 1: a live or
// paused session closed for its key ends with the key's reason.
package agents_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	agentKey  = "aaaaaaaa-0000-0000-0000-000000000001"
	plainKey  = "aaaaaaaa-0000-0000-0000-000000000002"
	loginKey  = "aaaaaaaa-0000-0000-0000-000000000003"
	agentRate = 5000 // api.OverageMillicentsPerGBHour
	// gbHourMBMs is one GB-hour in MB-ms.
	gbHourMBMs = 3686400000
)

func TestSandboxCreatorKey(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO api_keys (id, account_id, org_id, scopes, label) VALUES
		($1, $4, $4, '{agent,sandboxes:write}', NULL), ($2, $4, $4, '{deploy:write}', NULL), ($3, $4, $4, '{deploy:write}', 'mcp-login')`,
		agentKey, plainKey, loginKey, account); err != nil {
		t.Fatal(err)
	}
	live := admitSandbox(t, s, agents.SandboxAdmission{CreatedByKeyID: agentKey})
	if claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || !found || claim.ID != live.ID {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	if err := s.MarkSandboxReady(ctx, live.ID, "tok", "node-a", "vm"); err != nil {
		t.Fatal(err)
	}
	queued := admitSandbox(t, s, agents.SandboxAdmission{CreatedByKeyID: agentKey})
	plain := admitSandbox(t, s, agents.SandboxAdmission{CreatedByKeyID: plainKey})
	signedIn := admitSandbox(t, s, agents.SandboxAdmission{})
	if got, _ := s.Sandbox(ctx, account, queued.ID); got.CreatedByKeyID != agentKey {
		t.Fatalf("creator = %q, want %q", got.CreatedByKeyID, agentKey)
	}
	if got, _ := s.Sandbox(ctx, account, signedIn.ID); got.CreatedByKeyID != "" {
		t.Fatalf("signed-in session records key %q", got.CreatedByKeyID)
	}
	byKey, err := s.Sandboxes(ctx, account, agents.SandboxFilter{CreatedByKey: agentKey, Limit: 10})
	if err != nil || len(byKey) != 2 {
		t.Fatalf("sessions by key = %d, %v; want 2", len(byKey), err)
	}

	// Measured use: 1 GB-hour on the live session costs agentRate.
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_session_usage (sandbox_id, account_id, method, samples, expected_samples,
		measured_ms, paused_ms, frozen_ms, private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot)
		VALUES ($1, $3, 1, 1, 1, 1000, 0, 0, $4, $4, $4, 1024, true), ($2, $3, 1, 1, 1, 1000, 0, 0, $4, $4, $4, 1024, true)`,
		live.ID, plain.ID, account, gbHourMBMs); err != nil {
		t.Fatal(err)
	}
	charges, err := s.ChargeSandboxBudgets(ctx, agentRate, "agent", "mcp-login")
	if err != nil || len(charges) != 1 || charges[0].KeyID != agentKey || charges[0].AccountID != account {
		t.Fatalf("charges = %+v, %v; want the agent key only", charges, err)
	}
	if got := sandboxSpend(t, pool, agentKey); got != agentRate {
		t.Fatalf("spend = %d, want %d", got, agentRate)
	}
	// Unchanged use is not charged again; more use adds only the difference.
	if charges, err := s.ChargeSandboxBudgets(ctx, agentRate, "agent", "mcp-login"); err != nil || len(charges) != 0 {
		t.Fatalf("recharge = %+v, %v", charges, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_session_usage SET measured_ms=2000, private_mb_ms=$2, unpaused_private_mb_ms=$2, billable_mb_ms=$2
		WHERE sandbox_id=$1`, live.ID, 3*gbHourMBMs); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChargeSandboxBudgets(ctx, agentRate, "agent", "mcp-login"); err != nil {
		t.Fatal(err)
	}
	if got := sandboxSpend(t, pool, agentKey); got != 3*agentRate {
		t.Fatalf("spend = %d, want %d", got, 3*agentRate)
	}

	// No dead keys yet; revoking the agent key makes it one.
	if dead, err := s.DeadKeysWithOpenSandboxes(ctx, 10); err != nil || len(dead) != 0 {
		t.Fatalf("dead = %v, %v", dead, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE api_keys SET status='revoked' WHERE id=$1`, agentKey); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE api_keys SET expires_at=now() - interval '1 second' WHERE id=$1`, plainKey); err != nil {
		t.Fatal(err)
	}
	dead, err := s.DeadKeysWithOpenSandboxes(ctx, 10)
	if err != nil || len(dead) != 2 {
		t.Fatalf("dead = %v, %v; want the revoked and the expired key", dead, err)
	}

	refs, err := s.CloseSandboxesCreatedByKey(ctx, agentKey, agents.SandboxOutcomeKeyRevoked, "revoked")
	if err != nil || len(refs) != 2 {
		t.Fatalf("closed = %+v, %v; want both of the key's sessions", refs, err)
	}
	if got, _ := s.Sandbox(ctx, account, queued.ID); got.State != agents.SandboxClosed {
		t.Fatalf("queued session state %s, want closed", got.State)
	}
	got, _ := s.Sandbox(ctx, account, live.ID)
	if got.State != agents.SandboxReady {
		t.Fatalf("live session state %s; apid must leave it to agentd", got.State)
	}
	if lease, err := s.RenewSandbox(ctx, live.ID, "tok", ttl, time.Now()); err != nil || !lease.CloseRequested ||
		lease.CloseCode != agents.SandboxOutcomeKeyRevoked || lease.CloseMessage != "revoked" {
		t.Fatalf("renew = %+v, %v; want the close requested with the key's reason", lease, err)
	}
	if again, err := s.CloseSandboxesCreatedByKey(ctx, agentKey, agents.SandboxOutcomeKeyRevoked, "revoked"); err != nil || len(again) != 0 {
		t.Fatalf("second close = %+v, %v; want nothing left", again, err)
	}
	if got, _ := s.Sandbox(ctx, account, signedIn.ID); got.State != agents.SandboxQueued {
		t.Fatalf("a session without a key was closed: %s", got.State)
	}

	// A paused session has no VM: the sweep ends it with the reason.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='paused', kind='persistent', paused_at=now() WHERE id=$1`, plain.ID); err != nil {
		t.Fatal(err)
	}
	if refs, err := s.CloseSandboxesCreatedByKey(ctx, plainKey, agents.SandboxOutcomeBudgetExceeded, "over budget"); err != nil || len(refs) != 1 {
		t.Fatalf("close paused = %+v, %v", refs, err)
	}
	if _, _, _, err := s.ExpireSandboxLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Sandbox(ctx, account, plain.ID); got.State != agents.SandboxClosed ||
		got.OutcomeCode != agents.SandboxOutcomeBudgetExceeded || got.OutcomeMessage != "over budget" {
		t.Fatalf("paused session = %s %q %q; want closed with the budget reason", got.State, got.OutcomeCode, got.OutcomeMessage)
	}
}

// sandboxSpend is keyID's sandbox spend this UTC month.
func sandboxSpend(t *testing.T, pool *pgxpool.Pool, keyID string) int64 {
	t.Helper()
	var spent int64
	if err := pool.QueryRow(context.Background(), `SELECT coalesce(sum(spent_millicents), 0)::bigint FROM agent_sandbox_spend
		WHERE key_id=$1 AND month=date_trunc('month', now() AT TIME ZONE 'UTC')::date`, keyID).Scan(&spent); err != nil {
		t.Fatal(err)
	}
	return spent
}

// An operator closes every session of an account: queued ones close at once,
// live and paused ones are asked to close with the operator reason, and the
// paused one ends with it on the next sweep.
func TestCloseAccountSandboxes(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	live := admitSandbox(t, s, agents.SandboxAdmission{})
	if claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || !found || claim.ID != live.ID {
		t.Fatalf("claim = %+v, %v, %v", claim, found, err)
	}
	if err := s.MarkSandboxReady(ctx, live.ID, "tok", "node-a", "vm"); err != nil {
		t.Fatal(err)
	}
	queued := admitSandbox(t, s, agents.SandboxAdmission{})
	paused := admitSandbox(t, s, agents.SandboxAdmission{})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='paused', kind='persistent', paused_at=now() WHERE id=$1`, paused.ID); err != nil {
		t.Fatal(err)
	}

	if refs, err := s.CloseAccountSandboxes(ctx, "not-a-uuid", agents.SandboxOutcomeOperatorClosed, "closed"); err != nil || len(refs) != 0 {
		t.Fatalf("bad id = %+v, %v", refs, err)
	}
	refs, err := s.CloseAccountSandboxes(ctx, account, agents.SandboxOutcomeOperatorClosed, "an operator closed it")
	if err != nil || len(refs) != 3 {
		t.Fatalf("closed = %+v, %v; want all three sessions", refs, err)
	}
	for _, r := range refs {
		if r.AccountID != account {
			t.Fatalf("ref %+v is not the account's", r)
		}
	}
	if got, _ := s.Sandbox(ctx, account, queued.ID); got.State != agents.SandboxClosed || got.OutcomeCode != agents.SandboxOutcomeOperatorClosed {
		t.Fatalf("queued session = %s %q, want closed by the operator", got.State, got.OutcomeCode)
	}
	if lease, err := s.RenewSandbox(ctx, live.ID, "tok", ttl, time.Now()); err != nil || !lease.CloseRequested ||
		lease.CloseCode != agents.SandboxOutcomeOperatorClosed {
		t.Fatalf("renew = %+v, %v; want the close requested with the operator reason", lease, err)
	}
	if again, err := s.CloseAccountSandboxes(ctx, account, agents.SandboxOutcomeOperatorClosed, "again"); err != nil || len(again) != 0 {
		t.Fatalf("second close = %+v, %v; want nothing left", again, err)
	}
	if _, _, _, err := s.ExpireSandboxLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Sandbox(ctx, account, paused.ID); got.State != agents.SandboxClosed || got.OutcomeCode != agents.SandboxOutcomeOperatorClosed {
		t.Fatalf("paused session = %s %q, want closed by the operator", got.State, got.OutcomeCode)
	}
}

// adr: 20261214155209 amendment 1, decision 2 — an account suspended for a
// used-up Free allowance has its queued sessions closed, its running ones
// asked to close, and its running persistent ones asked to pause; paused
// sessions stay.
func TestStopAccountSandboxesForAllowance(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	// One running session that keeps nothing and one persistent.
	running := map[string]agents.Sandbox{}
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
		running[kind] = sb
	}
	live, kept := running["ephemeral"], running["persistent"]
	queued := admitSandbox(t, s, agents.SandboxAdmission{})
	paused := admitSandbox(t, s, agents.SandboxAdmission{})
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='paused', kind='persistent', paused_at=now() WHERE id=$1`, paused.ID); err != nil {
		t.Fatal(err)
	}

	if got, err := s.FreeQuotaSuspendedAccountsWithRunningSandboxes(ctx, 10); err != nil || len(got) != 0 {
		t.Fatalf("active account listed: %v, %v", got, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE accounts SET status='suspended', suspended_reason='free_quota' WHERE id=$1`, account); err != nil {
		t.Fatal(err)
	}
	if got, err := s.FreeQuotaSuspendedAccountsWithRunningSandboxes(ctx, 10); err != nil || len(got) != 1 || got[0] != account {
		t.Fatalf("suspended accounts = %v, %v; want the account", got, err)
	}
	if refs, err := s.StopAccountSandboxesForAllowance(ctx, "not-a-uuid", "stopped"); err != nil || len(refs) != 0 {
		t.Fatalf("bad id = %+v, %v", refs, err)
	}
	refs, err := s.StopAccountSandboxesForAllowance(ctx, account, "allowance used up")
	if err != nil || len(refs) != 3 {
		t.Fatalf("stopped = %+v, %v; want the queued, running and persistent sessions", refs, err)
	}
	if got, _ := s.Sandbox(ctx, account, queued.ID); got.State != agents.SandboxClosed || got.OutcomeCode != agents.SandboxOutcomeAllowanceExhausted {
		t.Fatalf("queued session = %s %q, want closed for the allowance", got.State, got.OutcomeCode)
	}
	if lease, err := s.RenewSandbox(ctx, live.ID, "tok-"+live.ID, ttl, time.Now()); err != nil || !lease.CloseRequested ||
		lease.CloseCode != agents.SandboxOutcomeAllowanceExhausted {
		t.Fatalf("renew = %+v, %v; want the close requested for the allowance", lease, err)
	}
	var pauseAsked, closeAsked bool
	if err := pool.QueryRow(ctx, `SELECT pause_requested_at IS NOT NULL, close_requested_at IS NOT NULL FROM sandbox_sessions WHERE id=$1`,
		kept.ID).Scan(&pauseAsked, &closeAsked); err != nil || !pauseAsked || closeAsked {
		t.Fatalf("persistent session pause asked %v, close asked %v, %v; want a pause and no close", pauseAsked, closeAsked, err)
	}
	if got, _ := s.Sandbox(ctx, account, paused.ID); got.State != agents.SandboxPaused || got.CloseRequestedAt != nil {
		t.Fatalf("paused session = %s, close requested %v; want it left paused", got.State, got.CloseRequestedAt)
	}
	if got, err := s.FreeQuotaSuspendedAccountsWithRunningSandboxes(ctx, 10); err != nil || len(got) != 0 {
		t.Fatalf("after the stop = %v, %v; want nothing left to stop", got, err)
	}
	if again, err := s.StopAccountSandboxesForAllowance(ctx, account, "again"); err != nil || len(again) != 0 {
		t.Fatalf("second stop = %+v, %v; want nothing left", again, err)
	}
}

// adr: 20261224160500 — an account that is suspended, held for abuse or
// waiting for deletion has its queued sessions closed, its running ones asked
// to close and its running persistent ones asked to pause; a session queued
// later does not start until the account may run again.
func TestStopSandboxesOfBlockedAccounts(t *testing.T) {
	for name, tc := range map[string]struct {
		block, reason string
	}{
		"suspended":               {`UPDATE accounts SET status='suspended'`, agents.SandboxOutcomeAccountSuspended},
		"abuse hold":              {`UPDATE accounts SET abuse_hold_at=now()`, agents.SandboxOutcomeAccountHeld},
		"hold while suspended":    {`UPDATE accounts SET status='suspended', suspended_reason='free_quota', abuse_hold_at=now()`, agents.SandboxOutcomeAccountHeld},
		"waiting for deletion":    {`UPDATE accounts SET status='deleted_pending'`, agents.SandboxOutcomeAccountDeleted},
		"organization suspended":  {`INSERT INTO orgs (id, status) SELECT id, 'suspended' FROM accounts`, agents.SandboxOutcomeAccountSuspended},
		"organization on hold":    {`INSERT INTO orgs (id, abuse_hold_at) SELECT id, now() FROM accounts`, agents.SandboxOutcomeAccountHeld},
		"organization in removal": {`INSERT INTO orgs (id, deleted_pending) SELECT id, true FROM accounts`, agents.SandboxOutcomeAccountDeleted},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			pool, s := agentdFixture(t)
			running := map[string]agents.Sandbox{}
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
				running[kind] = sb
			}
			queued := admitSandbox(t, s, agents.SandboxAdmission{})
			if got, err := s.BlockedAccountsWithRunningSandboxes(ctx, 10); err != nil || len(got) != 0 {
				t.Fatalf("active account listed: %v, %v", got, err)
			}

			if _, err := pool.Exec(ctx, tc.block); err != nil {
				t.Fatal(err)
			}
			if claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok-blocked", ttl, maxLive(5)); err != nil || found {
				t.Fatalf("claimed %s of a blocked account: %v", claim.ID, err)
			}
			got, err := s.BlockedAccountsWithRunningSandboxes(ctx, 10)
			if err != nil || len(got) != 1 || got[0] != (agents.BlockedSandboxAccount{AccountID: account, Reason: tc.reason}) {
				t.Fatalf("blocked accounts = %+v, %v; want the account for %s", got, err, tc.reason)
			}
			refs, err := s.StopAccountSandboxes(ctx, account, tc.reason, "stopped")
			if err != nil || len(refs) != 3 {
				t.Fatalf("stopped = %+v, %v; want the queued, running and persistent sessions", refs, err)
			}
			if got, _ := s.Sandbox(ctx, account, queued.ID); got.State != agents.SandboxClosed || got.OutcomeCode != tc.reason {
				t.Fatalf("queued session = %s %q, want closed for %s", got.State, got.OutcomeCode, tc.reason)
			}
			live := running["ephemeral"].ID
			if lease, err := s.RenewSandbox(ctx, live, "tok-"+live, ttl, time.Now()); err != nil || !lease.CloseRequested || lease.CloseCode != tc.reason {
				t.Fatalf("renew = %+v, %v; want the close requested for %s", lease, err, tc.reason)
			}
			kept := running["persistent"].ID
			if lease, err := s.RenewSandbox(ctx, kept, "tok-"+kept, ttl, time.Now()); err != nil || lease.CloseRequested || !lease.PauseRequested {
				t.Fatalf("renew = %+v, %v; want the persistent session asked to pause", lease, err)
			}
			if got, err := s.BlockedAccountsWithRunningSandboxes(ctx, 10); err != nil || len(got) != 0 {
				t.Fatalf("after the stop = %v, %v; want nothing left to stop", got, err)
			}
		})
	}
}

// A Free account stopped for its allowance is the allowance pass's.
func TestBlockedAccountsLeaveTheAllowanceStop(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	admitSandbox(t, s, agents.SandboxAdmission{})
	if _, err := pool.Exec(ctx, `UPDATE accounts SET status='suspended', suspended_reason='free_quota'`); err != nil {
		t.Fatal(err)
	}
	if got, err := s.BlockedAccountsWithRunningSandboxes(ctx, 10); err != nil || len(got) != 0 {
		t.Fatalf("blocked accounts = %v, %v; want none", got, err)
	}
	if claim, found, err := s.ClaimSandbox(ctx, "agentd", "tok", ttl, maxLive(5)); err != nil || found {
		t.Fatalf("claimed %s of a suspended account: %v", claim.ID, err)
	}
}

// adr: 20261214155209 — amendment 4: an account whose month reached its
// spend cap is listed while a session of it is queued or running, and its
// sessions stop as a blocked account's do. A hold for another month, or for
// a cap the customer has changed since, stops nothing.
func TestStopSandboxesAtTheSpendCap(t *testing.T) {
	const thisMonth = `date_trunc('month', timezone('UTC', now()))::date`
	for name, tc := range map[string]struct {
		setup string
		want  bool
	}{
		"stored cap reached": {`UPDATE accounts SET overage_cap_cents=500;
			INSERT INTO account_spend_cap_holds (account_id, month, cap_cents, observed_cents) SELECT id, ` + thisMonth + `, 500, 512 FROM accounts`, true},
		"plan default cap reached": {`INSERT INTO account_spend_cap_holds (account_id, month, cap_cents, observed_cents)
			SELECT id, ` + thisMonth + `, ` + strconv.FormatInt(proDefaultCap(t), 10) + `, ` + strconv.FormatInt(proDefaultCap(t), 10) + ` FROM accounts`, true},
		"zero cap pauses": {`UPDATE accounts SET overage_cap_cents=0;
			INSERT INTO account_spend_cap_holds (account_id, month, cap_cents, observed_cents) SELECT id, ` + thisMonth + `, 0, 0 FROM accounts`, true},
		"organization at its cap": {`INSERT INTO orgs (id, overage_cap_cents) SELECT id, 700 FROM accounts;
			INSERT INTO account_spend_cap_holds (account_id, month, cap_cents, observed_cents) SELECT id, ` + thisMonth + `, 700, 700 FROM orgs`, true},
		"cap raised since the hold": {`UPDATE accounts SET overage_cap_cents=900;
			INSERT INTO account_spend_cap_holds (account_id, month, cap_cents, observed_cents) SELECT id, ` + thisMonth + `, 500, 512 FROM accounts`, false},
		"last month's hold": {`UPDATE accounts SET overage_cap_cents=500;
			INSERT INTO account_spend_cap_holds (account_id, month, cap_cents, observed_cents)
			SELECT id, (` + thisMonth + ` - interval '1 month')::date, 500, 512 FROM accounts`, false},
		"no hold": {`UPDATE accounts SET overage_cap_cents=500`, false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			pool, s := agentdFixture(t)
			running := map[string]agents.Sandbox{}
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
				running[kind] = sb
			}
			queued := admitSandbox(t, s, agents.SandboxAdmission{})
			if got, err := s.SpendCapReachedAccountsWithRunningSandboxes(ctx, 10); err != nil || len(got) != 0 {
				t.Fatalf("account under its cap listed: %v, %v", got, err)
			}
			if _, err := pool.Exec(ctx, tc.setup); err != nil {
				t.Fatal(err)
			}
			got, err := s.SpendCapReachedAccountsWithRunningSandboxes(ctx, 10)
			if err != nil {
				t.Fatal(err)
			}
			reached, ok, err := s.AccountSpendCapReached(ctx, account)
			if err != nil || ok != tc.want {
				t.Fatalf("spend cap reached = %+v, %v, %v; want %v", reached, ok, err, tc.want)
			}
			if !tc.want {
				if len(got) != 0 {
					t.Fatalf("listed %+v, want no account", got)
				}
				return
			}
			if len(got) != 1 || got[0] != reached || reached.AccountID != account || reached.ObservedCents < reached.CapCents {
				t.Fatalf("listed %+v, read %+v; want the account with its cap and spend", got, reached)
			}
			refs, err := s.StopAccountSandboxes(ctx, account, agents.SandboxOutcomeSpendCapReached, "stopped")
			if err != nil || len(refs) != 3 {
				t.Fatalf("stopped = %+v, %v; want the queued, running and persistent sessions", refs, err)
			}
			if got, _ := s.Sandbox(ctx, account, queued.ID); got.State != agents.SandboxClosed || got.OutcomeCode != agents.SandboxOutcomeSpendCapReached {
				t.Fatalf("queued session = %s %q, want closed for the spend cap", got.State, got.OutcomeCode)
			}
			live := running["ephemeral"].ID
			if lease, err := s.RenewSandbox(ctx, live, "tok-"+live, ttl, time.Now()); err != nil || !lease.CloseRequested ||
				lease.CloseCode != agents.SandboxOutcomeSpendCapReached {
				t.Fatalf("renew = %+v, %v; want the close requested for the spend cap", lease, err)
			}
			kept := running["persistent"].ID
			if lease, err := s.RenewSandbox(ctx, kept, "tok-"+kept, ttl, time.Now()); err != nil || lease.CloseRequested || !lease.PauseRequested || lease.PauseCutsCalls {
				t.Fatalf("renew = %+v, %v; want the persistent session asked to pause, waiting for its calls", lease, err)
			}
			if got, err := s.SpendCapReachedAccountsWithRunningSandboxes(ctx, 10); err != nil || len(got) != 0 {
				t.Fatalf("after the stop = %v, %v; want nothing left to stop", got, err)
			}
		})
	}
}

// proDefaultCap is the cap a Pro account without a stored one is held to.
func proDefaultCap(t *testing.T) int64 {
	t.Helper()
	capCents, ok := state.EffectiveOverageCapCents(api.PlanPro, nil)
	if !ok {
		t.Fatal("Pro has no default spend cap")
	}
	return capCents
}

// adr: 20261214155209 — amendment 4: an account at its spend cap admits no
// agent run; a run its dedupe key already holds is still answered.
func TestAdmitRunRefusedAtTheSpendCap(t *testing.T) {
	ctx := context.Background()
	pool, s := agentdFixture(t)
	first := admit(t, s, agents.Admission{DedupeKey: "before-the-cap", Limits: roomy})
	if _, err := pool.Exec(ctx, `UPDATE accounts SET overage_cap_cents=500;
		INSERT INTO account_spend_cap_holds (account_id, month, cap_cents, observed_cents)
		SELECT id, date_trunc('month', timezone('UTC', now()))::date, 500, 512 FROM accounts`); err != nil {
		t.Fatal(err)
	}
	_, _, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", Limits: roomy})
	var refused *agents.SpendCapError
	if !errors.As(err, &refused) || refused.CapCents != 500 || refused.ObservedCents != 512 {
		t.Fatalf("admit at the cap = %v, want the spend cap refusal with 500 and 512", err)
	}
	again, existing, err := s.AdmitRun(ctx, agents.Admission{AccountID: account, Agent: "triage", Trigger: "api", DedupeKey: "before-the-cap", Limits: roomy})
	if err != nil || !existing || again.ID != first.ID {
		t.Fatalf("deduped admit at the cap = %s, %v, %v; want the first run", again.ID, existing, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE accounts SET overage_cap_cents=5000`); err != nil {
		t.Fatal(err)
	}
	admit(t, s, agents.Admission{Limits: roomy})
}
