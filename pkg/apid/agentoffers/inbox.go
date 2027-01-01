package agentoffers

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A person of the seller's takes over a customer's chat (ADR-20270101104445).
//
// The seller's own account does it over the API. The people it names do it on
// the inbox page: they have no account, and their session reaches only these
// chats. Both run the same handlers.

const (
	// InboxPath is the page; its script, session and calls sit beside it.
	InboxPath = "/v1/agent-inbox"

	inboxCookie       = "__Host-gregale_inbox"
	inboxNameMaxChars = 60
	noticeChats       = 20
)

// InboxStore holds the people who answer and the chats they take over.
type InboxStore interface {
	InboxPeople(ctx context.Context, accountID string) ([]agentstore.InboxPerson, error)
	PutInboxPeople(ctx context.Context, accountID string, people []agentstore.InboxPerson) ([]agentstore.InboxPerson, error)
	InboxChats(ctx context.Context, accountID string, openOnly bool, limit int) ([]agentstore.InboxChat, error)
	Conversation(ctx context.Context, accountID, id string) (agentstore.Conversation, error)
	AskForPerson(ctx context.Context, accountID, tenantID, id, reason string) (agentstore.Conversation, error)
	ReturnToAgent(ctx context.Context, accountID, tenantID, id string) (agentstore.Conversation, error)
	JoinConversation(ctx context.Context, accountID, id string, p agentstore.InboxPerson) (agentstore.Conversation, error)
	LeaveConversation(ctx context.Context, accountID, id, email string) (agentstore.Conversation, error)
	AnswerConversation(ctx context.Context, accountID, id string, m agentstore.PersonMessage) (agentstore.Message, bool, error)
	InboxesOfEmail(ctx context.Context, email string) ([]string, error)
	CreateInboxLink(ctx context.Context, accountID, email, secret string, ttl time.Duration) error
	OpenInboxLink(ctx context.Context, link, session string, ttl time.Duration) (agentstore.InboxSession, error)
	InboxSession(ctx context.Context, session string) (agentstore.InboxSession, error)
	EndInboxSession(ctx context.Context, session string) error
	EndOverdueTakeovers(ctx context.Context, limit int) (int, error)
	ClaimChatNotices(ctx context.Context, limit int) ([]agentstore.ChatNotice, error)
	SettleChatNotice(ctx context.Context, id string) error
}

// --- the customer -------------------------------------------------------

