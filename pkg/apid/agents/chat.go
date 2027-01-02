package agents

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Browser access to a conversation (ADR-20261224213000 §10). A backend
// creates a token for one conversation; the page sends it as a bearer token
// to /v1/agent-chat, which reads, sends, streams and stops, and nothing
// else. The path names no conversation: the token does.

// ConversationTokenStore holds browser tokens; *agentstore.Store implements
// it.
type ConversationTokenStore interface {
	CreateConversationToken(ctx context.Context, accountID, conversationID string, n agentstore.NewConversationToken) (time.Time, error)
	ConversationTokenByHash(ctx context.Context, hash []byte) (agentstore.ConversationToken, error)
	RevokeConversationTokens(ctx context.Context, accountID, conversationID string) error
}

// CreateConversationToken handles POST /v1/agent-conversations/{id}/tokens.
func (h *Handler) CreateConversationToken(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if prob := h.conversationsOff(acct); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var body api.CreateAgentConversationTokenRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentRequestMaxBytes) {
		return
	}
	n, prob := tokenRequest(body)
	if prob == nil && h.ConversationTokens == nil {
		prob = api.ErrCapacity("conversation tokens are not available on this host")
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	secret := make([]byte, 32)
	_, _ = rand.Read(secret) // never fails (crypto/rand)
	token := api.AgentConversationTokenPrefix + base64.RawURLEncoding.EncodeToString(secret)
	n.Hash = tokenHash(token)
	id := r.PathValue("id")
	expires, err := h.ConversationTokens.CreateConversationToken(r.Context(), acct.ID, id, n)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_conversation.token", err))
		return
	}
	h.Audit(r.Context(), "agent_conversation.token_created", acct.ID, map[string]any{"conversation_id": id, "allowed_origins": n.Origins})
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusCreated, api.AgentConversationToken{Token: token, ConversationID: id, AllowedOrigins: n.Origins,
		MaxMessages: n.Messages, Files: n.Files, ExpiresAt: expires})
}

// RevokeConversationTokens handles DELETE /v1/agent-conversations/{id}/tokens.
func (h *Handler) RevokeConversationTokens(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	if h.ConversationTokens == nil {
		api.WriteProblem(w, conversationProblem(agentstore.ErrConversationNotFound))
		return
	}
	if err := h.ConversationTokens.RevokeConversationTokens(r.Context(), acct.ID, id); err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_conversation.revoke_tokens", err))
		return
	}
	h.Audit(r.Context(), "agent_conversation.tokens_revoked", acct.ID, map[string]any{"conversation_id": id})
	w.WriteHeader(http.StatusNoContent)
}

func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func tokenRequest(in api.CreateAgentConversationTokenRequest) (agentstore.NewConversationToken, *api.Problem) {
	if in.TTLSeconds == 0 {
		in.TTLSeconds = api.AgentConversationTokenTTLSec
	}
	if in.MaxMessages == 0 {
		in.MaxMessages = api.AgentConversationTokenMessages
	}
	n := agentstore.NewConversationToken{Messages: in.MaxMessages, Files: in.Files, TTL: time.Duration(in.TTLSeconds) * time.Second}
	switch {
	case in.TTLSeconds < 60 || in.TTLSeconds > api.AgentConversationTokenMaxTTLSec:
		return n, api.ErrValidation(fmt.Sprintf("ttl_seconds must be between 60 and %d", api.AgentConversationTokenMaxTTLSec))
	case in.MaxMessages < 1 || in.MaxMessages > api.AgentConversationTokenMaxMessages:
		return n, api.ErrValidation(fmt.Sprintf("max_messages must be between 1 and %d", api.AgentConversationTokenMaxMessages))
	}
	var prob *api.Problem
	n.Origins, prob = webOrigins(in.AllowedOrigins)
	return n, prob
}

