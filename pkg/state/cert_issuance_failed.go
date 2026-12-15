package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// CountFailedCertIssuancesSince counts legacy custom domains whose current
// failed episode started at or before since. The caller supplies the
// sustained-failure cutoff (F2 uses now-15m).
func (s *PgStore) CountFailedCertIssuancesSince(ctx context.Context, accountID, appID string, since time.Time) (int, error) {
	appArg := any(nil)
	if appID != "" {
		appArg = appID
	}
	var total int
	err := s.pool.QueryRow(ctx, `
		select count(*)::int
		  from custom_domains d
		  join apps a on a.id = d.app_id
		 where a.account_id = $1
		   and d.cert_status = 'failed'
		   and d.cert_failed_at is not null
		   and d.cert_failed_at <= $2
		   and ($3::uuid is null or d.app_id = $3::uuid)`,
		accountID, since.UTC(), appArg).Scan(&total)
	if err != nil {
		return 0, err
	}
	return total, nil
}

// CustomDomainCertFailureEmailCooldownStore is the durable per-domain gate
// for F2. It stays separate from Store so narrow test doubles remain source
// compatible while PgStore and MemStore provide the production implementation.
type CustomDomainCertFailureEmailCooldownStore interface {
	// ClaimCustomDomainCertFailureEmail atomically claims the next notification
	// slot. It returns false when the failure is younger than 15 minutes or the
	// domain was notified within the last 24 hours.
	ClaimCustomDomainCertFailureEmail(ctx context.Context, domain string, at time.Time) (bool, error)
}

// CustomDomainCertFailureEmailAttemptStore releases only the failed delivery
// attempt for its captured claim. It cannot clear another worker's cooldown.
type CustomDomainCertFailureEmailAttemptStore interface {
	CustomDomainCertFailureEmailCooldownStore
	ReleaseCustomDomainCertFailureEmail(context.Context, CustomDomain, time.Time) error
}

func (s *PgStore) ReleaseCustomDomainCertFailureEmail(ctx context.Context, claim CustomDomain, at time.Time) error {
	return sqlc.New().ReleaseCustomDomainProbeFailureEmail(ctx, s.pool, sqlc.ReleaseCustomDomainProbeFailureEmailParams{Domain: claim.Domain, AppID: claim.AppID, Token: claim.ChallengeToken, At: pgtypeFromTime(at.UTC())})
}

func (m *MemStore) ReleaseCustomDomainCertFailureEmail(_ context.Context, claim CustomDomain, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.domains[claim.Domain]
	if ok && SameCustomDomainClaim(claim, d) && d.CertFailureEmailAt.Equal(at) {
		d.CertFailureEmailAt = time.Time{}
		m.putCustomDomainLocked(claim.Domain, d)
	}
	return nil
}

// ClaimCustomDomainCertFailureEmail is the cross-replica serialization
// primitive for the F2 cooldown. The status and failure-age predicates live
// in the UPDATE so concurrent doctor passes cannot both win.
func (s *PgStore) ClaimCustomDomainCertFailureEmail(ctx context.Context, domain string, at time.Time) (bool, error) {
	if claim, bound := CustomDomainProbe(ctx); bound {
		if err := probeDomainMatches(claim, domain); err != nil {
			return false, err
		}
		n, err := sqlc.New().ClaimCustomDomainProbeFailureEmail(ctx, s.pool, sqlc.ClaimCustomDomainProbeFailureEmailParams{Domain: domain, AppID: claim.AppID, Token: claim.ChallengeToken, At: pgtypeFromTime(at.UTC())})
		return n > 0, err
	}

	if domain == "" {
		return false, ErrNotFound
	}
	at = at.UTC()
	failedBefore := at.Add(-15 * time.Minute)
	emailedBefore := at.Add(-24 * time.Hour)
	var claimed string
	err := s.pool.QueryRow(ctx, `
		update custom_domains
		   set last_cert_issuance_failed_email_at = $2
		 where domain = $1
		   and cert_status = 'failed'
		   and cert_failed_at is not null
		   and cert_failed_at <= $3
		   and (last_cert_issuance_failed_email_at is null
		        or last_cert_issuance_failed_email_at < $4)
		 returning domain`, domain, at, failedBefore, emailedBefore).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return claimed != "", nil
}

// ClaimCustomDomainCertFailureEmail mirrors the Postgres atomic gate under
// the MemStore mutex. The timestamp is kept in the domain row so tests and
// the in-memory daemon observe the same lifecycle as production.
func (m *MemStore) ClaimCustomDomainCertFailureEmail(ctx context.Context, domain string, at time.Time) (bool, error) {
	if domain == "" {
		return false, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.domains[domain]
	if !ok {
		return false, ErrNotFound
	}
	if !customDomainProbeMatches(ctx, d) {
		return false, ErrStaleCustomDomainProbe
	}
	if d.CertStatus != CustomDomainCertFailed || d.CertFailedAt.IsZero() || d.CertFailedAt.After(at.UTC().Add(-15*time.Minute)) {
		return false, nil
	}
	if !d.CertFailureEmailAt.IsZero() && !d.CertFailureEmailAt.Before(at.UTC().Add(-24*time.Hour)) {
		return false, nil
	}
	d.CertFailureEmailAt = at.UTC()
	m.putCustomDomainLocked(domain, d)
	return true, nil
}