// AskSelfPerson handles
// POST /v1/platform-tenant-self/agent-conversations/{id}/person.
func (s *Service) AskSelfPerson(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	var body api.AskAgentPersonRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	reason := strings.TrimSpace(body.Reason)
	if len(reason) > api.AgentTakeoverReasonMaxBytes || !utf8.ValidString(reason) || strings.ContainsRune(reason, 0) {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("reason must be text of at most %d bytes", api.AgentTakeoverReasonMaxBytes)))
		return
	}
	conv, ok := c.conversation(r.Context())
	if !ok {
		return
	}
	conv, err := c.store.AskForPerson(r.Context(), acct.ID, c.tenantID, conv.ID, reason)
	if err != nil {
		c.fail(r.Context(), "customer_agent_conversation.ask_person", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_chat.person_requested", acct.ID, map[string]any{"conversation_id": conv.ID, "agent": conv.AgentName, "tenant_id": c.tenantID, "by": "tenant"})
	c.writeConversation(r.Context(), http.StatusOK, conv)
}

// EndSelfPerson handles
// DELETE /v1/platform-tenant-self/agent-conversations/{id}/person: the
// customer goes on with the agent.
func (s *Service) EndSelfPerson(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	conv, ok := c.conversation(r.Context())
	if !ok {
		return
	}
	conv, err := c.store.ReturnToAgent(r.Context(), acct.ID, c.tenantID, conv.ID)
	if err != nil {
		c.fail(r.Context(), "customer_agent_conversation.end_person", err)
		return
	}
	c.writeConversation(r.Context(), http.StatusOK, conv)
}

func customerPerson(t agentstore.Takeover) *api.CustomerAgentPerson {
	if t.State == "" {
		return nil
	}
	return &api.CustomerAgentPerson{State: t.State, Name: t.Name, EndedBy: t.EndedBy, AskedAt: t.AskedAt}
}

// --- who answers --------------------------------------------------------

// GetInbox handles GET /v1/account/agent-inbox.
func (s *Service) GetInbox(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	people, err := store.InboxPeople(r.Context(), acct.ID)
	if err != nil {
		s.fail(w, acct, "agent_inbox.get", err)
		return
	}
	s.writeInbox(w, people)
}

// PutInbox handles PUT /v1/account/agent-inbox.
func (s *Service) PutInbox(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	var body api.AgentInboxRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	people, prob := inboxPeople(body.People)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	people, err := store.PutInboxPeople(r.Context(), acct.ID, people)
	if err != nil {
		s.fail(w, acct, "agent_inbox.put", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_inbox.saved", acct.ID, map[string]any{"people": len(people)})
	s.writeInbox(w, people)
}

func (s *Service) writeInbox(w http.ResponseWriter, people []agentstore.InboxPerson) {
	out := api.AgentInbox{People: make([]api.AgentInboxPerson, 0, len(people)), URL: s.inboxURL()}
	for _, p := range people {
		out.People = append(out.People, api.AgentInboxPerson{Email: p.Email, Name: p.Name})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) inboxURL() string { return s.Host.PublicOrigin() + InboxPath }

func inboxPeople(in []api.AgentInboxPerson) ([]agentstore.InboxPerson, *api.Problem) {
	if len(in) > api.AgentInboxPeopleMax {
		return nil, api.ErrValidation(fmt.Sprintf("people may name at most %d", api.AgentInboxPeopleMax)).WithLimit(api.AgentInboxPeopleMax, int64(len(in)))
	}
	out := make([]agentstore.InboxPerson, 0, len(in))
	for _, p := range in {
		email, ok := inboxEmail(p.Email)
		if !ok {
			return nil, api.ErrValidation(fmt.Sprintf("%q is not an email address", p.Email))
		}
		name, prob := personName(p.Name)
		if prob != nil {
			return nil, prob
		}
		if slices.ContainsFunc(out, func(o agentstore.InboxPerson) bool { return o.Email == email }) {
			return nil, api.ErrValidation(fmt.Sprintf("people names %s twice", email))
		}
		if slices.ContainsFunc(out, func(o agentstore.InboxPerson) bool { return o.Name == name }) {
			return nil, api.ErrValidation(fmt.Sprintf("two people are named %q; customers and your team tell them apart by name", name))
		}
		out = append(out, agentstore.InboxPerson{Email: email, Name: name})
	}
	return out, nil
}

func inboxEmail(raw string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(raw))
	parsed, err := mail.ParseAddress(email)
	return email, err == nil && parsed.Address == email && len(email) <= emailMaxBytes &&
		!strings.ContainsFunc(email, func(r rune) bool { return r <= ' ' || r > '~' })
}

func personName(raw string) (string, *api.Problem) {
	name := strings.TrimSpace(raw)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > inboxNameMaxChars || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", api.ErrValidation(fmt.Sprintf("name must be 1 to %d printable characters; customers read it in the chat", inboxNameMaxChars))
	}
	return name, nil
}

// --- the chats ----------------------------------------------------------

// StaffRequest is a request of whoever answers for the seller: a person of its
// inbox, or with an empty email the seller's own account.
type StaffRequest struct {
	s      *Service
	w      http.ResponseWriter
	r      *http.Request
	acct   state.Account
	store  Store
	person agentstore.InboxPerson
}

// Staff serves the seller's own routes under /v1/account/agent-chats.
func (s *Service) Staff(serve func(StaffRequest)) func(http.ResponseWriter, *http.Request, state.Account) {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		store, ok := s.offers(w, acct)
		if !ok {
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		serve(StaffRequest{s: s, w: w, r: r, acct: acct, store: store})
	}
}

// What both may do with a chat.
var (
	StaffList     = StaffRequest.list
	StaffGet      = StaffRequest.get
	StaffMessages = StaffRequest.messages
	StaffJoin     = StaffRequest.join
	StaffAnswer   = StaffRequest.answer
	StaffLeave    = StaffRequest.leave
)

func (f StaffRequest) fail(operation string, err error) {
	var joined *agentstore.PersonJoinedError
	refuse := func(status int, code, title, detail string) {
		api.WriteProblem(f.w, api.NewProblem(status, code, title, detail))
	}
	switch {
	case errors.As(err, &joined):
		refuse(http.StatusConflict, api.CodeAgentChatPersonJoined, "Somebody has this chat", joined.Name+" has this chat; they must hand it back first")
	case errors.Is(err, agentstore.ErrPersonNotJoined):
		refuse(http.StatusConflict, api.CodeAgentChatPersonNotJoined, "Not your chat", "take the chat over first; the agent took it back if a customer's message waited for 30 minutes")
	case errors.Is(err, agentstore.ErrConversationNotFound), errors.Is(err, agentstore.ErrPersonOff):
		refuse(http.StatusNotFound, api.CodeAgentConversationNotFound, "Chat not found", "there is no such chat that a person can take over: turn on chat_person in the agent's offer, or the customer deleted it")
	case errors.Is(err, agentstore.ErrConversationFull):
		refuse(http.StatusConflict, api.CodeAgentConversationFull, "Conversation full", "the conversation holds all the messages it can")
	default:
		f.s.fail(f.w, f.acct, operation, err)
	}
}

// chat reads the chat the path names, unless no person may take it over.
func (f StaffRequest) chat() (agentstore.Conversation, bool) {
	conv, err := f.store.Conversation(f.r.Context(), f.acct.ID, f.r.PathValue("id"))
	if err == nil && !conv.PersonOn {
		err = agentstore.ErrPersonOff
	}
	if err != nil {
		f.fail("agent_chat.get", err)
	}
	return conv, err == nil
}

func (f StaffRequest) list() {
	all := f.r.URL.Query().Get("all")
	if all != "" && all != "true" && all != "false" {
		api.WriteProblem(f.w, api.ErrValidation("all must be true or false"))
		return
	}
	chats, err := f.store.InboxChats(f.r.Context(), f.acct.ID, all != "true", api.AgentInboxChatsMax+1)
	if err != nil {
		f.fail("agent_chat.list", err)
		return
	}
	out := api.AgentInboxChatList{Items: make([]api.AgentInboxChat, 0, len(chats)), More: len(chats) > api.AgentInboxChatsMax}
	for _, c := range chats[:min(len(chats), api.AgentInboxChatsMax)] {
		out.Items = append(out.Items, api.AgentInboxChat{ID: c.ID, Agent: c.AgentName, Title: c.Title, Tenant: c.TenantID, Customer: c.TenantName, Visitor: c.Visitor,
			State: c.State, AskedBy: c.AskedBy, Reason: c.Reason, AskedAt: optTime(c.AskedAt), Person: c.Name, Mine: c.State == agentstore.TakeoverJoined && c.Email == f.person.Email,
			AnswerDueAt: optTime(c.AnswerDueAt), CreatedAt: c.CreatedAt, LastMessageAt: optTime(c.LastMessageAt)})
	}
	httpkit.WriteJSON(f.w, http.StatusOK, out)
}

func optTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (f StaffRequest) get() {
	if conv, ok := f.chat(); ok {
		f.write(http.StatusOK, conv)
	}
}

// write leaves out what is between the customer and the agent: the run.
func (f StaffRequest) write(status int, conv agentstore.Conversation) {
	out := conversationJSON(conv)
	out.RunID, out.MessagesLeft, out.CanAskPerson = "", nil, false
	httpkit.WriteJSON(f.w, status, out)
}

func (f StaffRequest) messages() {
	limit, after, prob := messagePage(f.r)
	if prob != nil {
		api.WriteProblem(f.w, prob)
		return
	}
	conv, ok := f.chat()
	if !ok {
		return
	}
	found, err := f.store.ConversationMessages(f.r.Context(), f.acct.ID, conv.ID, after, limit+1)
	if err != nil {
		f.fail("agent_chat.messages", err)
		return
	}
	out := messageList(found, limit)
	for i := range out.Items {
		out.Items[i].RunID = ""
	}
	httpkit.WriteJSON(f.w, http.StatusOK, out)
}

func (f StaffRequest) join() {
	who := f.person
	if who.Email == "" {
		var body api.JoinAgentChatRequest
		if !httpkit.DecodeJSONLimit(f.w, f.r, &body, requestMaxBytes) {
			return
		}
		name, prob := personName(body.Name)
		if prob != nil {
			api.WriteProblem(f.w, prob)
			return
		}
		who.Name = name
	}
	conv, err := f.store.JoinConversation(f.r.Context(), f.acct.ID, f.r.PathValue("id"), who)
	if err != nil {
		f.fail("agent_chat.join", err)
		return
	}
	f.audit("agent_chat.joined", conv)
	f.write(http.StatusOK, conv)
}

func (f StaffRequest) leave() {
	conv, err := f.store.LeaveConversation(f.r.Context(), f.acct.ID, f.r.PathValue("id"), f.person.Email)
	if err != nil {
		f.fail("agent_chat.leave", err)
		return
	}
	f.audit("agent_chat.left", conv)
	f.write(http.StatusOK, conv)
}

func (f StaffRequest) audit(event string, conv agentstore.Conversation) {
	f.s.Host.Audit(f.r.Context(), event, f.acct.ID, map[string]any{"conversation_id": conv.ID, "agent": conv.AgentName, "tenant_id": conv.TenantID,
		"person": cmp.Or(f.person.Email, "account")})
}

func (f StaffRequest) answer() {
	var body api.AgentInboxMessageRequest
	if !httpkit.DecodeJSONLimit(f.w, f.r, &body, api.AgentRequestMaxBytes) {
		return
	}
	prob := customerMessage(body.Message)
	if k := body.DedupeKey; prob == nil && (len(k) > agentstore.CustomerDedupeKeyMaxLen || !utf8.ValidString(k) || strings.ContainsFunc(k, unicode.IsControl)) {
		prob = api.ErrValidation(fmt.Sprintf("dedupe_key must be at most %d bytes of printable text", agentstore.CustomerDedupeKeyMaxLen))
	}
	if prob != nil {
		api.WriteProblem(f.w, prob)
		return
	}
	key := body.DedupeKey
	if key != "" {
		key = "person:" + key // never the customer's
	}
	msg, first, err := f.store.AnswerConversation(f.r.Context(), f.acct.ID, f.r.PathValue("id"), agentstore.PersonMessage{Email: f.person.Email, Content: body.Message, DedupeKey: key})
	if err != nil {
		f.fail("agent_chat.answer", err)
		return
	}
	if first {
		f.tellCustomer(msg)
	}
	httpkit.WriteJSON(f.w, http.StatusAccepted, customerMessageJSON(msg))
}

// tellCustomer emails a customer with a confirmed address that a person
// answered. Visitors have none. The answer is saved, so a failure is logged.
func (f StaffRequest) tellCustomer(msg agentstore.Message) {
	ctx, id := f.r.Context(), f.r.PathValue("id")
	conv, err := f.store.Conversation(ctx, f.acct.ID, id)
	if err == nil {
		_, err = f.s.emailCustomer(ctx, f.store, f.acct.ID, conv.TenantID, func(page string, look state.AgentSellerPage) Mail {
			where := page + "#" + url.Values{"chat": {id}}.Encode()
			if look.HomeURL != "" {
				where += "\n\nIf the page asks you to sign in, open it from " + look.HomeURL
			}
			return Mail{ID: fmt.Sprintf("agent-chat-answer:%s:%d", id, msg.Seq), Subject: oneLine(conv.Title) + ": " + msg.Author + " answered you",
				Text: fmt.Sprintf("%s answered you in your conversation with %s.\n\nRead it:\n%s\n", msg.Author, conv.Title, where)}
		})
	}
	if err != nil {
		f.s.Host.Log().Warn("agent inbox: tell the customer of an answer", "conversation_id", id, "err", err)
	}
}

// --- the page -----------------------------------------------------------

// inboxStore refuses requests another site made and hosts that are not
// Gregale's own. On false it has written the problem.
func (s *Service) inboxStore(w http.ResponseWriter, r *http.Request) (Store, bool) {
	if !s.Host.PlatformHost(hostname(r.Host)) {
		httpkit.NoSuchRoute(w)
		return nil, false
	}
	return s.pageStore(w, r)
}

func setInboxCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: inboxCookie, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

func inboxCSRF(session string) string {
	sum := sha256.Sum256([]byte("gregale agents inbox csrf\x00" + session))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func inboxEnded(w http.ResponseWriter, detail string) {
	api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeAgentInboxSession, "Not signed in", detail))
}

// Inbox serves the page.
func (s *Service) Inbox(w http.ResponseWriter, r *http.Request) {
	s.inboxFile(w, r, "inbox.html", "text/html; charset=utf-8")
}

// InboxScript serves its script.
func (s *Service) InboxScript(w http.ResponseWriter, r *http.Request) {
	s.inboxFile(w, r, "inbox.js", "text/javascript; charset=utf-8")
}

func (s *Service) inboxFile(w http.ResponseWriter, r *http.Request, name, contentType string) {
	if !s.Host.PlatformHost(hostname(r.Host)) {
		httpkit.NoSuchRoute(w)
		return
	}
	servePageFile(w, name, contentType)
}

// MailInboxLink handles POST /v1/agent-inbox/link. It answers the same whether
// or not anybody knows the address.
func (s *Service) MailInboxLink(w http.ResponseWriter, r *http.Request) {
	store, ok := s.inboxStore(w, r)
	if !ok {
		return
	}
	var body api.AgentInboxLinkRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	email, valid := inboxEmail(body.Email)
	if !valid {
		api.WriteProblem(w, api.ErrValidation("email must be one email address"))
		return
	}
	if !s.pages.signups.allow(s.Host.ClientIP(r), api.AgentCustomerPageOpensPerIPPerMinute) {
		pageTooMany(w)
		return
	}
	// Past an address's own budget nothing is sent, and the answer stays the
	// same: another one would say that the address is known.
	if s.pages.inboxMail.allowPer(email, api.AgentInboxLinksPerEmailPerHour, time.Hour) {
		// Not waited for, so the time it takes says nothing either.
		ctx := context.WithoutCancel(r.Context())
		s.background(func() { s.mailInboxLinks(ctx, store, email) })
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Service) mailInboxLinks(ctx context.Context, store Store, email string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	accounts, err := store.InboxesOfEmail(ctx, email)
	for _, accountID := range accounts {
		var acct state.Account
		if acct, err = s.Host.AccountByID(ctx, accountID); err != nil || !acct.Active() || !s.Host.OffersOn(acct) {
			continue
		}
		secret := pageSecret()
		if err = store.CreateInboxLink(ctx, accountID, email, secret, api.AgentInboxLinkTTLSec*time.Second); err != nil {
			continue
		}
		name := sellerName(s.look(ctx, accountID))
		err = s.Host.SendMail(ctx, Mail{To: email, Subject: "Your link to the inbox of " + name, ID: "agent-inbox-link:" + inboxCSRF(secret),
			Text: fmt.Sprintf("Open the inbox of %s:\n%s\n\nThe link works once, for an hour. If you did not ask for it, ignore this email.\n\nSent by Gregale for %s.\n",
				name, s.inboxLink(secret, ""), name)})
	}
	if err != nil {
		s.Host.Log().Warn("agent inbox: mail a link", "err", err)
	}
}

func (s *Service) inboxLink(secret, chat string) string {
	values := url.Values{"link": {secret}}
	if chat != "" {
		values.Set("chat", chat)
	}
	return s.inboxURL() + "#" + values.Encode()
}

// OpenInbox handles POST /v1/agent-inbox/session.
func (s *Service) OpenInbox(w http.ResponseWriter, r *http.Request) {
	store, ok := s.inboxStore(w, r)
	if !ok {
		return
	}
	if !s.pages.opens.allow(s.Host.ClientIP(r), api.AgentCustomerPageOpensPerIPPerMinute) {
		pageTooMany(w)
		return
	}
	var body api.OpenAgentInboxRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	secret, session, err := pageSecret(), agentstore.InboxSession{}, agentstore.ErrInboxSession
	if validPageSecret(body.Link) {
		session, err = store.OpenInboxLink(r.Context(), body.Link, secret, api.AgentInboxSessionTTLSec*time.Second)
	}
	if errors.Is(err, agentstore.ErrInboxSession) {
		inboxEnded(w, "this link was already used or has expired; ask for another one below")
		return
	}
	if err != nil {
		s.pageFailed(w, "agent_inbox.open", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_inbox.opened", session.AccountID, map[string]any{"session_id": session.ID, "person": session.Person.Email})
	setInboxCookie(w, secret, api.AgentInboxSessionTTLSec)
	httpkit.WriteJSON(w, http.StatusCreated, s.inboxSessionJSON(r.Context(), session, secret))
}

func (s *Service) inboxSessionJSON(ctx context.Context, session agentstore.InboxSession, secret string) api.AgentInboxSession {
	look := s.look(ctx, session.AccountID)
	return api.AgentInboxSession{SellerName: look.SellerName, AccentColor: look.AccentColor, Name: session.Person.Name, Email: session.Person.Email,
		CSRFToken: inboxCSRF(secret), ExpiresAt: session.ExpiresAt}
}

// inboxSession authenticates the page's cookie, and on a write its CSRF token.
// On false it has written the problem.
func (s *Service) inboxSession(w http.ResponseWriter, r *http.Request) (Store, agentstore.InboxSession, string, bool) {
	store, ok := s.inboxStore(w, r)
	if !ok {
		return nil, agentstore.InboxSession{}, "", false
	}
	cookie, err := r.Cookie(inboxCookie)
	if err != nil || !validPageSecret(cookie.Value) {
		inboxEnded(w, "enter your email address to get a link")
		return nil, agentstore.InboxSession{}, "", false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead &&
		subtle.ConstantTimeCompare([]byte(r.Header.Get(pageCSRFHeader)), []byte(inboxCSRF(cookie.Value))) != 1 {
		pageForgery(w)
		return nil, agentstore.InboxSession{}, "", false
	}
	session, err := store.InboxSession(r.Context(), cookie.Value)
	if errors.Is(err, agentstore.ErrInboxSession) {
		setInboxCookie(w, "", -1)
		inboxEnded(w, "your session has ended; enter your email address to get a link")
		return nil, session, "", false
	}
	if err != nil {
		s.pageFailed(w, "agent_inbox.session", err)
		return nil, session, "", false
	}
	return store, session, cookie.Value, true
}

// GetInboxSession handles GET /v1/agent-inbox/session.
func (s *Service) GetInboxSession(w http.ResponseWriter, r *http.Request) {
	if _, session, secret, ok := s.inboxSession(w, r); ok {
		httpkit.WriteJSON(w, http.StatusOK, s.inboxSessionJSON(r.Context(), session, secret))
	}
}

// CloseInbox handles DELETE /v1/agent-inbox/session.
func (s *Service) CloseInbox(w http.ResponseWriter, r *http.Request) {
	store, _, secret, ok := s.inboxSession(w, r)
	if !ok {
		return
	}
	if err := store.EndInboxSession(r.Context(), secret); err != nil {
		s.pageFailed(w, "agent_inbox.close", err)
		return
	}
	setInboxCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

type inboxPersonKey struct{}

// WithInboxSession runs next as the seller's account for a person of its
// inbox. next must serve only InboxCall routes: it carries no API principal.
func (s *Service) WithInboxSession(next func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, session, _, ok := s.inboxSession(w, r)
		if !ok {
			return
		}
		if !s.pages.turns.allow(session.ID, api.AgentCustomerPageCallsPerMinute) {
			api.WriteProblem(w, api.ErrAgentPageRateLimited(busyRetrySec))
			return
		}
		acct, err := s.Host.AccountByID(r.Context(), session.AccountID)
		if err != nil {
			s.pageFailed(w, "agent_inbox.account", err)
			return
		}
		if !acct.Active() {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentUnavailable, "Inbox unavailable", "this inbox is unavailable now; contact the seller"))
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), inboxPersonKey{}, session.Person)), acct)
	}
}

