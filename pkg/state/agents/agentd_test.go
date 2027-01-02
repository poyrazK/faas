// adr: 20261027090010, 20261027090014
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const ttl = 30 * time.Second

func maxLive(limit int) func(string) int { return func(string) int { return limit } }

func agentdFixture(t *testing.T) (*pgxpool.Pool, *agents.Store) {
	t.Helper()
	pool := open(t)
	s := agents.New(pool)
	if _, _, err := s.CreateAgent(context.Background(), account, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	return pool, s
}

func TestClaimLifecycle(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	prompt := "look at PR 7"
	run := admit(t, s, agents.Admission{Prompt: &prompt, Inputs: json.RawMessage(`{"pr":7}`)})

	claim, found, err := s.ClaimRun(ctx, "agentd-1", "tok-1", ttl, maxLive(5))
	if err != nil || !found || claim.RunID != run.ID {
		t.Fatalf("claim %+v %v %v", claim, found, err)
	}
	var inputs map[string]int
	if claim.Plan != "pro" || claim.Harness.Preset != "codex" || claim.Template == "" || *claim.Prompt != prompt ||
		json.Unmarshal(claim.Inputs, &inputs) != nil || inputs["pr"] != 7 || claim.TimeoutSec != 300 {
		t.Fatalf("claim fields %+v", claim)
	}
	if _, found, _ := s.ClaimRun(ctx, "agentd-2", "tok-2", ttl, maxLive(5)); found {
		t.Fatal("a claimed run was claimed twice")
	}
	if got, _ := s.Run(ctx, account, run.ID); got.State != agents.StateStarting {
		t.Fatalf("state %s", got.State)
	}
	if err := s.MarkRunning(ctx, run.ID, "tok-wrong", "node", "inst", 1000); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a wrong token moved the run: %v", err)
	}
	if err := s.MarkRunning(ctx, run.ID, "tok-1", "agents-1", "agent-"+run.ID, 0); err == nil {
		t.Fatal("a run became running without a spend cap")
	}
	if err := s.MarkRunning(ctx, run.ID, "tok-1", "agents-1", "agent-"+run.ID, 200_000); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordBoot(ctx, run.ID, "tok-1", 900*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := s.Requeue(ctx, run.ID, "tok-1"); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a running run went back to the queue: %v", err)
	}
	if cancel, err := s.Renew(ctx, run.ID, "tok-1", ttl); err != nil || cancel {
		t.Fatalf("renew %v %v", cancel, err)
	}
	if _, err := s.CancelRun(ctx, account, run.ID); err != nil {
		t.Fatal(err)
	}
	if cancel, err := s.Renew(ctx, run.ID, "tok-1", ttl); err != nil || !cancel {
		t.Fatalf("renew after cancel %v %v", cancel, err)
	}
	exit := 0
	if err := s.FinishRun(ctx, account, run.ID, "tok-1", agents.Finish{State: agents.StateSucceeded, ExitCode: &exit,
		Result: json.RawMessage(`{"verdict":"ok"}`), Files: []agents.OutputFile{{Name: "a.md", Size: 1, SHA256: "sha256:x"}},
		LogTail: "done", LogTruncated: true}); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishRun(ctx, account, run.ID, "tok-1", agents.Finish{State: agents.StateFailed}); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a finished run finished twice: %v", err)
	}
	got, _ := s.Run(ctx, account, run.ID)
	if got.State != agents.StateSucceeded || got.FinishedAt == nil {
		t.Fatalf("finished run %+v", got)
	}
	out, err := s.RunOutputs(ctx, account, run.ID)
	if err != nil || len(out.Files) != 1 || out.LogTail != "done" || !out.LogTruncated {
		t.Fatalf("outputs %+v %v", out, err)
	}
	var verdict map[string]string
	if json.Unmarshal(out.Result, &verdict) != nil || verdict["verdict"] != "ok" {
		t.Fatalf("result %s", out.Result)
	}
	var token *string
	if err := pool.QueryRow(ctx, `SELECT lease_token FROM agent_runs WHERE id=$1`, run.ID).Scan(&token); err != nil || token != nil {
		t.Fatalf("lease kept after finish: %v %v", token, err)
	}
	if _, err := s.RunOutputs(ctx, other, run.ID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account read the outputs: %v", err)
	}
}

