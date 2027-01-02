package api

import (
	"encoding/json"
	"time"
)

// Conversations with hosted agents (ADR-20261224213000).

const (
	// CodeAgentConversationNotFound: the account has no such conversation,
	// or it was deleted or expired.
	CodeAgentConversationNotFound = "agent_conversation_not_found"
	// CodeAgentConversationFull: the conversation holds all the messages it
	// can; start another.
	CodeAgentConversationFull = "agent_conversation_full"
	// CodeAgentConversationsUnavailable: conversations are not switched on
	// for the account.
	CodeAgentConversationsUnavailable = "agent_conversations_unavailable"
	// CodeAgentConversationBudgetReached: the model calls of the
	// conversation's turns cost all that its budget allows.
	CodeAgentConversationBudgetReached = "agent_conversation_budget_reached"
	// CodeAgentConversationFileNotFound: a message names a file that was not
	// uploaded to its conversation, was sent already, or waited too long.
	CodeAgentConversationFileNotFound = "agent_conversation_file_not_found"
	// CodeAgentConversationBusy: a message cannot be replaced while the agent
	// works or a message waits.
	CodeAgentConversationBusy = "agent_conversation_busy"
	// CodeAgentMessageNotLast: only a user's last message can be replaced.
	CodeAgentMessageNotLast = "agent_message_not_last"
)

// States of an AgentConversation.
const (
	AgentConversationIdle    = "idle"
	AgentConversationWorking = "working"
)

// AgentConversationWaitsApproval is WaitingFor of a turn whose tool call
// waits for the agent's owner to approve it.
const AgentConversationWaitsApproval = "approval"

// What a running turn does, as an AgentConversationActivity's Kind.
const (
	AgentActivityReadingFiles    = "reading_files"
	AgentActivityEditingFiles    = "editing_files"
	AgentActivityRunningCommands = "running_commands"
	AgentActivityBrowsing        = "browsing"
	AgentActivityPlanning        = "planning"
	AgentActivityUsingTool       = "using_tool"
)

// States of an AgentConversationMessage. A user's message is queued, then
// working while its turn runs, then done, failed or cancelled; a reply has
// the end state of its turn.
const (
	AgentMessageQueued    = "queued"
	AgentMessageWorking   = "working"
	AgentMessageDone      = "done"
	AgentMessageFailed    = "failed"
	AgentMessageCancelled = "cancelled"
)

// CreateAgentConversationRequest is the body of POST
// /v1/agents/{agent}/conversations. Every field is optional.
type CreateAgentConversationRequest struct {
	// Version is the agent version every turn runs; omitted, the version a
	// run would get now.
	Version  int             `json:"version,omitempty"`
	Tenant   string          `json:"tenant,omitempty"`
	Inputs   json.RawMessage `json:"inputs,omitempty"`
	Checkout *AgentCheckout  `json:"checkout,omitempty"`
	// InputUntrusted marks inputs and messages as text an outsider may
	// have written: every turn starts tainted.
	InputUntrusted bool   `json:"input_untrusted,omitempty"`
	DedupeKey      string `json:"dedupe_key,omitempty"`
	// AIBudgetMillicents caps what the model calls of all turns cost
	// together; omitted, only each turn's own budget applies.
	AIBudgetMillicents int64 `json:"ai_budget_millicents,omitempty"`
	// Message is the first message; its turn starts at once. It has no
	// files: they are uploaded to a conversation.
	Message *SendAgentMessageRequest `json:"message,omitempty"`
}

// SendAgentMessageRequest is the body of POST
// /v1/agent-conversations/{id}/messages. Sending the same dedupe_key again
// returns the first message.
type SendAgentMessageRequest struct {
	// Content may be empty only with Replaces: the same text again.
	Content   string `json:"content"`
	DedupeKey string `json:"dedupe_key,omitempty"`
	// Files are the IDs of files uploaded to the conversation. A message that
	// replaces another keeps the files of that one when Files is omitted.
	Files []string `json:"files,omitempty"`
	// Replaces is the seq of the user's last message. This one takes its
	// place: the agent forgets that turn and starts from the files before it.
	Replaces int64 `json:"replaces,omitempty"`
}

