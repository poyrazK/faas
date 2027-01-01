package agents_test

// adr: 20270101104445: while a person has a customer's chat no message starts
// or is charged as a run, the agent reads afterwards what was said, and a
// person who leaves the customer waiting loses the chat to the agent.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

var (
	ada = agents.InboxPerson{Email: "ada@seller.example", Name: "Ada"}
	bob = agents.InboxPerson{Email: "bob@seller.example", Name: "Bob"}
)

// personChat is a visitor's chat with an agent a person may take over, whose
// first message's run has not ended.
func personChat(t *testing.T, people ...agents.InboxPerson) (*agents.Store, *pgxpool.Pool, agents.Conversation) {
	t.Helper()
	s, pool := widget(t, 3, 100)
	offerChat(t, s)
	setPerson(t, s, true)
	if _, err := s.PutInboxPeople(context.Background(), account, people); err != nil {
		t.Fatal(err)
	}
	c, err := ask(s, visit(t, s, "visitor"), "where is my order?")
	if err != nil {
		t.Fatal(err)
	}
	return s, pool, c
}

func setPerson(t *testing.T, s *agents.Store, on bool) {
	t.Helper()
	offer, err := s.Offer(context.Background(), account, "triage")
	if err != nil {
		t.Fatal(err)
	}
	offer.ChatPerson = on
	if _, _, err := s.PutOffer(context.Background(), account, "triage", offer.OfferSpec, 10); err != nil {
		t.Fatal(err)
	}
}

