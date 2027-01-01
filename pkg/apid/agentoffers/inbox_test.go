package agentoffers_test

// adr: 20270101104445: a person of the inbox reaches their seller's chats and
// nothing else, under their own name; a link says nothing of who is known; and
// neither an email nor the customer's view tells what it should not.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentoffers"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const inboxURL = "https://api.example" + agentoffers.InboxPath

var ada = agentstore.InboxPerson{Email: "ada@acme.example", Name: "Ada"}

// inboxExtras is what the fake host has for a person who takes over a chat.
type inboxExtras struct {
	people     []agentstore.InboxPerson
	chats      []agentstore.InboxChat
	links      []string // address and secret
	usedLink   string   // the link used up
	ended      string   // the session ended
	noSession  bool
	asked      string // why the customer asked
	returned   bool
	joinedAs   agentstore.InboxPerson
	left       []string
	said       agentstore.PersonMessage
	chatAlerts []agentstore.ChatNotice
	settledIDs []string
}

func (s fakeStore) InboxPeople(context.Context, string) ([]agentstore.InboxPerson, error) {
	return s.f.people, nil
}
func (s fakeStore) PutInboxPeople(_ context.Context, _ string, people []agentstore.InboxPerson) ([]agentstore.InboxPerson, error) {
	s.f.people = people
	return people, nil
}
func (s fakeStore) InboxChats(_ context.Context, _ string, _ bool, limit int) ([]agentstore.InboxChat, error) {
	return s.f.chats[:min(limit, len(s.f.chats))], nil
}
func (s fakeStore) Conversation(_ context.Context, _, id string) (agentstore.Conversation, error) {
	return s.CustomerConversation(context.Background(), "", "", id)
}
func (s fakeStore) AskForPerson(_ context.Context, _, _, _, reason string) (agentstore.Conversation, error) {
	s.f.asked = reason
	return s.f.conv, s.f.err
}
func (s fakeStore) ReturnToAgent(context.Context, string, string, string) (agentstore.Conversation, error) {
	s.f.returned = true
	return s.f.conv, nil
}
func (s fakeStore) JoinConversation(_ context.Context, _, _ string, p agentstore.InboxPerson) (agentstore.Conversation, error) {
	s.f.joinedAs = p
	return s.f.conv, s.f.storeErr
}
func (s fakeStore) LeaveConversation(_ context.Context, _, _, email string) (agentstore.Conversation, error) {
	s.f.left = append(s.f.left, email)
	return s.f.conv, s.f.storeErr
}
func (s fakeStore) AnswerConversation(_ context.Context, _, _ string, m agentstore.PersonMessage) (agentstore.Message, bool, error) {
	s.f.said = m
	return agentstore.Message{Seq: 4, Role: agentstore.RolePerson, Author: "Ada", Content: m.Content}, true, s.f.storeErr
}
func (s fakeStore) InboxesOfEmail(_ context.Context, email string) ([]string, error) {
	for _, p := range s.f.people {
		if p.Email == email {
			return []string{"seller"}, nil
		}
	}
	return nil, nil
}
func (s fakeStore) CreateInboxLink(_ context.Context, _, email, secret string, _ time.Duration) error {
	s.f.links = append(s.f.links, email+" "+secret)
	return nil
}
func (s fakeStore) OpenInboxLink(_ context.Context, link, _ string, _ time.Duration) (agentstore.InboxSession, error) {
	if s.f.noSession {
		return agentstore.InboxSession{}, agentstore.ErrInboxSession
	}
	s.f.usedLink = link
	return agentstore.InboxSession{ID: "i1", AccountID: "seller", Person: ada}, nil
}
func (s fakeStore) InboxSession(context.Context, string) (agentstore.InboxSession, error) {
	if s.f.noSession {
		return agentstore.InboxSession{}, agentstore.ErrInboxSession
	}
	return agentstore.InboxSession{ID: "i1", AccountID: "seller", Person: ada}, nil
}
func (s fakeStore) EndInboxSession(_ context.Context, session string) error {
	s.f.ended = session
	return nil
}
func (s fakeStore) EndOverdueTakeovers(context.Context, int) (int, error) { return 0, nil }
func (s fakeStore) ClaimChatNotices(context.Context, int) ([]agentstore.ChatNotice, error) {
	claimed := s.f.chatAlerts
	s.f.chatAlerts = nil
	return claimed, nil
}
func (s fakeStore) SettleChatNotice(_ context.Context, id string) error {
	s.f.settledIDs = append(s.f.settledIDs, id)
	return nil
}

func inboxFake() *fake {
	f := publicFake()
	f.people = []agentstore.InboxPerson{ada, {Email: "bob@acme.example", Name: "Bob"}}
	f.conv = agentstore.Conversation{ID: "c1", AgentName: "triage", Title: "Triage", TenantID: "t1", RunID: "r1", PersonOn: true, InboxStaffed: true}
	return f
}

