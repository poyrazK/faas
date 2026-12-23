package agents_test

// ADR-20261218143724 slice 5d, against migrated Postgres: inbound A2A tasks
// join one mission per caller context, a Gregale caller's signed chain sets
// their depth and refuses loops, manual-accept listings hold tasks, and
// outbound tasks to Gregale agents carry the chain.
import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func newA2AMissionFixture(t *testing.T, listing agentstore.ListingIn) (*eventFixture, a2aClient) {
	t.Helper()
	f, _ := newCrossAccountFixture(t)
	card, err := agentcard.Validate(api.AgentCard{Name: "Partner reviewer", Description: "Reviews contracts for another company.",
		Accepts: []string{"handoffs", "a2a"}, Skills: []api.AgentCardSkill{{ID: "review", Description: "Review a contract."}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveAgentCard(t.Context(), partnerAccount, partnerApp, partnerDeploy, card); err != nil {
		t.Fatal(err)
	}
	listing.AccountID, listing.App, listing.Accounts, listing.MaxConcurrent = partnerAccount, "partner", []string{callbackAccount}, 8
	if _, err := f.store.CreateListing(t.Context(), listing); err != nil {
		t.Fatal(err)
	}
	f.store.WithA2AChainHash(f.h.Callbacks.A2AChainHash)
	return f, a2aClient{t: t, f: f, caller: agentstore.A2ACaller{Account: callbackAccount}}
}

// a2aInContext is a message in an A2A context, with an optional chain
// extension.
func a2aInContext(id, contextID, chain string) map[string]any {
	m := a2aMessage(id, "Review the NDA")
	msg := m["message"].(map[string]any)
	msg["contextId"] = contextID
	if chain != "" {
		msg["metadata"] = map[string]any{agents.A2AChainExtension: chain}
	}
	return m
}

func TestA2AInboundMissions(t *testing.T) {
	f, caller := newA2AMissionFixture(t, agentstore.ListingIn{MissionBudgetCents: 500})
	ctx := t.Context()
	send := func(id, contextID, chain string) (string, int) {
		t.Helper()
		res, code := caller.rpc("SendMessage", a2aInContext(id, contextID, chain))
		if code != 0 {
			return "", code
		}
		task, _ := taskOf(t, res)
		return task, 0
	}
	missionOf := func(task string) (mission string, depth int) {
		t.Helper()
		if err := f.pool.QueryRow(ctx, `SELECT mission_id::text, depth FROM agent_mission_threads WHERE thread_id = $1`, "handoff-"+task).Scan(&mission, &depth); err != nil {
			t.Fatalf("thread of %s: %v", task, err)
		}
		return mission, depth
	}

	// Without the missions flag a task joins nothing.
	plain, code := send("p1", "ctx-0", "")
	if code != 0 {
		t.Fatalf("send: %d", code)
	}
	var n int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_mission_threads WHERE thread_id = $1`, "handoff-"+plain).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a task joined a mission with the flag off: %d %v", n, err)
	}

	// One mission per caller context, owned by the receiving account, with
	// the listing's budget; an outside caller stands at depth 0.
	f.h.A2AMissions = func(context.Context, string) bool { return true }
	t1, _ := send("m1", "ctx-1", "")
	t2, _ := send("m2", "ctx-1", "")
	t3, _ := send("m3", "ctx-2", "")
	m1, d1 := missionOf(t1)
	m2, _ := missionOf(t2)
	m3, _ := missionOf(t3)
	if m1 != m2 || m1 == m3 || d1 != 1 {
		t.Fatalf("context missions: %s %s %s depth %d", m1, m2, m3, d1)
	}
	var account string
	var budget int64
	if err := f.pool.QueryRow(ctx, `SELECT account_id::text, budget_cents FROM agent_missions WHERE id = $1`, m1).Scan(&account, &budget); err != nil ||
		account != partnerAccount || budget != 500 {
		t.Fatalf("inbound mission: %s %d %v", account, budget, err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_mission_events WHERE mission_id = $1 AND kind = 'handoff_offered' AND reason = 'a2a'`, m1).Scan(&n); err != nil || n != 2 {
		t.Fatalf("timeline: %d %v", n, err)
	}
	// Inbound missions do not count against the account's own.
	missions, err := f.store.AccountMissions(ctx, partnerAccount, "open", "", 10, f.now)
	if err != nil || len(missions) != 2 {
		t.Fatalf("owner list: %d %v", len(missions), err)
	}

	// A Gregale caller's chain sets the receiving thread's depth.
	hash := f.h.Callbacks.A2AChainHash
	a, b, c := hash("11111111-1111-4111-8111-111111111111"), hash("22222222-2222-4222-8222-222222222222"), hash("33333333-3333-4333-8333-333333333333")
	sign := func(app string, depth int, anc []string, exp time.Time) string {
		return agents.SignA2AChainForTest(f.h.Callbacks, app, depth, anc, exp)
	}
	soon := f.now.Add(time.Minute)
	deep, code := send("c1", "ctx-3", sign("partner", 3, []string{a, b, c}, soon))
	if code != 0 {
		t.Fatalf("chain send: %d", code)
	}
	if _, d := missionOf(deep); d != 3 {
		t.Fatalf("chain depth: %d", d)
	}
	var stored int
	if err := f.pool.QueryRow(ctx, `SELECT a2a_depth FROM agent_handoffs WHERE id = $1`, deep).Scan(&stored); err != nil || stored != 3 {
		t.Fatalf("stored chain: %d %v", stored, err)
	}
	// A loop back to the receiving app, and a chain past the mission's
	// depth, are refused.
	if _, code := send("c2", "ctx-3", sign("partner", 2, []string{a, hash(partnerApp)}, soon)); code != -32004 {
		t.Fatalf("loop: %d", code)
	}
	if _, code := send("c3", "ctx-3", sign("partner", 5, []string{a, b, c, a, b}, soon)); code != -32004 {
		t.Fatalf("past the mission's depth: %d", code)
	}
	if _, code := send("c4", "ctx-9", sign("partner", 9, []string{a, b, c, a, b, c, a, b, c}, soon)); code != -32004 {
		t.Fatalf("past the platform's depth: %d", code)
	}
	// A chain for another agent, or an expired one, is ignored.
	for i, chain := range []string{sign("other", 3, []string{a, b, c}, soon), sign("partner", 3, []string{a, b, c}, f.now.Add(-time.Second)), "agch1.x.y"} {
		task, code := send("i"+string(rune('0'+i)), "ctx-4", chain)
		if code != 0 {
			t.Fatalf("ignored chain %d: %d", i, code)
		}
		if _, d := missionOf(task); d != 1 {
			t.Fatalf("ignored chain %d set depth %d", i, d)
		}
	}

	// A mission that reached its budget takes no more tasks.
	f.sql(t, `UPDATE agent_missions SET budget_reached_at = now() WHERE id = $1`, m1)
	if _, code := send("m4", "ctx-1", ""); code != -32004 {
		t.Fatalf("budget reached: %d", code)
	}

	// Cancelling the mission cancels its open A2A tasks.
	if _, err := f.store.CancelAccountMission(ctx, partnerAccount, m3, f.now); err != nil {
		t.Fatal(err)
	}
	if res, _ := caller.rpc("GetTask", map[string]any{"id": t3}); res == nil {
		t.Fatal("get")
	} else if _, s := taskOf(t, res); s != "TASK_STATE_CANCELED" {
		t.Fatalf("task of a cancelled mission: %s", s)
	}

	// A context with nothing open finishes after an hour; its next task
	// starts a new mission.
	if res, code := caller.rpc("CancelTask", map[string]any{"id": deep}); code != 0 || res == nil {
		t.Fatalf("cancel: %d", code)
	}
	m4, _ := missionOf(deep)
	f.now = f.now.Add(2 * time.Hour)
	if err := f.store.SweepMissions(ctx, f.now); err != nil {
		t.Fatal(err)
	}
	var st string
	if err := f.pool.QueryRow(ctx, `SELECT state FROM agent_missions WHERE id = $1`, m4).Scan(&st); err != nil || st != "finished" {
		t.Fatalf("idle mission: %s %v", st, err)
	}
	again, _ := send("c5", "ctx-3", "")
	if m, _ := missionOf(again); m == m4 {
		t.Fatal("a finished context mission took a new task")
	}
}

// adr: 20261218143724 slice 5d — a task that lands while the idle sweep waits
// for the mission keeps the mission open.
func TestA2AMissionIdleRecheck(t *testing.T) {
	f, caller := newA2AMissionFixture(t, agentstore.ListingIn{MissionBudgetCents: 500})
	f.h.A2AMissions = func(context.Context, string) bool { return true }
	ctx := t.Context()
	msg := a2aInContext("m1", "ctx-1", "")
	msg["configuration"] = map[string]any{"returnImmediately": true}
	res, code := caller.rpc("SendMessage", msg)
	if code != 0 {
		t.Fatalf("send: %d", code)
	}
	id, _ := taskOf(t, res)
	if _, code := caller.rpc("CancelTask", map[string]any{"id": id}); code != 0 {
		t.Fatalf("cancel: %d", code)
	}
	f.now = f.now.Add((api.AgentA2AMissionIdleSeconds + 60) * time.Second)
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var mission string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM agent_missions WHERE a2a_context_id = 'ctx-1' AND state = 'open' FOR UPDATE`).Scan(&mission); err != nil {
		t.Fatal(err)
	}
	swept := make(chan error, 1)
	go func() { swept <- f.store.SweepMissions(ctx, f.now) }()
	waitForLockWait(t, f)
	if _, err := tx.Exec(ctx, `UPDATE agent_handoffs SET finished_at = $2 WHERE id = $1`, id, f.now); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-swept; err != nil {
		t.Fatal(err)
	}
	var state string
	if err := f.pool.QueryRow(ctx, `SELECT state FROM agent_missions WHERE id = $1`, mission).Scan(&state); err != nil || state != "open" {
		t.Fatalf("mission %q %v", state, err)
	}
}

// adr: 20261218143724 slice 5a — an A2A message is held to its skill's input
// schema, and the served card declares both of Gregale's extensions.
func TestA2ASkillInput(t *testing.T) {
	f, caller := newA2AMissionFixture(t, agentstore.ListingIn{})
	card, err := agentcard.Validate(api.AgentCard{Name: "Partner reviewer", Description: "Reviews contracts for another company.", Accepts: []string{"handoffs", "a2a"},
		Skills: []api.AgentCardSkill{{ID: "review", Description: "Review a contract.",
			InputSchema: json.RawMessage(`{"type":"object","required":["party"],"properties":{"party":{"type":"string"}}}`)}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveAgentCard(t.Context(), partnerAccount, partnerApp, partnerDeploy, card); err != nil {
		t.Fatal(err)
	}
	send := func(id string, data any) int {
		parts := []map[string]any{{"text": "Review the NDA"}}
		if data != nil {
			parts = append(parts, map[string]any{"data": data})
		}
		_, code := caller.rpc("SendMessage", map[string]any{"message": map[string]any{"messageId": id, "role": "ROLE_USER", "parts": parts},
			"configuration": map[string]any{"returnImmediately": true}})
		return code
	}
	if code := send("none", nil); code != -32602 {
		t.Fatalf("no data part: %d", code)
	}
	if code := send("wrong", map[string]any{"party": 7}); code != -32602 {
		t.Fatalf("wrong type: %d", code)
	}
	if code := send("ok", map[string]any{"party": "Acme"}); code != 0 {
		t.Fatalf("matching input: %d", code)
	}
	body := caller.do("GET", "/.well-known/agent-card.json", nil, false).Body.String()
	for _, uri := range []string{agentcard.ExtensionURI, agents.A2AChainExtension} {
		if !strings.Contains(body, `"uri":"`+uri+`"`) {
			t.Fatalf("the card does not declare %s: %s", uri, body)
		}
	}
}

func TestA2AManualAccept(t *testing.T) {
	f, caller := newA2AMissionFixture(t, agentstore.ListingIn{ManualAccept: true})
	ctx := t.Context()
	deliver := func() {
		t.Helper()
		if _, err := deliverAll(ctx, f.h); err != nil {
			t.Fatal(err)
		}
	}
	scope := agentstore.HoldScope{Hold: agentstore.HoldReceiver, RecipientAccount: partnerAccount}
	res, code := caller.rpc("SendMessage", a2aMessage("h1", "Review the NDA"))
	if code != 0 {
		t.Fatalf("send: %d", code)
	}
	held, state := taskOf(t, res)
	if state != "TASK_STATE_SUBMITTED" {
		t.Fatal(state)
	}
	before := len(f.inbox.messages)
	deliver()
	if len(f.inbox.messages) != before {
		t.Fatal("a held task reached the receiver")
	}
	pending, err := f.store.HeldHandoffs(ctx, scope, f.now)
	if err != nil || len(pending) != 1 || pending[0].ID != held {
		t.Fatalf("pending: %v %v", pending, err)
	}
	if _, err := f.store.ReleaseHold(ctx, scope, held, f.now); err != nil {
		t.Fatal(err)
	}
	deliver()
	if len(f.inbox.messages) == before || !strings.Contains(string(f.inbox.messages[len(f.inbox.messages)-1].Data), held) {
		t.Fatal("a released task was not delivered")
	}

	res, _ = caller.rpc("SendMessage", a2aMessage("h2", "Review the lease"))
	refused, _ := taskOf(t, res)
	if _, err := f.store.RefuseHold(ctx, scope, refused, f.now); err != nil {
		t.Fatal(err)
	}
	if res, _ := caller.rpc("GetTask", map[string]any{"id": refused}); res == nil {
		t.Fatal("get")
	} else if _, s := taskOf(t, res); s != "TASK_STATE_REJECTED" {
		t.Fatalf("refused: %s", s)
	}
}

func TestA2AOutboundChain(t *testing.T) {
	f, org := newCrossAccountFixture(t)
	ctx := t.Context()
	agent := newOutsideAgent(t)
	// Gregale's own A2A host is the fake agent too.
	client := agent.srv.Client()
	inner := client.Transport
	target, _ := url.Parse(agent.srv.URL)
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "api.example.test" {
			r = r.Clone(r.Context())
			r.URL.Host, r.Host = target.Host, target.Host
		}
		return inner.RoundTrip(r)
	})
	f.h.A2AClient = client
	f.h.A2AOutboundReleased = func(context.Context, state.Account, string) bool { return true }
	f.store.WithA2AChainHash(f.h.Callbacks.A2AChainHash)
	owner := state.Account{ID: callbackAccount}
	for name, card := range map[string]string{"outside": agent.srv.URL, "research": agent.srv.URL + "/gregale-card.json"} {
		w := ownerCall(t, func(w http.ResponseWriter, r *http.Request) { f.h.CreateA2ARemote(w, r, owner, org) }, "",
			map[string]any{"name": name, "card_url": card, "estimate_cents": 0, "approval": "never", "credential": "k-1"})
		if w.Code != http.StatusCreated {
			t.Fatalf("remote %s: %d %s", name, w.Code, w.Body.String())
		}
	}
	sendOne := func(call, remote string) json.RawMessage {
		t.Helper()
		handoffID(t, f.call(t, "worker", "handoff", call, map[string]any{"agent": "a2a:" + remote, "task": "Find papers"}), "pending")
		if _, err := deliverAll(ctx, f.h); err != nil {
			t.Fatal(err)
		}
		_, _, _, sent := agent.seen()
		return sent[len(sent)-1]
	}

	// A remote outside Gregale gets no chain.
	if sent := sendOne("o1", "outside"); strings.Contains(string(sent), agents.A2AChainExtension) {
		t.Fatalf("chain sent outside Gregale: %s", sent)
	}

	// A Gregale agent gets the chain: the sending app as the one ancestor.
	sent := sendOne("o2", "research")
	var p struct {
		Message struct {
			Metadata map[string]string `json:"metadata"`
		} `json:"message"`
	}
	if err := json.Unmarshal(sent, &p); err != nil {
		t.Fatal(err)
	}
	token := p.Message.Metadata[agents.A2AChainExtension]
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != "agch1" {
		t.Fatalf("chain token: %q in %s", token, sent)
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims struct {
		Aud   string   `json:"aud"`
		Depth int      `json:"depth"`
		Anc   []string `json:"anc"`
	}
	if err := json.Unmarshal(body, &claims); err != nil || claims.Aud != "research" || claims.Depth != 1 ||
		len(claims.Anc) != 1 || claims.Anc[0] != f.h.Callbacks.A2AChainHash(eventApp) {
		t.Fatalf("claims: %s %v", body, err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
