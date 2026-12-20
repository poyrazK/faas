package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type RetentionFollowUpCloseoutClaim struct {
	Cohort                                SavedAccountCohort
	AccountID, ProjectID, EnvironmentSlug string
	Plan                                  string
	LeaseUntil                            time.Time
}

type RetentionFollowUpCloseoutStore interface {
	SavedRetentionFollowUpStore
	ClaimRetentionFollowUpCloseouts(ctx context.Context, now, leaseUntil time.Time, limit int) ([]RetentionFollowUpCloseoutClaim, error)
	DeferRetentionFollowUpCloseout(ctx context.Context, claim RetentionFollowUpCloseoutClaim, next time.Time) error
	CompleteRetentionFollowUpCloseout(ctx context.Context, claim RetentionFollowUpCloseoutClaim, closedAt time.Time, result api.RetentionFollowUpProgress) (bool, error)
}

type RetentionFollowUpCloseoutReader interface {
	GetRetentionFollowUpCloseout(ctx context.Context, environmentID, cohortID string) (api.RetentionFollowUpProgress, error)
	ListRetentionAlertFollowUps(ctx context.Context, environmentID, reportID, alertID string) ([]SavedRetentionAlertFollowUp, error)
}

type SavedRetentionAlertFollowUp struct {
	api.RetentionAlertFollowUp
	AlertID       string
	Source        []byte
	AlertSnapshot []byte
}

