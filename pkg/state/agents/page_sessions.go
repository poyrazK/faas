package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// The hosted page a customer sees its agents on (ADR-20261222164500 §9). A
// seller's link becomes one browser's session; only hashes are stored.

// ErrPageSession means the link or session does not exist: it was used,
// ended or expired, or its customer is suspended.
var ErrPageSession = errors.New("agents: the page link or session is not valid")

// PageLink is a link to mint.
type PageLink struct {
	// Secret is what the link carries.
	Secret     string
	SellerName string
	Scopes     []string
	TTL        time.Duration
}

// PageSession is one browser's access to one customer's agents.
type PageSession struct {
	ID, AccountID, TenantID, TenantName, SellerName string
	Scopes                                          []string
	ExpiresAt                                       time.Time
}

func pageSecretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// CreatePageLink stores a link for an active tenant and returns when it
// expires. It also clears links and sessions that already have.
func (s *Store) CreatePageLink(ctx context.Context, accountID, tenantID string, link PageLink) (expiresAt time.Time, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.checkTenant(ctx, tx, accountID, tenantID); err != nil {
			return err
		}
		if err := s.q.DeleteExpiredPageSessions(ctx, tx); err != nil {
			return fmt.Errorf("delete expired page sessions: %w", err)
		}
		at, err := s.q.InsertPageLink(ctx, tx, sqlc.InsertPageLinkParams{AccountID: accountID, TenantID: tenantID, SellerName: link.SellerName,
			Scopes: link.Scopes, LinkSha256: pageSecretHash(link.Secret), TtlSec: int32(link.TTL / time.Second)})
		if err != nil {
			return fmt.Errorf("insert page link: %w", err)
		}
		expiresAt = at.Time
		return nil
	})
	return expiresAt, err
}

// OpenPageLink uses a link up and starts the session it was for.
// An accountID limits it to that account's links.
func (s *Store) OpenPageLink(ctx context.Context, link, session, accountID string, ttl time.Duration) (PageSession, error) {
	row, err := s.q.OpenPageLink(ctx, s.pool, sqlc.OpenPageLinkParams{LinkSha256: pageSecretHash(link), SessionSha256: pageSecretHash(session),
		AccountID: optText(accountID), TtlSec: int32(ttl / time.Second)})
	return pageSession(sqlc.GetPageSessionRow(row), err)
}

// PageSession reads a live session.
func (s *Store) PageSession(ctx context.Context, session string) (PageSession, error) {
	return pageSession(s.q.GetPageSession(ctx, s.pool, pageSecretHash(session)))
}

func pageSession(row sqlc.GetPageSessionRow, err error) (PageSession, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return PageSession{}, ErrPageSession
	}
	if err != nil {
		return PageSession{}, fmt.Errorf("read page session: %w", err)
	}
	return PageSession{ID: row.ID, AccountID: row.AccountID, TenantID: row.TenantID, TenantName: row.TenantName, SellerName: row.SellerName,
		Scopes: row.Scopes, ExpiresAt: row.ExpiresAt.Time}, nil
}

// EndPageSession signs one browser out.
func (s *Store) EndPageSession(ctx context.Context, session string) error {
	if err := s.q.DeletePageSession(ctx, s.pool, pageSecretHash(session)); err != nil {
		return fmt.Errorf("end page session: %w", err)
	}
	return nil
}

// EndTenantPageSessions ends every link and session of one customer.
func (s *Store) EndTenantPageSessions(ctx context.Context, accountID, tenantID string) (int64, error) {
	n, err := s.q.DeleteTenantPageSessions(ctx, s.pool, sqlc.DeleteTenantPageSessionsParams{AccountID: accountID, TenantID: tenantID})
	if err != nil {
		return 0, fmt.Errorf("end the tenant's page sessions: %w", err)
	}
	return n, nil
}