// webOrigins checks the web origins a browser token is for.
func webOrigins(in []string) ([]string, *api.Problem) {
	if len(in) == 0 || len(in) > api.AgentConversationTokenOriginsMax {
		return nil, api.ErrValidation(fmt.Sprintf("allowed_origins must name 1 to %d web origins", api.AgentConversationTokenOriginsMax))
	}
	var out []string
	for _, raw := range in {
		origin, ok := webOrigin(raw)
		if !ok {
			return nil, api.ErrValidation(fmt.Sprintf("%q is not a web origin: use https://host or https://host:port (http only for localhost)", raw))
		}
		if !slices.Contains(out, origin) {
			out = append(out, origin)
		}
	}
	return out, nil
}

func webOrigin(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSuffix(strings.TrimSpace(raw), "/"))
	if err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || strings.Contains(u.Host, "*") {
		return "", false
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return "", false
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), true
}

// chatPaths are the browser routes and the method of each.
var chatPaths = map[string]string{"/v1/agent-chat": "GET", "/v1/agent-chat/messages": "GET, POST", "/v1/agent-chat/stream": "GET",
	"/v1/agent-chat/stop": "POST", "/v1/agent-chat/files": "POST"}

func chatMethods(path string) string {
	if rest, ok := strings.CutPrefix(path, "/v1/agent-chat/messages/"); ok && strings.Contains(rest, "/files/") {
		return "GET"
	}
	return chatPaths[path]
}

// ChatPreflight answers CORS preflight for the browser routes. It cannot see
// the token, so it allows any origin; the request itself is checked.
func ChatPreflight(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); origin != "" && chatMethods(r.URL.Path) != "" {
		header := w.Header()
		header.Set("Access-Control-Allow-Origin", origin)
		header.Add("Vary", "Origin")
		header.Set("Access-Control-Allow-Methods", chatMethods(r.URL.Path))
		header.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Last-Event-ID")
		header.Set("Access-Control-Max-Age", "600")
	}
	w.WriteHeader(http.StatusNoContent)
}

// chatLimiter paces each token's requests on this host.
type chatLimiter struct {
	mu     sync.Mutex
	tokens map[string]*rate.Limiter
}

func (l *chatLimiter) allow(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.tokens == nil || len(l.tokens) > 10_000 {
		l.tokens = map[string]*rate.Limiter{}
	}
	lim, ok := l.tokens[id]
	if !ok {
		lim = rate.NewLimiter(api.AgentConversationTokenRequestsPerSecond, api.AgentConversationTokenRequestBurst)
		l.tokens[id] = lim
	}
	return lim.Allow()
}

// Chat checks a browser token, its origin and its pace, then serves the
// request as the account that owns the conversation.
func (h *Handler) Chat(serve func(*Handler, http.ResponseWriter, *http.Request, state.Account, agentstore.ConversationToken)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, acct, prob := h.chatAccess(w, r)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		serve(h, w, r, acct, token)
	}
}

func (h *Handler) chatAccess(w http.ResponseWriter, r *http.Request) (agentstore.ConversationToken, state.Account, *api.Problem) {
	denied := api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Conversation token not accepted",
		"send a live conversation token as Authorization: Bearer "+api.AgentConversationTokenPrefix+"...")
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !strings.HasPrefix(raw, api.AgentConversationTokenPrefix) || h.ConversationTokens == nil || h.ChatAccount == nil {
		return agentstore.ConversationToken{}, state.Account{}, denied
	}
	token, err := h.ConversationTokens.ConversationTokenByHash(r.Context(), tokenHash(raw))
	if errors.Is(err, agentstore.ErrTokenInvalid) {
		return token, state.Account{}, denied
	}
	if err != nil {
		return token, state.Account{}, h.chatUnchecked(r, err)
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		if !slices.Contains(token.Origins, strings.ToLower(origin)) {
			return token, state.Account{}, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Origin not allowed",
				"this conversation token is for other web origins")
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Expose-Headers", "Retry-After")
		w.Header().Add("Vary", "Origin")
	}
	if !h.chatPace.allow(token.ID) {
		w.Header().Set("Retry-After", "1")
		return token, state.Account{}, api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many requests",
			fmt.Sprintf("a conversation token sends at most %d requests a second", api.AgentConversationTokenRequestsPerSecond))
	}
	acct, err := h.ChatAccount(r.Context(), token.AccountID)
	if errors.Is(err, state.ErrNotFound) || err == nil && !acct.Active() {
		return token, state.Account{}, denied
	}
	if err != nil {
		return token, state.Account{}, h.chatUnchecked(r, err)
	}
	return token, acct, nil
}

