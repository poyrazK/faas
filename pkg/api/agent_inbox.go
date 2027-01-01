package api

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// A person of the seller's takes over a customer's chat (ADR-20270101104445).

const (
	// CodeAgentChatPersonOff: no person takes over chats with this agent.
	CodeAgentChatPersonOff = "agent_chat_person_off"
	// CodeAgentChatPersonJoined: somebody else has the chat.
	CodeAgentChatPersonJoined = "agent_chat_person_joined"
	// CodeAgentChatPersonNotJoined: join the chat before answering in it.
	CodeAgentChatPersonNotJoined = "agent_chat_person_not_joined"
	// CodeAgentChatPersonHas: the customer cannot edit while a person has the
	// chat.
	CodeAgentChatPersonHas = "agent_chat_person_has_chat"
	CodeAgentInboxSession  = "agent_inbox_session"
)

// AgentChatPersonRequestedPayload is the agent_chat.person_requested body. It
// says nothing of what was said. AskedBy is customer or agent.
type AgentChatPersonRequestedPayload struct {
	ConversationID string    `json:"conversation_id"`
	Agent          string    `json:"agent"`
	Tenant         string    `json:"tenant"`
	Visitor        bool      `json:"visitor,omitempty"`
	AskedBy        string    `json:"asked_by"`
	AskedAt        time.Time `json:"asked_at"`
}

// AgentInboxPerson answers a seller's customers, who read the name.
type AgentInboxPerson struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

// AgentInboxRequest is the body of PUT /v1/account/agent-inbox. It replaces
// the people; none closes the inbox.
type AgentInboxRequest struct {
	People []AgentInboxPerson `json:"people"`
}

// AgentInbox is who answers, and the page they do it on.
type AgentInbox struct {
	People []AgentInboxPerson `json:"people"`
	URL    string             `json:"url"`
}

// AgentInboxChat is a customer's conversation as the seller's people see it.
// State is waiting, joined, or empty while the agent has it alone.
type AgentInboxChat struct {
	ID            string     `json:"id"`
	Agent         string     `json:"agent"`
	Title         string     `json:"title"`
	Tenant        string     `json:"tenant"`
	Customer      string     `json:"customer"`
	Visitor       bool       `json:"visitor,omitempty"`
	State         string     `json:"state,omitempty"`
	AskedBy       string     `json:"asked_by,omitempty"`
	Reason        string     `json:"reason,omitempty"`
	AskedAt       *time.Time `json:"asked_at,omitempty"`
	Person        string     `json:"person,omitempty"`
	Mine          bool       `json:"mine,omitempty"`
	AnswerDueAt   *time.Time `json:"answer_due_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	LastMessageAt *time.Time `json:"last_message_at,omitempty"`
}

// AgentInboxChatList holds the chats that wait first. More says that there
// are others.
type AgentInboxChatList struct {
	Items []AgentInboxChat `json:"items"`
	More  bool             `json:"more,omitempty"`
}

// AgentInboxMessageRequest is what the person who has the chat writes.
type AgentInboxMessageRequest struct {
	Message   string `json:"message"`
	DedupeKey string `json:"dedupe_key,omitempty"`
}

// JoinAgentChatRequest is the body of the seller's own
// POST /v1/account/agent-chats/{id}/join. Customers read the name.
type JoinAgentChatRequest struct {
	Name string `json:"name"`
}

// AskAgentPersonRequest is the body of
// POST /v1/platform-tenant-self/agent-conversations/{id}/person.
type AskAgentPersonRequest struct {
	Reason string `json:"reason,omitempty"`
}

// CustomerAgentPerson is the newest takeover as the customer sees it. State is
// waiting, joined or ended; EndedBy is person, customer or timeout.
type CustomerAgentPerson struct {
	State   string    `json:"state"`
	Name    string    `json:"name,omitempty"`
	EndedBy string    `json:"ended_by,omitempty"`
	AskedAt time.Time `json:"asked_at"`
}

// AgentInboxSession is the body of the inbox page's session routes.
type AgentInboxSession struct {
	SellerName  string    `json:"seller_name,omitempty"`
	AccentColor string    `json:"accent_color,omitempty"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	CSRFToken   string    `json:"csrf_token"`
	ExpiresAt   time.Time `json:"expires_at"`
}

// OpenAgentInboxRequest uses an emailed link up.
type OpenAgentInboxRequest struct {
	Link string `json:"link"`
}

// AgentInboxLinkRequest asks for a link by email.
type AgentInboxLinkRequest struct {
	Email string `json:"email"`
}

// GetAgentInbox reads who answers the seller's customers.
func (c *Client) GetAgentInbox(ctx context.Context) (AgentInbox, error) {
	var out AgentInbox
	return out, c.do(ctx, "GET", "/v1/account/agent-inbox", nil, &out)
}

// PutAgentInbox replaces them.
func (c *Client) PutAgentInbox(ctx context.Context, req AgentInboxRequest) (AgentInbox, error) {
	var out AgentInbox
	return out, c.do(ctx, "PUT", "/v1/account/agent-inbox", req, &out)
}

// ListAgentChats lists the chats a person can take over; all also lists the
// ones nobody asked about.
func (c *Client) ListAgentChats(ctx context.Context, all bool) (AgentInboxChatList, error) {
	var out AgentInboxChatList
	return out, c.do(ctx, "GET", "/v1/account/agent-chats?all="+strconv.FormatBool(all), nil, &out)
}

// ListAgentChatMessages reads a chat after a message.
func (c *Client) ListAgentChatMessages(ctx context.Context, id string, after int64) (CustomerAgentMessageList, error) {
	var out CustomerAgentMessageList
	return out, c.do(ctx, "GET", "/v1/account/agent-chats/"+url.PathEscape(id)+"/messages?after="+strconv.FormatInt(after, 10), nil, &out)
}

// JoinAgentChat takes a chat over.
func (c *Client) JoinAgentChat(ctx context.Context, id, name string) (CustomerAgentConversation, error) {
	var out CustomerAgentConversation
	return out, c.do(ctx, "POST", "/v1/account/agent-chats/"+url.PathEscape(id)+"/join", JoinAgentChatRequest{Name: name}, &out)
}

// AnswerAgentChat writes to the customer of a chat the seller's account took
// over.
func (c *Client) AnswerAgentChat(ctx context.Context, id string, req AgentInboxMessageRequest) (CustomerAgentMessage, error) {
	var out CustomerAgentMessage
	return out, c.do(ctx, "POST", "/v1/account/agent-chats/"+url.PathEscape(id)+"/messages", req, &out)
}

// LeaveAgentChat gives a chat back to its agent.
func (c *Client) LeaveAgentChat(ctx context.Context, id string) (CustomerAgentConversation, error) {
	var out CustomerAgentConversation
	return out, c.do(ctx, "POST", "/v1/account/agent-chats/"+url.PathEscape(id)+"/leave", struct{}{}, &out)
}
