package agentoffers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Conversations a customer holds with an agent it buys (ADR-20261222164500
// amendment 9). Every message starts one run of the customer's, which is
// priced, counted and refused as any other.

// ChatStore holds the conversations.
type ChatStore interface {
	StartCustomerConversation(ctx context.Context, accountID, tenantID string, n agentstore.NewConversation) (agentstore.Conversation, bool, error)
	CustomerConversation(ctx context.Context, accountID, tenantID, id string) (agentstore.Conversation, error)
	SendMessage(ctx context.Context, accountID, conversationID string, m agentstore.NewMessage, limits agentstore.ConversationLimits) (agentstore.Message, bool, error)
	Conversations(ctx context.Context, accountID string, f agentstore.ConversationFilter) ([]agentstore.Conversation, error)
	ConversationMessages(ctx context.Context, accountID, id string, after int64, limit int) ([]agentstore.Message, error)
	StopConversation(ctx context.Context, accountID, id string) (agentstore.Conversation, error)
	DeleteConversation(ctx context.Context, accountID, id string) error
	FollowConversation(ctx context.Context, accountID, id string) (agentstore.LiveConversation, error)
}

func chatOff(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeAgentChatOff, "No conversations", detail)
}

// chatting refuses new messages while conversations are off for the seller;
// reading, stopping and deleting always work.
func (c customer) chatting() bool {
	on := c.s.Host.ChatOn(c.acct)
	if !on {
		api.WriteProblem(c.w, chatOff("conversations are not available now; start a run instead"))
	}
	return on
}

// conversation reads the tenant's conversation the path names and notes its
// agent; on false it has written the problem.
func (c *customer) conversation(ctx context.Context) (agentstore.Conversation, bool) {
	id := c.r.PathValue("id")
	if c.visitor != nil && c.visitor.ConversationID != id {
		c.fail(ctx, "customer_agent_conversation.get", agentstore.ErrConversationNotFound)
		return agentstore.Conversation{}, false
	}
	conv, err := c.store.CustomerConversation(ctx, c.acct.ID, c.tenantID, id)
	if err != nil {
		c.fail(ctx, "customer_agent_conversation.get", err)
		return conv, false
	}
	c.agent = conv.AgentName
	return conv, true
}

// CreateSelfConversation handles
// POST /v1/platform-tenant-self/agents/{agent}/conversations.
func (s *Service) CreateSelfConversation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok || !c.chatting() {
		return
	}
	var body api.CreateCustomerAgentConversationRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	if len(body.Inputs) == 0 {
		body.Inputs = json.RawMessage(`{}`)
	}
	inputs, prob := customerInputs(api.CreateCustomerAgentRunRequest{Inputs: body.Inputs, DedupeKey: body.DedupeKey})
	if prob == nil {
		prob = customerMessage(body.Message)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	chat := &agentstore.CustomerChat{FilesID: body.FilesID, CheckInputs: func(schema string) error { return checkInputs(schema, inputs) }}
	if c.visitor != nil {
		if !c.visitorMessage(body.Message) {
			return
		}
		// One conversation a session, whatever key it sends: other visitors'
		// keys are in the same tenant.
		chat.FilesID, chat.VisitorSession, body.DedupeKey = "", c.visitor.ID, "visitor:"+c.visitor.ID
	}
	conv, existing, err := c.store.StartCustomerConversation(r.Context(), acct.ID, c.tenantID, agentstore.NewConversation{Agent: c.agent, DedupeKey: body.DedupeKey,
		Inputs: inputs, Message: &agentstore.NewMessage{Content: body.Message}, Limits: agentstore.ConversationPlanLimits(acct.Plan),
		Customer: chat})
	if err != nil {
		c.limitReached(r.Context(), err)
		c.fail(r.Context(), "customer_agent_conversation.create", err)
		return
	}
	if existing {
		c.writeConversation(r.Context(), http.StatusOK, conv)
		return
	}
	s.Host.Audit(r.Context(), "agent_conversation.created", acct.ID, map[string]any{"conversation_id": conv.ID, "agent": conv.AgentName, "tenant_id": c.tenantID, "by": "tenant"})
	c.writeConversation(r.Context(), http.StatusCreated, conv)
}

func customerMessage(content string) *api.Problem {
	if strings.TrimSpace(content) == "" || len(content) > api.AgentConversationMessageMaxBytes || !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return api.ErrValidation(fmt.Sprintf("message must be text of 1 to %d bytes", api.AgentConversationMessageMaxBytes))
	}
	return nil
}