func TestClaimRespectsAccountConcurrency(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	for range 3 {
		admit(t, s, agents.Admission{})
	}
	claimed := 0
	for i := range 3 {
		if _, found, err := s.ClaimRun(ctx, "agentd", "tok-"+string(rune('a'+i)), ttl, maxLive(2)); err != nil {
			t.Fatal(err)
		} else if found {
			claimed++
		}
	}
	if claimed != 2 {
		t.Fatalf("claimed %d runs with a limit of 2", claimed)
	}
	if _, found, _ := s.ClaimRun(ctx, "agentd", "tok-z", ttl, maxLive(0)); found {
		t.Fatal("a plan with no agent runs was claimed")
	}
}

// secondAccount adds an account with its own triage agent.
func secondAccount(t *testing.T, pool *pgxpool.Pool, s *agents.Store) string {
	t.Helper()
	id := uuid.NewString()
	if _, err := pool.Exec(context.Background(), `INSERT INTO accounts (id, plan) VALUES ($1, 'pro')`, id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateAgent(context.Background(), id, "triage", "", spec(), 10); err != nil {
		t.Fatal(err)
	}
	return id
}

// Agent service review 2026-12-24: the claim looked at the 64 oldest queued
// runs, so an account at its limit with that many queued hid everyone else's.
func TestClaimPassesAnAccountsBacklog(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	other := secondAccount(t, pool, s)
	limits := roomy
	limits.QueuedMax, limits.RunsPerDay = 1000, 1000
	var busy []string
	for range 70 {
		busy = append(busy, admit(t, s, agents.Admission{Limits: limits}).ID)
	}
	waiting := admit(t, s, agents.Admission{AccountID: other}).ID

	// The accounts take turns: the longest wait first, then the account with
	// no started run, then the first account's next run in its own order.
	for i, want := range []string{busy[0], waiting, busy[1]} {
		claim, found, err := s.ClaimRun(ctx, "agentd", "tok-"+want, ttl, maxLive(2))
		if err != nil || !found || claim.RunID != want {
			t.Fatalf("claim %d: %s %v %v, want %s", i, claim.RunID, found, err, want)
		}
	}
	late := admit(t, s, agents.Admission{AccountID: other}).ID
	if claim, found, err := s.ClaimRun(ctx, "agentd", "tok-late", ttl, maxLive(2)); err != nil || !found || claim.RunID != late {
		t.Fatalf("claim behind a full account's backlog: %s %v %v", claim.RunID, found, err)
	}
	if claim, found, err := s.ClaimRun(ctx, "agentd", "tok-none", ttl, maxLive(2)); err != nil || found {
		t.Fatalf("claimed %s past both accounts' limits: %v", claim.RunID, err)
	}
}

// A run no node has room for waits before its next try. Its account waits
// with it, and the other accounts' runs are claimed meanwhile.
func TestRequeuedRunLetsOtherAccountsPass(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	other := secondAccount(t, pool, s)
	large, next := admit(t, s, agents.Admission{}).ID, admit(t, s, agents.Admission{}).ID
	small := admit(t, s, agents.Admission{AccountID: other}).ID
	if claim, _, err := s.ClaimRun(ctx, "agentd", "tok-1", ttl, maxLive(5)); err != nil || claim.RunID != large {
		t.Fatalf("first claim %s %v", claim.RunID, err)
	}
	if err := s.Requeue(ctx, large, "tok-1"); err != nil {
		t.Fatal(err)
	}
	if claim, _, err := s.ClaimRun(ctx, "agentd", "tok-2", ttl, maxLive(5)); err != nil || claim.RunID != small {
		t.Fatalf("claim after a requeue %s %v, want the other account's run", claim.RunID, err)
	}
	if claim, found, err := s.ClaimRun(ctx, "agentd", "tok-3", ttl, maxLive(5)); err != nil || found {
		t.Fatalf("claimed %s before the requeued run's next try: %v", claim.RunID, err)
	}
	retryNow(t, pool)
	for _, want := range []string{large, next} {
		if claim, _, err := s.ClaimRun(ctx, "agentd", "tok-"+want, ttl, maxLive(5)); err != nil || claim.RunID != want {
			t.Fatalf("claim after the wait %s %v, want %s", claim.RunID, err, want)
		}
	}
}

// A run asked to cancel while it waits in the queue, as when its issue is
// erased, is claimed at once: the claim is what ends it.
func TestCancelRequestedRunSkipsTheRetryWait(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	run := admit(t, s, agents.Admission{}).ID
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET cancel_requested_at=now(), updated_at=now()+interval '1 second' WHERE id=$1`, run); err != nil {
		t.Fatal(err)
	}
	if claim, found, err := s.ClaimRun(ctx, "agentd", "tok-1", ttl, maxLive(5)); err != nil || !found || claim.RunID != run || !claim.CancelRequested {
		t.Fatalf("claim %+v %v %v, want the run asked to cancel", claim, found, err)
	}
}

// adr: 20261224160500 — no run of a blocked account starts, however many are
// queued, and other accounts' runs do. A run asked to cancel is still claimed,
// because the claim ends it. Lifting the block starts them again.
func TestClaimSkipsBlockedAccounts(t *testing.T) {
	for name, block := range map[string]string{
		"held":              `UPDATE accounts SET abuse_hold_at=now() WHERE id=$1`,
		"suspended":         `UPDATE accounts SET status='suspended' WHERE id=$1`,
		"deleted":           `UPDATE accounts SET status='deleted_pending' WHERE id=$1`,
		"held organization": `INSERT INTO orgs (id, abuse_hold_at) VALUES ($1, now())`,
	} {
		t.Run(name, func(t *testing.T) {
			pool, s := agentdFixture(t)
			ctx := context.Background()
			other := secondAccount(t, pool, s)
			run := admit(t, s, agents.Admission{}).ID
			theirs := admit(t, s, agents.Admission{AccountID: other}).ID
			if _, err := pool.Exec(ctx, block, account); err != nil {
				t.Fatal(err)
			}
			if claim, found, err := s.ClaimRun(ctx, "agentd", "tok-1", ttl, maxLive(5)); err != nil || !found || claim.RunID != theirs {
				t.Fatalf("claim = %s %v %v, want the other account's run", claim.RunID, found, err)
			}
			if claim, found, err := s.ClaimRun(ctx, "agentd", "tok-2", ttl, maxLive(5)); err != nil || found {
				t.Fatalf("claimed %s of a blocked account: %v", claim.RunID, err)
			}
			if _, err := pool.Exec(ctx, `UPDATE agent_runs SET cancel_requested_at=now() WHERE id=$1`, run); err != nil {
				t.Fatal(err)
			}
			if claim, found, err := s.ClaimRun(ctx, "agentd", "tok-3", ttl, maxLive(5)); err != nil || !found || claim.RunID != run || !claim.CancelRequested {
				t.Fatalf("claim = %+v %v %v, want the cancelled run", claim, found, err)
			}
			next := admit(t, s, agents.Admission{}).ID
			if _, err := pool.Exec(ctx, `UPDATE accounts SET abuse_hold_at=NULL, status='active'`); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `DELETE FROM orgs`); err != nil {
				t.Fatal(err)
			}
			if claim, found, err := s.ClaimRun(ctx, "agentd", "tok-4", ttl, maxLive(5)); err != nil || !found || claim.RunID != next {
				t.Fatalf("claim = %s %v %v, want the unblocked account's run", claim.RunID, found, err)
			}
		})
	}
}

// retryNow ends the wait of every run that went back to the queue.
func retryNow(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE agent_runs SET updated_at = queued_at WHERE state='queued'`); err != nil {
		t.Fatal(err)
	}
}

