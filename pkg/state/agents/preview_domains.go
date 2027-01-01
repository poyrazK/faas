package agents

// Customers' own domains for sandbox previews (ADR-20261225220552). apid is
// the only writer; gatewayd-internal reads the verified ones with a session's
// route. edgednsd writes their certificates (pkg/edgecert).

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var (
	// ErrPreviewDomainExists: the account already has the domain.
	ErrPreviewDomainExists = errors.New("agents: sandbox preview domain already exists")
	// ErrPreviewDomainHeld: another account holds the domain verified.
	ErrPreviewDomainHeld = errors.New("agents: sandbox preview domain is verified by another account")
)

// PreviewDomain is one registered domain and what is known of its DNS records
// and certificate.
type PreviewDomain struct {
	ID             string
	AccountID      string
	Domain         string
	ChallengeToken string
	VerifiedAt     *time.Time
	// MissingSince is when a verified domain's TXT record was first missed.
	MissingSince *time.Time
	RoutingOK    bool
	DelegationOK bool
	CheckedAt    *time.Time
	CreatedAt    time.Time
	// CertError is why the last order failed, "" after a success.
	CertError         string
	CertNotAfter      *time.Time
	CertNextAttemptAt *time.Time
}

// CertLive reports whether the domain has a certificate valid at now.
func (d PreviewDomain) CertLive(now time.Time) bool {
	return d.CertNotAfter != nil && now.Before(*d.CertNotAfter)
}

// Serves reports whether previews answer on the domain at now.
func (d PreviewDomain) Serves(now time.Time) bool { return d.VerifiedAt != nil && d.CertLive(now) }

// PreviewDomainCheck is what one look at a domain's records found.
// TXTUnknown: the resolver failed on the TXT record, so nothing is known of
// who owns the domain.
type PreviewDomainCheck struct{ TXT, TXTUnknown, Routing, Delegation bool }

// CreatePreviewDomain registers a domain within the plan's max, unverified.
func (s *Store) CreatePreviewDomain(ctx context.Context, accountID, domain, token string, max int) (PreviewDomain, error) {
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.CountSandboxPreviewDomains(ctx, tx, accountID)
		if err != nil {
			return fmt.Errorf("count sandbox preview domains: %w", err)
		}
		if int(n) >= max {
			return &LimitError{Limit: "SandboxPreviewDomainsMax", Max: max, Observed: int(n)}
		}
		err = s.q.InsertSandboxPreviewDomain(ctx, tx, sqlc.InsertSandboxPreviewDomainParams{AccountID: accountID, Domain: domain, ChallengeToken: token})
		if isUniqueViolation(err) {
			return ErrPreviewDomainExists
		}
		if err != nil {
			return fmt.Errorf("create sandbox preview domain: %w", err)
		}
		return nil
	})
	if err != nil {
		return PreviewDomain{}, err
	}
	return s.PreviewDomain(ctx, accountID, domain)
}

// PreviewDomains lists an account's preview domains by name.
func (s *Store) PreviewDomains(ctx context.Context, accountID string) ([]PreviewDomain, error) {
	return s.previewDomains(ctx, accountID, "")
}

// PreviewDomain reads one of an account's preview domains.
func (s *Store) PreviewDomain(ctx context.Context, accountID, domain string) (PreviewDomain, error) {
	if domain == "" {
		return PreviewDomain{}, ErrNotFound
	}
	list, err := s.previewDomains(ctx, accountID, domain)
	if err != nil {
		return PreviewDomain{}, err
	}
	if len(list) == 0 {
		return PreviewDomain{}, ErrNotFound
	}
	return list[0], nil
}