// chatUnchecked is the answer when a token could not be checked. It is never
// a 401: those count against the caller's address.
func (h *Handler) chatUnchecked(r *http.Request, err error) *api.Problem {
	if r.Context().Err() == nil {
		h.Log.Warn("agents: check conversation token", "err", err)
	}
	return api.ErrCapacity("the conversation token could not be checked; try again")
}

// ChatStatus handles GET /v1/agent-chat.
func (h *Handler) ChatStatus(w http.ResponseWriter, r *http.Request, acct state.Account, t agentstore.ConversationToken) {
	h.writeChat(w, r, acct, t, h.conversationStore().Conversation)
}

// ChatStop handles POST /v1/agent-chat/stop.
func (h *Handler) ChatStop(w http.ResponseWriter, r *http.Request, acct state.Account, t agentstore.ConversationToken) {
	h.writeChat(w, r, acct, t, h.conversationStore().StopConversation)
}

func (h *Handler) writeChat(w http.ResponseWriter, r *http.Request, acct state.Account, t agentstore.ConversationToken,
	read func(ctx context.Context, accountID, id string) (agentstore.Conversation, error)) {
	c, err := read(r.Context(), acct.ID, t.ConversationID)
	if err != nil {
		api.WriteProblem(w, h.chatProblem(w, acct, err))
		return
	}
	full := conversationJSON(c)
	httpkit.WriteJSON(w, http.StatusOK, api.AgentChat{State: full.State, WaitingFor: full.WaitingFor, QueuedMessages: full.QueuedMessages, MessageCount: full.MessageCount,
		MessagesLeft: t.MessagesLeft, Files: t.Files, TokenExpiresAt: t.ExpiresAt})
}