// A replica's share passes over an account at it, whatever its plan allows,
// and does not count the account's sandboxes.
func TestClaimSharedLeavesASlot(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	other := secondAccount(t, pool, s)
	for range 4 {
		admit(t, s, agents.Admission{})
	}
	theirs := admit(t, s, agents.Admission{AccountID: other}).ID
	claim := func(token string) (string, bool) {
		t.Helper()
		c, found, err := s.ClaimRunShared(ctx, "agentd", token, ttl, maxLive(20), 1)
		if err != nil {
			t.Fatal(err)
		}
		return c.RunID, found
	}
	if _, found := claim("tok-1"); !found {
		t.Fatal("the first run was not claimed")
	}
	if id, found := claim("tok-2"); !found || id != theirs {
		t.Fatalf("claimed %s %v, want the other account's run", id, found)
	}
	if id, found := claim("tok-3"); found {
		t.Fatalf("claimed %s past the replica's share", id)
	}
	if _, found, err := s.ClaimRun(ctx, "agentd", "tok-4", ttl, maxLive(20)); err != nil || !found {
		t.Fatalf("without a share the plan is the limit: %v %v", found, err)
	}
}

func TestRequeueAndExpiry(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	starting := admit(t, s, agents.Admission{})
	running := admit(t, s, agents.Admission{})
	requeued := admit(t, s, agents.Admission{})
	for i, want := range []string{starting.ID, running.ID, requeued.ID} {
		claim, found, err := s.ClaimRun(ctx, "agentd", "tok-"+want, ttl, maxLive(5))
		if err != nil || !found || claim.RunID != want {
			t.Fatalf("claim %d: %+v %v %v", i, claim, found, err)
		}
	}
	if err := s.MarkRunning(ctx, running.ID, "tok-"+running.ID, "agents-1", "agent-x", 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.Requeue(ctx, requeued.ID, "tok-"+requeued.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Run(ctx, account, requeued.ID); got.State != agents.StateQueued || got.StartedAt != nil {
		t.Fatalf("requeued run %+v", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET lease_expires_at = now() - interval '1 second' WHERE lease_token IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	expired, err := s.ExpireLeases(ctx, 1)
	if err != nil || expired != (agents.Expired{Requeued: 1, Failed: 1}) {
		t.Fatalf("expire %+v %v", expired, err)
	}
	if got, _ := s.Run(ctx, account, starting.ID); got.State != agents.StateQueued {
		t.Fatalf("expired starting run %s", got.State)
	}
	if got, _ := s.Run(ctx, account, running.ID); got.State != agents.StateFailed || got.OutcomeCode != "lease_lost" {
		t.Fatalf("expired running run %+v", got)
	}
	if _, err := s.Renew(ctx, running.ID, "tok-"+running.ID, ttl); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("renew after expiry: %v", err)
	}
}

// adr: 20261222164500 — a suspended tenant's queued run never starts and is
// cancelled; the other runs are not touched.
func TestSuspendedTenantRunsAreCancelled(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const gone = "5b0c7a7e-9d11-4a53-8a0e-3f6c1b2d4e90"
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants (id, account_id, status) VALUES ($1, $2, 'active')`, gone, account); err != nil {
		t.Fatal(err)
	}
	suspended := admit(t, s, agents.Admission{TenantID: gone})
	kept := admit(t, s, agents.Admission{})
	if n, err := s.CancelSuspendedTenantRuns(ctx); err != nil || n != 0 {
		t.Fatalf("an active tenant's run was cancelled: %d %v", n, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE platform_tenants SET status = 'suspended' WHERE id = $1`, gone); err != nil {
		t.Fatal(err)
	}
	if claim, found, err := s.ClaimRun(ctx, "agentd", "tok-1", ttl, maxLive(5)); err != nil || !found || claim.RunID != kept.ID {
		t.Fatalf("claim %+v %v %v, want the run without a tenant", claim, found, err)
	}
	if n, err := s.CancelSuspendedTenantRuns(ctx); err != nil || n != 1 {
		t.Fatalf("cancelled %d %v", n, err)
	}
	if got, _ := s.Run(ctx, account, suspended.ID); got.State != agents.StateCancelled || got.OutcomeCode != "tenant_suspended" {
		t.Fatalf("suspended tenant's run %+v", got)
	}
	if got, _ := s.Run(ctx, account, kept.ID); got.State != agents.StateStarting {
		t.Fatalf("other run %s", got.State)
	}
}

// The queue stats count every queued run and the oldest one's wait, and a
// claim carries when its run was queued.
func TestQueueStats(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	if queued, oldest, err := s.QueueStats(ctx); err != nil || queued != 0 || oldest != 0 {
		t.Fatalf("empty queue %d %v %v", queued, oldest, err)
	}
	first := admit(t, s, agents.Admission{})
	admit(t, s, agents.Admission{})
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET queued_at = now() - interval '90 seconds', updated_at = now() - interval '90 seconds' WHERE id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	queued, oldest, err := s.QueueStats(ctx)
	if err != nil || queued != 2 || oldest < 90*time.Second || oldest > 2*time.Minute {
		t.Fatalf("queue %d %v %v", queued, oldest, err)
	}
	claim, found, err := s.ClaimRun(ctx, "agentd", "tok-1", ttl, maxLive(5))
	if err != nil || !found || claim.RunID != first.ID || time.Since(claim.QueuedAt) < 90*time.Second {
		t.Fatalf("claim %+v %v %v", claim, found, err)
	}
	if queued, _, err := s.QueueStats(ctx); err != nil || queued != 1 {
		t.Fatalf("after a claim %d %v", queued, err)
	}
}

// A version names only the account's enabled customer AI integrations, one
// per provider, and a claim carries them with the version's spend cap.
func TestVersionModelIntegrations(t *testing.T) {
	pool := open(t)
	s := agents.New(pool)
	ctx := context.Background()
	openai, anthropic, disabled, foreignID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO outbound_integrations (id, account_id, enabled, owner_kind, ai_provider) VALUES
		($1, $5, true, 'customer', 'openai'), ($2, $5, true, 'customer', 'anthropic'),
		($3, $5, false, 'customer', 'openai'), ($4, $6, true, 'customer', 'openai')`,
		openai, anthropic, disabled, foreignID, account, other); err != nil {
		t.Fatal(err)
	}
	withIntegration := func(id string) agents.VersionSpec {
		v := spec()
		v.Integrations, v.AIBudgetMillicents = map[string]string{"openai": id}, 75_000
		return v
	}
	for name, id := range map[string]string{"wrong provider": anthropic, "disabled": disabled, "another account's": foreignID, "unknown": uuid.NewString()} {
		var invalid *agents.IntegrationError
		if _, _, err := s.CreateAgent(ctx, account, "bad", "", withIntegration(id), 10); !errors.As(err, &invalid) || invalid.Provider != "openai" {
			t.Errorf("%s integration: %v", name, err)
		}
	}
	_, version, err := s.CreateAgent(ctx, account, "triage", "", withIntegration(openai), 10)
	if err != nil || version.Integrations["openai"] != openai || version.AIBudgetMillicents != 75_000 {
		t.Fatalf("version %+v %v", version, err)
	}
	run := admit(t, s, agents.Admission{})
	claim, found, err := s.ClaimRun(ctx, "agentd-1", "tok-1", ttl, maxLive(5))
	if err != nil || !found || claim.RunID != run.ID || claim.Integrations["openai"] != openai || claim.AIBudgetMillicents != 75_000 {
		t.Fatalf("claim %+v %v %v", claim, found, err)
	}
}

// A checkout is fixed to the account's named or most recent installation at
// admission, and refused when there is none.
func TestAdmitCheckout(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	const commit = "0123456789abcdef0123456789abcdef01234567"
	if _, err := admitErr(s, agents.Admission{Checkout: &agents.Checkout{Repository: "acme/app", Commit: commit}}); !errors.Is(err, agents.ErrCheckoutUnavailable) {
		t.Fatalf("no installation: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id, sealed_at) VALUES
		($1, 7, now() - interval '1 day'), ($1, 8, now()), ($2, 9, now())`, account, other); err != nil {
		t.Fatal(err)
	}
	latest := admit(t, s, agents.Admission{Checkout: &agents.Checkout{Repository: "acme/app", Commit: commit}})
	named := admit(t, s, agents.Admission{Checkout: &agents.Checkout{Repository: "acme/app", Commit: commit, InstallationID: 7}})
	if latest.Checkout == nil || latest.Checkout.InstallationID != 8 || named.Checkout.InstallationID != 7 || named.Checkout.Commit != commit {
		t.Fatalf("checkouts %+v %+v", latest.Checkout, named.Checkout)
	}
	if _, err := admitErr(s, agents.Admission{Checkout: &agents.Checkout{Repository: "acme/app", Commit: commit, InstallationID: 9}}); !errors.Is(err, agents.ErrCheckoutUnavailable) {
		t.Fatalf("another account's installation: %v", err)
	}
	claim, found, err := s.ClaimRun(ctx, "agentd-1", "tok-1", ttl, maxLive(5))
	if err != nil || !found || claim.Checkout == nil || claim.Checkout.Repository != "acme/app" {
		t.Fatalf("claim %+v %v %v", claim, found, err)
	}
}

// adr: 20261231160000 §1 — only the holder of a starting run's lease fixes
// its commit, once.
func TestPinCheckout(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	head, later := strings.Repeat("a", 40), strings.Repeat("b", 40)
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id, sealed_at) VALUES ($1, 7, now())`, account); err != nil {
		t.Fatal(err)
	}
	run := admit(t, s, agents.Admission{Checkout: &agents.Checkout{Repository: "acme/app", Branch: "main"}})
	claim, found, err := s.ClaimRun(ctx, "agentd-1", "tok-1", ttl, maxLive(5))
	if err != nil || !found || claim.Checkout == nil || claim.Checkout.Branch != "main" || claim.Checkout.Commit != "" {
		t.Fatalf("claim %+v %v %v", claim.Checkout, found, err)
	}
	if _, err := s.PinCheckout(ctx, run.ID, "tok-2", head); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("another replica: %v", err)
	}
	if got, err := s.PinCheckout(ctx, run.ID, "tok-1", head); err != nil || got != head {
		t.Fatalf("pin %q %v", got, err)
	}
	if _, err := s.PinCheckout(ctx, run.ID, "tok-1", later); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("second pin: %v", err)
	}
	if got := runState(t, s, run.ID); got.Checkout.Commit != head || got.Checkout.Branch != "main" {
		t.Fatalf("run %+v", got.Checkout)
	}
}

// A run may name one of the account's live agent contexts; the row lands in
// the admitting transaction and travels on the run and its claim.
func TestAdmitRunContext(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	if _, err := admitErr(s, agents.Admission{Context: &agents.RunContext{Name: "shop"}}); !errors.Is(err, agents.ErrContextUnavailable) {
		t.Fatalf("no context: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_contexts (account_id, name, deleted_at) VALUES
		($1, 'shop', NULL), ($1, 'gone', now()), ($2, 'theirs', NULL)`, account, other); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gone", "theirs"} {
		if _, err := admitErr(s, agents.Admission{Context: &agents.RunContext{Name: name}}); !errors.Is(err, agents.ErrContextUnavailable) {
			t.Fatalf("context %s: %v", name, err)
		}
	}
	var runs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_runs`).Scan(&runs); err != nil || runs != 0 {
		t.Fatalf("a refused admission left %d runs: %v", runs, err)
	}
	run := admit(t, s, agents.Admission{Context: &agents.RunContext{Name: "shop", Version: 3}})
	if run.Context == nil || *run.Context != (agents.RunContext{Name: "shop", Version: 3}) {
		t.Fatalf("run context %+v", run.Context)
	}
	claim, found, err := s.ClaimRun(ctx, "agentd-1", "tok-1", ttl, maxLive(5))
	if err != nil || !found || claim.Context == nil || *claim.Context != (agents.RunContext{Name: "shop", Version: 3}) {
		t.Fatalf("claim %+v %v %v", claim.Context, found, err)
	}
	plain := admit(t, s, agents.Admission{})
	if plain.Context != nil {
		t.Fatalf("a run without a context got %+v", plain.Context)
	}
}

func admitErr(s *agents.Store, a agents.Admission) (agents.Run, error) {
	a.AccountID, a.Agent, a.Trigger, a.Limits = account, "triage", "api", roomy
	run, _, err := s.AdmitRun(context.Background(), a)
	return run, err
}

// Every terminal run is announced once to the account's subscribed account
// receivers, whichever path ended it (ADR-20261027090010 §8).
func TestFinishedRunsAreAnnounced(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	subscribed, other, release := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO app_webhooks (id, account_id, scope, enabled, event_filter) VALUES
		($1, $4, 'account', true, ARRAY['agent_run.finished']), ($2, $5, 'account', true, ARRAY['agent_run.finished']),
		($3, $4, 'account', true, ARRAY['deployment.live'])`, subscribed, other, release, account, other); err != nil {
		t.Fatal(err)
	}
	deliveries := func(runID string) []api.AgentRunFinishedWebhookPayload {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT webhook_id::text, payload FROM app_webhook_deliveries WHERE source_event_id = $1`, runID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []api.AgentRunFinishedWebhookPayload
		for rows.Next() {
			var webhook string
			var body []byte
			if err := rows.Scan(&webhook, &body); err != nil {
				t.Fatal(err)
			}
			if webhook != subscribed {
				t.Fatalf("delivered to %s", webhook)
			}
			var p api.AgentRunFinishedWebhookPayload
			if err := json.Unmarshal(body, &p); err != nil {
				t.Fatal(err)
			}
			out = append(out, p)
		}
		return out
	}
	done := admit(t, s, agents.Admission{})
	if _, _, err := s.ClaimRun(ctx, "agentd-1", "tok-1", ttl, maxLive(5)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkRunning(ctx, done.ID, "tok-1", "agents-1", "agent-x", 1000); err != nil {
		t.Fatal(err)
	}
	exit := 0
	if err := s.FinishRun(ctx, account, done.ID, "tok-1", agents.Finish{State: agents.StateSucceeded, ExitCode: &exit,
		Result: json.RawMessage(`{"verdict":"ok"}`), Files: []agents.OutputFile{{Name: "a.md", Size: 1, SHA256: "sha256:x"}}}); err != nil {
		t.Fatal(err)
	}
	got := deliveries(done.ID)
	var verdict map[string]string
	if len(got) != 1 || got[0].State != agents.StateSucceeded || json.Unmarshal(got[0].Result, &verdict) != nil || verdict["verdict"] != "ok" ||
		len(got[0].Files) != 1 || got[0].Agent != "triage" || got[0].FinishedAt.IsZero() {
		t.Fatalf("succeeded run deliveries %+v", got)
	}

	// A failed run announces its end but delivers nothing it wrote.
	broken := admit(t, s, agents.Admission{})
	if _, _, err := s.ClaimRun(ctx, "agentd-1", "tok-3", ttl, maxLive(5)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkRunning(ctx, broken.ID, "tok-3", "agents-1", "agent-z", 1000); err != nil {
		t.Fatal(err)
	}
	exit = 1
	if err := s.FinishRun(ctx, account, broken.ID, "tok-3", agents.Finish{State: agents.StateFailed, ExitCode: &exit,
		Result: json.RawMessage(`{"verdict":"partial"}`), Files: []agents.OutputFile{{Name: "b.md", Size: 1, SHA256: "sha256:y"}}}); err != nil {
		t.Fatal(err)
	}
	if got := deliveries(broken.ID); len(got) != 1 || got[0].State != agents.StateFailed || got[0].Result != nil ||
		got[0].ResultOmitted || got[0].Files != nil || got[0].ExitCode == nil || *got[0].ExitCode != 1 {
		t.Fatalf("failed run deliveries %+v", got)
	}

	queued := admit(t, s, agents.Admission{})
	if _, err := s.CancelRun(ctx, account, queued.ID); err != nil {
		t.Fatal(err)
	}
	if got := deliveries(queued.ID); len(got) != 1 || got[0].State != agents.StateCancelled {
		t.Fatalf("cancelled-while-queued deliveries %+v", got)
	}

	lost := admit(t, s, agents.Admission{})
	if _, _, err := s.ClaimRun(ctx, "agentd-1", "tok-2", ttl, maxLive(5)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkRunning(ctx, lost.ID, "tok-2", "agents-1", "agent-y", 1000); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET lease_expires_at = now() - interval '1 minute' WHERE id = $1`, lost.ID); err != nil {
		t.Fatal(err)
	}
	if expired, err := s.ExpireLeases(ctx, 1); err != nil || expired.Failed != 1 {
		t.Fatalf("expire %+v %v", expired, err)
	}
	if got := deliveries(lost.ID); len(got) != 1 || got[0].Outcome == nil || got[0].Outcome.Code != "lease_lost" {
		t.Fatalf("lease-lost deliveries %+v", got)
	}
}

