// adr: 20261218142233 §6–§7 — a grant replaces the grantee's last one and
// counts against the tool's cap; a grantee's calls are recorded in the
// owner's account, bounded by the grant's daily cap, and readable by the
// owner and that grantee alone; idempotency keys belong to the caller; a
// revoked or expired grant lists nothing.
package agents_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxToolGrantsBoundGrantedCalls(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	var toolID, versionID string
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_tools (account_id, name) VALUES ($1, 'analyze-report') RETURNING id::text`,
		account).Scan(&toolID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_tool_versions (tool_id, account_id, n, state, step, source_session_id,
		command, description, input_schema, examples, timeout_sec, ready_at)
		VALUES ($1, $2, 1, 'ready', 'done', gen_random_uuid(), '{python3,analyze.py}', 'Summarize', '{"type":"object"}', '[]', 60, now())
		RETURNING id::text`, toolID, account).Scan(&versionID); err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	grant := func(kind, id string, expires time.Time) (agents.SandboxToolGrant, error) {
		return store.GrantSandboxTool(ctx, agents.SandboxToolGrantCreate{GrantsMax: 1, SandboxToolGrant: agents.SandboxToolGrant{
			ToolID: toolID, AccountID: account, GranteeKind: kind, GranteeID: id, GranteeLabel: "b@example.com",
			MinVersion: 1, CallsPerDay: 2, ExpiresAt: expires}})
	}
	later := time.Now().Add(24 * time.Hour)
	if _, err := grant(agents.SandboxToolGranteeAccount, other, later); err != nil {
		t.Fatal(err)
	}
	g, err := grant(agents.SandboxToolGranteeAccount, other, later)
	if err != nil || g.ToolName != "analyze-report" || g.MaxVersion != 0 {
		t.Fatalf("replacing grant = %+v, %v", g, err)
	}
	var limit *agents.LimitError
	if _, err := grant(agents.SandboxToolGranteeOrg, testOrg, later); !errors.As(err, &limit) || limit.Limit != "SandboxToolGrantsMax" {
		t.Fatalf("second grantee = %v, want SandboxToolGrantsMax", err)
	}
	if granted, err := store.GrantedSandboxTools(ctx, other, nil); err != nil || len(granted) != 1 || granted[0].ID != g.ID {
		t.Fatalf("granted to grantee = %+v, %v", granted, err)
	}
	if granted, err := store.GrantedSandboxTools(ctx, account, []string{other}); err != nil || len(granted) != 0 {
		t.Fatalf("the owner's own tool listed as granted: %+v, %v", granted, err)
	}

	call := func(caller, grantID, key string) (agents.SandboxToolCall, bool, error) {
		return store.CreateSandboxToolCall(ctx, agents.SandboxToolCallCreate{AccountID: account, CallerAccountID: caller,
			GrantID: grantID, GrantCallsPerDay: 2, VersionID: versionID, Input: json.RawMessage(`{"ticker":"ACME"}`),
			IdempotencyKey: key, ActiveMax: 10, GrantActiveMax: 10})
	}
	first, created, err := call(other, g.ID, "k")
	if err != nil || !created || first.AccountID != account || first.CallerAccountID != other || first.GrantID != g.ID {
		t.Fatalf("granted call = %+v %v, %v", first, created, err)
	}
	if again, created, err := call(other, g.ID, "k"); err != nil || created || again.ID != first.ID {
		t.Fatalf("repeated key = %+v %v, %v", again, created, err)
	}
	if byKey, err := store.SandboxToolCallByKey(ctx, other, "k"); err != nil || byKey.ID != first.ID || byKey.ToolName != "analyze-report" {
		t.Fatalf("call by key = %+v, %v", byKey, err)
	}
	if _, err := store.SandboxToolCallByKey(ctx, other, "unused"); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("unused key = %v", err)
	}
	own, created, err := call(account, "", "k")
	if err != nil || !created || own.ID == first.ID {
		t.Fatalf("the owner's call with the grantee's key = %+v %v, %v", own, created, err)
	}
	checkToolCallHistory(t, store, toolID, first.ID, own.ID)
	if _, _, err := call(other, g.ID, ""); err != nil {
		t.Fatal(err)
	}
	// Grantees together hold at most GrantActiveMax of the owner's slots;
	// the owner's own calls still find room.
	capped := agents.SandboxToolCallCreate{AccountID: account, CallerAccountID: other, GrantID: g.ID, GrantCallsPerDay: 10,
		VersionID: versionID, Input: json.RawMessage(`{"ticker":"ACME"}`), ActiveMax: 10, GrantActiveMax: 2}
	if _, _, err := store.CreateSandboxToolCall(ctx, capped); !errors.As(err, &limit) || limit.Limit != "SandboxToolGrantCallsActiveMax" {
		t.Fatalf("grantee past its share of slots = %v, want SandboxToolGrantCallsActiveMax", err)
	}
	capped.CallerAccountID, capped.GrantID = account, ""
	if _, _, err := store.CreateSandboxToolCall(ctx, capped); err != nil {
		t.Fatalf("owner call beside grantee calls = %v", err)
	}
	if _, _, err := call(other, g.ID, ""); !errors.As(err, &limit) || limit.Limit != "SandboxToolGrantCallsPerDay" {
		t.Fatalf("third call in a day = %v, want SandboxToolGrantCallsPerDay", err)
	}
	for who, want := range map[string]error{account: nil, other: nil, "77777777-7777-7777-7777-777777777777": agents.ErrNotFound} {
		if _, err := store.SandboxToolCall(ctx, who, first.ID); !errors.Is(err, want) {
			t.Errorf("read by %s = %v, want %v", who, err, want)
		}
	}

	if err := store.RevokeSandboxToolGrant(ctx, account, toolID, g.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.RevokeSandboxToolGrant(ctx, account, toolID, g.ID); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("second revoke = %v", err)
	}
	if _, err := grant(agents.SandboxToolGranteeOrg, testOrg, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if granted, err := store.GrantedSandboxTools(ctx, other, []string{testOrg}); err != nil || len(granted) != 0 {
		t.Fatalf("revoked or expired grants listed: %+v, %v", granted, err)
	}

	// Deleting one version frees its place under SandboxToolVersionsMax and
	// leaves the tool.
	if err := store.DeleteSandboxToolVersion(ctx, account, "analyze-report", 1); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteSandboxToolVersion(ctx, account, "analyze-report", 1); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("second version delete = %v", err)
	}
	var step string
	var deleted bool
	if err := pool.QueryRow(ctx, `SELECT step, deleted_at IS NOT NULL FROM sandbox_tool_versions WHERE id=$1`, versionID).
		Scan(&step, &deleted); err != nil || step != "cleanup" || !deleted {
		t.Fatalf("deleted version step %q deleted %v, %v", step, deleted, err)
	}
	if tools, err := store.SandboxTools(ctx, account, "analyze-report"); err != nil || len(tools) != 1 {
		t.Fatalf("the tool after its version went = %+v, %v", tools, err)
	}
}

