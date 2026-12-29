package agents

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ConversationStore holds conversations (ADR-20261224213000);
// *agentstore.Store implements it.
type ConversationStore interface {
	StartConversation(ctx context.Context, n agentstore.NewConversation) (agentstore.Conversation, bool, error)
	SendMessage(ctx context.Context, accountID, conversationID string, m agentstore.NewMessage, limits agentstore.ConversationLimits) (agentstore.Message, bool, error)
	Conversation(ctx context.Context, accountID, id string) (agentstore.Conversation, error)
	Conversations(ctx context.Context, accountID string, f agentstore.ConversationFilter) ([]agentstore.Conversation, error)
	ConversationMessages(ctx context.Context, accountID, id string, after int64, limit int) ([]agentstore.Message, error)
	StopConversation(ctx context.Context, accountID, id string) (agentstore.Conversation, error)
	DeleteConversation(ctx context.Context, accountID, id string) error
	FollowConversation(ctx context.Context, accountID, id string) (agentstore.LiveConversation, error)
}

// conversationsOff refuses new conversations and messages while they are not
// switched on; reading, stopping and deleting always work.
func (h *Handler) conversationsOff(acct state.Account) *api.Problem {
	if h.Conversations != nil && h.ConversationsEnabled != nil && h.ConversationsEnabled(acct) {
		return nil
	}
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentConversationsUnavailable, "Conversations are not available yet",
		"conversations with hosted agents are not switched on for this account")
}

// CreateConversation handles POST /v1/agents/{agent}/conversations.
func (h *Handler) CreateConversation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if prob := h.conversationsOff(acct); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var body api.CreateAgentConversationRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	n, prob := conversationRequest(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	n.AccountID, n.Agent, n.Limits = acct.ID, r.PathValue("agent"), agentstore.ConversationPlanLimits(acct.Plan)
	c, existing, err := h.Conversations.StartConversation(r.Context(), n)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_conversation.create", err))
		return
	}
	if existing {
		httpkit.WriteJSON(w, http.StatusOK, conversationJSON(c))
		return
	}
	h.Audit(r.Context(), "agent_conversation.created", acct.ID, map[string]any{"conversation_id": c.ID, "agent_id": c.AgentID,
		"version": c.AgentVersion, "tenant_id": c.TenantID})
	httpkit.WriteJSON(w, http.StatusCreated, conversationJSON(c))
}

func conversationRequest(in api.CreateAgentConversationRequest) (agentstore.NewConversation, *api.Problem) {
	a, prob := runRequest(api.CreateAgentRunRequest{Version: in.Version, Tenant: in.Tenant, Inputs: in.Inputs, Checkout: in.Checkout,
		DedupeKey: in.DedupeKey, InputUntrusted: in.InputUntrusted})
	if prob != nil {
		return agentstore.NewConversation{}, prob
	}
	n := agentstore.NewConversation{Version: a.Version, TenantID: a.TenantID, Inputs: a.Inputs, Checkout: a.Checkout, DedupeKey: a.DedupeKey,
		Untrusted: a.InputUntrusted, BudgetMillicents: in.AIBudgetMillicents}
	if prob := budgetProblem(in.AIBudgetMillicents); prob != nil {
		return n, prob
	}
	if in.Message != nil {
		m, prob := messageRequest(*in.Message)
		if prob != nil {
			return n, prob
		}
		if len(m.Files) > 0 {
			return n, filesRefused(http.StatusUnprocessableEntity, "files are uploaded to a conversation: start it without a message, upload them, then send the message")
		}
		n.Message = &m
	}
	return n, nil
}

func messageRequest(in api.SendAgentMessageRequest) (agentstore.NewMessage, *api.Problem) {
	if strings.TrimSpace(in.Content) == "" {
		return agentstore.NewMessage{}, api.ErrValidation("a message needs content")
	}
	if prob := validText("content", in.Content, api.AgentConversationMessageMaxBytes); prob != nil {
		return agentstore.NewMessage{}, prob
	}
	if in.DedupeKey != "" && !dedupeKey.MatchString(in.DedupeKey) {
		return agentstore.NewMessage{}, api.ErrValidation(fmt.Sprintf("dedupe_key must be 1-%d printable ASCII characters without spaces", api.AgentRunDedupeKeyMaxLen))
	}
	return agentstore.NewMessage{Content: in.Content, DedupeKey: in.DedupeKey, Files: in.Files}, messageFileIDs(in.Files)
}