// A run's usage is recorded once, only by the replica holding its lease
// while it runs, and reads back only to its own account (ADR-20261027090011).
func TestRecordUsage(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	run := admit(t, s, agents.Admission{})
	if _, found, err := s.ClaimRun(ctx, "agentd-1", "tok-1", ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim %v %v", found, err)
	}
	usage := agents.Usage{Method: 1, Samples: 9, ExpectedSamples: 10, MeasuredMillis: 10_000, PausedMillis: 4_000,
		PrivateMBMillis: 3_000_000, UnpausedPrivateMBMillis: 1_800_000, BillableMBMillis: 1_848_000, PeakPrivateMB: 410, ColdBoot: true}
	if err := s.RecordUsage(ctx, run.ID, "tok-1", usage); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a starting run recorded usage: %v", err)
	}
	if err := s.MarkRunning(ctx, run.ID, "tok-1", "agents-1", "agent-"+run.ID, 200_000); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordUsage(ctx, run.ID, "tok-wrong", usage); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a wrong token recorded usage: %v", err)
	}
	for _, bad := range []agents.Usage{{Method: 0}, {Method: 1, Samples: 2, ExpectedSamples: 1}, {Method: 1, MeasuredMillis: 5, PausedMillis: 6},
		{Method: 1, PrivateMBMillis: 5, UnpausedPrivateMBMillis: 6}} {
		if err := s.RecordUsage(ctx, run.ID, "tok-1", bad); err == nil || errors.Is(err, agents.ErrLeaseLost) {
			t.Fatalf("inconsistent usage %+v recorded: %v", bad, err)
		}
	}
	if err := s.RecordUsage(ctx, run.ID, "tok-1", usage); err != nil {
		t.Fatal(err)
	}
	again := usage
	again.Samples = 1
	if err := s.RecordUsage(ctx, run.ID, "tok-1", again); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a second record was taken: %v", err)
	}
	if got, found, err := s.Usage(ctx, account, run.ID); err != nil || !found || got != usage {
		t.Fatalf("usage %+v %v %v, want %+v", got, found, err, usage)
	}
	if _, found, err := s.Usage(ctx, other, run.ID); err != nil || found {
		t.Fatalf("another account read the usage: %v %v", found, err)
	}
}