// InboxCall serves one of the Staff handlers to the session's person; it runs inside
// WithInboxSession.
func (s *Service) InboxCall(serve func(StaffRequest)) func(http.ResponseWriter, *http.Request, state.Account) {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		person, _ := r.Context().Value(inboxPersonKey{}).(agentstore.InboxPerson)
		store, ok := s.offers(w, acct)
		if !ok {
			return
		}
		if person.Email == "" { // without one it would act as the account
			inboxEnded(w, "enter your email address to get a link")
			return
		}
		serve(StaffRequest{s: s, w: w, r: r, acct: acct, store: store, person: person})
	}
}

// --- telling the seller -------------------------------------------------

// SendChatNotices ends the takeovers nobody attends to, and writes to the
// people of each inbox a chat waits in. Any number of hosts may call it.
func (s *Service) SendChatNotices(ctx context.Context) {
	store := s.Host.Offers()
	if store == nil {
		return
	}
	if _, err := store.EndOverdueTakeovers(ctx, noticeChats); err != nil {
		s.Host.Log().Warn("agent inbox: end overdue takeovers", "err", err)
	}
	for ctx.Err() == nil {
		notices, err := store.ClaimChatNotices(ctx, noticeChats)
		if err != nil {
			s.Host.Log().Warn("agent inbox: claim notices", "err", err)
			return
		}
		for _, n := range notices {
			if err := s.sendChatNotice(ctx, store, n); err != nil {
				s.Host.Log().Warn("agent inbox: send notice", "takeover_id", n.ID, "attempt", n.Attempts, "err", err)
				if n.Attempts < api.AgentInboxNoticeAttemptsMax {
					continue
				}
			}
			if err := store.SettleChatNotice(ctx, n.ID); err != nil {
				s.Host.Log().Warn("agent inbox: settle notice", "takeover_id", n.ID, "err", err)
			}
		}
		if len(notices) < noticeChats {
			return
		}
	}
}