// SendConversationMessage handles POST /v1/agent-conversations/{id}/messages.
func (h *Handler) SendConversationMessage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if prob := h.conversationsOff(acct); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var body api.SendAgentMessageRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	m, prob := messageRequest(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	msg, existing, err := h.Conversations.SendMessage(r.Context(), acct.ID, r.PathValue("id"), m, agentstore.ConversationPlanLimits(acct.Plan))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_conversation.send", err))
		return
	}
	status := http.StatusAccepted
	if existing {
		status = http.StatusOK
	}
	httpkit.WriteJSON(w, status, messageJSON(msg))
}

// GetConversation handles GET /v1/agent-conversations/{id}.
func (h *Handler) GetConversation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.writeConversation(w, r, acct, "agent_conversation.get", h.conversationStore().Conversation)
}

// StopConversation handles POST /v1/agent-conversations/{id}/stop: the
// running turn ends soon after, and the messages waiting are cancelled.
func (h *Handler) StopConversation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.writeConversation(w, r, acct, "agent_conversation.stop", h.conversationStore().StopConversation)
}

func (h *Handler) writeConversation(w http.ResponseWriter, r *http.Request, acct state.Account, operation string,
	read func(ctx context.Context, accountID, id string) (agentstore.Conversation, error)) {
	c, err := read(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, operation, err))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, conversationJSON(c))
}

// DeleteConversation handles DELETE /v1/agent-conversations/{id}.
func (h *Handler) DeleteConversation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	if err := h.conversationStore().DeleteConversation(r.Context(), acct.ID, id); err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_conversation.delete", err))
		return
	}
	h.Audit(r.Context(), "agent_conversation.deleted", acct.ID, map[string]any{"conversation_id": id})
	w.WriteHeader(http.StatusNoContent)
}

