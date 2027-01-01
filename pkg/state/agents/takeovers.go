package agents

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// A person of the seller's takes over a customer's chat (ADR-20270101104445).
// While one has it no message starts a run: what the customer writes is stored
// with the reason errorToPerson, which everything that queues, starts, counts
// or charges a message already passes over.

var (
	// ErrPersonOff means no person can take over the conversation: its agent
	// is not offered with that, or it is not a customer's.
	ErrPersonOff = errors.New("agents: no person takes over this conversation")
	// ErrInboxEmpty means the seller named nobody to answer.
	ErrInboxEmpty = errors.New("agents: the seller's inbox has no people")
	// ErrPersonNotJoined means the sender does not have the chat.
	ErrPersonNotJoined = errors.New("agents: this person does not have the conversation")
	// ErrPersonHasChat means a message cannot replace another while a person
	// has the chat.
	ErrPersonHasChat = errors.New("agents: a person has the conversation")
	// ErrInboxSession means the link or session of the inbox does not exist.
	ErrInboxSession = errors.New("agents: the inbox link or session is not valid")
)

// PersonJoinedError means somebody else has the chat already.
type PersonJoinedError struct{ Name string }

func (e *PersonJoinedError) Error() string {
	return fmt.Sprintf("agents: %s has the conversation already", e.Name)
}

// RolePerson is the role of what a person of the seller's wrote.
const RolePerson = "person"

const (
	errorToPerson = "to_person"

	TakeoverWaiting = "waiting"
	TakeoverJoined  = "joined"
	TakeoverEnded   = "ended"

	AskedByCustomer = "customer"
	AskedByAgent    = "agent"
	AskedBySeller   = "seller"

	endedByPerson   = "person"
	endedByCustomer = "customer"
)

// Takeover is a conversation's newest takeover; its State is empty when there
// was none.
type Takeover struct {
	State, AskedBy string
	// Name and Email are of the person who joined. Email is empty when the
	// seller's own account did.
	Name, Email string
	EndedBy     string // person, customer or timeout
	AskedAt     time.Time
}

// InboxPerson answers a seller's customers.
type InboxPerson struct {
	Email, Name string
	CreatedAt   time.Time
}

// AskForPerson asks the seller's inbox to take over the tenant's conversation.
// It changes nothing while one was asked for already or has it.
func (s *Store) AskForPerson(ctx context.Context, accountID, tenantID, id, reason string) (Conversation, error) {
	return s.changeTakeover(ctx, accountID, id, func(tx pgx.Tx, c Conversation) error {
		if !c.CustomerStarted || c.TenantID != tenantID {
			return ErrConversationNotFound
		}
		if !c.PersonOn {
			return ErrPersonOff
		}
		if !c.InboxStaffed {
			return ErrInboxEmpty
		}
		if err := s.q.AskForPerson(ctx, tx, sqlc.AskForPersonParams{AccountID: accountID, ConversationID: c.ID, AskedBy: AskedByCustomer, Reason: reason}); err != nil {
			return fmt.Errorf("ask for a person: %w", err)
		}
		return nil
	})
}