func (s *Service) sendChatNotice(ctx context.Context, store Store, n agentstore.ChatNotice) error {
	acct, err := s.Host.AccountByID(ctx, n.AccountID)
	if err != nil {
		return fmt.Errorf("read account: %w", err)
	}
	if !n.Email || !acct.Active() || !s.Host.OffersOn(acct) {
		return nil
	}
	people, err := store.InboxPeople(ctx, n.AccountID)
	if err != nil {
		return err
	}
	name := sellerName(s.look(ctx, n.AccountID))
	who := oneLine(n.TenantName)
	if n.Visitor {
		who = "A website visitor"
	}
	asked := who + " asked for a person"
	if n.AskedBy == agentstore.AskedByAgent {
		asked = "The agent asked for a person to help " + who
	}
	var failed []error
	for _, p := range people {
		secret := pageSecret()
		if err := store.CreateInboxLink(ctx, n.AccountID, p.Email, secret, api.AgentInboxLinkTTLSec*time.Second); err != nil {
			if !errors.Is(err, agentstore.ErrInboxSession) { // taken off the list just now
				failed = append(failed, err)
			}
			continue
		}
		// What the customer wrote stays out of the email.
		if err := s.Host.SendMail(ctx, Mail{To: p.Email, Subject: oneLine(n.Title) + ": a chat needs a person", ID: "agent-chat-waiting:" + n.ID + ":" + p.Email,
			Text: fmt.Sprintf("%s in a chat with %s.\n\nOpen the chat:\n%s\n\nThe link is yours alone and works once, for an hour. After that, sign in at %s.\n"+
				"The agent goes on answering until somebody joins.\n\nSent by Gregale for %s.\n", asked, oneLine(n.Title), s.inboxLink(secret, n.ConversationID), s.inboxURL(), name)}); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}
