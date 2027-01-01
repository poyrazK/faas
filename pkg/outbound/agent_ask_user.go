package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
)

// AgentConversationQuestions keeps what a conversation's turn asks its user
// (ADR-20261224213000 amendment 5).
type AgentConversationQuestions interface {
	// SaveConversationQuestion keeps the turn's question for its reply, in
	// place of an earlier one.
	SaveConversationQuestion(ctx context.Context, run AgentRunIdentity, q api.AgentConversationQuestion) error
}

// askUserTool is the gateway's own, like none of the policy's tools: every
// turn of a conversation lists it, and calls spend no tool-call budget. It
// does not wait. A turn that waited would keep its VM for a user who may
// answer tomorrow.
var askUserTool = &mcp.Tool{Name: api.AgentCapabilityAskUser,
	Description: "Ask the user you are talking with a question that you cannot go on without. " +
		"The user sees it when your turn ends, and answers with the next message, so end your turn right after this call. " +
		"The question is shown below your reply: do not repeat it there.",
	InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"question"},
		"properties": map[string]any{
			"question": map[string]any{"type": "string", "minLength": 1, "maxLength": api.AgentConversationQuestionMaxBytes},
			"choices": map[string]any{"type": "array", "minItems": 2, "maxItems": api.AgentConversationChoicesMax,
				"description": "Answers to pick from, when a few cover it. The user may still write another.",
				"items":       map[string]any{"type": "string", "minLength": 1, "maxLength": api.AgentConversationChoiceMaxBytes}}}}}

func askUser(store AgentConversationQuestions, run AgentRunIdentity) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in struct {
			Question string   `json:"question"`
			Choices  []string `json:"choices"`
		}
		if json.Unmarshal(req.Params.Arguments, &in) != nil {
			return errorResult(askUserTool.Name + ": question must be text, and choices a list of texts"), nil
		}
		q, err := agentcontent.Question(api.AgentConversationQuestion{Text: in.Question, Choices: in.Choices})
		if err != nil {
			return errorResult(askUserTool.Name + ": " + err.Error()), nil
		}
		ctx, cancel := context.WithTimeout(ctx, capabilityChargeTimeout)
		defer cancel()
		if err := store.SaveConversationQuestion(ctx, run, q); err != nil {
			return errorResult(askUserTool.Name + " is unavailable; ask in your reply instead"), nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{
			Text: "The user will see the question when your turn ends. End your turn now; the answer is the next message."}}}, nil
	}
}

// SaveConversationQuestion implements AgentConversationQuestions.
func (a *PostgresAgentRuns) SaveConversationQuestion(ctx context.Context, run AgentRunIdentity, q api.AgentConversationQuestion) error {
	raw, err := json.Marshal(q)
	if err != nil {
		return fmt.Errorf("encode conversation question: %w", err)
	}
	saved, err := a.pool.Exec(ctx, `
		INSERT INTO agent_conversation_drafts (run_id, call_id, content, question)
		SELECT run.id, gen_random_uuid(), '', $3::jsonb FROM agent_runs run
		 WHERE run.id = $1::uuid AND run.lease_token = $2 AND run.state = 'running'
		ON CONFLICT (run_id) DO UPDATE SET question = excluded.question, updated_at = now()`,
		run.RunID, run.LeaseToken, string(raw))
	if err != nil {
		return fmt.Errorf("save conversation question: %w", err)
	}
	if saved.RowsAffected() == 0 {
		return errors.New("save conversation question: the run no longer runs under this lease")
	}
	return nil
}
