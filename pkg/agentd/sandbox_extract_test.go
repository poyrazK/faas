package agentd_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20261210083758 §3 — an extract action's page goes to outboundd
// through a sandbox_extractions row; the action runs until the answer is on
// the row, ends with it, and the row goes. A guest's coded failure ends
// the action without a row.
func TestSandboxExtractWaitsForTheModelsAnswer(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	const endpoint = "77777777-7777-7777-7777-777777777771"
	if _, err := pool.Exec(ctx, `INSERT INTO managed_realtime_endpoints VALUES ($1)`, endpoint); err != nil {
		t.Fatal(err)
	}
	sb, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
		RAMMB: 1024, NetworkMode: "web", Browser: true, IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100})
	if err != nil {
		t.Fatal(err)
	}
	extract := func(call, selector string) agentstore.SandboxAction {
		a, _, err := store.CreateSandboxAction(ctx, account, sb.ID, api.SandboxBrowserActionExtract, agentstore.SandboxActionArgs{
			Extract: &api.SandboxBrowserExtract{IntegrationID: "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11", Model: "gpt-4.1-mini",
				Instruction: "the price", Selector: selector, Schema: json.RawMessage(`{"type":"object"}`)}},
			agentstore.SandboxTaskCall{EndpointID: endpoint, ThreadID: "thread-1", ToolCallID: call, IssuedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	actionState := func(id string) (state string, exit *int, output string) {
		var out []byte
		if err := pool.QueryRow(ctx, `SELECT state, exit_code, output FROM sandbox_actions WHERE id=$1`, id).Scan(&state, &exit, &out); err != nil {
			t.Fatal(err)
		}
		return state, exit, string(out)
	}
	rows := func(id string) (n int) {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM sandbox_extractions WHERE action_id=$1`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	fake := &fakeSandboxSchedd{scripts: map[string]string{sb.ID: "actions"}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{})
	done := holdSandbox(t, sbx)
	waitFor(t, "ready", func() bool { return sandboxState(t, store, sb.ID).State == agentstore.SandboxReady })
	pump := func() {
		if err := sbx.PumpActionsOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}

	miss := extract("call_1", "#none")
	waitFor(t, "the selector miss", func() bool {
		pump()
		state, _, _ := actionState(miss.ID)
		return state == agentstore.SandboxActionDone
	})
	if _, exit, out := actionState(miss.ID); exit == nil || *exit != 1 || rows(miss.ID) != 0 ||
		out != `{"code":"sandbox_extract_selector_no_match","detail":"the selector matched nothing"}` {
		t.Fatalf("selector miss = %v %q", exit, out)
	}

	a := extract("call_2", "")
	waitFor(t, "the hand-off", func() bool { pump(); return rows(a.ID) == 1 })
	pump()
	if state, _, _ := actionState(a.ID); state != agentstore.SandboxActionRunning {
		t.Fatalf("an extraction waiting on the model = %s", state)
	}
	claimed, ok, err := store.ClaimSandboxExtraction(ctx)
	if err != nil || !ok || claimed.ActionID != a.ID || claimed.Page.Text != "# Example\n\nPrice: $5" || claimed.Instruction != "the price" {
		t.Fatalf("claim = %+v %v %v", claimed, ok, err)
	}
	if err := store.CompleteSandboxExtraction(ctx, a.ID, agentstore.SandboxExtractionOutcome{Data: json.RawMessage(`{"price":5}`),
		AIRequestID: "air_1", Usage: api.SandboxBrowserExtractUsage{InputTokens: 120, OutputTokens: 8, Calls: 1}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the answer", func() bool {
		pump()
		state, _, _ := actionState(a.ID)
		return state == agentstore.SandboxActionDone
	})
	_, exit, out := actionState(a.ID)
	var got api.SandboxBrowserExtracted
	if err := json.Unmarshal([]byte(out), &got); err != nil || exit == nil || *exit != 0 || string(got.Data) != `{"price":5}` ||
		got.URL != "https://example.com/" || got.Title != "Example" || got.Model != "gpt-4.1-mini" || got.AIRequestID != "air_1" ||
		got.Usage.InputTokens != 120 || got.Usage.Calls != 1 {
		t.Fatalf("answer = %v %q (%v)", exit, out, err)
	}
	if rows(a.ID) != 0 {
		t.Fatal("the extraction's row (and page) outlived its action")
	}
	if _, err := store.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	if !<-done {
		t.Fatal("nothing was claimed")
	}
}
