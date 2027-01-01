package api

import (
	"encoding/json"
	"time"
)

// Conversations a platform tenant holds with an agent it buys, and the events
// sellers and customers hear over webhooks (ADR-20261222164500 amendment 9).

// Account events about the agents a seller's customers use. agent_run.finished
// already covers their runs.
const (
	// AgentSchedulePausedWebhookEvent: a customer's schedule stopped by
	// itself, after refusals or failed runs.
	AgentSchedulePausedWebhookEvent = "agent_schedule.paused"
	// AgentCustomerLimitWebhookEvent: a customer was refused a run for a limit
	// it reached, once per limit and period.
	AgentCustomerLimitWebhookEvent = "agent_customer_limit.reached"
	// AgentChargeDisputedWebhookEvent: a customer disputed what a run cost it.
	AgentChargeDisputedWebhookEvent = "agent_charge.disputed"
	// AgentChatPersonRequestedWebhookEvent: a customer's chat asks for a
	// person, once per takeover.
	AgentChatPersonRequestedWebhookEvent = "agent_chat.person_requested"
)

// Events a receiver of one tenant hears: the seller's receivers for the
// tenant, and the one the tenant sets itself.
const (
	CustomerAgentRunFinishedWebhookEvent    = "platform_tenant.agent_run.finished"
	CustomerAgentSchedulePausedWebhookEvent = "platform_tenant.agent_schedule.paused"
	CustomerAgentLimitWebhookEvent          = "platform_tenant.agent_limit.reached"
	// CustomerAgentChargeDisputeDecidedWebhookEvent: the seller answered the
	// tenant's dispute.
	CustomerAgentChargeDisputeDecidedWebhookEvent = "platform_tenant.agent_charge.dispute_decided"
)

// CustomerAgentWebhookEvents is what a tenant's own receiver may name.
var CustomerAgentWebhookEvents = []string{CustomerAgentRunFinishedWebhookEvent, CustomerAgentSchedulePausedWebhookEvent, CustomerAgentLimitWebhookEvent,
	CustomerAgentChargeDisputeDecidedWebhookEvent}

// CustomerAgentRunFinishedPayload is the platform_tenant.agent_run.finished
// body: the run as its customer sees it. A result too large for an event is
// left out, and ResultOmitted set.
type CustomerAgentRunFinishedPayload struct {
	RunID             string            `json:"run_id"`
	Agent             string            `json:"agent"`
	Title             string            `json:"title"`
	State             string            `json:"state"`
	StartedByCustomer bool              `json:"started_by_customer"`
	Scheduled         bool              `json:"scheduled,omitempty"`
	ConversationID    string            `json:"conversation_id,omitempty"`
	Result            json.RawMessage   `json:"result,omitempty"`
	ResultOmitted     bool              `json:"result_omitted,omitempty"`
	Files             []AgentOutputFile `json:"files,omitempty"`
	FinishedAt        time.Time         `json:"finished_at"`
}

// AgentSchedulePausedPayload is the body of both schedule events. Tenant is
// set for the seller only. Reason is refused or failing.
type AgentSchedulePausedPayload struct {
	Tenant      string `json:"tenant,omitempty"`
	ScheduleID  string `json:"schedule_id"`
	Agent       string `json:"agent"`
	Reason      string `json:"reason"`
	LastRefusal string `json:"last_refusal,omitempty"`
}

// AgentCustomerLimitPayload is the body of both limit events. Tenant is set
// for the seller only. PeriodStart is the UTC day, or the first day of the
// month, the limit counts from. Agent is empty for a limit on all agents.
type AgentCustomerLimitPayload struct {
	Tenant      string `json:"tenant,omitempty"`
	Agent       string `json:"agent,omitempty"`
	Limit       string `json:"limit"`
	Max         int64  `json:"max"`
	PeriodStart string `json:"period_start"`
}

