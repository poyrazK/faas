package outbound

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// adr: 20270101104445: only a turn of a customer's conversation that a person
// can take over may ask for one, and asking spends none of the run's calls.

type fakePeople struct {
	reason string
	err    error
}

func (f *fakePeople) AskPerson(_ context.Context, _ AgentRunIdentity, reason string) error {
	f.reason = reason
	return f.err
}

func TestAskPerson(t *testing.T) {
	store := &fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Policy: &api.AgentCapabilityPolicy{}, Conversation: true}}
	srv, g := serveCapabilityGateway(t, store)
	people := &fakePeople{}
	g.People = people
	ask := func(reason any) (string, bool) {
		t.Helper()
		res, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: api.AgentCapabilityAskPerson, Arguments: map[string]any{"reason": reason}})
		if err != nil {
			return err.Error(), true
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	if _, failed := ask("help"); !failed || people.reason != "" {
		t.Error("a run nobody can take over asked for a person")
	}
	store.caps.Person = true
	if text, failed := ask(" wants a refund "); failed || people.reason != "wants a refund" {
		t.Errorf("asked %q: %s %v", people.reason, text, failed)
	}
	for _, reason := range []any{"", "  ", strings.Repeat("x", api.AgentTakeoverReasonMaxBytes+1), 7} {
		if _, failed := ask(reason); !failed {
			t.Errorf("reason %.10v was accepted", reason)
		}
	}
	people.err = errors.New("down")
	if text, failed := ask("help"); !failed || strings.Contains(text, "down") {
		t.Errorf("a store that is down: %s %v", text, failed)
	}
	if store.calls != 0 {
		t.Errorf("asking spent %d tool calls", store.calls)
	}
}

func TestPostgresAskPerson(t *testing.T) {
	pool := agentRunsPool(t)
	ctx := context.Background()
	account, tenant := uuid.NewString(), uuid.NewString()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO accounts (id, plan) VALUES ($1, 'scale')`, account)
	exec(`INSERT INTO platform_tenants (id, account_id, external_ref, name) VALUES ($1, $2, 'ada', 'Ada')`, tenant, account)
	store := agents.New(pool)
	agent, _, err := store.CreateAgent(ctx, account, "helper", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"}, PromptTemplate: "go", TimeoutSec: 300}, 10)
	if err != nil {
		t.Fatal(err)
	}
	conv, _, err := store.StartConversation(ctx, agents.NewConversation{AccountID: account, Agent: "helper", TenantID: tenant, Message: &agents.NewMessage{Content: "hi"},
		Limits: agents.ConversationLimits{Open: 5, Runs: agents.AdmitLimits{RunsPerDay: 10, QueuedMax: 10, TimeoutMaxSec: 3600, RAMMBMax: 4096}}})
	if err != nil {
		t.Fatal(err)
	}
	lease := uuid.NewString()
	claim, found, err := store.ClaimRun(ctx, "agentd-1", lease, time.Minute, func(string) int { return 5 })
	if err != nil || !found {
		t.Fatalf("claim %v %v", found, err)
	}
	if err := store.MarkRunning(ctx, claim.RunID, lease, "agents-1", "agent-"+claim.RunID, 1000); err != nil {
		t.Fatal(err)
	}
	a, err := NewPostgresAgentRuns(pool)
	if err != nil {
		t.Fatal(err)
	}
	run := AgentRunIdentity{AccountID: account, RunID: claim.RunID, LeaseToken: lease, AgentID: agent.ID, AgentVersion: 1, TenantID: tenant}
	can := func(want bool) {
		t.Helper()
		caps, ok, err := a.AgentRunCapabilities(ctx, run)
		if err != nil || !ok || caps.Person != want {
			t.Fatalf("capabilities %+v %v %v, want person %v", caps, ok, err, want)
		}
		if err := a.AskPerson(ctx, run, "wants a refund"); (err == nil) != want {
			t.Fatalf("ask = %v, want it to work: %v", err, want)
		}
	}
	can(false)
	if _, _, err := store.PutOffer(ctx, account, "helper", agents.OfferSpec{Title: "Helper", Chat: true, ChatPerson: true, CustomerStart: true,
		PricingModel: api.AgentPricingPerRun, PriceMillicents: 5000, ModelKey: "seller", InputSchema: `{"type":"object"}`}, 10); err != nil {
		t.Fatal(err)
	}
	can(false) // nobody is in the inbox
	if _, err := store.PutInboxPeople(ctx, account, []agents.InboxPerson{{Email: "ada@seller.example", Name: "Ada"}}); err != nil {
		t.Fatal(err)
	}
	can(false) // the seller's own conversation, not one a customer started
	exec(`UPDATE agent_conversations SET customer_started = true WHERE id = $1`, conv.ID)
	can(true)
	can(true) // asking again changes nothing
	var asked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_chat_takeovers WHERE conversation_id = $1 AND asked_by = 'agent' AND state = 'waiting'`, conv.ID).Scan(&asked); err != nil || asked != 1 {
		t.Fatalf("%d takeovers, %v", asked, err)
	}
	run.LeaseToken = uuid.NewString()
	if err := a.AskPerson(ctx, run, "x"); err == nil {
		t.Error("another lease asked")
	}
}
