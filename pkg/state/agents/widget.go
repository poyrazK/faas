package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// The widget that puts a seller's agents on its own sites (ADR-20261231165000).
// Visitors who have not signed in share one tenant; what keeps them apart is
// that each one's session reaches only its own conversation.

var (
	// ErrWidgetNotFound means no seller has a widget of that key, or it is
	// closed.
	ErrWidgetNotFound = errors.New("agents: no such widget")
	// ErrVisitorSignIn means a visitor must sign in to go on: it sent its
	// messages, or the agent does not answer visitors.
	ErrVisitorSignIn = errors.New("agents: the visitor must sign in")
)

// Widget is a seller's agents on its own sites.
type Widget struct {
	AccountID, Key string
	// Sites are the origins that may show it; empty while it is closed.
	Sites []string
	// VisitorMessages is what a visitor may send before it signs in, 0 for
	// nothing, and VisitorMessagesPerDay what all of them may in a UTC day.
	VisitorMessages, VisitorMessagesPerDay int
	// VisitorTenantID is the tenant they share. VisitorsSuspended: the seller
	// suspended it, which stops them.
	VisitorTenantID   string
	VisitorsSuspended bool
	UpdatedAt         time.Time
}

// Widget reads an account's widget.
func (s *Store) Widget(ctx context.Context, accountID string) (Widget, error) {
	return s.widget(ctx, sqlc.GetAgentWidgetParams{AccountID: optText(accountID)})
}

// WidgetByKey reads the widget a site's script tag names.
func (s *Store) WidgetByKey(ctx context.Context, key string) (Widget, error) {
	return s.widget(ctx, sqlc.GetAgentWidgetParams{WidgetKey: optText(key)})
}

func (s *Store) widget(ctx context.Context, by sqlc.GetAgentWidgetParams) (Widget, error) {
	row, err := s.q.GetAgentWidget(ctx, s.pool, by)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && len(row.Sites) == 0 {
		return Widget{}, ErrWidgetNotFound
	}
	if err != nil {
		return Widget{}, fmt.Errorf("read the widget: %w", err)
	}
	return Widget{AccountID: row.AccountID, Key: row.WidgetKey, Sites: row.Sites, VisitorMessages: int(row.VisitorMessages),
		VisitorMessagesPerDay: int(row.VisitorMessagesPerDay), VisitorTenantID: row.VisitorTenantID, VisitorsSuspended: row.VisitorsSuspended, UpdatedAt: row.UpdatedAt.Time}, nil
}

// PutWidget opens the widget or changes it. An account that had one keeps its
// key.
func (s *Store) PutWidget(ctx context.Context, w Widget) (Widget, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if w.VisitorTenantID != "" {
			if err := s.checkTenant(ctx, tx, w.AccountID, w.VisitorTenantID); err != nil && !errors.Is(err, ErrTenantInactive) {
				return err
			}
			if err := s.q.HoldAgentVisitors(ctx, tx, sqlc.HoldAgentVisitorsParams{TenantID: w.VisitorTenantID, AccountID: w.AccountID}); err != nil {
				return fmt.Errorf("hold visitors to free runs: %w", err)
			}
		}
		if err := s.q.PutAgentWidget(ctx, tx, sqlc.PutAgentWidgetParams{AccountID: w.AccountID, WidgetKey: w.Key, Sites: w.Sites,
			VisitorMessages: int32(w.VisitorMessages), VisitorMessagesPerDay: int32(w.VisitorMessagesPerDay), VisitorTenantID: optText(w.VisitorTenantID)}); err != nil {
			return fmt.Errorf("save the widget: %w", err)
		}
		return nil
	})
	if err != nil {
		return Widget{}, err
	}
	return s.Widget(ctx, w.AccountID)
}

// CloseWidget takes the widget off every site. Its sessions end with it.
func (s *Store) CloseWidget(ctx context.Context, accountID string) error {
	if err := s.q.CloseAgentWidget(ctx, s.pool, accountID); err != nil {
		return fmt.Errorf("close the widget: %w", err)
	}
	return nil
}

// VisitorSession is a session to start for somebody who has not signed in.
type VisitorSession struct {
	AccountID, Secret, Site string
	Scopes                  []string
	TTL                     time.Duration
}

