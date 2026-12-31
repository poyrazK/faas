package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// What an account's receivers hear of its conversations (ADR-20261224213000
// amendment 7). Every message a user sent ends in one event, queued in the
// transaction that ends it, except in a conversation that was deleted.

// announceReply tells of the reply of a run that ended, if the run was a
// conversation's turn. Call it once the reply and the outputs are saved.
func (s *Store) announceReply(ctx context.Context, tx pgx.Tx, accountID, runID string) error {
	row, err := s.q.AgentRunConversationReply(ctx, tx, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the run's reply: %w", err)
	}
	return s.announceMessage(ctx, tx, accountID, row.ReplySeq, api.AgentConversationWebhookPayload{ConversationID: row.ConversationID,
		Agent: row.AgentName, AgentID: row.AgentID, Tenant: row.TenantID, MessageSeq: row.MessageSeq})
}

// announceUnanswered tells of a message that ended without a turn.
func (s *Store) announceUnanswered(ctx context.Context, tx pgx.Tx, accountID string, c Conversation, seq int64) error {
	return s.announceMessage(ctx, tx, accountID, seq, api.AgentConversationWebhookPayload{ConversationID: c.ID,
		Agent: c.AgentName, AgentID: c.AgentID, Tenant: c.TenantID, MessageSeq: seq})
}

// failExpired ends the messages that still wait in a conversation that
// expired. It reports false for one that was deleted.
func (s *Store) failExpired(ctx context.Context, tx pgx.Tx, ended EndedConversation) (bool, error) {
	row, err := s.q.GetExpiredAgentConversation(ctx, tx, ended.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the expired conversation: %w", err)
	}
	waiting, err := s.q.FailWaitingAgentConversationMessages(ctx, tx, sqlc.FailWaitingAgentConversationMessagesParams{ErrorCode: "conversation_expired",
		ConversationID: row.ID})
	if err != nil {
		return false, fmt.Errorf("fail the expired conversation's messages: %w", err)
	}
	c := Conversation{ID: row.ID, AgentID: row.AgentID, AgentName: row.AgentName, TenantID: row.TenantID}
	for _, seq := range waiting {
		if err := s.announceUnanswered(ctx, tx, ended.AccountID, c, seq); err != nil {
			return false, err
		}
	}
	return true, nil
}

// announceMessage queues the event of the message at seq.
func (s *Store) announceMessage(ctx context.Context, tx pgx.Tx, accountID string, seq int64, payload api.AgentConversationWebhookPayload) error {
	found, err := s.messages(ctx, tx, payload.ConversationID, seq-1, 1)
	if err != nil {
		return err
	}
	if len(found) != 1 || found[0].Seq != seq {
		return fmt.Errorf("agents: conversation %s has no message %d", payload.ConversationID, seq)
	}
	payload.Message = found[0].API()
	event := api.AgentConversationMessageFailedWebhookEvent
	if payload.Message.State == api.AgentMessageDone {
		event = api.AgentConversationRepliedWebhookEvent
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode %s: %w", event, err)
	}
	if err := s.q.InsertAgentConversationWebhookDeliveries(ctx, tx, sqlc.InsertAgentConversationWebhookDeliveriesParams{Event: event, Payload: body,
		ConversationID: payload.ConversationID, MessageSeq: payload.MessageSeq, AccountID: accountID}); err != nil {
		return fmt.Errorf("queue %s: %w", event, err)
	}
	return nil
}

// API is the message as the API and webhooks show it.
func (m Message) API() api.AgentConversationMessage {
	out := api.AgentConversationMessage{Seq: m.Seq, Role: m.Role, State: m.State(), Content: m.Content, Truncated: m.Truncated,
		ReplyTo: m.ReplyTo, RunID: m.RunID, Files: storedFiles(m.Files), Question: m.Question, CreatedAt: m.CreatedAt}
	switch {
	case m.ErrorCode != "" && m.ErrorCode != StateCancelled:
		out.Error = &api.AgentRunOutcome{Code: m.ErrorCode, Message: refusedMessages[m.ErrorCode]}
	case out.State == api.AgentMessageFailed:
		code := m.OutcomeCode
		if code == "" {
			code = m.RunState
		}
		out.Error = &api.AgentRunOutcome{Code: code, Message: m.OutcomeMessage}
	}
	return out
}

// refusedMessages explain why a waiting message got no turn.
var refusedMessages = map[string]string{
	"limit_reached":               "the account reached an agent run limit of its plan before the message's turn came",
	"conversation_budget_reached": "the conversation spent its model budget before the message's turn came",
	"conversation_expired":        "the conversation expired before the message's turn came",
	"spend_cap_reached":           "the account reached its monthly spend cap before the message's turn came",
	"agent_not_found":             "the agent was deleted before the message's turn came",
	"offer_unavailable":           "the agent's offer cannot be billed to the tenant, or the tenant has stored no model key it needs",
	"tenant_inactive":             "the tenant was suspended before the message's turn came",
	"customer_limit_reached":      "the tenant reached one of its limits before the message's turn came",
	"connection_required":         "the tenant has not connected an account the agent works on",
	"spend_held":                  "the tenant reached its spend cap or has an overdue invoice",
	"payment_required":            "the tenant used its free runs and has no saved card or approval",
	"starts_paused":               "the tenant's new runs are paused",
	"files_missing":               "the files the tenant sent are gone",
	"checkout_unavailable":        "the GitHub installation of the conversation's repository is gone",
}

// storedFiles lists the files whose contents are stored.
func storedFiles(files []OutputFile) []api.AgentConversationFile {
	var out []api.AgentConversationFile
	for _, f := range files {
		if f.Key != "" {
			out = append(out, api.AgentConversationFile{Name: f.Name, Size: int64(f.Size)})
		}
	}
	return out
}