// SendSelfMessage handles
// POST /v1/platform-tenant-self/agent-conversations/{id}/messages.
func (s *Service) SendSelfMessage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok || !c.chatting() {
		return
	}
	var body api.SendCustomerAgentMessageRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	_, prob := customerInputs(api.CreateCustomerAgentRunRequest{Inputs: json.RawMessage(`{}`), DedupeKey: body.DedupeKey})
	if prob == nil && body.Replaces < 0 {
		prob = api.ErrValidation("replaces must be the seq of your last message")
	}
	if prob == nil && (body.Message != "" || body.Replaces == 0) {
		prob = customerMessage(body.Message)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	conv, ok := c.conversation(r.Context())
	// What a visitor writes to a person starts no run, so it uses up none of
	// its messages.
	if !ok || conv.Person.State != agentstore.TakeoverJoined && !c.visitorMessage(body.Message) {
		return
	}
	msg, existing, err := c.store.SendMessage(r.Context(), acct.ID, conv.ID, agentstore.NewMessage{Content: body.Message, DedupeKey: body.DedupeKey, TenantID: c.tenantID, Replaces: body.Replaces},
		agentstore.ConversationPlanLimits(acct.Plan))
	if err != nil {
		c.limitReached(r.Context(), err)
		c.fail(r.Context(), "customer_agent_conversation.send", err)
		return
	}
	status := http.StatusAccepted
	if existing {
		status = http.StatusOK
	}
	c.write(status, customerMessageJSON(msg))
}

// GetSelfConversation handles
// GET /v1/platform-tenant-self/agent-conversations/{id}.
func (s *Service) GetSelfConversation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if c, ok := s.customer(w, r, acct); ok {
		if conv, ok := c.conversation(r.Context()); ok {
			c.writeConversation(r.Context(), http.StatusOK, conv)
		}
	}
}

// writeConversation adds the text of the answer so far.
func (c customer) writeConversation(ctx context.Context, status int, conv agentstore.Conversation) {
	out := conversationJSON(conv)
	if c.visitor != nil {
		left := max(0, c.visitor.VisitorMessages-conv.MessagesSent)
		out.MessagesLeft = &left
	}
	if conv.RunID != "" {
		live, err := c.store.FollowConversation(ctx, c.acct.ID, conv.ID)
		if err != nil && !errors.Is(err, agentstore.ErrConversationNotFound) {
			c.fail(ctx, "customer_agent_conversation.follow", err)
			return
		}
		if live.RunID == conv.RunID {
			out.Draft = live.Draft
		}
	}
	c.write(status, out)
}

func conversationJSON(conv agentstore.Conversation) api.CustomerAgentConversation {
	out := api.CustomerAgentConversation{ID: conv.ID, Agent: conv.AgentName, Title: conv.Title, State: api.AgentConversationIdle, RunID: conv.RunID,
		Messages: conv.Messages, CreatedAt: conv.CreatedAt, ExpiresAt: conv.ExpiresAt,
		Person: customerPerson(conv.Person), CanAskPerson: conv.PersonOn && conv.InboxStaffed && (conv.Person.State == "" || conv.Person.State == agentstore.TakeoverEnded)}
	if conv.RunID != "" || conv.Queued > 0 {
		out.State = api.AgentConversationWorking
	}
	if !conv.LastMessageAt.IsZero() {
		out.LastMessageAt = &conv.LastMessageAt
	}
	if conv.OfferRevision != 0 {
		left := max(0, conv.MessagesMax-conv.MessagesSent)
		out.MessagesLeft = &left
	}
	return out
}

