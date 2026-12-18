package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

const ReleaseRecoveryWindow = 7 * 24 * time.Hour
const releaseRecoveryEventGrace = time.Hour

func releaseRecoveryDueAt(activation time.Time) time.Time {
	return activation.Add(ReleaseRecoveryWindow + releaseRecoveryEventGrace)
}

type ReleaseRecoveryCounts struct {
	Recovered   int `json:"recovered"`
	Remaining   int `json:"remaining"`
	Unavailable int `json:"unavailable"`
}

func (counts ReleaseRecoveryCounts) Rate() *float64 {
	available := counts.Recovered + counts.Remaining
	if available == 0 {
		return nil
	}
	rate := float64(counts.Recovered) / float64(available)
	return &rate
}

type ReleaseRecoveryCloseout struct {
	ClosedAt time.Time
	Counts   *ReleaseRecoveryCounts
}

type ReleaseRecoveryCloseoutClaim struct {
	Cohort                                SavedAccountCohort
	ReviewID, FixID                       string
	AccountID, ProjectID, EnvironmentSlug string
	Plan                                  string
	LeaseUntil                            time.Time
}

type ReleaseRecoveryCloseoutNotification struct {
	CohortID, ReviewID, FixID             string
	AccountID, ProjectID, EnvironmentSlug string
	ChannelID, Name                       string
	Closeout                              ReleaseRecoveryCloseout
	Validation                            json.RawMessage
	ValidationUnavailable                 string
	// Attempts counts earlier claims that failed before any provider call.
	Attempts         int
	ValidationTarget *api.ReleaseRecoveryValidationTarget
}

type ReleaseRecoveryCloseoutStore interface {
	ReleaseRecoveryStore
	ClaimReleaseRecoveryCloseouts(ctx context.Context, now, leaseUntil time.Time, limit int) ([]ReleaseRecoveryCloseoutClaim, error)
	DeferReleaseRecoveryCloseout(ctx context.Context, claim ReleaseRecoveryCloseoutClaim, next time.Time) error
	CompleteReleaseRecoveryCloseout(ctx context.Context, claim ReleaseRecoveryCloseoutClaim, final ReleaseRecoveryCloseout) error
	ClaimReleaseRecoveryCloseoutNotification(ctx context.Context, now time.Time) (ReleaseRecoveryCloseoutNotification, error)
	// RetryReleaseRecoveryCloseoutNotification returns a claimed summary that
	// made no provider call to the queue until retryAt. attempted counts the
	// claim against the summary's attempts.
	RetryReleaseRecoveryCloseoutNotification(ctx context.Context, notice ReleaseRecoveryCloseoutNotification, retryAt time.Time, attempted bool) error
	ClaimReleaseRecoveryValidations(ctx context.Context, now, leaseUntil time.Time, limit int) ([]ReleaseRecoveryCloseoutClaim, error)
	DeferReleaseRecoveryValidation(ctx context.Context, claim ReleaseRecoveryCloseoutClaim, next time.Time) error
	MarkReleaseRecoveryValidationUnavailable(ctx context.Context, claim ReleaseRecoveryCloseoutClaim, now time.Time, reason string) error
}

func (s *PgStore) GetReleaseRecoveryCloseout(ctx context.Context, environmentID, cohortID, fixID string) (ReleaseRecoveryCloseout, error) {
	var closeout ReleaseRecoveryCloseout
	var raw []byte
	err := s.pool.QueryRow(ctx, `
SELECT r.closed_at, r.counts FROM release_recovery_closeouts r
JOIN saved_account_cohorts c ON c.id = r.cohort_id
WHERE c.environment_id = $1::uuid AND r.cohort_id = $2::uuid AND r.fix_activation_id = $3::uuid
  AND r.closed_at IS NOT NULL`, uuidToPgtype(environmentID), uuidToPgtype(cohortID), uuidToPgtype(fixID)).Scan(&closeout.ClosedAt, &raw)
	if err != nil {
		return closeout, mapErr(err)
	}
	if raw != nil {
		err = json.Unmarshal(raw, &closeout.Counts)
	}
	return closeout, err
}