func (s *Store) previewDomains(ctx context.Context, accountID, domain string) ([]PreviewDomain, error) {
	rows, err := s.q.ListSandboxPreviewDomains(ctx, s.pool, sqlc.ListSandboxPreviewDomainsParams{AccountID: accountID, Domain: domain})
	if err != nil {
		return nil, fmt.Errorf("list sandbox preview domains: %w", err)
	}
	out := make([]PreviewDomain, 0, len(rows))
	for _, r := range rows {
		out = append(out, PreviewDomain{ID: r.ID, AccountID: r.AccountID, Domain: r.Domain, ChallengeToken: r.ChallengeToken,
			VerifiedAt: optTime(r.VerifiedAt), MissingSince: optTime(r.MissingSince), RoutingOK: r.RoutingOk, DelegationOK: r.DelegationOk,
			CheckedAt: optTime(r.CheckedAt), CreatedAt: r.CreatedAt.Time.UTC(), CertError: r.CertError,
			CertNotAfter: optTime(r.CertNotAfter), CertNextAttemptAt: optTime(r.CertNextAttemptAt)})
	}
	return out, nil
}

// PreviewDomainsDue lists up to max domains whose records are due a check:
// verified ones every verifiedEvery, unfinished ones every pendingEvery until
// they are pendingFor old. Only their identity and token are filled.
func (s *Store) PreviewDomainsDue(ctx context.Context, now time.Time, verifiedEvery, pendingEvery, pendingFor time.Duration, max int) ([]PreviewDomain, error) {
	at := func(d time.Duration) pgtype.Timestamptz { return pgtype.Timestamptz{Time: now.Add(-d), Valid: true} }
	rows, err := s.q.ListSandboxPreviewDomainsDue(ctx, s.pool, sqlc.ListSandboxPreviewDomainsDueParams{VerifiedBefore: at(verifiedEvery),
		CreatedAfter: at(pendingFor), PendingBefore: at(pendingEvery), Max: int32(max)})
	if err != nil {
		return nil, fmt.Errorf("list sandbox preview domains due: %w", err)
	}
	out := make([]PreviewDomain, 0, len(rows))
	for _, r := range rows {
		out = append(out, PreviewDomain{ID: r.ID, AccountID: r.AccountID, Domain: r.Domain, ChallengeToken: r.ChallengeToken})
	}
	return out, nil
}

// RecordPreviewDomainCheck stores what a check found. A right TXT record
// verifies the domain, or is ErrPreviewDomainHeld while another account holds
// it. A verified domain whose record has been missing since before
// lapseBefore loses its verification.
func (s *Store) RecordPreviewDomainCheck(ctx context.Context, id string, c PreviewDomainCheck, lapseBefore time.Time) error {
	err := s.recordPreviewDomainCheck(ctx, id, c, lapseBefore)
	if errors.Is(err, ErrPreviewDomainHeld) {
		// Still a check: the row keeps its turn and stays unverified.
		c.TXT, c.TXTUnknown = false, true
		if err := s.recordPreviewDomainCheck(ctx, id, c, lapseBefore); err != nil {
			return err
		}
	}
	return err
}

func (s *Store) recordPreviewDomainCheck(ctx context.Context, id string, c PreviewDomainCheck, lapseBefore time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.RecordSandboxPreviewDomainCheck(ctx, tx, sqlc.RecordSandboxPreviewDomainCheckParams{ID: id, TxtOk: c.TXT,
			TxtUnknown: c.TXTUnknown, RoutingOk: c.Routing, DelegationOk: c.Delegation,
			LapseBefore: pgtype.Timestamptz{Time: lapseBefore, Valid: true}})
		if isUniqueViolation(err) {
			return ErrPreviewDomainHeld
		}
		if err != nil {
			return fmt.Errorf("record sandbox preview domain check: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return s.notifyPreviewDomains(ctx, tx, id)
	})
}

// DeletePreviewDomain removes a domain and its certificate. Gateways stop
// serving it within their route cache's lifetime.
func (s *Store) DeletePreviewDomain(ctx context.Context, accountID, domain string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		id, err := s.q.DeleteSandboxPreviewDomain(ctx, tx, sqlc.DeleteSandboxPreviewDomainParams{AccountID: accountID, Domain: domain})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("delete sandbox preview domain: %w", err)
		}
		return s.notifyPreviewDomains(ctx, tx, id)
	})
}

func (s *Store) notifyPreviewDomains(ctx context.Context, tx pgx.Tx, id string) error {
	if err := s.q.NotifySandboxPreviewDomains(ctx, tx, id); err != nil {
		return fmt.Errorf("announce sandbox preview domain: %w", err)
	}
	return nil
}
