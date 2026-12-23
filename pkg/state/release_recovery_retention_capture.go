package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	ReleaseRetentionScheduled   = "scheduled"
	ReleaseRetentionReady       = "ready"
	ReleaseRetentionUnavailable = "unavailable"
)

type ReleaseRetentionCapture struct {
	ActivationID string                  `json:"activation_id"`
	Segment      int                     `json:"segment_index"`
	Days         int                     `json:"follow_up_days"`
	ReadyAt      time.Time               `json:"ready_at"`
	Status       string                  `json:"status"`
	Reason       string                  `json:"reason,omitempty"`
	Target       *ReleaseRetentionTarget `json:"target,omitempty"`
}

func (capture ReleaseRetentionCapture) readyFromSnapshot(raw json.RawMessage) (ReleaseRetentionCapture, error) {
	var snapshot struct {
		CapturedAt time.Time               `json:"captured_at"`
		Target     *ReleaseRetentionTarget `json:"target"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return ReleaseRetentionCapture{}, err
	}
	capture.ReadyAt, capture.Status, capture.Target = snapshot.CapturedAt, ReleaseRetentionReady, snapshot.Target
	return capture, nil
}

type ReleaseRetentionCaptureClaim struct {
	ReleaseRecoveryCloseoutClaim
	Capture ReleaseRetentionCapture
}

type ReleaseRetentionCaptureStore interface {
	ListReleaseRetentionCaptures(ctx context.Context, environmentID, reviewID, cohortID string) ([]ReleaseRetentionCapture, error)
	ScheduleReleaseRetentionCapture(ctx context.Context, environmentID, reviewID, cohortID string, capture ReleaseRetentionCapture) (ReleaseRetentionCapture, error)
	ClaimReleaseRetentionCaptures(ctx context.Context, now, leaseUntil time.Time, limit int) ([]ReleaseRetentionCaptureClaim, error)
	DeferReleaseRetentionCapture(ctx context.Context, claim ReleaseRetentionCaptureClaim, now, next, readyAt time.Time) error
	FinishReleaseRetentionCapture(ctx context.Context, claim ReleaseRetentionCaptureClaim, now time.Time, snapshot json.RawMessage, reason string) error
}

const retentionCaptureColumns = `r.fix_activation_id::text, r.segment_index, r.follow_up_days, r.ready_at,
CASE WHEN r.next_check_at IS NOT NULL THEN 'scheduled' WHEN r.unavailable_reason IS NOT NULL THEN 'unavailable' ELSE 'ready' END,
COALESCE(r.unavailable_reason, ''), r.target`

func scanReleaseRetentionCapture(row pgx.Row) (ReleaseRetentionCapture, error) {
	var capture ReleaseRetentionCapture
	err := row.Scan(&capture.ActivationID, &capture.Segment, &capture.Days, &capture.ReadyAt, &capture.Status, &capture.Reason, &capture.Target)
	return capture, mapErr(err)
}

func (s *PgStore) ListReleaseRetentionCaptures(ctx context.Context, environmentID, reviewID, cohortID string) ([]ReleaseRetentionCapture, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+retentionCaptureColumns+`
FROM release_recovery_retention_captures r JOIN saved_account_cohorts c ON c.id = r.cohort_id
WHERE c.environment_id = $1::uuid AND c.id = $2::uuid AND c.source #>> '{release_recovery,review_id}' = $3::text
ORDER BY r.fix_activation_id, r.segment_index, r.follow_up_days`, uuidToPgtype(environmentID), uuidToPgtype(cohortID), reviewID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var captures []ReleaseRetentionCapture
	for rows.Next() {
		capture, err := scanReleaseRetentionCapture(rows)
		if err != nil {
			return nil, err
		}
		captures = append(captures, capture)
	}
	return captures, rows.Err()
}

func (s *PgStore) ScheduleReleaseRetentionCapture(ctx context.Context, environmentID, reviewID, cohortID string, capture ReleaseRetentionCapture) (ReleaseRetentionCapture, error) {
	if capture.Segment < 0 {
		return ReleaseRetentionCapture{}, ErrNotFound
	}
	if capture.Target != nil {
		if err := capture.Target.Validate(); err != nil {
			return ReleaseRetentionCapture{}, err
		}
	}
	slot := releaseRetentionSlot{environmentID, reviewID, cohortID, capture.ActivationID, capture.Segment, capture.Days}
	var result ReleaseRetentionCapture
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		stored, err := slot.lockSnapshot(ctx, tx)
		if err != nil {
			return err
		}
		if stored != nil {
			result, err = capture.readyFromSnapshot(stored)
			return err
		}
		result, err = scanReleaseRetentionCapture(tx.QueryRow(ctx, `
INSERT INTO release_recovery_retention_captures AS r (cohort_id, fix_activation_id, segment_index, follow_up_days, ready_at, next_check_at, target)
SELECT c.id, $4::uuid, $5::int, $6::int, $7, $7, NULLIF($8::jsonb, 'null'::jsonb)
FROM saved_account_cohorts c
WHERE c.environment_id = $1::uuid AND c.id = $2::uuid AND c.source #>> '{release_recovery,review_id}' = $3::text
  AND c.source #> ARRAY['release_recovery', 'validations', $4::uuid::text, 'segments', 'rows', $5::int::text] IS NOT NULL
ON CONFLICT (cohort_id, fix_activation_id, segment_index, follow_up_days) DO UPDATE SET ready_at = r.ready_at
RETURNING `+retentionCaptureColumns, uuidToPgtype(environmentID), uuidToPgtype(cohortID), reviewID,
			uuidToPgtype(capture.ActivationID), capture.Segment, capture.Days, capture.ReadyAt, capture.Target))
		return err
	})
	return result, mapErr(err)
}

func (s *PgStore) ClaimReleaseRetentionCaptures(ctx context.Context, now, leaseUntil time.Time, limit int) ([]ReleaseRetentionCaptureClaim, error) {
	rows, err := s.pool.Query(ctx, `
WITH due AS (
    SELECT r.cohort_id, r.fix_activation_id, r.segment_index, r.follow_up_days
    FROM release_recovery_retention_captures r
    WHERE r.next_check_at <= $1 AND (r.lease_until IS NULL OR r.lease_until <= $1)
    ORDER BY r.next_check_at, r.cohort_id, r.fix_activation_id, r.segment_index, r.follow_up_days
    LIMIT $3 FOR UPDATE SKIP LOCKED
), claimed AS (
    UPDATE release_recovery_retention_captures r SET lease_until = $2 FROM due
    WHERE (r.cohort_id, r.fix_activation_id, r.segment_index, r.follow_up_days) =
          (due.cohort_id, due.fix_activation_id, due.segment_index, due.follow_up_days)
    RETURNING r.*
)
SELECT c.id::text, c.environment_id::text, c.name, c.source, c.captured_at, c.accounts,
       c.source #>> '{release_recovery,review_id}', r.fix_activation_id::text,
       e.account_id::text, e.project_id::text, e.slug, a.plan, r.lease_until,
       r.segment_index, r.follow_up_days, r.ready_at
FROM claimed r JOIN saved_account_cohorts c ON c.id = r.cohort_id
JOIN project_environments e ON e.id = c.environment_id JOIN accounts a ON a.id = e.account_id`, now, leaseUntil, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	var claims []ReleaseRetentionCaptureClaim
	for rows.Next() {
		var claim ReleaseRetentionCaptureClaim
		cohort, capture := &claim.Cohort, &claim.Capture
		if err := rows.Scan(&cohort.ID, &cohort.EnvironmentID, &cohort.Name, &cohort.Source, &cohort.CapturedAt, &cohort.Accounts,
			&claim.ReviewID, &claim.FixID, &claim.AccountID, &claim.ProjectID, &claim.EnvironmentSlug, &claim.Plan,
			&claim.LeaseUntil, &capture.Segment, &capture.Days, &capture.ReadyAt); err != nil {
			return nil, err
		}
		capture.ActivationID, capture.Status = claim.FixID, ReleaseRetentionScheduled
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

const activeRetentionCapture = `
WHERE cohort_id = $1::uuid AND fix_activation_id = $2::uuid AND segment_index = $3::int AND follow_up_days = $4::int
  AND lease_until = $5 AND lease_until > $6 AND next_check_at IS NOT NULL`

func (s *PgStore) DeferReleaseRetentionCapture(ctx context.Context, claim ReleaseRetentionCaptureClaim, now, next, readyAt time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE release_recovery_retention_captures
SET lease_until = NULL, next_check_at = $7, ready_at = $8`+activeRetentionCapture,
		uuidToPgtype(claim.Cohort.ID), uuidToPgtype(claim.FixID), claim.Capture.Segment, claim.Capture.Days,
		claim.LeaseUntil, now, next, readyAt)
	return mapErr(err)
}