func rowCount(t *testing.T, pool *pgxpool.Pool, query string, args ...any) (n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func reply(s *agents.Store, c agents.Conversation, p agents.InboxPerson, text string) (agents.Message, bool, error) {
	return s.AnswerConversation(context.Background(), account, c.ID, agents.PersonMessage{Email: p.Email, Content: text})
}

func endRuns(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE agent_runs SET state='succeeded', finished_at=now() WHERE state IN ('queued','starting','running')`); err != nil {
		t.Fatal(err)
	}
}

func TestPersonTakesOverAChat(t *testing.T) {
	s, pool, c := personChat(t, ada, bob)
	ctx := context.Background()
	got, err := s.AskForPerson(ctx, account, c.TenantID, c.ID, "my order is late")
	if err != nil || got.Person.State != agents.TakeoverWaiting || got.Person.AskedBy != agents.AskedByCustomer {
		t.Fatalf("asked = %+v, %v", got.Person, err)
	}
	if _, err := s.AskForPerson(ctx, account, c.TenantID, c.ID, "again"); err != nil {
		t.Fatal(err)
	}
	if n := rowCount(t, pool, `SELECT count(*) FROM agent_chat_takeovers`); n != 1 {
		t.Fatalf("%d takeovers after asking twice, want 1", n)
	}
	// Until somebody joins, a message waits for the agent as always.
	if err := say(s, c, "still there?"); err != nil {
		t.Fatal(err)
	}
	if got, _ = s.Conversation(ctx, account, c.ID); got.Queued != 1 {
		t.Fatalf("queued = %d before anybody joined, want 1", got.Queued)
	}
	if got, err = s.JoinConversation(ctx, account, c.ID, ada); err != nil || got.Person.State != agents.TakeoverJoined || got.Person.Name != "Ada" || got.Queued != 0 {
		t.Fatalf("joined = %+v, queued %d, %v", got.Person, got.Queued, err)
	}
	var joined *agents.PersonJoinedError
	if _, err := s.JoinConversation(ctx, account, c.ID, bob); !errors.As(err, &joined) || joined.Name != "Ada" {
		t.Fatalf("a second person joined: %v", err)
	}
	if _, _, err := reply(s, c, bob, "hi"); !errors.Is(err, agents.ErrPersonNotJoined) {
		t.Fatalf("somebody without the chat answered: %v", err)
	}

	// A visitor has sent its limit of messages; those to a person are free.
	runs := rowCount(t, pool, `SELECT count(*) FROM agent_runs`)
	for _, text := range []string{"order 7", "please hurry", "hello?"} {
		if err := say(s, c, text); err != nil {
			t.Fatalf("message to the person: %v", err)
		}
	}
	endRuns(t, pool)
	if err := s.AdvanceConversations(ctx); err != nil {
		t.Fatal(err)
	}
	if n := rowCount(t, pool, `SELECT count(*) FROM agent_runs`); n != runs {
		t.Fatalf("%d runs, want %d: a message to a person started one", n, runs)
	}
	msg, first, err := reply(s, c, ada, "It ships today.")
	if err != nil || !first || msg.Role != agents.RolePerson || msg.Author != "Ada" || msg.State() != api.AgentMessageDone {
		t.Fatalf("answer = %+v, first %v, %v", msg, first, err)
	}
	if _, first, err = reply(s, c, ada, "Anything else?"); err != nil || first {
		t.Fatalf("second answer: first %v, %v", first, err)
	}
	if got, _ = s.Conversation(ctx, account, c.ID); got.MessagesSent != 1 {
		t.Fatalf("messages sent = %d, want 1: only the agent's count", got.MessagesSent)
	}

	if _, err := s.LeaveConversation(ctx, account, c.ID, bob.Email); !errors.Is(err, agents.ErrPersonNotJoined) {
		t.Fatalf("somebody else handed the chat back: %v", err)
	}
	if got, err = s.LeaveConversation(ctx, account, c.ID, ada.Email); err != nil || got.Person.State != agents.TakeoverEnded || got.Person.EndedBy != "person" {
		t.Fatalf("handed back = %+v, %v", got.Person, err)
	}
	if err := say(s, c, "and order 8?"); err != nil {
		t.Fatal(err)
	}
	var prompt string
	if err := pool.QueryRow(ctx, `SELECT r.prompt FROM agent_runs r JOIN agent_conversation_messages m ON m.run_id=r.id WHERE m.role='user' ORDER BY m.seq DESC LIMIT 1`).Scan(&prompt); err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, want := range []string{"still there?", "order 7", `{"content":"It ships today.","role":"person"}`, "Anything else?", "and order 8?"} {
		at := strings.Index(prompt, want)
		if at <= last {
			t.Fatalf("%q is missing or out of order in the agent's prompt:\n%s", want, prompt)
		}
		last = at
	}
}

func TestPersonNeedsTheOfferAndAnInbox(t *testing.T) {
	s, _, c := personChat(t)
	ctx := context.Background()
	if _, err := s.AskForPerson(ctx, account, c.TenantID, c.ID, ""); !errors.Is(err, agents.ErrInboxEmpty) {
		t.Fatalf("asked an empty inbox: %v", err)
	}
	if _, err := s.AskForPerson(ctx, account, tenant, c.ID, ""); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Fatalf("another customer asked: %v", err)
	}
	if _, err := s.JoinConversation(ctx, other, c.ID, ada); !errors.Is(err, agents.ErrConversationNotFound) {
		t.Fatalf("another seller joined: %v", err)
	}
	setPerson(t, s, false)
	if _, err := s.JoinConversation(ctx, account, c.ID, ada); !errors.Is(err, agents.ErrPersonOff) {
		t.Fatalf("joined an agent without it: %v", err)
	}
}

func TestEditKeepsAPersonsWords(t *testing.T) {
	s, pool, c := personChat(t, ada)
	ctx := context.Background()
	edit := func() error {
		_, _, err := s.SendMessage(ctx, account, c.ID, agents.NewMessage{Content: "changed", Replaces: 1, TenantID: c.TenantID}, agents.ConversationPlanLimits(api.PlanPro))
		return err
	}
	endRuns(t, pool)
	if _, err := s.JoinConversation(ctx, account, c.ID, ada); err != nil {
		t.Fatal(err)
	}
	if err := edit(); !errors.Is(err, agents.ErrPersonHasChat) {
		t.Fatalf("edit while a person has the chat: %v", err)
	}
	if _, _, err := reply(s, c, ada, "It ships today."); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReturnToAgent(ctx, account, c.TenantID, c.ID); err != nil {
		t.Fatal(err)
	}
	if err := edit(); !errors.Is(err, agents.ErrMessageNotLast) {
		t.Fatalf("edit of a message a person answered: %v", err)
	}
}

func TestAgentTakesAnUnansweredChatBack(t *testing.T) {
	s, pool, c := personChat(t, ada)
	ctx := context.Background()
	sweep := func(want int) {
		t.Helper()
		if n, err := s.EndOverdueTakeovers(ctx, 10); err != nil || n != want {
			t.Fatalf("sweep ended %d, want %d: %v", n, want, err)
		}
	}
	age := func(column string, by time.Duration) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE agent_chat_takeovers SET `+column+`=`+column+`-make_interval(secs=>$1)`, by.Seconds()); err != nil {
			t.Fatal(err)
		}
	}
	endRuns(t, pool)
	if _, err := s.JoinConversation(ctx, account, c.ID, ada); err != nil {
		t.Fatal(err)
	}
	// Nothing waits for Ada yet, and an answer in time keeps the chat.
	if err := say(s, c, "hello?"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := reply(s, c, ada, "one moment"); err != nil {
		t.Fatal(err)
	}
	age("answer_due_at", api.AgentTakeoverIdleSec*time.Second)
	sweep(0)
	if err := say(s, c, "still waiting"); err != nil {
		t.Fatal(err)
	}
	sweep(0)
	age("answer_due_at", api.AgentTakeoverIdleSec*time.Second)
	sweep(1)
	got, err := s.Conversation(ctx, account, c.ID)
	if err != nil || got.Person.EndedBy != "timeout" || got.Queued != 0 {
		t.Fatalf("after the wait = %+v, queued %d, %v", got.Person, got.Queued, err)
	}
	if _, _, err := reply(s, c, ada, "sorry"); !errors.Is(err, agents.ErrPersonNotJoined) {
		t.Fatalf("answered a chat the agent took back: %v", err)
	}
	if _, err := s.AskForPerson(ctx, account, c.TenantID, c.ID, ""); err != nil {
		t.Fatal(err)
	}
	age("asked_at", api.AgentTakeoverWaitSec*time.Second)
	sweep(1)
}