// Usage that comes with a run's end is stored with it, unless a record is
// there; usage the table refuses does not keep the run from ending.
func TestFinishRecordsLateUsage(t *testing.T) {
	good := agents.Usage{Method: 1, Samples: 9, ExpectedSamples: 10, MeasuredMillis: 10_000, BillableMBMillis: 1_848_000}
	earlier := agents.Usage{Method: 1, Samples: 1, ExpectedSamples: 10}
	for _, tt := range []struct {
		name    string
		earlier *agents.Usage
		late    agents.Usage
		want    *agents.Usage
	}{
		{"stored", nil, good, &good},
		{"earlier record stays", &earlier, good, &earlier},
		{"out of range", nil, agents.Usage{Method: 0}, nil},
		{"refused by the table", nil, agents.Usage{Method: 1, MeasuredMillis: 5, PausedMillis: 6}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, s := agentdFixture(t)
			ctx := context.Background()
			run := admit(t, s, agents.Admission{})
			if _, found, err := s.ClaimRun(ctx, "agentd-1", "tok-1", ttl, maxLive(5)); err != nil || !found {
				t.Fatalf("claim %v %v", found, err)
			}
			if err := s.MarkRunning(ctx, run.ID, "tok-1", "agents-1", "agent-"+run.ID, 200_000); err != nil {
				t.Fatal(err)
			}
			if tt.earlier != nil {
				if err := s.RecordUsage(ctx, run.ID, "tok-1", *tt.earlier); err != nil {
					t.Fatal(err)
				}
			}
			finish := agents.Finish{State: agents.StateFailed, OutcomeCode: "timeout", Usage: &tt.late}
			if err := s.FinishRun(ctx, account, run.ID, "tok-wrong", finish); !errors.Is(err, agents.ErrLeaseLost) {
				t.Fatalf("a wrong token finished the run: %v", err)
			}
			if err := s.FinishRun(ctx, account, run.ID, "tok-1", finish); err != nil {
				t.Fatal(err)
			}
			got, found, err := s.Usage(ctx, account, run.ID)
			if err != nil || found != (tt.want != nil) || found && got != *tt.want {
				t.Fatalf("usage %+v %v %v, want %+v", got, found, err, tt.want)
			}
		})
	}
}