func (s *PgStore) ClaimRetentionFollowUpCloseouts(ctx context.Context, now, leaseUntil time.Time, limit int) ([]RetentionFollowUpCloseoutClaim, error) {
	rows, err := s.pool.Query(ctx, `
WITH due AS (
    SELECT j.cohort_id
    FROM saved_retention_follow_up_closeouts j
    WHERE j.closed_at IS NULL AND j.next_check_at <= $1 AND (j.lease_until IS NULL OR j.lease_until <= $1)
    ORDER BY j.next_check_at, j.cohort_id LIMIT $3 FOR UPDATE SKIP LOCKED
), claimed AS (
    UPDATE saved_retention_follow_up_closeouts j SET lease_until = $2 FROM due
    WHERE j.cohort_id = due.cohort_id RETURNING j.cohort_id, j.lease_until, j.next_check_at
)
SELECT c.id::text, c.environment_id::text, c.name, c.source, c.captured_at, c.accounts,
       e.account_id::text, e.project_id::text, e.slug, a.plan::text, j.lease_until
FROM claimed j JOIN saved_account_cohorts c ON c.id = j.cohort_id
JOIN project_environments e ON e.id = c.environment_id JOIN accounts a ON a.id = e.account_id
ORDER BY j.next_check_at, j.cohort_id`, now, leaseUntil, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var claims []RetentionFollowUpCloseoutClaim
	for rows.Next() {
		var claim RetentionFollowUpCloseoutClaim
		cohort := &claim.Cohort
		if err := rows.Scan(&cohort.ID, &cohort.EnvironmentID, &cohort.Name, &cohort.Source, &cohort.CapturedAt, &cohort.Accounts,
			&claim.AccountID, &claim.ProjectID, &claim.EnvironmentSlug, &claim.Plan, &claim.LeaseUntil); err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

func (s *PgStore) DeferRetentionFollowUpCloseout(ctx context.Context, claim RetentionFollowUpCloseoutClaim, next time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE saved_retention_follow_up_closeouts SET lease_until = NULL, next_check_at = $3
WHERE cohort_id = $1::uuid AND lease_until = $2 AND closed_at IS NULL`, uuidToPgtype(claim.Cohort.ID), claim.LeaseUntil, next)
	return err
}

func (s *PgStore) CompleteRetentionFollowUpCloseout(ctx context.Context, claim RetentionFollowUpCloseoutClaim, closedAt time.Time, result api.RetentionFollowUpProgress) (bool, error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return false, fmt.Errorf("encode retention follow-up closeout: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `UPDATE saved_retention_follow_up_closeouts SET lease_until = NULL, closed_at = $3, result = $4::jsonb
WHERE cohort_id = $1::uuid AND lease_until = $2 AND lease_until > $3 AND window_end_at <= $3 AND closed_at IS NULL`,
		uuidToPgtype(claim.Cohort.ID), claim.LeaseUntil, closedAt, raw)
	return tag.RowsAffected() != 0, err
}

func (s *PgStore) GetRetentionFollowUpCloseout(ctx context.Context, environmentID, cohortID string) (api.RetentionFollowUpProgress, error) {
	var closedAt time.Time
	var raw, source []byte
	err := s.pool.QueryRow(ctx, `SELECT j.closed_at, j.result, c.source FROM saved_retention_follow_up_closeouts j
JOIN saved_account_cohorts c ON c.id = j.cohort_id
WHERE c.environment_id = $1::uuid AND j.cohort_id = $2::uuid AND j.closed_at IS NOT NULL`,
		uuidToPgtype(environmentID), uuidToPgtype(cohortID)).Scan(&closedAt, &raw, &source)
	if err != nil {
		return api.RetentionFollowUpProgress{}, mapErr(err)
	}
	return decodeRetentionFollowUpCloseout(raw, closedAt, retentionFollowUpTarget(source))
}

func (s *PgStore) ListSavedAccountCohortsWithCloseouts(ctx context.Context, environmentID string) ([]SavedAccountCohort, error) {
	rows, err := s.pool.Query(ctx, `
SELECT c.id::text, c.environment_id::text, c.name, c.source, c.captured_at, c.accounts, j.closed_at, j.result,
       CASE WHEN j.cohort_id IS NOT NULL THEN EXISTS (
           SELECT 1 FROM saved_insights s
           JOIN saved_retention_alert_history h ON h.saved_insight_id = s.id AND h.id = j.alert_id
           WHERE s.environment_id = c.environment_id AND s.key = (c.source #>> '{retention_follow_up,report_key}')
       ) END
FROM saved_account_cohorts c
LEFT JOIN saved_retention_follow_up_closeouts j ON j.cohort_id = c.id
WHERE c.environment_id = $1::uuid
ORDER BY c.captured_at DESC, c.id DESC`, uuidToPgtype(environmentID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SavedAccountCohort{}
	for rows.Next() {
		var c SavedAccountCohort
		var closedAt *time.Time
		var raw []byte
		if err := rows.Scan(&c.ID, &c.EnvironmentID, &c.Name, &c.Source, &c.CapturedAt, &c.Accounts,
			&closedAt, &raw, &c.RetentionAlertAvailable); err != nil {
			return nil, err
		}
		c.CapturedAt = c.CapturedAt.UTC()
		if closedAt != nil {
			result, err := decodeRetentionFollowUpCloseout(raw, *closedAt, retentionFollowUpTarget(c.Source))
			if err != nil {
				return nil, err
			}
			c.RetentionFollowUpResult = &result
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PgStore) ListRetentionAlertFollowUps(ctx context.Context, environmentID, reportID, alertID string) ([]SavedRetentionAlertFollowUp, error) {
	rows, err := s.pool.Query(ctx, `
SELECT c.id::text, c.name, j.window_end_at, j.closed_at, j.result, j.alert_id::text, c.source, h.snapshot
FROM saved_account_cohorts c
JOIN saved_retention_follow_up_closeouts j ON j.cohort_id = c.id
LEFT JOIN saved_retention_alert_history h ON h.saved_insight_id = $2::uuid AND h.id = j.alert_id
WHERE c.environment_id = $1::uuid AND (j.alert_id = $3::uuid OR (h.id IS NOT NULL AND j.closed_at IS NOT NULL))
ORDER BY j.window_end_at, j.cohort_id`, uuidToPgtype(environmentID), uuidToPgtype(reportID), uuidToPgtype(alertID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SavedRetentionAlertFollowUp
	for rows.Next() {
		var item SavedRetentionAlertFollowUp
		var closedAt *time.Time
		var raw []byte
		if err := rows.Scan(&item.CohortID, &item.Name, &item.Until, &closedAt, &raw,
			&item.AlertID, &item.Source, &item.AlertSnapshot); err != nil {
			return nil, err
		}
		item.TargetReturnRateBPS = retentionFollowUpTarget(item.Source)
		if closedAt != nil {
			result, err := decodeRetentionFollowUpCloseout(raw, *closedAt, item.TargetReturnRateBPS)
			if err != nil {
				return nil, err
			}
			item.Result = &result
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func retentionFollowUpTarget(raw []byte) *int {
	var source api.InsightSavedAccountCohortSource
	if json.Unmarshal(raw, &source) != nil || source.RetentionFollowUp == nil {
		return nil
	}
	return source.RetentionFollowUp.TargetReturnRateBPS
}

func decodeRetentionFollowUpCloseout(raw []byte, closedAt time.Time, target *int) (api.RetentionFollowUpProgress, error) {
	var result api.RetentionFollowUpProgress
	if err := json.Unmarshal(raw, &result); err != nil {
		return result, fmt.Errorf("decode retention follow-up closeout: %w", err)
	}
	closedAt = closedAt.UTC()
	result.FinalizedAt = &closedAt
	// Older workers may close a cohort during rollout. Its target and counts
	// are already frozen, so they can be used to restore the assessment.
	if result.TargetReturnRateBPS == nil {
		result.TargetReturnRateBPS = target
	}
	if result.TargetVerdict == "" {
		result.TargetVerdict = result.AssessTarget()
	}
	return result, nil
}