// JoinConversation gives a customer's conversation to a person. A turn that
// runs ends as usual; the messages waiting for one go to the person.
func (s *Store) JoinConversation(ctx context.Context, accountID, id string, p InboxPerson) (Conversation, error) {
	return s.changeTakeover(ctx, accountID, id, func(tx pgx.Tx, c Conversation) error {
		if !c.PersonOn {
			return ErrPersonOff
		}
		open, err := s.openTakeover(ctx, tx, c.ID)
		if err != nil {
			return err
		}
		if open.State == TakeoverJoined {
			if open.JoinedEmail == p.Email {
				return nil
			}
			return &PersonJoinedError{Name: open.JoinedName}
		}
		if err := s.q.JoinChatTakeover(ctx, tx, sqlc.JoinChatTakeoverParams{AccountID: accountID, ConversationID: c.ID, JoinedName: p.Name, JoinedEmail: p.Email}); err != nil {
			return fmt.Errorf("join the conversation: %w", err)
		}
		waiting, err := s.q.FailWaitingAgentConversationMessages(ctx, tx, sqlc.FailWaitingAgentConversationMessagesParams{ErrorCode: errorToPerson, ConversationID: c.ID})
		if err != nil {
			return fmt.Errorf("give waiting messages to the person: %w", err)
		}
		if len(waiting) > 0 {
			if _, err := s.waitForPerson(ctx, tx, c.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// LeaveConversation gives a conversation back to its agent. email names the
// person who has it; empty is the seller's own account, which may end anyone's.
func (s *Store) LeaveConversation(ctx context.Context, accountID, id, email string) (Conversation, error) {
	return s.changeTakeover(ctx, accountID, id, func(tx pgx.Tx, c Conversation) error {
		open, err := s.openTakeover(ctx, tx, c.ID)
		if err != nil {
			return err
		}
		if open.State == "" || open.State == TakeoverJoined && email != "" && open.JoinedEmail != email {
			return ErrPersonNotJoined
		}
		return s.endTakeover(ctx, tx, c.ID, endedByPerson)
	})
}

// ReturnToAgent is the customer's own way back. Without a takeover it changes
// nothing.
func (s *Store) ReturnToAgent(ctx context.Context, accountID, tenantID, id string) (Conversation, error) {
	return s.changeTakeover(ctx, accountID, id, func(tx pgx.Tx, c Conversation) error {
		if !c.CustomerStarted || c.TenantID != tenantID {
			return ErrConversationNotFound
		}
		return s.endTakeover(ctx, tx, c.ID, endedByCustomer)
	})
}

// PersonMessage is what the person who has a conversation writes.
type PersonMessage struct {
	Email, Content, DedupeKey string
}

// AnswerConversation adds the message of the person who has the conversation.
// first is true for the first one of a takeover.
func (s *Store) AnswerConversation(ctx context.Context, accountID, id string, m PersonMessage) (msg Message, first bool, err error) {
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		c, err := s.conversation(ctx, tx, accountID, id)
		if err != nil {
			return err
		}
		if m.DedupeKey != "" {
			seq, err := s.q.FindDedupedAgentConversationMessage(ctx, tx, sqlc.FindDedupedAgentConversationMessageParams{ConversationID: c.ID, DedupeKey: m.DedupeKey})
			if err == nil {
				msg, err = s.message(ctx, tx, c.ID, seq)
				return err
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("find deduped message: %w", err)
			}
		}
		open, err := s.openTakeover(ctx, tx, c.ID)
		if err != nil {
			return err
		}
		if open.State != TakeoverJoined || open.JoinedEmail != m.Email {
			return ErrPersonNotJoined
		}
		if !c.roomFor(1) {
			return ErrConversationFull
		}
		answered, err := s.q.AnswerAsPerson(ctx, tx, c.ID)
		if err != nil {
			return fmt.Errorf("answer the customer: %w", err)
		}
		first = answered.First
		seq, err := s.nextSeq(ctx, tx, accountID, c)
		if err != nil {
			return err
		}
		if err := s.q.InsertPersonMessage(ctx, tx, sqlc.InsertPersonMessageParams{ConversationID: c.ID, Seq: seq, Content: m.Content, Author: open.JoinedName,
			DedupeKey: optText(m.DedupeKey)}); err != nil {
			return fmt.Errorf("insert the person's message: %w", err)
		}
		if err := s.q.NotifyAgentConversationChanged(ctx, tx, c.ID); err != nil {
			return fmt.Errorf("announce the person's message: %w", err)
		}
		msg, err = s.message(ctx, tx, c.ID, seq)
		return err
	})
	if err != nil {
		return Message{}, false, err
	}
	return msg, first, nil
}

// sendToPerson stores a customer's message for the person who has the
// conversation. ok is false when nobody has it any more.
func (s *Store) sendToPerson(ctx context.Context, tx pgx.Tx, accountID string, c Conversation, m NewMessage) (seq int64, ok bool, err error) {
	if c.Person.State != TakeoverJoined {
		return 0, false, nil
	}
	if waits, err := s.waitForPerson(ctx, tx, c.ID); err != nil || !waits {
		return 0, false, err
	}
	if m.Replaces != 0 {
		return 0, false, ErrPersonHasChat
	}
	if !c.roomFor(1) {
		return 0, false, ErrConversationFull
	}
	if seq, err = s.nextSeq(ctx, tx, accountID, c); err != nil {
		return 0, false, err
	}
	if err := s.q.InsertAgentConversationMessage(ctx, tx, sqlc.InsertAgentConversationMessageParams{ConversationID: c.ID, Seq: seq, Content: m.Content,
		DedupeKey: optText(m.DedupeKey), Untrusted: true}); err != nil {
		return 0, false, fmt.Errorf("insert message: %w", err)
	}
	if err := s.q.SendConversationMessageToPerson(ctx, tx, sqlc.SendConversationMessageToPersonParams{ConversationID: c.ID, Seq: seq}); err != nil {
		return 0, false, fmt.Errorf("give the message to the person: %w", err)
	}
	if err := s.q.NotifyAgentConversationChanged(ctx, tx, c.ID); err != nil {
		return 0, false, fmt.Errorf("announce message: %w", err)
	}
	return seq, true, nil
}

// waitForPerson reports false when nobody has the conversation. It holds the
// takeover's row, so the sweep cannot end it before the caller commits.
func (s *Store) waitForPerson(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	n, err := s.q.WaitForPerson(ctx, tx, sqlc.WaitForPersonParams{ConversationID: id, IdleSeconds: api.AgentTakeoverIdleSec})
	if err != nil {
		return false, fmt.Errorf("wait for the person: %w", err)
	}
	return n > 0, nil
}

// nextSeq numbers a message no agent answers, and keeps the conversation and
// its files as long as any other message does.
func (s *Store) nextSeq(ctx context.Context, tx pgx.Tx, accountID string, c Conversation) (int64, error) {
	days := int32(api.AgentConversationRetentionDays)
	v, err := s.visitors(ctx, tx, accountID, c.TenantID)
	if err != nil {
		return 0, err
	}
	if v != nil {
		days = api.AgentVisitorConversationRetentionDays
	}
	if err := s.q.ExtendConversationWorkspaces(ctx, tx, sqlc.ExtendConversationWorkspacesParams{ConversationID: c.ID, RetentionDays: days}); err != nil {
		return 0, fmt.Errorf("extend conversation workspaces: %w", err)
	}
	seq, err := s.q.TakeAgentConversationSeq(ctx, tx, sqlc.TakeAgentConversationSeqParams{ConversationID: c.ID, RetentionDays: days})
	if err != nil {
		return 0, fmt.Errorf("number message: %w", err)
	}
	return seq, nil
}

// roomFor reports whether n more messages fit, beside the replies to come.
func (c Conversation) roomFor(n int) bool {
	pending := c.Queued
	if c.RunID != "" {
		pending++
	}
	return c.Messages+pending+n <= api.AgentConversationMessagesMax
}

func (s *Store) openTakeover(ctx context.Context, tx pgx.Tx, id string) (sqlc.GetOpenChatTakeoverRow, error) {
	row, err := s.q.GetOpenChatTakeover(ctx, tx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return row, fmt.Errorf("read the takeover: %w", err)
	}
	return row, nil
}

func (s *Store) endTakeover(ctx context.Context, tx pgx.Tx, id, by string) error {
	if _, err := s.q.EndChatTakeover(ctx, tx, sqlc.EndChatTakeoverParams{ConversationID: id, EndedBy: by}); err != nil {
		return fmt.Errorf("end the takeover: %w", err)
	}
	return nil
}

func (s *Store) changeTakeover(ctx context.Context, accountID, id string, change func(pgx.Tx, Conversation) error) (out Conversation, err error) {
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		c, err := s.conversation(ctx, tx, accountID, id)
		if err != nil {
			return err
		}
		if err := change(tx, c); err != nil {
			return err
		}
		if err := s.q.NotifyAgentConversationChanged(ctx, tx, c.ID); err != nil {
			return fmt.Errorf("announce the takeover: %w", err)
		}
		out, err = s.conversation(ctx, tx, accountID, id)
		return err
	})
	return out, err
}

// EndOverdueTakeovers gives back to their agents the chats nobody came to, or
// whose person left the customer waiting.
func (s *Store) EndOverdueTakeovers(ctx context.Context, limit int) (int, error) {
	var ended []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		if ended, err = s.q.EndOverdueChatTakeovers(ctx, tx, sqlc.EndOverdueChatTakeoversParams{WaitSeconds: api.AgentTakeoverWaitSec, MaxRows: int32(limit)}); err != nil {
			return fmt.Errorf("end overdue takeovers: %w", err)
		}
		for _, id := range ended {
			if err := s.q.NotifyAgentConversationChanged(ctx, tx, id); err != nil {
				return fmt.Errorf("announce an ended takeover: %w", err)
			}
		}
		if err := s.q.DeleteExpiredInboxSessions(ctx, tx); err != nil {
			return fmt.Errorf("delete expired inbox sessions: %w", err)
		}
		return nil
	})
	return len(ended), err
}