// ChatMessages handles GET /v1/agent-chat/messages.
func (h *Handler) ChatMessages(w http.ResponseWriter, r *http.Request, acct state.Account, t agentstore.ConversationToken) {
	limit, prob := pageSize(r)
	after, afterProb := messageCursor(r)
	if prob = firstProblem(prob, afterProb); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	found, err := h.conversationStore().ConversationMessages(r.Context(), acct.ID, t.ConversationID, after, limit+1)
	if err != nil {
		api.WriteProblem(w, h.chatProblem(w, acct, err))
		return
	}
	out := api.AgentChatMessageList{Items: make([]api.AgentChatMessage, 0, min(len(found), limit))}
	if len(found) > limit {
		found, out.NextAfter = found[:limit], found[limit-1].Seq
	}
	for _, m := range found {
		out.Items = append(out.Items, chatMessageJSON(m, t.Files))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// ChatSend handles POST /v1/agent-chat/messages.
func (h *Handler) ChatSend(w http.ResponseWriter, r *http.Request, acct state.Account, t agentstore.ConversationToken) {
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
	if len(m.Files) > 0 && !t.Files {
		api.WriteProblem(w, chatFilesOff(t))
		return
	}
	m.TokenID = t.ID
	msg, existing, err := h.conversationStore().SendMessage(r.Context(), acct.ID, t.ConversationID, m, agentstore.ConversationPlanLimits(acct.Plan))
	if err != nil {
		api.WriteProblem(w, h.chatProblem(w, acct, err))
		return
	}
	status := http.StatusAccepted
	if existing {
		status = http.StatusOK
	}
	httpkit.WriteJSON(w, status, chatMessageJSON(msg, t.Files))
}

// ChatStream handles GET /v1/agent-chat/stream. A stream does not outlive
// its token, revoked or expired.
func (h *Handler) ChatStream(w http.ResponseWriter, r *http.Request, acct state.Account, t agentstore.ConversationToken) {
	if !h.chatStreams.acquire(t.ID, api.AgentConversationTokenStreams) {
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeAgentLimit, "Too many streams",
			fmt.Sprintf("a conversation token holds at most %d streams open", api.AgentConversationTokenStreams)))
		return
	}
	defer h.chatStreams.release(t.ID)
	hash := tokenHash(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	h.stream(w, r, acct, conversationFollower{id: t.ConversationID, browser: true, files: t.Files, checked: time.Now(), alive: func(ctx context.Context) error {
		_, err := h.ConversationTokens.ConversationTokenByHash(ctx, hash)
		return err
	}}, time.Until(t.ExpiresAt))
}

// chatProblem maps an error for a page's visitor: limits and refusals of the
// owner's account are not theirs to read.
func (h *Handler) chatProblem(w http.ResponseWriter, acct state.Account, err error) *api.Problem {
	var limit *agentstore.LimitError
	switch {
	case errors.As(err, &limit) && limit.Limit == "AgentConversationBrowserPerMinute":
		w.Header().Set("Retry-After", "60")
		return api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many messages",
			fmt.Sprintf("a conversation takes at most %d messages a minute from web pages", limit.Max))
	case errors.As(err, &limit) && limit.Limit == "AgentConversationUploadsPerMinute":
		w.Header().Set("Retry-After", "60")
		return api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many files",
			fmt.Sprintf("a conversation takes at most %d files a minute from web pages", limit.Max))
	case errors.As(err, &limit) && limit.Limit == "AgentConversationQueuedMax":
		return api.NewProblem(http.StatusTooManyRequests, api.CodeAgentLimit, "Too many waiting messages",
			fmt.Sprintf("at most %d messages wait for the agent; send more once it has answered", limit.Max))
	case errors.As(err, &limit) && strings.HasPrefix(limit.Limit, "AgentConversationFile"):
		return api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "No room for more files", "this conversation cannot take the file")
	case errors.Is(err, agentstore.ErrConversationBudget):
		return api.NewProblem(http.StatusForbidden, api.CodeAgentConversationBudgetReached, "Conversation ended",
			"this conversation has reached its limit and takes no more messages")
	case errors.Is(err, agentstore.ErrTokenSpent):
		return api.NewProblem(http.StatusForbidden, api.CodeAgentConversationTokenSpent, "No messages left",
			"this conversation token has sent all its messages")
	}
	if p := conversationProblem(err); p != nil {
		return p
	}
	p := h.problem(acct, "agent_chat", err)
	if p.Status >= http.StatusInternalServerError {
		return p
	}
	h.Log.Info("agents: chat message refused", "account_id", acct.ID, "code", p.Code)
	return api.ErrCapacity("the agent cannot answer right now")
}

func chatMessageJSON(m agentstore.Message, files bool) api.AgentChatMessage {
	full := m.API()
	out := api.AgentChatMessage{Seq: full.Seq, Role: full.Role, State: full.State, Content: full.Content, Truncated: full.Truncated,
		ReplyTo: full.ReplyTo, Replaces: full.Replaces, Question: full.Question, CreatedAt: full.CreatedAt}
	if files && chatShowsFiles(m) {
		out.Files = full.Files
	}
	switch {
	case full.Error == nil:
	case m.RunState == agentstore.StateTimedOut:
		out.ErrorCode = "timed_out"
	default:
		out.ErrorCode = "failed"
	}
	return out
}
