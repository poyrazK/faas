package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func (s *PgStore) ListReleaseRecoveryMembers(ctx context.Context, environmentID, reviewID, cohortID string) (map[string]struct{}, error) {
	rows, err := s.pool.Query(ctx, `
SELECT m.customer_id::text FROM saved_account_cohorts c
JOIN saved_account_cohort_members m ON m.cohort_id = c.id
WHERE c.environment_id = $1::uuid AND c.id = $2::uuid AND c.source #>> '{release_recovery,review_id}' = $3::text`,
		uuidToPgtype(environmentID), uuidToPgtype(cohortID), reviewID)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	members := make(map[string]struct{})
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		members[id] = struct{}{}
	}
	return members, rows.Err()
}

// SaveReleaseRecoveryValidation preserves the first result for each fix and
// refuses writes from a comparison whose selected fix or duration changed.
func (s *PgStore) SaveReleaseRecoveryValidation(ctx context.Context, environmentID, reviewID, cohortID, fixID string, windowDays int, snapshot json.RawMessage) (json.RawMessage, error) {
	var stored json.RawMessage
	err := s.pool.QueryRow(ctx, `
WITH stored AS (
UPDATE saved_account_cohorts c
SET source = jsonb_set(c.source, '{release_recovery,validations}',
    jsonb_build_object($4::text, $5::jsonb) || COALESCE(c.source #> '{release_recovery,validations}', '{}'::jsonb))
WHERE c.environment_id = $1::uuid AND c.id = $2::uuid AND c.source #>> '{release_recovery,review_id}' = $3::text
  AND c.source #>> '{release_recovery,fix,id}' = $4::text
  AND COALESCE((c.source #>> ARRAY['release_recovery', 'validation_windows', $4::text])::int, 1) = $6::int
RETURNING c.id, source #> ARRAY['release_recovery', 'validations', $4::text] AS validation
), settled AS (
    UPDATE release_recovery_closeouts r SET validation_next_check_at = NULL, validation_lease_until = NULL, validation_unavailable = NULL
    FROM stored WHERE r.cohort_id = stored.id AND r.fix_activation_id::text = $4::text
)
SELECT validation FROM stored`,
		uuidToPgtype(environmentID), uuidToPgtype(cohortID), reviewID, fixID, snapshot, windowDays).Scan(&stored)
	return stored, mapErr(err)
}

func (s *PgStore) ReleaseRecoveryValidationUnavailable(ctx context.Context, environmentID, cohortID, fixID string) (string, error) {
	var reason string
	err := s.pool.QueryRow(ctx, `
SELECT COALESCE(r.validation_unavailable, '') FROM release_recovery_closeouts r
JOIN saved_account_cohorts c ON c.id = r.cohort_id
WHERE c.environment_id = $1::uuid AND r.cohort_id = $2::uuid AND r.fix_activation_id = $3::uuid`,
		uuidToPgtype(environmentID), uuidToPgtype(cohortID), uuidToPgtype(fixID)).Scan(&reason)
	err = mapErr(err)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return reason, err
}

func (s *PgStore) ClaimReleaseRecoveryValidations(ctx context.Context, now, leaseUntil time.Time, limit int) ([]ReleaseRecoveryCloseoutClaim, error) {
	rows, err := s.pool.Query(ctx, `
WITH due AS (
    SELECT r.cohort_id, r.fix_activation_id
    FROM release_recovery_closeouts r JOIN saved_account_cohorts c ON c.id = r.cohort_id
    WHERE r.validation_next_check_at <= $1 AND (r.validation_lease_until IS NULL OR r.validation_lease_until <= $1)
      AND c.source #>> '{release_recovery,fix,id}' = r.fix_activation_id::text
      AND c.source #> ARRAY['release_recovery', 'validations', r.fix_activation_id::text] IS NULL
    ORDER BY r.validation_next_check_at, r.cohort_id, r.fix_activation_id LIMIT $3 FOR UPDATE OF r SKIP LOCKED
), claimed AS (
    UPDATE release_recovery_closeouts r SET validation_lease_until = $2 FROM due
    WHERE r.cohort_id = due.cohort_id AND r.fix_activation_id = due.fix_activation_id
    RETURNING r.cohort_id, r.fix_activation_id, r.validation_lease_until AS lease_until
)`+releaseRecoveryClaimSelect, now, leaseUntil, limit)
	return readReleaseRecoveryClaims(rows, err)
}