func TestPutInbox(t *testing.T) {
	eleven := strings.TrimSuffix(strings.Repeat(`{"email":"a@b.example","name":"A"},`, 11), ",")
	for name, tc := range map[string]struct{ body, want string }{
		"people":     {`{"people":[{"email":" Ada@Acme.example ","name":" Ada "}]}`, `{"people":[{"email":"ada@acme.example","name":"Ada"}],"url":"https://api.example/v1/agent-inbox"}`},
		"nobody":     {`{"people":[]}`, `{"people":[]`},
		"no address": {`{"people":[{"email":"ada","name":"Ada"}]}`, "not an email address"},
		"two lines":  {`{"people":[{"email":"ada@acme.example\nBcc: x@y.example","name":"Ada"}]}`, "not an email address"},
		"no name":    {`{"people":[{"email":"ada@acme.example"}]}`, "name must be"},
		"twice":      {`{"people":[{"email":"ada@acme.example","name":"Ada"},{"email":"ADA@acme.example","name":"Bo"}]}`, "twice"},
		"same name":  {`{"people":[{"email":"ada@acme.example","name":"Ada"},{"email":"bo@acme.example","name":"Ada"}]}`, "two people are named"},
		"too many":   {`{"people":[` + eleven + `]}`, "at most 10"},
	} {
		if rec := call(publicService(publicFake()).PutInbox, "/", tc.body); !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s = %d %s, want %q", name, rec.Code, rec.Body, tc.want)
		}
	}
}

func TestCustomerAsksForAPerson(t *testing.T) {
	f := inboxFake()
	f.conv.Person = agentstore.Takeover{State: agentstore.TakeoverJoined, Name: "Ada", Email: ada.Email}
	rec := asChat(f, (*agentoffers.Service).AskSelfPerson, "c1", `{"reason":" it is wrong "}`)
	if rec.Code != http.StatusOK || f.asked != "it is wrong" || !strings.Contains(rec.Body.String(), `"name":"Ada"`) || strings.Contains(rec.Body.String(), ada.Email) {
		t.Fatalf("asked %q: %d %s", f.asked, rec.Code, rec.Body)
	}
	if rec := asChat(f, (*agentoffers.Service).AskSelfPerson, "another", `{}`); rec.Code != http.StatusNotFound {
		t.Errorf("another customer's chat = %d %s", rec.Code, rec.Body)
	}
	if rec := asChat(f, (*agentoffers.Service).AskSelfPerson, "c1", `{"reason":"`+strings.Repeat("x", api.AgentTakeoverReasonMaxBytes+1)+`"}`); rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
		t.Errorf("a long reason = %d %s", rec.Code, rec.Body)
	}
	if rec := asChat(f, (*agentoffers.Service).EndSelfPerson, "c1", ``); rec.Code != http.StatusOK || !f.returned {
		t.Errorf("back to the agent = %d %s", rec.Code, rec.Body)
	}
	for _, err := range []error{agentstore.ErrPersonOff, agentstore.ErrInboxEmpty} {
		f := inboxFake()
		f.err = err
		if rec := asChat(f, (*agentoffers.Service).AskSelfPerson, "c1", `{}`); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodeAgentChatPersonOff) {
			t.Errorf("%v = %d %s", err, rec.Code, rec.Body)
		}
	}
}

// staff calls a chat route as the seller's own account.
func staff(f *fake, serve func(agentoffers.StaffRequest), body string) *httptest.ResponseRecorder {
	return call(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		r.SetPathValue("id", "c1")
		publicService(f).Staff(serve)(w, r, acct)
	}, "/", body)
}