// ChatNotice is a takeover to tell the seller of.
type ChatNotice struct {
	ID, AccountID, ConversationID, State, AskedBy, Reason string
	AgentName, Title, TenantID, TenantName                string
	Visitor                                               bool
	AskedAt                                               time.Time
	Attempts                                              int
	// Email is false when the chat needs none: somebody joined, it was
	// deleted, or the day's are used.
	Email bool
}

// ClaimChatNotices takes up to limit takeovers to tell sellers of, and queues
// the account event of each once. One not settled comes back later.
func (s *Store) ClaimChatNotices(ctx context.Context, limit int) ([]ChatNotice, error) {
	var out []ChatNotice
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := s.q.ClaimChatNotices(ctx, tx, int32(limit))
		if err != nil {
			return fmt.Errorf("claim chat notices: %w", err)
		}
		for _, r := range rows {
			n := ChatNotice{ID: r.ID, AccountID: r.AccountID, ConversationID: r.ConversationID, State: r.State, AskedBy: r.AskedBy, Reason: r.Reason,
				AgentName: r.AgentName, Title: r.Title, TenantID: r.TenantID, TenantName: r.TenantName, Visitor: r.Visitor, AskedAt: r.AskedAt.Time, Attempts: int(r.NoticeAttempts),
				Email: r.State == TakeoverWaiting && !r.Deleted && r.ToldToday < api.AgentInboxNoticesPerDay}
			if n.Attempts == 1 && !r.Deleted {
				if err := s.tellSeller(ctx, tx, n.AccountID, api.AgentChatPersonRequestedWebhookEvent, api.AgentChatPersonRequestedPayload{ConversationID: n.ConversationID,
					Agent: n.AgentName, Tenant: n.TenantID, Visitor: n.Visitor, AskedBy: n.AskedBy, AskedAt: n.AskedAt}); err != nil {
					return err
				}
			}
			out = append(out, n)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SettleChatNotice ends the emails about a takeover.
func (s *Store) SettleChatNotice(ctx context.Context, id string) error {
	if err := s.q.SettleChatNotice(ctx, s.pool, id); err != nil {
		return fmt.Errorf("settle chat notice: %w", err)
	}
	return nil
}

// InboxChat is a customer's conversation in the seller's inbox.
type InboxChat struct {
	ID, AgentName, Title, TenantID, TenantName string
	Visitor                                    bool
	CreatedAt, LastMessageAt                   time.Time
	State, AskedBy, Reason, Name, Email        string
	AskedAt, AnswerDueAt                       time.Time
}

// InboxChats lists the chats a person can take over, those that wait first.
// openOnly leaves out the ones nobody asked about.
func (s *Store) InboxChats(ctx context.Context, accountID string, openOnly bool, limit int) ([]InboxChat, error) {
	rows, err := s.q.ListInboxChats(ctx, s.pool, sqlc.ListInboxChatsParams{AccountID: accountID, OpenOnly: openOnly, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list inbox chats: %w", err)
	}
	out := make([]InboxChat, 0, len(rows))
	for _, r := range rows {
		out = append(out, InboxChat{ID: r.ID, AgentName: r.AgentName, Title: r.Title, TenantID: r.TenantID, TenantName: r.TenantName, Visitor: r.Visitor,
			CreatedAt: r.CreatedAt.Time, LastMessageAt: r.LastMessageAt.Time, State: r.State, AskedBy: r.AskedBy, Reason: r.Reason, Name: r.JoinedName, Email: r.JoinedEmail,
			AskedAt: r.AskedAt.Time, AnswerDueAt: r.AnswerDueAt.Time})
	}
	return out, nil
}

// InboxPeople lists who answers for the seller.
func (s *Store) InboxPeople(ctx context.Context, accountID string) ([]InboxPerson, error) {
	rows, err := s.q.ListInboxPeople(ctx, s.pool, accountID)
	if err != nil {
		return nil, fmt.Errorf("list inbox people: %w", err)
	}
	out := make([]InboxPerson, 0, len(rows))
	for _, r := range rows {
		out = append(out, InboxPerson{Email: r.Email, Name: r.Name, CreatedAt: r.CreatedAt.Time})
	}
	return out, nil
}

// PutInboxPeople replaces them. The links and browsers of whoever is left out
// end.
func (s *Store) PutInboxPeople(ctx context.Context, accountID string, people []InboxPerson) ([]InboxPerson, error) {
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		emails := make([]string, 0, len(people))
		for _, p := range people {
			emails = append(emails, p.Email)
		}
		if err := s.q.RemoveOtherInboxPeople(ctx, tx, sqlc.RemoveOtherInboxPeopleParams{AccountID: accountID, Emails: emails}); err != nil {
			return fmt.Errorf("remove inbox people: %w", err)
		}
		for _, p := range people {
			if err := s.q.PutInboxPerson(ctx, tx, sqlc.PutInboxPersonParams{AccountID: accountID, Email: p.Email, Name: p.Name}); err != nil {
				return fmt.Errorf("save inbox person: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.InboxPeople(ctx, accountID)
}

// InboxSession is one person's browser.
type InboxSession struct {
	ID, AccountID string
	Person        InboxPerson
	ExpiresAt     time.Time
}

// InboxesOfEmail lists the accounts a person answers for.
func (s *Store) InboxesOfEmail(ctx context.Context, email string) ([]string, error) {
	rows, err := s.q.ListInboxesOfEmail(ctx, s.pool, sqlc.ListInboxesOfEmailParams{Email: strings.ToLower(email), MaxRows: api.AgentInboxesPerEmailMax})
	if err != nil {
		return nil, fmt.Errorf("list the person's inboxes: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.AccountID)
	}
	return out, nil
}

// CreateInboxLink stores a link for a person; ErrInboxSession when the seller
// no longer lists them.
func (s *Store) CreateInboxLink(ctx context.Context, accountID, email, secret string, ttl time.Duration) error {
	n, err := s.q.InsertInboxLink(ctx, s.pool, sqlc.InsertInboxLinkParams{AccountID: accountID, Email: email, LinkSha256: pageSecretHash(secret), TtlSec: int32(ttl / time.Second)})
	if err != nil {
		return fmt.Errorf("insert inbox link: %w", err)
	}
	if n == 0 {
		return ErrInboxSession
	}
	return nil
}

// OpenInboxLink uses a link up and starts its person's session.
func (s *Store) OpenInboxLink(ctx context.Context, link, session string, ttl time.Duration) (InboxSession, error) {
	n, err := s.q.OpenInboxLink(ctx, s.pool, sqlc.OpenInboxLinkParams{LinkSha256: pageSecretHash(link), SessionSha256: pageSecretHash(session), TtlSec: int32(ttl / time.Second)})
	if err != nil {
		return InboxSession{}, fmt.Errorf("open inbox link: %w", err)
	}
	if n == 0 {
		return InboxSession{}, ErrInboxSession
	}
	return s.InboxSession(ctx, session)
}

// InboxSession reads a live session.
func (s *Store) InboxSession(ctx context.Context, session string) (InboxSession, error) {
	row, err := s.q.GetInboxSession(ctx, s.pool, pageSecretHash(session))
	if errors.Is(err, pgx.ErrNoRows) {
		return InboxSession{}, ErrInboxSession
	}
	if err != nil {
		return InboxSession{}, fmt.Errorf("read inbox session: %w", err)
	}
	return InboxSession{ID: row.ID, AccountID: row.AccountID, Person: InboxPerson{Email: row.Email, Name: row.Name}, ExpiresAt: row.ExpiresAt.Time}, nil
}

// EndInboxSession signs one browser out.
func (s *Store) EndInboxSession(ctx context.Context, session string) error {
	if err := s.q.DeleteInboxSession(ctx, s.pool, pageSecretHash(session)); err != nil {
		return fmt.Errorf("end inbox session: %w", err)
	}
	return nil
}