// UpdateAgentConversationRequest is the body of PATCH
// /v1/agent-conversations/{id}. An omitted field stays as it is. A turn that
// runs keeps the version and the budget it started with.
type UpdateAgentConversationRequest struct {
	// AIBudgetMillicents of 0 removes the limit.
	AIBudgetMillicents *int64 `json:"ai_budget_millicents,omitempty"`
	// AgentVersion is the version of the next turns; 0 is the one that a new
	// conversation would get now.
	AgentVersion *int `json:"agent_version,omitempty"`
}

// AgentConversationUpload is a file to send with a message, by its ID.
type AgentConversationUpload struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// AgentConversationFile is a file of a message, read by its name.
type AgentConversationFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// AgentConversation is one conversation with an agent.
type AgentConversation struct {
	ID           string `json:"id"`
	Agent        string `json:"agent"`
	AgentID      string `json:"agent_id"`
	AgentVersion int    `json:"agent_version"`
	Tenant       string `json:"tenant,omitempty"`
	State        string `json:"state"`
	// RunID is the running turn's run.
	RunID string `json:"run_id,omitempty"`
	// WaitingFor is "approval" while the turn waits for a decision.
	WaitingFor string `json:"waiting_for,omitempty"`
	// QueuedMessages wait behind the running turn.
	QueuedMessages int `json:"queued_messages"`
	// MessageCount counts messages and replies; it is the newest seq.
	MessageCount  int            `json:"message_count"`
	Checkout      *AgentCheckout `json:"checkout,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	LastMessageAt *time.Time     `json:"last_message_at,omitempty"`
	// AIBudgetMillicents is the cap on all turns' model calls, if it has
	// one, and AISpentMillicents what they have cost.
	AIBudgetMillicents int64 `json:"ai_budget_millicents,omitempty"`
	AISpentMillicents  int64 `json:"ai_spent_millicents"`
	// ExpiresAt moves with every message sent.
	ExpiresAt time.Time `json:"expires_at"`
}

// AgentConversationList is a page of conversations, newest first.
type AgentConversationList struct {
	Items      []AgentConversation `json:"items"`
	NextBefore string              `json:"next_before,omitempty"`
}

// AgentConversationMessage is a user's message or the agent's reply.
type AgentConversationMessage struct {
	Seq     int64  `json:"seq"`
	Role    string `json:"role"` // user or assistant
	State   string `json:"state"`
	Content string `json:"content"`
	// Truncated: the start of a long reply is missing.
	Truncated bool `json:"truncated,omitempty"`
	// ReplyTo is the seq of the message a reply answers.
	ReplyTo int64 `json:"reply_to,omitempty"`
	// Replaces: this message took the place of the user's messages from that
	// seq on, and of the replies to them. Those are no longer listed.
	Replaces int64  `json:"replaces,omitempty"`
	RunID    string `json:"run_id,omitempty"`
	// Files are what the user sent, or what the agent wrote to output/.
	Files []AgentConversationFile `json:"files,omitempty"`
	// Question is what the reply asks. The next message is its answer.
	Question *AgentConversationQuestion `json:"question,omitempty"`
	// Error says why the turn failed or never started.
	Error     *AgentRunOutcome `json:"error,omitempty"`
	CreatedAt time.Time        `json:"created_at"`
}

// AgentConversationWebhookPayload is agent_conversation.replied and
// agent_conversation.message_failed.
type AgentConversationWebhookPayload struct {
	ConversationID string `json:"conversation_id"`
	Agent          string `json:"agent"`
	AgentID        string `json:"agent_id"`
	Tenant         string `json:"tenant,omitempty"`
	// MessageSeq is the user's message that ended.
	MessageSeq int64 `json:"message_seq"`
	// Message is the reply, or the user's message when no turn ran for it.
	Message AgentConversationMessage `json:"message"`
}

// AgentConversationQuestion is what an agent asks its user at the end of a
// turn. Choices are suggestions: any message answers it.
type AgentConversationQuestion struct {
	Text    string   `json:"text"`
	Choices []string `json:"choices,omitempty"`
}

// AgentConversationStatus is a stream's state event.
type AgentConversationStatus struct {
	State          string `json:"state"`
	RunID          string `json:"run_id,omitempty"`
	WaitingFor     string `json:"waiting_for,omitempty"`
	QueuedMessages int    `json:"queued_messages"`
}

// AgentConversationActivity is a stream's activity event: the tool the
// running turn asked for last. Kind is empty while it uses none. Browser
// tokens see only Kind.
type AgentConversationActivity struct {
	RunID string `json:"run_id,omitempty"`
	Tool  string `json:"tool,omitempty"`
	Kind  string `json:"kind"`
}

// AgentConversationApprovals is a stream's approvals event: every call that
// waits for a decision now. Browser tokens do not get it.
type AgentConversationApprovals struct {
	Items []AgentRunApproval `json:"items"`
}

// AgentConversationDraft is a stream's draft event: what the agent is
// writing. Text goes after the text before it, or replaces it when Reset is
// set. The reply that is saved later is what counts.
type AgentConversationDraft struct {
	RunID string `json:"run_id,omitempty"`
	Text  string `json:"text"`
	Reset bool   `json:"reset,omitempty"`
}

// AgentConversationMessageList is a page of messages, oldest first.
type AgentConversationMessageList struct {
	Items []AgentConversationMessage `json:"items"`
	// NextAfter continues the listing; absent on the last page.
	NextAfter int64 `json:"next_after,omitempty"`
}

// AgentConversationTokenPrefix starts every browser token of a conversation.
const AgentConversationTokenPrefix = "gcv_"

// CodeAgentConversationTokenSpent: a browser token sent all its messages.
const CodeAgentConversationTokenSpent = "agent_conversation_token_spent"

// CreateAgentConversationTokenRequest is the body of POST
// /v1/agent-conversations/{id}/tokens.
type CreateAgentConversationTokenRequest struct {
	// AllowedOrigins are the web origins that may use the token.
	AllowedOrigins []string `json:"allowed_origins"`
	TTLSeconds     int      `json:"ttl_seconds,omitempty"`
	// MaxMessages is how many messages the token may send.
	MaxMessages int `json:"max_messages,omitempty"`
	// Files lets the page send files and read those of the conversation.
	Files bool `json:"files,omitempty"`
}

// AgentConversationToken is a new token. It is shown once.
type AgentConversationToken struct {
	Token          string    `json:"token"`
	ConversationID string    `json:"conversation_id"`
	AllowedOrigins []string  `json:"allowed_origins"`
	MaxMessages    int       `json:"max_messages"`
	Files          bool      `json:"files,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// AgentChat is what a browser token sees of its conversation. It names no
// run, agent version or repository.
type AgentChat struct {
	State          string `json:"state"`
	WaitingFor     string `json:"waiting_for,omitempty"`
	QueuedMessages int    `json:"queued_messages"`
	MessageCount   int    `json:"message_count"`
	MessagesLeft   int    `json:"messages_left"`
	// Files says the page may send and read files.
	Files          bool      `json:"files,omitempty"`
	TokenExpiresAt time.Time `json:"token_expires_at"`
}

// AgentChatMessage is a message as a browser token sees it. ErrorCode says
// why there is no answer, without details meant for the agent's owner.
type AgentChatMessage struct {
	Seq       int64                      `json:"seq"`
	Role      string                     `json:"role"`
	State     string                     `json:"state"`
	Content   string                     `json:"content"`
	Truncated bool                       `json:"truncated,omitempty"`
	ReplyTo   int64                      `json:"reply_to,omitempty"`
	Replaces  int64                      `json:"replaces,omitempty"`
	Files     []AgentConversationFile    `json:"files,omitempty"`
	Question  *AgentConversationQuestion `json:"question,omitempty"`
	ErrorCode string                     `json:"error_code,omitempty"`
	CreatedAt time.Time                  `json:"created_at"`
}

// AgentChatMessageList is a page of messages, oldest first.
type AgentChatMessageList struct {
	Items     []AgentChatMessage `json:"items"`
	NextAfter int64              `json:"next_after,omitempty"`
}