func (s *PgStore) ClaimReleaseRecoveryCloseouts(ctx context.Context, now, leaseUntil time.Time, limit int) ([]ReleaseRecoveryCloseoutClaim, error) {
	rows, err := s.pool.Query(ctx, `
WITH due AS (
    SELECT r.cohort_id, r.fix_activation_id
    FROM release_recovery_closeouts r JOIN saved_account_cohorts c ON c.id = r.cohort_id
    WHERE r.closed_at IS NULL AND r.next_check_at <= $1 AND (r.lease_until IS NULL OR r.lease_until <= $1)
      AND c.source #>> '{release_recovery,fix,id}' = r.fix_activation_id::text
    ORDER BY r.next_check_at, r.cohort_id, r.fix_activation_id LIMIT $3 FOR UPDATE OF r SKIP LOCKED
), claimed AS (
    UPDATE release_recovery_closeouts r SET lease_until = $2 FROM due
    WHERE r.cohort_id = due.cohort_id AND r.fix_activation_id = due.fix_activation_id RETURNING r.*
 )`+releaseRecoveryClaimSelect, now, leaseUntil, limit)
	return readReleaseRecoveryClaims(rows, err)
}

const releaseRecoveryClaimSelect = `
SELECT c.id::text, c.environment_id::text, c.name, c.source, c.captured_at, c.accounts,
       c.source #>> '{release_recovery,review_id}', r.fix_activation_id::text,
       e.account_id::text, e.project_id::text, e.slug, a.plan, r.lease_until
FROM claimed r JOIN saved_account_cohorts c ON c.id = r.cohort_id
JOIN project_environments e ON e.id = c.environment_id
JOIN accounts a ON a.id = e.account_id`

