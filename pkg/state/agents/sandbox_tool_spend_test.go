// adr: 20261218142233 amendment 4 — a grantee's call holds its most
// possible use against the tool's monthly cap until its session's measured
// use replaces it; the owner's own calls never count; an overdue statement
// invoice refuses its grantee under the owner's rule.
package agents_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxToolSpendCapHoldsThenSettles(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	store := agents.New(pool)
	var checkpointID, toolID, versionID string
	newSession := func() string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO sandbox_sessions (account_id, preset, ram_mb, idle_timeout_sec, expires_at)
			VALUES ($1, 'codex', 1024, 60, now() + interval '1 hour') RETURNING id::text`, account).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_checkpoints (account_id, name, source_session_id, kind, preset, ram_mb, network_mode)
		VALUES ($1, 'ready', $2, 'ephemeral', 'codex', 1024, 'none') RETURNING id::text`, account, newSession()).Scan(&checkpointID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_tools (account_id, name) VALUES ($1, 'analyze-report') RETURNING id::text`,
		account).Scan(&toolID); err != nil {
		t.Fatal(err)
	}
	// 1 GB for 3540 s and the grace minute: a call holds one GB-hour.
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_tool_versions (tool_id, account_id, n, state, step, source_session_id,
		command, description, input_schema, examples, timeout_sec, ready_at, progress)
		VALUES ($1, $2, 1, 'ready', 'done', gen_random_uuid(), '{python3,analyze.py}', 'Summarize', '{"type":"object"}', '[]', 3540, now(),
			jsonb_build_object('ready_checkpoint_id', $3::text)) RETURNING id::text`, toolID, account, checkpointID).Scan(&versionID); err != nil {
		t.Fatal(err)
	}
	g, err := store.GrantSandboxTool(ctx, agents.SandboxToolGrantCreate{GrantsMax: 5, SandboxToolGrant: agents.SandboxToolGrant{
		ToolID: toolID, AccountID: account, GranteeKind: agents.SandboxToolGranteeAccount, GranteeID: other,
		GranteeLabel: "b@example.com", MinVersion: 1, CallsPerDay: 100, ExpiresAt: time.Now().Add(24 * time.Hour)}})
	if err != nil {
		t.Fatal(err)
	}
	call := func(caller, grant string) (agents.SandboxToolCall, error) {
		c, _, err := store.CreateSandboxToolCall(ctx, agents.SandboxToolCallCreate{AccountID: account, CallerAccountID: caller,
			GrantID: grant, GrantCallsPerDay: 100, VersionID: versionID, Input: json.RawMessage(`{}`), ActiveMax: 50, GrantActiveMax: 50})
		return c, err
	}
	spend := func(spent, held int64) {
		t.Helper()
		if got, err := store.SandboxToolSpend(ctx, toolID); err != nil || got.SpentMillicents != spent || got.HeldMillicents != held {
			t.Fatalf("spend = %+v, %v; want %d spent, %d held", got, err, spent, held)
		}
	}
	const hour = int64(api.OverageMillicentsPerGBHour)

	if err := store.SetSandboxToolSpendCap(ctx, other, toolID, 1); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("another account capped the tool: %v", err)
	}
	if err := store.SetSandboxToolSpendCap(ctx, account, toolID, 2*hour); err != nil {
		t.Fatal(err)
	}
	if tools, err := store.SandboxTools(ctx, account, "analyze-report"); err != nil || tools[0].SpendCapMillicents != 2*hour {
		t.Fatalf("tool = %+v, %v", tools, err)
	}
	first, err := call(other, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := call(other, g.ID); err != nil {
		t.Fatalf("a second call fits exactly: %v", err)
	}
	spend(0, 2*hour)
	if _, err := call(other, g.ID); !errors.Is(err, agents.ErrSandboxToolSpendCap) {
		t.Fatalf("a third call = %v, want the cap", err)
	}
	if _, err := call(account, ""); err != nil {
		t.Fatalf("the owner's own call = %v, want it never capped", err)
	}
	spend(0, 2*hour)

	// The first call runs in a session, then clears its progress.
	c, err := store.ClaimSandboxToolCall(ctx)
	if err != nil || c.ID != first.ID {
		t.Fatalf("claim = %+v, %v", c, err)
	}
	session := newSession()
	// A step's delay keeps its fraction of a second.
	c.State = api.SandboxToolCallRunning
	if err := store.SaveSandboxToolCall(ctx, c, 700*time.Millisecond, false); err != nil {
		t.Fatal(err)
	}
	var wait float64
	if err := pool.QueryRow(ctx, "SELECT extract(epoch FROM next_at-updated_at)::float8 FROM sandbox_tool_calls WHERE id=$1", c.ID).Scan(&wait); err != nil || wait != 0.7 {
		t.Fatalf("the next step is due in %v s, %v; want 0.7", wait, err)
	}
	c.State, c.Run.SessionID = api.SandboxToolCallRunning, session
	if err := store.SaveSandboxToolCall(ctx, c, 0, false); err != nil {
		t.Fatal(err)
	}
	c.State, c.Output, c.Run = api.SandboxToolCallSucceeded, json.RawMessage(`{}`), agents.SandboxToolRun{}
	if err := store.SaveSandboxToolCall(ctx, c, 0, true); err != nil {
		t.Fatal(err)
	}
	settle := func() {
		t.Helper()
		if err := store.SettleSandboxToolCalls(ctx); err != nil {
			t.Fatal(err)
		}
	}
	settle()
	spend(0, 2*hour) // its session is still open
	if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, session); err != nil {
		t.Fatal(err)
	}
	settle()
	spend(0, 2*hour) // closed, but its last usage frame may still come
	// A tenth of a GB-hour.
	if _, err := pool.Exec(ctx, `INSERT INTO sandbox_session_usage (sandbox_id, account_id, method, samples, expected_samples, measured_ms,
		paused_ms, frozen_ms, private_mb_ms, unpaused_private_mb_ms, billable_mb_ms, peak_private_mb, cold_boot, final)
		VALUES ($1, $2, 1, 1, 1, 360000, 0, 0, 368640000, 368640000, 368640000, 1024, false, true)`, session, account); err != nil {
		t.Fatal(err)
	}
	settle()
	settle()
	spend(hour/10, hour)
	if _, err := call(other, g.ID); !errors.Is(err, agents.ErrSandboxToolSpendCap) {
		t.Fatalf("a call past the cap = %v", err)
	}

	// Last month's spend does not count against this one.
	if _, err := pool.Exec(ctx, `UPDATE sandbox_tool_spend SET period_start=$2 WHERE tool_id=$1`, toolID,
		agents.SandboxToolPeriod(time.Now()).AddDate(0, -1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := call(other, g.ID); err != nil {
		t.Fatalf("a call in a new month = %v", err)
	}
	if err := store.SetSandboxToolSpendCap(ctx, account, toolID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := call(other, g.ID); err != nil {
		t.Fatalf("a call without a cap = %v", err)
	}
}

func TestSandboxToolOverdueGrantees(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	store := agents.New(pool)
	if _, err := pool.Exec(ctx, `CREATE TABLE usage_statement_invoice_exports (id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
		account_id uuid NOT NULL, source_kind text NOT NULL, statement_id uuid NOT NULL, status text NOT NULL, payment_status text,
		amount_remaining_minor bigint, due_at timestamptz, status_synced_at timestamptz, next_status_sync_at timestamptz)`); err != nil {
		t.Fatal(err)
	}
	var statement string
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_tool_statements (account_id, grantee_kind, grantee_id, grantee_label, period_start, lines, total_millicents)
		VALUES ($1, 'account', $2, 'b@example.com', $3, '[]', 10000) RETURNING id::text`, account, other,
		agents.SandboxToolPeriod(time.Now()).AddDate(0, -1, 0)).Scan(&statement); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO usage_statement_invoice_exports (account_id, source_kind, statement_id, status, payment_status,
		amount_remaining_minor, due_at, status_synced_at, next_status_sync_at)
		VALUES ($1, 'sandbox_tool', $2, 'completed', 'open', 10, now() - interval '5 days', now(), now() + interval '6 hours')`,
		account, statement); err != nil {
		t.Fatal(err)
	}
	refused := func(why string, want int) {
		t.Helper()
		got, err := store.OverdueSandboxToolGrantees(ctx, account, agents.SandboxToolGranteeAccount, other)
		if err != nil || len(got) != want {
			t.Fatalf("%s: overdue = %+v, %v; want %d", why, got, err, want)
		}
	}
	if _, err := store.SandboxToolBillingPolicy(ctx, account); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("policy = %v, want none", err)
	}
	refused("no rule", 0)
	for _, c := range []struct{ days, want int }{{14, 0}, {5, 1}} {
		if err := store.PutSandboxToolBillingPolicy(ctx, account, c.days); err != nil {
			t.Fatal(err)
		}
		refused("five days overdue", c.want)
	}
	if days, err := store.SandboxToolBillingPolicy(ctx, account); err != nil || days != 5 {
		t.Fatalf("policy = %d, %v", days, err)
	}
	var soon bool
	if err := pool.QueryRow(ctx, `SELECT next_status_sync_at <= now() + interval '15 minutes' FROM usage_statement_invoice_exports`).Scan(&soon); err != nil || !soon {
		t.Fatalf("a refused grantee's invoice is not read again soon (%v)", err)
	}
	if all, err := store.OverdueSandboxToolGrantees(ctx, account, "", ""); err != nil || len(all) != 1 || all[0].GranteeLabel != "b@example.com" ||
		all[0].StatementID != statement {
		t.Fatalf("overdue grantees = %+v, %v", all, err)
	}
	for why, set := range map[string]string{"paid": "payment_status='paid', status_synced_at=now()", "nothing remains": "payment_status='open', amount_remaining_minor=0, status_synced_at=now()",
		"a stale status": "payment_status='open', amount_remaining_minor=10, status_synced_at=now() - interval '25 hours'"} {
		if _, err := pool.Exec(ctx, `UPDATE usage_statement_invoice_exports SET `+set); err != nil {
			t.Fatal(err)
		}
		refused(why, 0)
	}
	if err := store.DeleteSandboxToolBillingPolicy(ctx, account); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteSandboxToolBillingPolicy(ctx, account); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("deleting no rule = %v", err)
	}
}