// CreateCustomerAgentConversationRequest is the body of
// POST /v1/platform-tenant-self/agents/{agent}/conversations: the first
// message, with the agent's inputs and files, which the conversation keeps.
type CreateCustomerAgentConversationRequest struct {
	Inputs    json.RawMessage `json:"inputs,omitempty"`
	Message   string          `json:"message"`
	FilesID   string          `json:"files_id,omitempty"`
	DedupeKey string          `json:"dedupe_key,omitempty"`
}

// SendCustomerAgentMessageRequest is the body of
// POST /v1/platform-tenant-self/agent-conversations/{id}/messages.
type SendCustomerAgentMessageRequest struct {
	// Message may be empty only with Replaces: the same text again.
	Message   string `json:"message"`
	DedupeKey string `json:"dedupe_key,omitempty"`
	// Replaces is the seq of the customer's last message. This one takes its
	// place, and is a new message for the offer's price.
	Replaces int64 `json:"replaces,omitempty"`
}

// CustomerAgentConversation is a conversation as its customer sees it. State
// is idle or working. RunID is the run that answers now, and Draft its text
// so far.
type CustomerAgentConversation struct {
	ID            string     `json:"id"`
	Agent         string     `json:"agent"`
	Title         string     `json:"title"`
	State         string     `json:"state"`
	RunID         string     `json:"run_id,omitempty"`
	Draft         string     `json:"draft,omitempty"`
	Messages      int        `json:"messages"`
	CreatedAt     time.Time  `json:"created_at"`
	LastMessageAt *time.Time `json:"last_message_at,omitempty"`
	ExpiresAt     time.Time  `json:"expires_at"`
	// MessagesLeft is how many more messages the conversation's one price
	// covers; absent when each message is charged.
	MessagesLeft *int `json:"messages_left,omitempty"`
	// Person is the newest time a person of the seller's was asked for or
	// joined, and CanAskPerson whether the customer can ask for one now. While
	// one has the conversation its messages start no run and cost nothing.
	Person       *CustomerAgentPerson `json:"person,omitempty"`
	CanAskPerson bool                 `json:"can_ask_person,omitempty"`
}

type CustomerAgentConversationList struct {
	Items      []CustomerAgentConversation `json:"items"`
	NextBefore string                      `json:"next_before,omitempty"`
}

// CustomerAgentMessage is one message or reply. Error says in the customer's
// words why a message got no answer; its Code is stable.
type CustomerAgentMessage struct {
	Seq int64 `json:"seq"`
	// Role is user, assistant, or person for what Author of the seller's wrote.
	Role      string `json:"role"`
	Author    string `json:"author,omitempty"`
	State     string `json:"state"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated,omitempty"`
	ReplyTo   int64  `json:"reply_to,omitempty"`
	// Replaces: this message took the place of the user's messages from that
	// seq on, and of the replies to them. Those are no longer listed.
	Replaces int64  `json:"replaces,omitempty"`
	RunID    string `json:"run_id,omitempty"`
	// Question is what the reply asks. The next message is its answer.
	Question  *AgentConversationQuestion `json:"question,omitempty"`
	Error     *AgentRunOutcome           `json:"error,omitempty"`
	CreatedAt time.Time                  `json:"created_at"`
}

type CustomerAgentMessageList struct {
	Items     []CustomerAgentMessage `json:"items"`
	NextAfter int64                  `json:"next_after,omitempty"`
}

// PutCustomerAgentWebhookRequest is the body of
// PUT /v1/platform-tenant-self/agent-webhook. It replaces the receiver. No
// events means all of CustomerAgentWebhookEvents.
type PutCustomerAgentWebhookRequest struct {
	URL    string   `json:"url"`
	Events []string `json:"events,omitempty"`
}

// CustomerAgentWebhook is a tenant's own receiver. Secret signs its
// deliveries; only the PUT that made it returns it.
type CustomerAgentWebhook struct {
	URL       string    `json:"url"`
	Events    []string  `json:"events"`
	Secret    string    `json:"secret,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}