// adr: 20261218142233 §8 — a checkpoint's warm nodes are the nodes of its
// other recent sessions, newest first, one entry per node; a tool
// version's checkpoint says so.
func TestSandboxCheckpointWarmNodes(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	store := agents.New(pool)
	src := admitSandbox(t, store, agents.SandboxAdmission{})
	var checkpointID string
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_checkpoints (account_id, name, source_session_id, kind, preset, ram_mb, network_mode)
		SELECT account_id, 'warm', id, kind, preset, ram_mb, network_mode FROM sandbox_sessions WHERE id=$1 RETURNING id::text`,
		src.ID).Scan(&checkpointID); err != nil {
		t.Fatal(err)
	}
	srcs := make([]agents.Sandbox, 6)
	for i := range srcs {
		srcs[i] = admitSandbox(t, store, agents.SandboxAdmission{})
	}
	next := 0
	start := func(node string, age time.Duration) string {
		t.Helper()
		sb := srcs[next]
		next++
		if _, err := pool.Exec(ctx, `UPDATE sandbox_sessions SET checkpoint_id=$2, node_id=NULLIF($3,''), created_at=now()-$4::interval
			WHERE id=$1`, sb.ID, checkpointID, node, fmt.Sprintf("%d seconds", int(age.Seconds()))); err != nil {
			t.Fatal(err)
		}
		return sb.ID
	}
	start("node-a", 30*time.Minute)
	start("node-b", 10*time.Minute)
	start("node-a", 5*time.Minute)
	start("", time.Minute)       // not placed yet
	start("node-c", 2*time.Hour) // outside the window
	self := start("node-d", 0)
	w, err := store.SandboxCheckpointWarmth(ctx, checkpointID, self, time.Hour, 3)
	if err != nil || !slices.Equal(w.Nodes, []string{"node-a", "node-b"}) || w.Tool {
		t.Fatalf("warmth = %+v, %v", w, err)
	}
	if w, err := store.SandboxCheckpointWarmth(ctx, checkpointID, self, time.Hour, 1); err != nil || !slices.Equal(w.Nodes, []string{"node-a"}) {
		t.Fatalf("capped warmth = %+v, %v", w, err)
	}
	if _, err := store.SandboxCheckpointWarmth(ctx, "77777777-7777-7777-7777-777777777777", self, time.Hour, 3); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("unknown checkpoint = %v", err)
	}
}

// A grant to an email no account has proved is pending under its pending
// id; a grant to the account replaces it, and binding moves a pending grant
// to the account once (ADR-20261218142233 §7).
func TestSandboxToolPendingGrant(t *testing.T) {
	pool := open(t)
	ctx := t.Context()
	var toolID string
	if err := pool.QueryRow(ctx, `INSERT INTO sandbox_tools (account_id, name) VALUES ($1, 'pending-tool') RETURNING id::text`,
		account).Scan(&toolID); err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	pending := agents.SandboxToolGrantPendingID("Later@Example.com")
	if pending != agents.SandboxToolGrantPendingID("later@example.com") {
		t.Fatal("pending id depends on the email's case")
	}
	grant := func(id string) agents.SandboxToolGrant {
		t.Helper()
		g, err := store.GrantSandboxTool(ctx, agents.SandboxToolGrantCreate{GrantsMax: 1, PendingID: pending,
			SandboxToolGrant: agents.SandboxToolGrant{ToolID: toolID, AccountID: account, GranteeKind: agents.SandboxToolGranteeAccount,
				GranteeID: id, GranteeLabel: "later@example.com", MinVersion: 1, CallsPerDay: 2, ExpiresAt: time.Now().Add(time.Hour)}})
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	p := grant(pending)
	if granted, err := store.GrantedSandboxTools(ctx, other, []string{pending}); err != nil || len(granted) != 1 || granted[0].ID != p.ID {
		t.Fatalf("pending grant listed = %+v, %v", granted, err)
	}
	// A grant to the account replaces its email's pending grant (GrantsMax 1).
	direct := grant(other)
	if err := store.BindSandboxToolGrant(ctx, p.ID, pending, other); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("bind of a replaced grant = %v", err)
	}
	if err := store.RevokeSandboxToolGrant(ctx, account, toolID, direct.ID); err != nil {
		t.Fatal(err)
	}
	p = grant(pending)
	if err := store.BindSandboxToolGrant(ctx, p.ID, pending, other); err != nil {
		t.Fatal(err)
	}
	if err := store.BindSandboxToolGrant(ctx, p.ID, pending, other); !errors.Is(err, agents.ErrNotFound) {
		t.Fatalf("second bind = %v", err)
	}
	if granted, err := store.GrantedSandboxTools(ctx, other, nil); err != nil || len(granted) != 1 || granted[0].GranteeID != other {
		t.Fatalf("bound grant = %+v, %v", granted, err)
	}
}

// checkToolCallHistory: the owner's history holds its own call and the
// grantee's older one, by caller, state and page; amendment 3.
func checkToolCallHistory(t *testing.T, store *agents.Store, toolID, granted, own string) {
	t.Helper()
	ctx := t.Context()
	q := agents.SandboxToolCallQuery{AccountID: account, ToolID: toolID, Limit: 10}
	for _, tc := range []struct {
		name string
		edit func(*agents.SandboxToolCallQuery)
		want []string
	}{
		{"every call", func(*agents.SandboxToolCallQuery) {}, []string{own, granted}},
		{"the grantee's", func(q *agents.SandboxToolCallQuery) { q.Caller = "b@example.com" }, []string{granted}},
		{"the owner's", func(q *agents.SandboxToolCallQuery) { q.Own = true }, []string{own}},
		{"another caller's", func(q *agents.SandboxToolCallQuery) { q.Caller = "c@example.com" }, nil},
		{"failed", func(q *agents.SandboxToolCallQuery) { q.State = "failed" }, nil},
		{"the first page", func(q *agents.SandboxToolCallQuery) { q.Limit = 1 }, []string{own}},
		{"the next page", func(q *agents.SandboxToolCallQuery) { q.Before = own }, []string{granted}},
		{"past the end", func(q *agents.SandboxToolCallQuery) { q.Before = granted }, nil},
		{"another account", func(q *agents.SandboxToolCallQuery) { q.AccountID = other }, nil},
	} {
		query := q
		tc.edit(&query)
		calls, err := store.SandboxToolCalls(ctx, query)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var got []string
		for _, c := range calls {
			got = append(got, c.ID)
			if grantee := c.ID == granted; grantee != (c.GranteeLabel == "b@example.com") || c.N != 1 {
				t.Errorf("%s: call %+v", tc.name, c)
			}
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s = %v, want %v", tc.name, got, tc.want)
		}
	}
	totals, err := store.SandboxToolCallTotals(ctx, agents.SandboxToolCallQuery{AccountID: account, ToolID: toolID})
	if err != nil || totals.Calls != 2 || totals.Active != 2 || totals.Succeeded != 0 {
		t.Errorf("totals = %+v, %v", totals, err)
	}
	if totals, err = store.SandboxToolCallTotals(ctx, agents.SandboxToolCallQuery{AccountID: account, ToolID: toolID, Own: true}); err != nil || totals.Calls != 1 {
		t.Errorf("own totals = %+v, %v", totals, err)
	}
}