// ListConversations handles GET /v1/agent-conversations, filtered by agent
// and tenant.
func (h *Handler) ListConversations(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limit, prob := pageSize(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	q := r.URL.Query()
	f := agentstore.ConversationFilter{Agent: q.Get("agent"), TenantID: q.Get("tenant"), Limit: limit + 1}
	if before := q.Get("before"); before != "" {
		c, err := h.conversationStore().Conversation(r.Context(), acct.ID, before)
		if err != nil {
			api.WriteProblem(w, h.problem(acct, "agent_conversation.list", err))
			return
		}
		f.Before = &c
	}
	found, err := h.conversationStore().Conversations(r.Context(), acct.ID, f)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_conversation.list", err))
		return
	}
	out := api.AgentConversationList{Items: make([]api.AgentConversation, 0, min(len(found), limit))}
	if len(found) > limit {
		found, out.NextBefore = found[:limit], found[limit-1].ID
	}
	for _, c := range found {
		out.Items = append(out.Items, conversationJSON(c))
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// ListConversationMessages handles GET
// /v1/agent-conversations/{id}/messages, oldest first after a seq.
func (h *Handler) ListConversationMessages(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limit, prob := pageSize(r)
	after, afterProb := messageCursor(r)
	if prob = firstProblem(prob, afterProb); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	found, err := h.conversationStore().ConversationMessages(r.Context(), acct.ID, r.PathValue("id"), after, limit+1)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_conversation.messages", err))
		return
	}
	out := api.AgentConversationMessageList{Items: make([]api.AgentConversationMessage, 0, min(len(found), limit))}
	if len(found) > limit {
		found, out.NextAfter = found[:limit], found[limit-1].Seq
	}
	for _, m := range found {
		out.Items = append(out.Items, messageJSON(m))
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func messageCursor(r *http.Request) (int64, *api.Problem) {
	raw := r.URL.Query().Get("after")
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, api.ErrValidation("after must be a message seq")
	}
	return n, nil
}

func conversationJSON(c agentstore.Conversation) api.AgentConversation {
	out := api.AgentConversation{ID: c.ID, Agent: c.AgentName, AgentID: c.AgentID, AgentVersion: c.AgentVersion, Tenant: c.TenantID,
		State: api.AgentConversationIdle, RunID: c.RunID, QueuedMessages: c.Queued, MessageCount: c.Messages, CreatedAt: c.CreatedAt,
		AIBudgetMillicents: c.BudgetMillicents, AISpentMillicents: c.SpentMillicents,
		ExpiresAt: c.ExpiresAt}
	if c.RunID != "" || c.Queued > 0 {
		out.State = api.AgentConversationWorking
	}
	if c.WaitsApproval {
		out.WaitingFor = api.AgentConversationWaitsApproval
	}
	if !c.LastMessageAt.IsZero() {
		out.LastMessageAt = &c.LastMessageAt
	}
	if c.Checkout != nil {
		out.Checkout = &api.AgentCheckout{Repository: c.Checkout.Repository, Commit: c.Checkout.Commit, InstallationID: c.Checkout.InstallationID}
	}
	return out
}

func messageJSON(m agentstore.Message) api.AgentConversationMessage {
	out := api.AgentConversationMessage{Seq: m.Seq, Role: m.Role, State: m.State(), Content: m.Content, Truncated: m.Truncated,
		ReplyTo: m.ReplyTo, RunID: m.RunID, Files: filesJSON(m.Files), Question: m.Question, CreatedAt: m.CreatedAt}
	switch {
	case m.ErrorCode != "" && m.ErrorCode != agentstore.StateCancelled:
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

// conversationStore is the store, or one that has no conversations.
func (h *Handler) conversationStore() ConversationStore {
	if h.Conversations == nil {
		return noConversations{}
	}
	return h.Conversations
}

type noConversations struct{ ConversationStore }

func (noConversations) Conversation(context.Context, string, string) (agentstore.Conversation, error) {
	return agentstore.Conversation{}, agentstore.ErrConversationNotFound
}

func (noConversations) StopConversation(context.Context, string, string) (agentstore.Conversation, error) {
	return agentstore.Conversation{}, agentstore.ErrConversationNotFound
}

func (noConversations) DeleteConversation(context.Context, string, string) error {
	return agentstore.ErrConversationNotFound
}

func (noConversations) FollowConversation(context.Context, string, string) (agentstore.LiveConversation, error) {
	return agentstore.LiveConversation{}, agentstore.ErrConversationNotFound
}

func (noConversations) Conversations(context.Context, string, agentstore.ConversationFilter) ([]agentstore.Conversation, error) {
	return nil, nil
}

func (noConversations) ConversationMessages(context.Context, string, string, int64, int) ([]agentstore.Message, error) {
	return nil, agentstore.ErrConversationNotFound
}

// conversationProblem maps the store errors only conversations have.
func conversationProblem(err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrConversationNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentConversationNotFound, "Conversation not found",
			fmt.Sprintf("the account has no such conversation, or it was deleted or ended %d days after its last message", api.AgentConversationRetentionDays))
	case errors.Is(err, agentstore.ErrCustomerConversation):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Customer's conversation",
			"the platform tenant holds this conversation itself, and each message is charged to it; only it can send messages and files, and it takes no budget")
	case errors.Is(err, agentstore.ErrConversationBudget):
		return api.NewProblem(http.StatusConflict, api.CodeAgentConversationBudgetReached, "Conversation budget spent",
			"what is left of this conversation's ai_budget_millicents does not fit another model call; raise it, or start another conversation")
	case errors.Is(err, agentstore.ErrConversationFileNotFound):
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentConversationFileNotFound, "File not found",
			fmt.Sprintf("each file must have been uploaded to this conversation in the last %d minutes and not been sent yet", api.AgentConversationFileUnsentTTLSec/60))
	case errors.Is(err, agentstore.ErrConversationFilesTooLarge):
		return filesRefused(http.StatusUnprocessableEntity, fmt.Sprintf("the files of a message may hold at most %d MiB together", api.AgentConversationTurnFileBytesMax>>20))
	case errors.Is(err, agentstore.ErrConversationFileNames):
		return filesRefused(http.StatusUnprocessableEntity, "each file of a message needs its own name")
	case errors.Is(err, agentstore.ErrConversationFull):
		return api.NewProblem(http.StatusConflict, api.CodeAgentConversationFull, "Conversation full",
			fmt.Sprintf("a conversation holds at most %d messages, replies included, or as many as the agent's offer covers with one price; start another", api.AgentConversationMessagesMax))
	}
	return nil
}