func readReleaseRecoveryClaims(rows pgx.Rows, err error) ([]ReleaseRecoveryCloseoutClaim, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var claims []ReleaseRecoveryCloseoutClaim
	for rows.Next() {
		var claim ReleaseRecoveryCloseoutClaim
		cohort := &claim.Cohort
		if err := rows.Scan(&cohort.ID, &cohort.EnvironmentID, &cohort.Name, &cohort.Source, &cohort.CapturedAt, &cohort.Accounts,
			&claim.ReviewID, &claim.FixID, &claim.AccountID, &claim.ProjectID, &claim.EnvironmentSlug, &claim.Plan, &claim.LeaseUntil); err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

func (s *PgStore) DeferReleaseRecoveryCloseout(ctx context.Context, claim ReleaseRecoveryCloseoutClaim, next time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE release_recovery_closeouts SET lease_until = NULL, next_check_at = $4
WHERE cohort_id = $1::uuid AND fix_activation_id = $2::uuid AND lease_until = $3 AND closed_at IS NULL`,
		uuidToPgtype(claim.Cohort.ID), uuidToPgtype(claim.FixID), claim.LeaseUntil, next)
	return err
}

func (s *PgStore) CompleteReleaseRecoveryCloseout(ctx context.Context, claim ReleaseRecoveryCloseoutClaim, final ReleaseRecoveryCloseout) error {
	var counts []byte
	if final.Counts != nil {
		var err error
		counts, err = json.Marshal(final.Counts)
		if err != nil {
			return err
		}
	}
	_, err := s.pool.Exec(ctx, `
WITH active AS (
    SELECT id, environment_id, (source #>> '{release_recovery,review_id}')::uuid AS review_id
    FROM saved_account_cohorts WHERE id = $1::uuid AND source #>> '{release_recovery,fix,id}' = $2::uuid::text
    FOR UPDATE
), recipient AS (
    SELECT m.revision FROM active c
    JOIN funnel_release_comparison_reviews review ON review.id = c.review_id AND review.environment_id = c.environment_id
    JOIN funnel_release_monitors m ON m.environment_id = c.environment_id
    JOIN saved_insights s ON s.id = m.report_id AND s.key = review.snapshot->>'report_key' AND s.kind = 'funnel'
    JOIN notification_channels ch ON ch.id = m.channel_id AND ch.account_id = s.account_id AND ch.kind <> 'pagerduty'
    WHERE $5::jsonb IS NOT NULL
)
UPDATE release_recovery_closeouts r
SET closed_at = $4, counts = $5::jsonb, lease_until = NULL, monitor_revision = (SELECT revision FROM recipient)
FROM active WHERE r.cohort_id = active.id AND r.fix_activation_id = $2::uuid
  AND r.lease_until = $3 AND r.lease_until > $4 AND r.closed_at IS NULL`,
		uuidToPgtype(claim.Cohort.ID), uuidToPgtype(claim.FixID), claim.LeaseUntil, final.ClosedAt, counts)
	return err
}

// ClaimReleaseRecoveryCloseoutNotification records dispatch before making an
// external call, like the release monitor's at-most-once notification.
func (s *PgStore) ClaimReleaseRecoveryCloseoutNotification(ctx context.Context, now time.Time) (ReleaseRecoveryCloseoutNotification, error) {
	var notice ReleaseRecoveryCloseoutNotification
	var counts, target []byte
	err := s.pool.QueryRow(ctx, `
WITH next AS (
    SELECT r.cohort_id, r.fix_activation_id, r.closed_at, r.counts, c.name, r.dispatch_attempts,
           c.source #>> '{release_recovery,review_id}' AS review_id,
           e.account_id, e.project_id, e.slug, m.channel_id, COALESCE(r.validation_unavailable, '') AS validation_unavailable,
           c.source #> ARRAY['release_recovery', 'validations', r.fix_activation_id::text] AS validation,
           c.source #> ARRAY['release_recovery', 'validation_targets', r.fix_activation_id::text] AS validation_target
    FROM release_recovery_closeouts r JOIN saved_account_cohorts c ON c.id = r.cohort_id
    JOIN funnel_release_monitors m ON m.environment_id = c.environment_id AND m.revision = r.monitor_revision
    JOIN project_environments e ON e.id = c.environment_id
    JOIN notification_channels ch ON ch.id = m.channel_id AND ch.account_id = e.account_id AND ch.kind <> 'pagerduty'
    WHERE r.monitor_revision IS NOT NULL AND r.dispatch_started_at = '-infinity'::timestamptz
      AND (r.dispatch_retry_at IS NULL OR r.dispatch_retry_at <= $1)
      AND c.source #>> '{release_recovery,fix,id}' = r.fix_activation_id::text
      AND (r.validation_unavailable IS NOT NULL OR c.source #> ARRAY['release_recovery', 'validations', r.fix_activation_id::text] IS NOT NULL)
    ORDER BY r.closed_at, r.cohort_id, r.fix_activation_id LIMIT 1 FOR UPDATE OF r, m SKIP LOCKED
)
UPDATE release_recovery_closeouts r SET dispatch_started_at = $1 FROM next
WHERE r.cohort_id = next.cohort_id AND r.fix_activation_id = next.fix_activation_id
RETURNING next.cohort_id::text, next.review_id, next.fix_activation_id::text, next.name, next.account_id::text,
          next.project_id::text, next.slug, next.channel_id::text, next.closed_at, next.counts,
          next.validation, next.validation_unavailable, next.validation_target, next.dispatch_attempts`, now).
		Scan(&notice.CohortID, &notice.ReviewID, &notice.FixID, &notice.Name, &notice.AccountID, &notice.ProjectID,
			&notice.EnvironmentSlug, &notice.ChannelID, &notice.Closeout.ClosedAt, &counts, &notice.Validation, &notice.ValidationUnavailable, &target,
			&notice.Attempts)
	if err != nil {
		return notice, mapErr(err)
	}
	err = json.Unmarshal(counts, &notice.Closeout.Counts)
	if err == nil && target != nil {
		err = json.Unmarshal(target, &notice.ValidationTarget)
	}
	return notice, err
}

func (s *PgStore) RetryReleaseRecoveryCloseoutNotification(ctx context.Context, notice ReleaseRecoveryCloseoutNotification, retryAt time.Time, attempted bool) error {
	attempts := 0
	if attempted {
		attempts = 1
	}
	_, err := s.pool.Exec(ctx, `
UPDATE release_recovery_closeouts
SET dispatch_started_at = '-infinity'::timestamptz, dispatch_retry_at = $3, dispatch_attempts = dispatch_attempts + $4
WHERE cohort_id = $1::uuid AND fix_activation_id = $2::uuid AND dispatch_started_at <> '-infinity'::timestamptz`,
		uuidToPgtype(notice.CohortID), uuidToPgtype(notice.FixID), retryAt.UTC(), attempts)
	return err
}
