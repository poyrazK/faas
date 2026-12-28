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

// adr: 20261224213000 amendment 5 — only a conversation's turn has a user to
// ask. Asking does not wait, and spends none of the run's tool calls.

type fakeQuestions struct {
	asked api.AgentConversationQuestion
	err   error
}

func (f *fakeQuestions) SaveConversationQuestion(_ context.Context, _ AgentRunIdentity, q api.AgentConversationQuestion) error {
	f.asked = q
	return f.err
}

func TestAskUser(t *testing.T) {
	store := &fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Policy: &api.AgentCapabilityPolicy{}}}
	srv, g := serveCapabilityGateway(t, store)
	questions := &fakeQuestions{}
	g.Questions = questions
	ask := func(args map[string]any) (string, bool) {
		t.Helper()
		res, err := connect(t, srv).CallTool(context.Background(), &mcp.CallToolParams{Name: api.AgentCapabilityAskUser, Arguments: args})
		if err != nil {
			return err.Error(), true
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	valid := map[string]any{"question": "Which site?", "choices": []string{"A", "B"}}
	if _, failed := ask(valid); !failed || questions.asked.Text != "" {
		t.Error("a run outside a conversation asked")
	}
	store.caps.Conversation = true
	if text, failed := ask(valid); failed || !strings.Contains(text, "End your turn") {
		t.Errorf("asked: %s %v", text, failed)
	}
	if questions.asked.Text != "Which site?" || len(questions.asked.Choices) != 2 {
		t.Errorf("saved %+v", questions.asked)
	}
	if _, failed := ask(map[string]any{"question": "Which?", "choices": []string{"only"}}); !failed {
		t.Error("one choice was accepted")
	}
	questions.err = errors.New("down")
	if text, failed := ask(valid); !failed || strings.Contains(text, "down") {
		t.Errorf("a store that is down: %s %v", text, failed)
	}
	if store.calls != 0 {
		t.Errorf("asking spent %d tool calls", store.calls)
	}
}

// TestPostgresConversationTurn follows a turn from the gateway to its reply.
func TestPostgresConversationTurn(t *testing.T) {
	pool := agentRunsPool(t)
	ctx := context.Background()
	account := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO accounts (id, plan) VALUES ($1, 'scale')`, account); err != nil {
		t.Fatal(err)
	}
	store := agents.New(pool)
	agent, _, err := store.CreateAgent(ctx, account, "helper", "", agents.VersionSpec{Harness: agents.Harness{Preset: "codex"},
		PromptTemplate: "go", TimeoutSec: 300}, 10)
	if err != nil {
		t.Fatal(err)
	}
	conv, _, err := store.StartConversation(ctx, agents.NewConversation{AccountID: account, Agent: "helper", Message: &agents.NewMessage{Content: "hi"},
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
	run := AgentRunIdentity{AccountID: account, RunID: claim.RunID, LeaseToken: lease, AgentID: agent.ID, AgentVersion: 1}
	if caps, ok, err := a.AgentRunCapabilities(ctx, run); err != nil || !ok || !caps.Conversation {
		t.Fatalf("capabilities %+v %v %v", caps, ok, err)
	}
	other := run
	other.LeaseToken = uuid.NewString()
	question := api.AgentConversationQuestion{Text: "Which site?", Choices: []string{"A", "B"}}
	if err := a.SaveConversationQuestion(ctx, other, question); err == nil {
		t.Error("another lease asked")
	}
	if err := a.SaveConversationQuestion(ctx, run, question); err != nil {
		t.Fatal(err)
	}
	// What the turn writes next keeps the question.
	if err := a.SaveConversationDraft(ctx, run, uuid.NewString(), turnDraft{text: "Asked.", activity: "Bash"}); err != nil {
		t.Fatal(err)
	}
	live, err := store.FollowConversation(ctx, account, conv.ID)
	if err != nil || live.Draft != "Asked." || live.Activity != "Bash" {
		t.Fatalf("live %+v %v", live, err)
	}
	// A later call that has said nothing yet ends the activity, not the text.
	if err := a.SaveConversationDraft(ctx, run, uuid.NewString(), turnDraft{}); err != nil {
		t.Fatal(err)
	}
	next, err := store.FollowConversation(ctx, account, conv.ID)
	if err != nil || next.Draft != "Asked." || next.CallID != live.CallID || next.Activity != "" {
		t.Fatalf("after an empty save %+v %v", next, err)
	}
	if err := a.SaveConversationDraft(ctx, run, uuid.NewString(), turnDraft{text: "More."}); err != nil {
		t.Fatal(err)
	}
	if next, err = store.FollowConversation(ctx, account, conv.ID); err != nil || next.Draft != "More." || next.CallID == live.CallID {
		t.Fatalf("after another call spoke %+v %v", next, err)
	}
	if err := store.FinishRun(ctx, account, claim.RunID, lease, agents.Finish{State: agents.StateSucceeded, Reply: agents.Reply{Text: "Asked."}}); err != nil {
		t.Fatal(err)
	}
	messages, err := store.ConversationMessages(ctx, account, conv.ID, 1, 10)
	if err != nil || len(messages) != 1 || messages[0].Question == nil || messages[0].Question.Text != question.Text || len(messages[0].Question.Choices) != 2 {
		t.Fatalf("reply %+v %v", messages, err)
	}
}
