package state

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentSellerPage is how a seller's customers see their agents page
// (ADR-20261222164500 amendment 8).
type AgentSellerPage struct {
	SellerName string
	// HomeURL is where a customer opens the page again.
	HomeURL     string
	AccentColor string
	// Domain is a verified custom domain of one of the account's apps that
	// serves the page instead of the app. DomainLive is false once the
	// account no longer owns it.
	Domain     string
	DomainLive bool
	HasLogo    bool
	UpdatedAt  time.Time
}

// AgentSellerPageStore holds the pages; apid writes them.
type AgentSellerPageStore interface {
	// AgentSellerPage is the zero page when the account set none.
	AgentSellerPage(ctx context.Context, accountID string) (AgentSellerPage, error)
	// PutAgentSellerPage replaces everything but the logo. ErrNotFound: the
	// account has no such verified custom domain.
	PutAgentSellerPage(ctx context.Context, accountID string, page AgentSellerPage) (AgentSellerPage, error)
	// PutAgentSellerPageLogo stores a logo, or removes it when empty.
	PutAgentSellerPageLogo(ctx context.Context, accountID string, logo []byte, contentType string) error
	AgentSellerPageLogo(ctx context.Context, accountID string) (logo []byte, contentType string, err error)
	AgentPageHostReader
}

// AgentPageHostReader names the hosts that serve the agents page.
type AgentPageHostReader interface {
	// AgentPageHosts maps each host to the seller's account. host narrows to
	// one; empty lists all.
	AgentPageHosts(ctx context.Context, host string) (map[string]string, error)
}

var (
	_ AgentSellerPageStore = (*PgStore)(nil)
	_ AgentPageHostReader  = (*EdgeStore)(nil)
)

func (s *PgStore) AgentSellerPage(ctx context.Context, accountID string) (AgentSellerPage, error) {
	row, err := sqlc.New().GetAgentSellerPage(ctx, s.pool, issueUUID(accountID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentSellerPage{}, nil
	}
	if err != nil {
		return AgentSellerPage{}, fmt.Errorf("read the agents page: %w", err)
	}
	return AgentSellerPage{SellerName: row.SellerName, HomeURL: row.HomeUrl, AccentColor: row.AccentColor, Domain: row.Domain,
		DomainLive: row.DomainLive, HasLogo: row.HasLogo, UpdatedAt: row.UpdatedAt.Time.UTC()}, nil
}

func (s *PgStore) PutAgentSellerPage(ctx context.Context, accountID string, page AgentSellerPage) (AgentSellerPage, error) {
	q, account := sqlc.New(), issueUUID(accountID)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		params := sqlc.PutAgentSellerPageParams{AccountID: account, SellerName: page.SellerName, HomeUrl: page.HomeURL, AccentColor: page.AccentColor}
		if page.Domain != "" {
			domain, err := q.AgentPageDomainOwned(ctx, tx, sqlc.AgentPageDomainOwnedParams{Domain: page.Domain, AccountID: account})
			if errors.Is(err, pgx.ErrNoRows) {
				// The page may keep a domain that is no longer verified: it is
				// not served there, and the rest can still change.
				domain, err = keptAgentPageDomain(ctx, q, tx, account, page.Domain)
			}
			if err != nil {
				return mapErr(err)
			}
			if err := q.ReleaseAgentPageDomain(ctx, tx, sqlc.ReleaseAgentPageDomainParams{Domain: domain, AccountID: account}); err != nil {
				return err
			}
			params.Domain = pgtype.Text{String: domain, Valid: true}
		}
		return q.PutAgentSellerPage(ctx, tx, params)
	})
	if err != nil {
		return AgentSellerPage{}, fmt.Errorf("save the agents page: %w", err)
	}
	return s.AgentSellerPage(ctx, accountID)
}

func keptAgentPageDomain(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, account pgtype.UUID, domain string) (string, error) {
	current, err := q.GetAgentSellerPage(ctx, tx, account)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(current.Domain, domain) {
		return "", pgx.ErrNoRows
	}
	return current.Domain, nil
}

func (s *PgStore) PutAgentSellerPageLogo(ctx context.Context, accountID string, logo []byte, contentType string) error {
	params := sqlc.PutAgentSellerPageLogoParams{AccountID: issueUUID(accountID)}
	if len(logo) > 0 {
		params.Logo, params.LogoType = logo, pgtype.Text{String: contentType, Valid: true}
	}
	if err := sqlc.New().PutAgentSellerPageLogo(ctx, s.pool, params); err != nil {
		return fmt.Errorf("save the agents page's logo: %w", err)
	}
	return nil
}

func (s *PgStore) AgentSellerPageLogo(ctx context.Context, accountID string) ([]byte, string, error) {
	row, err := sqlc.New().GetAgentSellerPageLogo(ctx, s.pool, issueUUID(accountID))
	if err != nil {
		return nil, "", mapErr(err)
	}
	return row.Logo, row.LogoType, nil
}

func (s *pgCore) AgentPageHosts(ctx context.Context, host string) (map[string]string, error) {
	rows, err := sqlc.New().ListAgentPageDomains(ctx, s.pool, pgtype.Text{String: host, Valid: host != ""})
	if err != nil {
		return nil, fmt.Errorf("list agents page domains: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		out[row.Domain] = issueID(row.AccountID)
	}
	return out, nil
}
