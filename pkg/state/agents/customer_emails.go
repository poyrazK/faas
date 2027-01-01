package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Where a customer hears that its runs finished (ADR-20261222164500
// amendment 8): one address, which gets only a confirmation until its owner
// confirms it, and a way to stop in every email.

// Which of its own runs a customer hears about.
const (
	EmailRunsScheduled = "scheduled"
	EmailRunsAll       = "all"
)

// CustomerLimitEmailConfirmations is the limit on confirmations per UTC day.
const CustomerLimitEmailConfirmations = "agent_email_confirmations_per_day"

var (
	// ErrEmailNotFound means the tenant set no address.
	ErrEmailNotFound = errors.New("agents: the tenant has no email address")
	// ErrEmailLink means a confirmation was used, replaced or expired.
	ErrEmailLink = errors.New("agents: the confirmation is not valid")
)

// CustomerEmail is a tenant's address.
type CustomerEmail struct {
	Email, Runs string
	Confirmed   bool
	// StopToken ends the emails without a session. It opens nothing else.
	StopToken string
}

// NewCustomerEmail is an address to set.
type NewCustomerEmail struct {
	Email, Runs string
	// ConfirmSecret is what the confirmation carries; only its hash is kept.
	ConfirmSecret, StopToken string
	ConfirmTTL               time.Duration
	// Confirmations the tenant and the account may send per UTC day.
	TenantPerDay, AccountPerDay int
}

// CustomerEmail reads the tenant's address.
func (s *Store) CustomerEmail(ctx context.Context, accountID, tenantID string) (CustomerEmail, error) {
	row, err := s.q.GetCustomerEmail(ctx, s.pool, sqlc.GetCustomerEmailParams{AccountID: accountID, TenantID: tenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerEmail{}, ErrEmailNotFound
	}
	if err != nil {
		return CustomerEmail{}, fmt.Errorf("read the tenant's email: %w", err)
	}
	return CustomerEmail{Email: row.Email, Runs: row.Runs, Confirmed: row.Confirmed, StopToken: row.StopToken}, nil
}

// PutCustomerEmail sets the tenant's address and reports whether it must be
// confirmed. An address already confirmed only changes what it hears about.
func (s *Store) PutCustomerEmail(ctx context.Context, accountID, tenantID string, in NewCustomerEmail) (confirm bool, err error) {
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		if err := s.checkTenant(ctx, tx, accountID, tenantID); err != nil {
			return err
		}
		n, err := s.q.SetCustomerEmailRuns(ctx, tx, sqlc.SetCustomerEmailRunsParams{AccountID: accountID, TenantID: tenantID, Email: in.Email, Runs: in.Runs})
		if err != nil {
			return fmt.Errorf("save the tenant's email: %w", err)
		}
		if n > 0 {
			return nil
		}
		sent, err := s.q.CustomerEmailConfirmations(ctx, tx, sqlc.CustomerEmailConfirmationsParams{AccountID: accountID, TenantID: tenantID})
		if err != nil {
			return fmt.Errorf("count confirmations: %w", err)
		}
		if int(sent.TenantSent) >= in.TenantPerDay {
			return &CustomerLimitError{Limit: CustomerLimitEmailConfirmations, Max: int64(in.TenantPerDay), Observed: int64(sent.TenantSent) + 1}
		}
		if int(sent.AccountSent) >= in.AccountPerDay {
			return ErrCustomerShareFull
		}
		confirm = true
		if err := s.q.PutCustomerEmail(ctx, tx, sqlc.PutCustomerEmailParams{TenantID: tenantID, AccountID: accountID, Email: in.Email, Runs: in.Runs,
			ConfirmSha256: pageSecretHash(in.ConfirmSecret), StopToken: in.StopToken, TtlSec: int32(in.ConfirmTTL / time.Second)}); err != nil {
			return fmt.Errorf("save the tenant's email: %w", err)
		}
		return nil
	})
	return confirm, err
}

// EmailOwner is whose address a link from an email changed.
type EmailOwner struct{ AccountID, TenantID, Email string }

// ConfirmCustomerEmail uses a confirmation up.
func (s *Store) ConfirmCustomerEmail(ctx context.Context, secret string) (EmailOwner, error) {
	row, err := s.q.ConfirmCustomerEmail(ctx, s.pool, pageSecretHash(secret))
	if errors.Is(err, pgx.ErrNoRows) {
		return EmailOwner{}, ErrEmailLink
	}
	if err != nil {
		return EmailOwner{}, fmt.Errorf("confirm the tenant's email: %w", err)
	}
	return EmailOwner{AccountID: row.AccountID, TenantID: row.TenantID, Email: row.Email}, nil
}

// RemoveCustomerEmail forgets the tenant's address.
func (s *Store) RemoveCustomerEmail(ctx context.Context, accountID, tenantID string) error {
	n, err := s.q.RemoveCustomerEmail(ctx, s.pool, sqlc.RemoveCustomerEmailParams{AccountID: accountID, TenantID: tenantID})
	if err != nil {
		return fmt.Errorf("remove the tenant's email: %w", err)
	}
	if n == 0 {
		return ErrEmailNotFound
	}
	return nil
}

// StopCustomerEmail forgets the address a stop link was sent to. A link that
// was used before is ErrEmailLink.
func (s *Store) StopCustomerEmail(ctx context.Context, token string) (EmailOwner, error) {
	row, err := s.q.StopCustomerEmail(ctx, s.pool, token)
	if errors.Is(err, pgx.ErrNoRows) {
		return EmailOwner{}, ErrEmailLink
	}
	if err != nil {
		return EmailOwner{}, fmt.Errorf("stop the tenant's email: %w", err)
	}
	return EmailOwner{AccountID: row.AccountID, TenantID: row.TenantID}, nil
}

// RunNotice is a finished run whose customer waits for an email.
type RunNotice struct {
	RunID, AccountID, TenantID, Title string
	State, OutcomeCode                string
	FinishedAt                        time.Time
	// Attempts counts this one.
	Attempts     int
	TenantActive bool
}

// ClaimRunNotices takes up to limit finished runs to write about. One that is
// not settled comes back later.
func (s *Store) ClaimRunNotices(ctx context.Context, limit int) ([]RunNotice, error) {
	rows, err := s.q.ClaimRunNotices(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("claim run notices: %w", err)
	}
	out := make([]RunNotice, 0, len(rows))
	for _, r := range rows {
		out = append(out, RunNotice{RunID: r.RunID, AccountID: r.AccountID, TenantID: r.TenantID, Title: r.Title, State: r.State, OutcomeCode: r.OutcomeCode,
			FinishedAt: r.FinishedAt.Time, Attempts: int(r.Attempts), TenantActive: r.TenantActive})
	}
	return out, nil
}

// TakeCustomerEmail counts one email to the tenant today, and reports false
// when it has no confirmed address or had its day's emails.
func (s *Store) TakeCustomerEmail(ctx context.Context, tenantID string, maxPerDay int) (bool, error) {
	n, err := s.q.CountRunNotice(ctx, s.pool, sqlc.CountRunNoticeParams{TenantID: tenantID, MaxPerDay: int32(maxPerDay)})
	if err != nil {
		return false, fmt.Errorf("count the tenant's emails: %w", err)
	}
	return n > 0, nil
}

// SettleRunNotice ends the wait for a run's email.
func (s *Store) SettleRunNotice(ctx context.Context, runID string) error {
	if err := s.q.DeleteRunNotice(ctx, s.pool, runID); err != nil {
		return fmt.Errorf("settle run notice: %w", err)
	}
	return nil
}