func (s *PgStore) DeferReleaseRecoveryValidation(ctx context.Context, claim ReleaseRecoveryCloseoutClaim, next time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE release_recovery_closeouts SET validation_lease_until = NULL, validation_next_check_at = $4
WHERE cohort_id = $1::uuid AND fix_activation_id = $2::uuid AND validation_lease_until = $3 AND validation_next_check_at IS NOT NULL`,
		uuidToPgtype(claim.Cohort.ID), uuidToPgtype(claim.FixID), claim.LeaseUntil, next)
	return err
}

func (s *PgStore) MarkReleaseRecoveryValidationUnavailable(ctx context.Context, claim ReleaseRecoveryCloseoutClaim, now time.Time, reason string) error {
	_, err := s.pool.Exec(ctx, `
WITH active AS (
    SELECT c.id FROM saved_account_cohorts c WHERE c.id = $1::uuid
      AND c.source #>> '{release_recovery,fix,id}' = $2::uuid::text
      AND c.source #> ARRAY['release_recovery', 'validations', $2::uuid::text] IS NULL
    FOR UPDATE
)
UPDATE release_recovery_closeouts r SET validation_lease_until = NULL, validation_next_check_at = NULL, validation_unavailable = $5
FROM active WHERE r.cohort_id = active.id AND r.fix_activation_id = $2::uuid
  AND r.validation_lease_until = $3 AND r.validation_lease_until > $4 AND r.validation_next_check_at IS NOT NULL`,
		uuidToPgtype(claim.Cohort.ID), uuidToPgtype(claim.FixID), claim.LeaseUntil, now, reason)
	return err
}

func (m *MemStore) ListReleaseRecoveryMembers(_ context.Context, environmentID, reviewID, cohortID string) (map[string]struct{}, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, _, _, err := m.releaseRecoveryCohortLocked(environmentID, reviewID, cohortID)
	return maps.Clone(entry.members), err
}

func (m *MemStore) SaveReleaseRecoveryValidation(_ context.Context, environmentID, reviewID, cohortID, fixID string, windowDays int, snapshot json.RawMessage) (json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, source, link, err := m.releaseRecoveryCohortLocked(environmentID, reviewID, cohortID)
	if err != nil {
		return nil, err
	}
	if entry.recoveryFixID == "" || entry.recoveryFixID != fixID {
		return nil, ErrNotFound
	}
	windows, err := readRecoveryValidationWindows(link)
	if err != nil {
		return nil, err
	}
	days := windows[fixID]
	if days == 0 {
		days = api.DefaultReleaseRecoveryValidationDays
	}
	if days != windowDays {
		return nil, ErrNotFound
	}
	validations := make(map[string]json.RawMessage)
	if raw := link["validations"]; raw != nil {
		if err := json.Unmarshal(raw, &validations); err != nil {
			return nil, err
		}
	}
	if stored := validations[fixID]; stored != nil {
		m.settleReleaseRecoveryValidationLocked(cohortID, fixID, stored)
		return bytes.Clone(stored), nil
	}
	validations[fixID] = snapshot
	link["validations"], err = json.Marshal(validations)
	if err != nil {
		return nil, err
	}
	source["release_recovery"], err = json.Marshal(link)
	if err != nil {
		return nil, err
	}
	entry.cohort.Source, err = json.Marshal(source)
	if err != nil {
		return nil, err
	}
	m.flagEventsLocked().savedAccountCohorts[cohortID] = entry
	m.settleReleaseRecoveryValidationLocked(cohortID, fixID, snapshot)
	return bytes.Clone(snapshot), nil
}
