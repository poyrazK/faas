package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// AgentPersonRequests asks a person of the seller's to take over the
// conversation a run answers in (ADR-20270101104445).
type AgentPersonRequests interface {
	// AskPerson asks once; asking again while one waits changes nothing.
	AskPerson(ctx context.Context, run AgentRunIdentity, reason string) error
}

// askPersonTool is the gateway's own, like askUserTool. It does not wait: the
// agent answers the customer until the person joins.
var askPersonTool = &mcp.Tool{Name: api.AgentCapabilityAskPerson,
	Description: "Ask for a person to take over this conversation, when you cannot help the user or they ask for one. " +
		"Somebody gets a message and joins when they can, which may take a while: tell the user so, and go on helping until then. " +
		"The reason is for that person, not for the user.",
	InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"reason"},
		"properties": map[string]any{
			"reason": map[string]any{"type": "string", "minLength": 1, "maxLength": api.AgentTakeoverReasonMaxBytes,
				"description": "What the user needs, in one or two sentences."}}}}

func askPerson(store AgentPersonRequests, run AgentRunIdentity) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal(req.Params.Arguments, &in) != nil {
			return errorResult(askPersonTool.Name + ": reason must be text"), nil
		}
		reason := strings.TrimSpace(in.Reason)
		if reason == "" || len(reason) > api.AgentTakeoverReasonMaxBytes || !utf8.ValidString(reason) || strings.ContainsRune(reason, 0) {
			return errorResult(fmt.Sprintf("%s: reason must be text of 1 to %d bytes", askPersonTool.Name, api.AgentTakeoverReasonMaxBytes)), nil
		}
		ctx, cancel := context.WithTimeout(ctx, capabilityChargeTimeout)
		defer cancel()
		if err := store.AskPerson(ctx, run, reason); err != nil {
			return errorResult(askPersonTool.Name + " is unavailable; tell the user that you could not reach anyone"), nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{
			Text: "Someone was asked to join. Tell the user, and go on helping until they do."}}}, nil
	}
}

// AskPerson implements AgentPersonRequests. apid's sweep tells the seller.
func (a *PostgresAgentRuns) AskPerson(ctx context.Context, run AgentRunIdentity, reason string) error {
	found := false
	err := a.pool.QueryRow(ctx, `
		WITH chat AS (
			SELECT c.id, c.account_id FROM agent_runs run
			  JOIN agent_conversation_messages turn ON turn.run_id = run.id AND turn.role = 'user'
			  JOIN agent_conversations c ON c.id = turn.conversation_id AND c.customer_started AND c.deleted_at IS NULL
			 WHERE run.id = $1::uuid AND run.lease_token = $2 AND run.state = 'running' AND `+personReachable+`
		), asked AS (
			INSERT INTO agent_chat_takeovers (account_id, conversation_id, asked_by, reason, notice_due_at)
			SELECT account_id, id, 'agent', $3, now() FROM chat
			ON CONFLICT (conversation_id) WHERE state <> 'ended' DO NOTHING RETURNING conversation_id
		)
		SELECT EXISTS (SELECT 1 FROM chat), (SELECT pg_notify('agent_conversation_changed', conversation_id::text) FROM asked)::text`,
		run.RunID, run.LeaseToken, reason).Scan(&found, new(*string))
	if err != nil {
		return fmt.Errorf("ask for a person: %w", err)
	}
	if !found {
		return errors.New("ask for a person: the run answers no customer's conversation that a person can take over")
	}
	return nil
}

// personReachable: the run's agent is offered with a person, and the seller's
// inbox has somebody in it.
const personReachable = `EXISTS (SELECT 1 FROM agent_offers offer JOIN agent_offer_revisions terms ON terms.agent_id = offer.agent_id AND terms.revision = offer.latest_revision
	WHERE offer.agent_id = run.agent_id AND offer.state = 'active' AND terms.chat_person)
	AND EXISTS (SELECT 1 FROM agent_inbox_people person WHERE person.account_id = run.account_id)`
