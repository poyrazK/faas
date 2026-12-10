// adr: 20261205144951
package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// SecretRotationDigestClaimStore records the weekly secret rotation digests
// apid mails directly through the platform mailer (ADR-20261205144951
// amendment 2026-12-10). Claim reports false when this owner, recipient and
// week was already mailed, so a second pass or a second apid never mails it
// twice; Release gives a claim back after its send failed, so the next pass
// retries it.
type SecretRotationDigestClaimStore interface {
	ClaimSecretRotationDigest(ctx context.Context, c SecretRotationDigestClaim) (bool, error)
	ReleaseSecretRotationDigest(ctx context.Context, c SecretRotationDigestClaim) error
}

// SecretRotationDigestClaim names one weekly digest: the account that owns
// the secrets, the account it is mailed to, the Monday 00:00 UTC of its ISO
// week and the time it was claimed.
type SecretRotationDigestClaim struct {
	OwnerAccountID     string
	RecipientAccountID string
	WeekStart          time.Time
	MailedAt           time.Time
}

var (
	_ SecretRotationDigestClaimStore = (*MemStore)(nil)
	_ SecretRotationDigestClaimStore = (*PgStore)(nil)
)

func (c SecretRotationDigestClaim) valid() bool {
	week := c.WeekStart.UTC()
	return c.OwnerAccountID != "" && c.RecipientAccountID != "" && !c.MailedAt.IsZero() &&
		week.Weekday() == time.Monday && week.Equal(week.Truncate(24*time.Hour))
}

func (c SecretRotationDigestClaim) key() string {
	return c.OwnerAccountID + "\x00" + c.RecipientAccountID + "\x00" + c.WeekStart.UTC().Format(time.DateOnly)
}

func (m *MemStore) ClaimSecretRotationDigest(_ context.Context, c SecretRotationDigestClaim) (bool, error) {
	if !c.valid() {
		return false, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secretRotationDigestClaims == nil {
		m.secretRotationDigestClaims = map[string]time.Time{}
	}
	if _, ok := m.secretRotationDigestClaims[c.key()]; ok {
		return false, nil
	}
	m.secretRotationDigestClaims[c.key()] = c.MailedAt.UTC()
	return true, nil
}

func (m *MemStore) ReleaseSecretRotationDigest(_ context.Context, c SecretRotationDigestClaim) error {
	if !c.valid() {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if at, ok := m.secretRotationDigestClaims[c.key()]; ok && at.Equal(c.MailedAt.UTC()) {
		delete(m.secretRotationDigestClaims, c.key())
	}
	return nil
}

func (s *PgStore) ClaimSecretRotationDigest(ctx context.Context, c SecretRotationDigestClaim) (bool, error) {
	params, err := secretRotationDigestClaimParams(c)
	if err != nil {
		return false, err
	}
	n, err := sqlc.New().ClaimSecretRotationDigestNotice(ctx, s.pool, params)
	if err != nil {
		return false, mapErr(err)
	}
	return n == 1, nil
}

func (s *PgStore) ReleaseSecretRotationDigest(ctx context.Context, c SecretRotationDigestClaim) error {
	params, err := secretRotationDigestClaimParams(c)
	if err != nil {
		return err
	}
	_, err = sqlc.New().ReleaseSecretRotationDigestNotice(ctx, s.pool, sqlc.ReleaseSecretRotationDigestNoticeParams(params))
	return mapErr(err)
}

func secretRotationDigestClaimParams(c SecretRotationDigestClaim) (sqlc.ClaimSecretRotationDigestNoticeParams, error) {
	if !c.valid() {
		return sqlc.ClaimSecretRotationDigestNoticeParams{}, ErrInvalidArgument
	}
	owner, err := parsePgUUID(c.OwnerAccountID)
	if err != nil {
		return sqlc.ClaimSecretRotationDigestNoticeParams{}, ErrInvalidArgument
	}
	recipient, err := parsePgUUID(c.RecipientAccountID)
	if err != nil {
		return sqlc.ClaimSecretRotationDigestNoticeParams{}, ErrInvalidArgument
	}
	return sqlc.ClaimSecretRotationDigestNoticeParams{OwnerAccountID: owner, RecipientAccountID: recipient,
		WeekStart: pgtype.Date{Time: c.WeekStart.UTC(), Valid: true},
		MailedAt:  pgtype.Timestamptz{Time: c.MailedAt.UTC(), Valid: true}}, nil
}