// A version's peak is the p95 of its recent measured runs of one input class,
// leaving out runs with too many missing samples (ADR-20261027090015 §3).
func TestVersionPeak(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	record := func(run agents.Run, peakMB int64, samples int, checkout bool) {
		t.Helper()
		token := "tok-" + run.ID
		if _, found, err := s.ClaimRun(ctx, "agentd-1", token, ttl, maxLive(100)); err != nil || !found {
			t.Fatalf("claim %v %v", found, err)
		}
		if err := s.MarkRunning(ctx, run.ID, token, "agents-1", "agent-"+run.ID, 200_000); err != nil {
			t.Fatal(err)
		}
		if checkout {
			if _, err := pool.Exec(ctx, `UPDATE agent_runs SET checkout_repository='acme/app', checkout_commit='0123456789abcdef0123456789abcdef01234567',
				checkout_installation_id=7 WHERE id=$1`, run.ID); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.RecordUsage(ctx, run.ID, token, agents.Usage{Method: 1, Samples: samples, ExpectedSamples: 10,
			MeasuredMillis: 10_000, PeakPrivateMB: peakMB}); err != nil {
			t.Fatal(err)
		}
		exit := 0
		if err := s.FinishRun(ctx, account, run.ID, token, agents.Finish{State: agents.StateSucceeded, ExitCode: &exit}); err != nil {
			t.Fatal(err)
		}
	}
	agent, _, _ := s.Agent(ctx, account, "triage")
	if peak, runs, err := s.VersionPeak(ctx, account, agent.ID, 1, false); err != nil || peak != 0 || runs != 0 {
		t.Fatalf("an unmeasured version: %d MB over %d runs, %v", peak, runs, err)
	}
	for mb := int64(1); mb <= 20; mb++ {
		record(admit(t, s, agents.Admission{}), mb*10, 10, false)
	}
	record(admit(t, s, agents.Admission{}), 5000, 7, false) // 30% of samples missing: left out
	record(admit(t, s, agents.Admission{}), 9000, 10, true) // another input class
	peak, runs, err := s.VersionPeak(ctx, account, agent.ID, 1, false)
	if err != nil || runs != 20 || peak != 190 {
		t.Fatalf("peak %d MB over %d runs, %v; want the p95 190 over 20", peak, runs, err)
	}
	if peak, runs, _ := s.VersionPeak(ctx, account, agent.ID, 1, true); runs != 1 || peak != 9000 {
		t.Fatalf("checkout class: %d MB over %d runs", peak, runs)
	}
	if _, runs, _ := s.VersionPeak(ctx, other, agent.ID, 1, false); runs != 0 {
		t.Fatal("another account read the version's history")
	}
}