func TestChatNotices(t *testing.T) {
	s, pool, c := personChat(t, ada)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO app_webhooks (id, account_id, scope, enabled, event_filter) VALUES (gen_random_uuid(), $1, 'account', true, ARRAY[$2])`,
		account, api.AgentChatPersonRequestedWebhookEvent); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AskForPerson(ctx, account, c.TenantID, c.ID, "late order"); err != nil {
		t.Fatal(err)
	}
	claim := func() []agents.ChatNotice {
		t.Helper()
		out, err := s.ClaimChatNotices(ctx, 10)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := claim()
	if len(got) != 1 || !got[0].Email || got[0].Reason != "late order" || !got[0].Visitor || got[0].ConversationID != c.ID {
		t.Fatalf("notices = %+v", got)
	}
	if again := claim(); len(again) != 0 {
		t.Fatalf("claimed again at once: %+v", again)
	}
	// A retry sends the email again and not the event.
	if _, err := pool.Exec(ctx, `UPDATE agent_chat_takeovers SET notice_due_at=now()`); err != nil {
		t.Fatal(err)
	}
	if again := claim(); len(again) != 1 || again[0].Attempts != 2 {
		t.Fatalf("retry = %+v", again)
	}
	if n := rowCount(t, pool, `SELECT count(*) FROM app_webhook_deliveries WHERE event=$1`, api.AgentChatPersonRequestedWebhookEvent); n != 1 {
		t.Fatalf("%d events, want 1", n)
	}
	chats, err := s.InboxChats(ctx, account, true, 10)
	if err != nil || len(chats) != 1 || chats[0].State != agents.TakeoverWaiting || chats[0].Reason != "late order" {
		t.Fatalf("inbox = %+v, %v", chats, err)
	}
	if theirs, err := s.InboxChats(ctx, other, false, 10); err != nil || len(theirs) != 0 {
		t.Fatalf("another seller's inbox = %+v, %v", theirs, err)
	}
}

func TestInboxSessionsEndWithTheirPerson(t *testing.T) {
	s, _, _ := personChat(t, ada, bob)
	ctx := context.Background()
	if err := s.CreateInboxLink(ctx, account, "eve@seller.example", "l0", time.Hour); !errors.Is(err, agents.ErrInboxSession) {
		t.Fatalf("a link for a stranger: %v", err)
	}
	if err := s.CreateInboxLink(ctx, account, ada.Email, "l1", time.Hour); err != nil {
		t.Fatal(err)
	}
	got, err := s.OpenInboxLink(ctx, "l1", "browser", time.Hour)
	if err != nil || got.Person.Name != "Ada" || got.AccountID != account {
		t.Fatalf("session = %+v, %v", got, err)
	}
	if _, err := s.OpenInboxLink(ctx, "l1", "second", time.Hour); !errors.Is(err, agents.ErrInboxSession) {
		t.Fatalf("a link opened twice: %v", err)
	}
	if _, err := s.PutInboxPeople(ctx, account, []agents.InboxPerson{bob}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InboxSession(ctx, "browser"); !errors.Is(err, agents.ErrInboxSession) {
		t.Fatalf("a removed person's browser: %v", err)
	}
}