// StartVisitorSession starts it; ErrVisitorSignIn while the widget takes no
// messages from visitors.
func (s *Store) StartVisitorSession(ctx context.Context, v VisitorSession) (PageSession, error) {
	if err := s.q.DeleteExpiredPageSessions(ctx, s.pool); err != nil {
		return PageSession{}, fmt.Errorf("delete expired page sessions: %w", err)
	}
	n, err := s.q.InsertVisitorSession(ctx, s.pool, sqlc.InsertVisitorSessionParams{Scopes: v.Scopes, SessionSha256: pageSecretHash(v.Secret),
		Site: v.Site, TtlSec: int32(v.TTL / time.Second), AccountID: v.AccountID})
	if err != nil {
		return PageSession{}, fmt.Errorf("start visitor session: %w", err)
	}
	if n == 0 {
		return PageSession{}, ErrVisitorSignIn
	}
	return s.PageSession(ctx, v.Secret)
}

// visitorLimits is what the visitors of one widget may send.
type visitorLimits struct{ messages, perDay int }

// visitors returns the limits when the tenant is the one visitors share, nil
// for a customer.
func (s *Store) visitors(ctx context.Context, db sqlc.DBTX, accountID, tenantID string) (*visitorLimits, error) {
	row, err := s.q.GetAgentVisitorLimits(ctx, db, sqlc.GetAgentVisitorLimitsParams{AccountID: accountID, TenantID: tenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read visitor limits: %w", err)
	}
	return &visitorLimits{messages: int(row.Messages), perDay: int(row.VisitorMessagesPerDay)}, nil
}

// checkStart lets visitors only talk, and only to an agent that
// remembers nothing: they share a tenant, so they would share its memory.
func (v *visitorLimits) checkStart(a *Admission, version Version) error {
	if v == nil {
		return nil
	}
	if v.messages == 0 || !a.Customer.Chat || version.Memory != nil {
		return ErrVisitorSignIn
	}
	a.Customer.visitor = true
	// The plan's limits on one customer are not for all visitors together.
	a.Limits.CustomerStartsPerDay = v.perDay
	return nil
}

// checkVisitorMessage refuses a message past the ones a visitor has, and
// returns how many days its conversation is kept.
func (s *Store) checkVisitorMessage(ctx context.Context, db sqlc.DBTX, accountID string, c Conversation) (retentionDays int32, err error) {
	if !c.CustomerStarted {
		return api.AgentConversationRetentionDays, nil
	}
	v, err := s.visitors(ctx, db, accountID, c.TenantID)
	if err != nil || v == nil {
		return api.AgentConversationRetentionDays, err
	}
	if c.MessagesSent >= v.messages {
		return 0, ErrVisitorSignIn
	}
	return api.AgentVisitorConversationRetentionDays, nil
}

// giveVisitor makes a new conversation the only one a visitor's session
// reaches.
func (s *Store) giveVisitor(ctx context.Context, tx pgx.Tx, n NewConversation, conversationID string) error {
	if n.Customer == nil || n.Customer.VisitorSession == "" {
		return nil
	}
	given, err := s.q.SetVisitorConversation(ctx, tx, sqlc.SetVisitorConversationParams{ConversationID: conversationID, SessionID: n.Customer.VisitorSession,
		TenantID: n.TenantID})
	if err != nil {
		return fmt.Errorf("give the visitor its conversation: %w", err)
	}
	if given == 0 {
		return ErrPageSession
	}
	return nil
}

// VisitorAgents names the plan's agents that can answer somebody who has not
// signed in: they talk, remember nothing, and need nothing from a customer.
func (s *Store) VisitorAgents(ctx context.Context, accountID, planID string) (names []string, err error) {
	rows, err := s.q.ListVisitorAgents(ctx, s.pool, sqlc.ListVisitorAgentsParams{AccountID: accountID, PlanID: planID})
	if err != nil {
		return nil, fmt.Errorf("list visitor agents: %w", err)
	}
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		for _, row := range rows {
			remembers, err := s.remembers(ctx, tx, accountID, row.AgentName, int(row.AgentVersion))
			if errors.Is(err, ErrNotReleased) || errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if !remembers {
				names = append(names, row.AgentName)
			}
		}
		return nil
	})
	return names, err
}

// remembers says whether a version a run of the agent may get has a memory.
func (s *Store) remembers(ctx context.Context, tx pgx.Tx, accountID, name string, number int) (bool, error) {
	agent, err := s.activeAgent(ctx, tx, accountID, name)
	if err != nil {
		return false, err
	}
	numbers := []int{number}
	if number == 0 {
		if numbers, err = s.runnableVersions(ctx, tx, agent, accountID); err != nil {
			return false, err
		}
	}
	for _, n := range numbers {
		version, err := s.version(ctx, tx, accountID, agent.ID, n)
		if err != nil || version.Memory != nil {
			return true, err
		}
	}
	return false, nil
}