func TestSellerAnswersAChat(t *testing.T) {
	f := inboxFake()
	rec := staff(f, agentoffers.StaffJoin, `{"name":"Ada"}`)
	if rec.Code != http.StatusOK || f.joinedAs != (agentstore.InboxPerson{Name: "Ada"}) || strings.Contains(rec.Body.String(), "r1") {
		t.Fatalf("join as %+v = %d %s", f.joinedAs, rec.Code, rec.Body)
	}
	f.email, f.page.HomeURL = agentstore.CustomerEmail{Email: "customer@shop.example", Confirmed: true}, "https://shop.example/agents"
	if rec := staff(f, agentoffers.StaffAnswer, `{"message":"on its way","dedupe_key":"k"}`); rec.Code != http.StatusAccepted || f.said.Content != "on its way" || f.said.DedupeKey == "k" {
		t.Fatalf("answer %+v = %d %s", f.said, rec.Code, rec.Body)
	}
	if len(f.mail) != 1 || f.mail[0].To != "customer@shop.example" || !strings.Contains(f.mail[0].Text, "#chat=c1") || strings.Contains(f.mail[0].Text, "on its way") {
		t.Fatalf("the customer got %+v", f.mail)
	}
	if rec := staff(f, agentoffers.StaffAnswer, `{"message":" "}`); rec.Code < 400 {
		t.Errorf("an empty answer = %d", rec.Code)
	}
	if rec := staff(f, agentoffers.StaffLeave, ``); rec.Code != http.StatusOK || len(f.left) != 1 {
		t.Errorf("leave = %d %s", rec.Code, rec.Body)
	}
	for want, err := range map[string]error{
		api.CodeAgentChatPersonJoined:    &agentstore.PersonJoinedError{Name: "Bob"},
		api.CodeAgentChatPersonNotJoined: agentstore.ErrPersonNotJoined,
		api.CodeAgentConversationFull:    agentstore.ErrConversationFull,
	} {
		f.storeErr = err
		if rec := staff(f, agentoffers.StaffAnswer, `{"message":"x"}`); !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%v = %d %s", err, rec.Code, rec.Body)
		}
	}
	// A chat of an agent nobody takes over is not there to read.
	f = inboxFake()
	f.conv.PersonOn = false
	for name, serve := range map[string]func(agentoffers.StaffRequest){"get": agentoffers.StaffGet, "messages": agentoffers.StaffMessages} {
		if rec := staff(f, serve, ``); rec.Code != http.StatusNotFound {
			t.Errorf("%s of an agent without it = %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestInboxLinkSaysNothing(t *testing.T) {
	f := inboxFake()
	s := publicService(f)
	known := stranger(s.MailInboxLink, http.MethodPost, inboxURL+"/link", `{"email":"Ada@acme.example"}`)
	unknown := stranger(s.MailInboxLink, http.MethodPost, inboxURL+"/link", `{"email":"eve@evil.example"}`)
	if known.Code != http.StatusAccepted || known.Code != unknown.Code || known.Body.String() != unknown.Body.String() {
		t.Fatalf("known %d %q, unknown %d %q", known.Code, known.Body, unknown.Code, unknown.Body)
	}
	if len(f.mail) != 1 || f.mail[0].To != ada.Email || len(f.links) != 1 || !strings.Contains(f.mail[0].Text, inboxURL+"#link="+strings.TrimPrefix(f.links[0], ada.Email+" ")) {
		t.Fatalf("mail %+v, links %q", f.mail, f.links)
	}
	for range 10 {
		if rec := stranger(s.MailInboxLink, http.MethodPost, inboxURL+"/link", `{"email":"ada@acme.example"}`); rec.Code != http.StatusAccepted {
			t.Fatalf("past the address's budget = %d %s", rec.Code, rec.Body)
		}
	}
	if len(f.mail) != api.AgentInboxLinksPerEmailPerHour {
		t.Errorf("%d emails to one address, want %d", len(f.mail), api.AgentInboxLinksPerEmailPerHour)
	}
	// Only Gregale's own host serves it; a seller's domain is not trusted
	// with the cookie.
	for _, serve := range []http.HandlerFunc{s.Inbox, s.InboxScript, s.GetInboxSession} {
		if rec := stranger(serve, http.MethodGet, "https://agents.shop.example"+agentoffers.InboxPath, ""); rec.Code != http.StatusNotFound {
			t.Errorf("another host = %d", rec.Code)
		}
	}
}

func TestInboxSession(t *testing.T) {
	f := inboxFake()
	s := publicService(f)
	link := strings.Repeat("A", 43)
	rec := stranger(s.OpenInbox, http.MethodPost, inboxURL+"/session", `{"link":"`+link+`"}`)
	var session api.AgentInboxSession
	cookies := rec.Result().Cookies()
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil || rec.Code != http.StatusCreated || f.usedLink != link || session.Name != "Ada" || len(cookies) != 1 {
		t.Fatalf("open = %d %s, %v", rec.Code, rec.Body, err)
	}
	if c := cookies[0]; !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || strings.Contains(rec.Body.String(), c.Value) {
		t.Fatalf("cookie %+v, body %s", c, rec.Body)
	}
	send := func(serve http.HandlerFunc, method, csrf, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, inboxURL+"/chats/c1", strings.NewReader(body))
		req.SetPathValue("id", "c1")
		req.AddCookie(cookies[0])
		if csrf != "" {
			req.Header.Set("X-Gregale-CSRF", csrf)
		}
		rec := httptest.NewRecorder()
		serve(rec, req)
		return rec
	}
	on := func(serve func(agentoffers.StaffRequest)) http.HandlerFunc {
		return s.WithInboxSession(s.InboxCall(serve))
	}

	for _, csrf := range []string{"", "x"} {
		if rec := send(on(agentoffers.StaffJoin), http.MethodPost, csrf, `{}`); rec.Code != http.StatusForbidden || f.joinedAs.Email != "" {
			t.Fatalf("join with token %q = %d %s", csrf, rec.Code, rec.Body)
		}
	}
	// The name is the one the seller gave, not one the browser sends.
	if rec := send(on(agentoffers.StaffJoin), http.MethodPost, session.CSRFToken, `{"name":"The CEO"}`); rec.Code != http.StatusOK || f.joinedAs != ada {
		t.Fatalf("joined as %+v = %d %s", f.joinedAs, rec.Code, rec.Body)
	}
	if rec := send(on(agentoffers.StaffAnswer), http.MethodPost, session.CSRFToken, `{"message":"hi"}`); rec.Code != http.StatusAccepted || f.said.Email != ada.Email {
		t.Fatalf("answered as %+v = %d %s", f.said, rec.Code, rec.Body)
	}
	f.chats = []agentstore.InboxChat{{ID: "c1", State: agentstore.TakeoverJoined, Name: "Ada", Email: ada.Email}, {ID: "c2", State: agentstore.TakeoverJoined, Name: "Bob", Email: "bob@acme.example"}}
	if rec := send(on(agentoffers.StaffList), http.MethodGet, "", ""); rec.Code != http.StatusOK || strings.Count(rec.Body.String(), `"mine":true`) != 1 || strings.Contains(rec.Body.String(), "@") {
		t.Fatalf("chats = %d %s", rec.Code, rec.Body)
	}
	// Without a person in the session it would act as the whole account.
	if rec := send(func(w http.ResponseWriter, r *http.Request) {
		s.InboxCall(agentoffers.StaffLeave)(w, r, state.Account{ID: "seller"})
	}, http.MethodPost, session.CSRFToken, ``); rec.Code != http.StatusUnauthorized || len(f.left) != 0 {
		t.Fatalf("no session = %d %s", rec.Code, rec.Body)
	}
	// The customer's page does not take the inbox's cookie.
	if rec := send(s.WithPageSession(func(w http.ResponseWriter, _ *http.Request, _ state.Account) { w.WriteHeader(http.StatusOK) }), http.MethodGet, "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("the customer page took the inbox's session: %d", rec.Code)
	}
	if rec := send(s.CloseInbox, http.MethodDelete, session.CSRFToken, ``); rec.Code != http.StatusNoContent || f.ended != cookies[0].Value {
		t.Errorf("sign out = %d %s", rec.Code, rec.Body)
	}
	f.noSession = true // taken off the list
	if rec := send(on(agentoffers.StaffList), http.MethodGet, "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("a removed person = %d %s", rec.Code, rec.Body)
	}
	if rec := stranger(s.OpenInbox, http.MethodPost, inboxURL+"/session", `{"link":"`+link+`"}`); rec.Code != http.StatusUnauthorized || len(rec.Result().Cookies()) != 0 {
		t.Errorf("a used link = %d %s", rec.Code, rec.Body)
	}
}

func TestChatNoticesAreMailed(t *testing.T) {
	waiting := agentstore.ChatNotice{ID: "k1", AccountID: "seller", ConversationID: "c1", AskedBy: agentstore.AskedByAgent, Reason: "card number 4242", Title: "Triage",
		TenantName: "Shop\r\nBcc: x@y.example", Email: true, Attempts: 1}
	f := inboxFake()
	silent := waiting
	silent.ID, silent.Email = "k2", false
	f.chatAlerts = []agentstore.ChatNotice{waiting, silent}
	publicService(f).SendChatNotices(context.Background())
	if len(f.mail) != 2 || f.mail[0].To == f.mail[1].To || len(f.links) != 2 || f.links[0] == f.links[1] || len(f.settledIDs) != 2 {
		t.Fatalf("mail %+v, links %q, settled %q", f.mail, f.links, f.settledIDs)
	}
	for _, m := range f.mail {
		if !strings.Contains(m.Text, "chat=c1") || strings.Contains(m.Text, "4242") || strings.Contains(m.Text, "\nBcc") || strings.ContainsAny(m.Subject, "\r\n") {
			t.Errorf("mail %+v", m)
		}
	}
	// A mail that fails is tried again, but not for ever.
	for attempts, settled := range map[int]int{1: 0, api.AgentInboxNoticeAttemptsMax: 1} {
		f := inboxFake()
		f.mailErr = errors.New("down")
		waiting.Attempts = attempts
		f.chatAlerts = []agentstore.ChatNotice{waiting}
		if publicService(f).SendChatNotices(context.Background()); len(f.settledIDs) != settled {
			t.Errorf("attempt %d settled %q", attempts, f.settledIDs)
		}
	}
}