// The lease fence and immutable aggregate write commit together. Manual saves
// use the same first-write-wins SQL and never need to acquire a capture lease.
func (s *PgStore) FinishReleaseRetentionCapture(ctx context.Context, claim ReleaseRetentionCaptureClaim, now time.Time, snapshot json.RawMessage, reason string) error {
	return mapErr(pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		slot := releaseRetentionSlot{claim.Cohort.EnvironmentID, claim.ReviewID, claim.Cohort.ID, claim.FixID, claim.Capture.Segment, claim.Capture.Days}
		if snapshot != nil {
			stored, err := slot.lockSnapshot(ctx, tx)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if stored != nil {
				snapshot = nil
			}
		}
		updated, err := tx.Exec(ctx, `UPDATE release_recovery_retention_captures
SET lease_until = NULL, next_check_at = NULL, unavailable_reason = NULLIF($7::text, '')`+activeRetentionCapture,
			uuidToPgtype(claim.Cohort.ID), uuidToPgtype(claim.FixID), claim.Capture.Segment, claim.Capture.Days,
			claim.LeaseUntil, now, reason)
		if err != nil || updated.RowsAffected() == 0 || snapshot == nil {
			return err
		}
		_, err = slot.saveSnapshot(ctx, tx, snapshot)
		return err
	}))
}