// ListSelfConversations handles
// GET /v1/platform-tenant-self/agent-conversations, newest first.
func (s *Service) ListSelfConversations(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	limit, prob := runPage(r)
	before := r.URL.Query().Get("before")
	if prob == nil && before != "" && uuid.Validate(before) != nil {
		prob = api.ErrValidation("before must be the next_before of an earlier page")
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	f := agentstore.ConversationFilter{Agent: r.URL.Query().Get("agent"), TenantID: c.tenantID, CustomerOnly: true, Limit: limit + 1}
	if before != "" {
		last, err := c.store.CustomerConversation(r.Context(), acct.ID, c.tenantID, before)
		if err != nil {
			c.fail(r.Context(), "customer_agent_conversation.list", err)
			return
		}
		f.Before = &last
	}
	found, err := c.store.Conversations(r.Context(), acct.ID, f)
	if err != nil {
		c.fail(r.Context(), "customer_agent_conversation.list", err)
		return
	}
	out := api.CustomerAgentConversationList{Items: make([]api.CustomerAgentConversation, 0, min(len(found), limit))}
	if len(found) > limit {
		found, out.NextBefore = found[:limit], found[limit-1].ID
	}
	for _, conv := range found {
		out.Items = append(out.Items, conversationJSON(conv))
	}
	c.write(http.StatusOK, out)
}

// ListSelfMessages handles
// GET /v1/platform-tenant-self/agent-conversations/{id}/messages, oldest
// first after a seq.
func (s *Service) ListSelfMessages(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	limit, after, prob := messagePage(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	conv, ok := c.conversation(r.Context())
	if !ok {
		return
	}
	found, err := c.store.ConversationMessages(r.Context(), acct.ID, conv.ID, after, limit+1)
	if err != nil {
		c.fail(r.Context(), "customer_agent_conversation.messages", err)
		return
	}
	c.write(http.StatusOK, messageList(found, limit))
}

// messagePage reads the page of messages a request asks for.
func messagePage(r *http.Request) (limit int, after int64, prob *api.Problem) {
	limit, prob = runPage(r)
	if raw := r.URL.Query().Get("after"); prob == nil && raw != "" {
		var err error
		if after, err = strconv.ParseInt(raw, 10, 64); err != nil || after < 0 {
			prob = api.ErrValidation("after must be a message seq")
		}
	}
	return limit, after, prob
}

// messageList is a page of found, which holds one more when there are others.
func messageList(found []agentstore.Message, limit int) api.CustomerAgentMessageList {
	out := api.CustomerAgentMessageList{Items: make([]api.CustomerAgentMessage, 0, min(len(found), limit))}
	if len(found) > limit {
		found, out.NextAfter = found[:limit], found[limit-1].Seq
	}
	for _, m := range found {
		out.Items = append(out.Items, customerMessageJSON(m))
	}
	return out
}

// customerMessageErrors say in the customer's words why a message got no
// answer. Any other reason is the seller's to know.
var customerMessageErrors = map[string]string{
	"customer_limit_reached": "you reached one of your limits before the message's turn came",
	"connection_required":    "connect the account the agent works on, then send the message again",
	"spend_held":             "you reached your spend cap or have an overdue invoice",
	"payment_required":       "you have no free runs left; paid runs are not open to you yet",
	"starts_paused":          "new runs are paused",
	"sign_in_required":       "sign in to go on",
	"files_missing":          "the conversation's files are gone; start another conversation",
	"offer_unavailable":      "the agent is no longer offered to you",
	"tenant_inactive":        "your account is suspended",
	"timed_out":              "the agent took too long to answer",
	"failed":                 "the agent could not answer; send the message again",
	"unavailable":            "the agent cannot answer now; try again later",
}

func customerMessageJSON(m agentstore.Message) api.CustomerAgentMessage {
	out := api.CustomerAgentMessage{Seq: m.Seq, Role: m.Role, Author: m.Author, State: m.State(), Content: m.Content, Truncated: m.Truncated, ReplyTo: m.ReplyTo, Replaces: m.Replaces, RunID: m.RunID,
		Question: m.Question, CreatedAt: m.CreatedAt}
	if out.State != api.AgentMessageFailed {
		return out
	}
	code := m.ErrorCode
	if code == "" {
		switch agentstore.CustomerRunState(m.RunState, m.OutcomeCode) {
		case api.CustomerRunSucceeded: // only the seller's own delivery failed
			out.State = api.AgentMessageDone
			return out
		case api.CustomerRunTimedOut:
			code = "timed_out"
		default:
			code = "failed"
		}
	}
	if customerMessageErrors[code] == "" {
		code = "unavailable"
	}
	out.Error = &api.AgentRunOutcome{Code: code, Message: customerMessageErrors[code]}
	return out
}

// StopSelfConversation handles
// POST /v1/platform-tenant-self/agent-conversations/{id}/stop: the running
// turn ends soon after, and the messages waiting are cancelled.
func (s *Service) StopSelfConversation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	conv, ok := c.conversation(r.Context())
	if !ok {
		return
	}
	stopped, err := c.store.StopConversation(r.Context(), acct.ID, conv.ID)
	if err != nil {
		c.fail(r.Context(), "customer_agent_conversation.stop", err)
		return
	}
	c.writeConversation(r.Context(), http.StatusOK, stopped)
}

// DeleteSelfConversation handles
// DELETE /v1/platform-tenant-self/agent-conversations/{id}.
func (s *Service) DeleteSelfConversation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	conv, ok := c.conversation(r.Context())
	if !ok {
		return
	}
	if err := c.store.DeleteConversation(r.Context(), acct.ID, conv.ID); err != nil {
		c.fail(r.Context(), "customer_agent_conversation.delete", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_conversation.deleted", acct.ID, map[string]any{"conversation_id": conv.ID, "tenant_id": c.tenantID, "by": "tenant"})
	w.WriteHeader(http.StatusNoContent)
}
