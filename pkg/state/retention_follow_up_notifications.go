package state

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type RetentionFollowUpNotification struct {
	CohortID, CohortName, ChannelID string
	Report                          SavedInsight
	Result                          api.RetentionFollowUpProgress
	LeaseUntil                      time.Time
	Attempts                        int
	ChannelConfigured               bool
}

type RetentionFollowUpNotificationOutcome struct {
	RetryAt   *time.Time
	Attempted bool
	Delivered bool
}

func (o RetentionFollowUpNotificationOutcome) status() string {
	if o.Delivered {
		return "delivered"
	}
	if o.RetryAt != nil {
		return "pending"
	}
	return "abandoned"
}

type RetentionFollowUpNotificationStore interface {
	ClaimRetentionFollowUpNotification(ctx context.Context, now, leaseUntil time.Time) (RetentionFollowUpNotification, error)
	SettleRetentionFollowUpNotification(ctx context.Context, claim RetentionFollowUpNotification, outcome RetentionFollowUpNotificationOutcome) error
}

func (s *PgStore) ClaimRetentionFollowUpNotification(ctx context.Context, now, leaseUntil time.Time) (RetentionFollowUpNotification, error) {
	var out RetentionFollowUpNotification
	var closedAt time.Time
	var raw, source []byte
	err := s.pool.QueryRow(ctx, `
WITH due AS (
    SELECT cohort_id, channel_id
    FROM saved_retention_follow_up_notifications
    WHERE status = 'pending' AND next_attempt_at <= $1 AND (lease_until IS NULL OR lease_until <= $1)
    ORDER BY next_attempt_at, cohort_id, channel_id LIMIT 1 FOR UPDATE SKIP LOCKED
), claimed AS (
    UPDATE saved_retention_follow_up_notifications n SET lease_until = $2 FROM due
    WHERE n.cohort_id = due.cohort_id AND n.channel_id = due.channel_id
    RETURNING n.cohort_id, n.channel_id, n.report_id, n.lease_until, n.attempts
)
SELECT n.cohort_id::text, c.name, n.channel_id::text, n.report_id::text, n.lease_until, n.attempts,
       e.account_id::text, e.project_id::text, e.id::text, e.slug, a.plan::text,
       s.alert_comparison = 'retention_period_drop' AND n.channel_id = ANY(s.channel_ids),
       j.closed_at, j.result, c.source
FROM claimed n
JOIN saved_retention_follow_up_closeouts j ON j.cohort_id = n.cohort_id
JOIN saved_account_cohorts c ON c.id = j.cohort_id
JOIN project_environments e ON e.id = c.environment_id
JOIN accounts a ON a.id = e.account_id
JOIN saved_insights s ON s.id = n.report_id AND s.environment_id = e.id AND s.account_id = e.account_id`, now, leaseUntil).
		Scan(&out.CohortID, &out.CohortName, &out.ChannelID, &out.Report.ID, &out.LeaseUntil, &out.Attempts,
			&out.Report.AccountID, &out.Report.ProjectID, &out.Report.EnvironmentID, &out.Report.EnvironmentSlug, &out.Report.Plan,
			&out.ChannelConfigured, &closedAt, &raw, &source)
	if err != nil {
		return out, mapErr(err)
	}
	out.Result, err = decodeRetentionFollowUpCloseout(raw, closedAt, retentionFollowUpTarget(source))
	return out, err
}

func (s *PgStore) SettleRetentionFollowUpNotification(ctx context.Context, claim RetentionFollowUpNotification, outcome RetentionFollowUpNotificationOutcome) error {
	_, err := s.pool.Exec(ctx, `
UPDATE saved_retention_follow_up_notifications
SET status = $4, next_attempt_at = COALESCE($5::timestamptz, next_attempt_at), lease_until = NULL,
    attempts = attempts + CASE WHEN $6::boolean THEN 1 ELSE 0 END
WHERE cohort_id = $1::uuid AND channel_id = $2::uuid AND lease_until = $3 AND status = 'pending'`,
		uuidToPgtype(claim.CohortID), uuidToPgtype(claim.ChannelID), claim.LeaseUntil, outcome.status(), outcome.RetryAt, outcome.Attempted)
	return err
}
