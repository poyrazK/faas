// adr: 20261218142233 §9 — a priced grantee call that succeeds adds one
// charge to its month, once; a month is finalized only once it has ended
// and its priced grantee calls have finished, into one frozen statement per
// grantee; finalizing again keeps it; a statement is handed off to one
// invoice.
package agents_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxToolStatementsChargeSucceededCalls(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	var toolID, versionID string
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_tools (account_id, name) VALUES ($1, 'analyze-report') RETURNING id::text`,
		account).Scan(&toolID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_tool_versions (tool_id, account_id, n, state, step, source_session_id,
		command, description, input_schema, examples, timeout_sec, ready_at, price_millicents)
		VALUES ($1, $2, 1, 'ready', 'done', gen_random_uuid(), '{python3,analyze.py}', 'Summarize', '{"type":"object"}', '[]', 60, now(), 5000)
		RETURNING id::text`, toolID, account).Scan(&versionID); err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	g, err := store.GrantSandboxTool(ctx, agents.SandboxToolGrantCreate{GrantsMax: 5, SandboxToolGrant: agents.SandboxToolGrant{
		ToolID: toolID, AccountID: account, GranteeKind: agents.SandboxToolGranteeAccount, GranteeID: other,
		GranteeLabel: "b@example.com", MinVersion: 1, CallsPerDay: 10, ExpiresAt: time.Now().Add(24 * time.Hour)}})
	if err != nil || g.PriceMillicents != nil {
		t.Fatalf("grant = %+v, %v", g, err)
	}
	now := time.Now()
	last := agents.SandboxToolPeriod(now).AddDate(0, -1, 0)
	// call records a grantee call made a day into last month.
	call := func(price int64) agents.SandboxToolCall {
		t.Helper()
		c, _, err := store.CreateSandboxToolCall(ctx, agents.SandboxToolCallCreate{AccountID: account, CallerAccountID: other,
			GrantID: g.ID, GrantCallsPerDay: 10, VersionID: versionID, Input: json.RawMessage(`{}`), ActiveMax: 10, GrantActiveMax: 10,
			PriceMillicents: price})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE sandbox_tool_calls SET created_at=$2 WHERE id=$1`, c.ID, last.Add(24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		return c
	}
	succeed := func(id string) {
		t.Helper()
		c, err := store.ClaimSandboxToolCall(ctx)
		if err != nil || c.ID != id {
			t.Fatalf("claim = %+v, %v; want %s", c, err, id)
		}
		c.State, c.Output = api.SandboxToolCallSucceeded, json.RawMessage(`{"score":1}`)
		// Saving the final state twice under the lease charges once.
		for range 2 {
			if err := store.SaveSandboxToolCall(ctx, c, 0, false); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.SaveSandboxToolCall(ctx, c, 0, true); err != nil {
			t.Fatal(err)
		}
	}
	succeed(call(5000).ID)
	succeed(call(5000).ID)
	running := call(5000)

	if _, err := store.FinalizeSandboxToolStatements(ctx, account, agents.SandboxToolPeriod(now), now); !errors.Is(err, agents.ErrSandboxToolPeriodOpen) {
		t.Fatalf("finalizing this month = %v, want the month still open", err)
	}
	if _, err := store.FinalizeSandboxToolStatements(ctx, account, last, now); !errors.Is(err, agents.ErrSandboxToolPeriodOpen) {
		t.Fatalf("finalizing with a call running = %v, want the month still open", err)
	}
	open, err := store.SandboxToolChargeStatements(ctx, account, last)
	if err != nil || len(open) != 1 || open[0].TotalMillicents != 10000 || len(open[0].Lines) != 1 || open[0].Lines[0].Calls != 2 ||
		open[0].GranteeID != other || open[0].ID != "" {
		t.Fatalf("open statements = %+v, %v", open, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE sandbox_tool_calls SET state='failed', error_code='tool_error', finished_at=now() WHERE id=$1`,
		running.ID); err != nil {
		t.Fatal(err)
	}
	final, err := store.FinalizeSandboxToolStatements(ctx, account, last, now)
	if err != nil || len(final) != 1 || final[0].ID == "" || final[0].TotalMillicents != 10000 || final[0].FinalizedAt == nil ||
		!final[0].PeriodStart.Equal(last) {
		t.Fatalf("finalized = %+v, %v", final, err)
	}
	again, err := store.FinalizeSandboxToolStatements(ctx, account, last, now)
	if err != nil || len(again) != 1 || again[0].ID != final[0].ID {
		t.Fatalf("finalizing again = %+v, %v", again, err)
	}
	if _, err := store.SandboxToolStatement(ctx, other, final[0].ID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("the grantee read the owner's statement: %v", err)
	}

	for _, invoice := range []string{"in_1", "in_1"} {
		if err := store.HandoffSandboxToolStatement(ctx, account, final[0].ID, invoice); err != nil {
			t.Fatalf("handoff %s = %v", invoice, err)
		}
	}
	if err := store.HandoffSandboxToolStatement(ctx, account, final[0].ID, "in_2"); !errors.Is(err, agents.ErrSandboxToolStatementHandedOff) {
		t.Fatalf("second invoice = %v", err)
	}
	if st, err := store.SandboxToolStatement(ctx, account, final[0].ID); err != nil || st.HandoffInvoiceID != "in_1" {
		t.Fatalf("statement = %+v, %v", st, err)
	}
}
