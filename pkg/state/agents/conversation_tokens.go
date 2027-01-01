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

// Browser tokens (ADR-20261224213000 §10): a web page talks in one
// conversation with a short-lived token that its backend asked for.

var (
	// ErrTokenInvalid means no live token of an open conversation matches.
	ErrTokenInvalid = errors.New("agents: conversation token is unknown or expired")
	// ErrTokenSpent means the token sent all the messages it may.
	ErrTokenSpent = errors.New("agents: conversation token has no messages left")
)

// NewConversationToken is a browser token to store.
type NewConversationToken struct {
	Hash     []byte // SHA-256 of the token
	Origins  []string
	Messages int
	TTL      time.Duration
	Files    bool // it may send files and read them
}

// ConversationToken is what a live browser token allows.
type ConversationToken struct {
	ID             string
	AccountID      string
	ConversationID string
	Origins        []string
	MessagesLeft   int
	Files          bool
	ExpiresAt      time.Time
}

// CreateConversationToken stores a token for an open conversation and returns
// when it ends.
func (s *Store) CreateConversationToken(ctx context.Context, accountID, conversationID string, n NewConversationToken) (time.Time, error) {
	var expires time.Time
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		c, err := s.conversation(ctx, tx, accountID, conversationID)
		if err != nil {
			return err
		}
		live, err := s.q.CountAgentConversationTokens(ctx, tx, c.ID)
		if err != nil {
			return fmt.Errorf("count conversation tokens: %w", err)
		}
		if live >= api.AgentConversationTokensMax {
			return &LimitError{Limit: "AgentConversationTokensMax", Max: api.AgentConversationTokensMax, Observed: int(live)}
		}
		at, err := s.q.InsertAgentConversationToken(ctx, tx, sqlc.InsertAgentConversationTokenParams{ConversationID: c.ID, TokenHash: n.Hash,
			AllowedOrigins: n.Origins, MessagesLeft: int32(n.Messages), TtlSeconds: n.TTL.Seconds(), Files: n.Files})
		if err != nil {
			return fmt.Errorf("insert conversation token: %w", err)
		}
		expires = at.Time
		return nil
	})
	return expires, err
}

// ConversationTokenByHash finds a live token of an open conversation.
func (s *Store) ConversationTokenByHash(ctx context.Context, hash []byte) (ConversationToken, error) {
	row, err := s.q.GetAgentConversationToken(ctx, s.pool, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConversationToken{}, ErrTokenInvalid
	}
	if err != nil {
		return ConversationToken{}, fmt.Errorf("read conversation token: %w", err)
	}
	return ConversationToken{ID: row.ID, AccountID: row.AccountID, ConversationID: row.ConversationID, Origins: row.AllowedOrigins,
		MessagesLeft: int(row.MessagesLeft), Files: row.Files, ExpiresAt: row.ExpiresAt.Time}, nil
}

// RevokeConversationTokens ends every token of a conversation.
func (s *Store) RevokeConversationTokens(ctx context.Context, accountID, conversationID string) error {
	c, err := s.conversation(ctx, s.pool, accountID, conversationID)
	if err != nil {
		return err
	}
	if _, err := s.q.RevokeAgentConversationTokens(ctx, s.pool, c.ID); err != nil {
		return fmt.Errorf("revoke conversation tokens: %w", err)
	}
	return nil
}

// useToken counts a message against the token and the conversation's pace.
func (s *Store) useToken(ctx context.Context, tx pgx.Tx, conversationID, tokenID string) error {
	recent, err := s.q.CountRecentAgentConversationMessages(ctx, tx, conversationID)
	if err != nil {
		return fmt.Errorf("count recent messages: %w", err)
	}
	if recent >= api.AgentConversationBrowserPerMinute {
		return &LimitError{Limit: "AgentConversationBrowserPerMinute", Max: api.AgentConversationBrowserPerMinute, Observed: int(recent)}
	}
	n, err := s.q.UseAgentConversationToken(ctx, tx, sqlc.UseAgentConversationTokenParams{TokenID: tokenID, ConversationID: conversationID})
	if err != nil {
		return fmt.Errorf("use conversation token: %w", err)
	}
	if n != 1 {
		return ErrTokenSpent
	}
	return nil
}
