package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// FunnelReleaseMonitorSettings describe one saved production funnel per environment.
type FunnelReleaseMonitorSettings struct {
	ReportKey   string  `json:"report_key"`
	ChannelID   string  `json:"channel_id"`
	Threshold   float64 `json:"threshold"`
	MinEntrants int     `json:"min_entrants"`
}

type FunnelReleaseMonitor struct {
	FunnelReleaseMonitorSettings
	StartedAt time.Time `json:"started_at"`
}

type FunnelReleaseMonitorClaim struct {
	FunnelReleaseMonitor
	Report     SavedInsight
	Revision   string
	LeaseUntil time.Time
}

// FunnelReleaseMonitorCheck is the outcome for one release activation or, from
// ADR-20261225220000 amendment 1 on, one ordinary deploy.
type FunnelReleaseMonitorCheck struct {
	// ActivationID is the activation's ID, or the deployment traffic change's.
	ActivationID string
	At           time.Time
	Review       *api.AnalyticsReleaseReview
	Notify       bool
	// Overlap is set for a deploy. It then alerts only when no earlier alert
	// of the same monitor settings covers the same time, and its review is
	// saved only when it alerts.
	Overlap *FunnelReleaseMonitorOverlap
}

// FunnelReleaseMonitorOverlap is a deploy's place in time: what its
// comparison observed, From to Until, and when it took all traffic. An
// earlier alert covers it when that change took over within the observed time
// and was itself still observed when this deploy took over.
type FunnelReleaseMonitorOverlap struct {
	From, ChangedAt, Until time.Time
}

type FunnelReleaseMonitorNotification struct {
	EnvironmentID, ActivationID           string
	AccountID, ProjectID, EnvironmentSlug string
	ChannelID                             string
	Threshold                             float64
	Review                                api.AnalyticsReleaseReview
	// Attempts counts earlier claims that failed before any provider call.
	Attempts int
}

type FunnelReleaseMonitorStore interface {
	GetFunnelReleaseMonitor(ctx context.Context, environmentID string) (FunnelReleaseMonitor, error)
	SetFunnelReleaseMonitor(ctx context.Context, environmentID, reportID string, settings FunnelReleaseMonitorSettings, now time.Time) (FunnelReleaseMonitor, error)
	DeleteFunnelReleaseMonitor(ctx context.Context, environmentID string) error
	ClaimFunnelReleaseMonitors(ctx context.Context, now, leaseUntil time.Time, limit int) ([]FunnelReleaseMonitorClaim, error)
	NextFunnelReleaseMonitorActivation(ctx context.Context, claim FunnelReleaseMonitorClaim) (api.ProjectReleaseActivation, error)
	// NextFunnelReleaseMonitorDeployment returns the oldest unchecked deploy
	// of any app in the project's environment since the monitor started and
	// not before since.
	NextFunnelReleaseMonitorDeployment(ctx context.Context, claim FunnelReleaseMonitorClaim, since time.Time) (api.DeploymentTrafficChange, error)
	DeferFunnelReleaseMonitor(ctx context.Context, claim FunnelReleaseMonitorClaim, next time.Time) error
	CompleteFunnelReleaseMonitorCheck(ctx context.Context, claim FunnelReleaseMonitorClaim, check FunnelReleaseMonitorCheck) (bool, error)
	ClaimFunnelReleaseMonitorNotification(ctx context.Context, now time.Time) (FunnelReleaseMonitorNotification, error)
	// RetryFunnelReleaseMonitorNotification returns a claimed notification
	// that made no provider call to the queue until retryAt. attempted counts
	// the claim against the notification's attempts.
	RetryFunnelReleaseMonitorNotification(ctx context.Context, notice FunnelReleaseMonitorNotification, retryAt time.Time, attempted bool) error
	// DropFunnelReleaseMonitorNotification records that a claimed
	// notification reached nobody, so it does not keep later deploys quiet.
	DropFunnelReleaseMonitorNotification(ctx context.Context, notice FunnelReleaseMonitorNotification) error
}

func (s *PgStore) GetFunnelReleaseMonitor(ctx context.Context, environmentID string) (FunnelReleaseMonitor, error) {
	var monitor FunnelReleaseMonitor
	err := s.pool.QueryRow(ctx, `
SELECT si.key, m.channel_id::text, m.threshold, m.min_entrants, m.started_at
FROM funnel_release_monitors m JOIN saved_insights si ON si.id = m.report_id AND si.kind = 'funnel'
WHERE m.environment_id = $1::uuid`, uuidToPgtype(environmentID)).
		Scan(&monitor.ReportKey, &monitor.ChannelID, &monitor.Threshold, &monitor.MinEntrants, &monitor.StartedAt)
	return monitor, mapErr(err)
}

func (s *PgStore) SetFunnelReleaseMonitor(ctx context.Context, environmentID, reportID string, settings FunnelReleaseMonitorSettings, now time.Time) (FunnelReleaseMonitor, error) {
	monitor := FunnelReleaseMonitor{FunnelReleaseMonitorSettings: settings}
	err := s.pool.QueryRow(ctx, `
INSERT INTO funnel_release_monitors AS monitor (environment_id, report_id, revision, channel_id, threshold, min_entrants, started_at, next_check_at)
SELECT s.environment_id, s.id, $3::uuid, c.id, $5, $6, $7, $7
FROM saved_insights s
JOIN project_environments e ON e.id = s.environment_id AND e.slug = 'production'
JOIN notification_channels c ON c.id = $4::uuid AND c.account_id = s.account_id
WHERE s.environment_id = $1::uuid AND s.id = $2::uuid AND s.kind = 'funnel'
ON CONFLICT (environment_id) DO UPDATE
SET report_id = excluded.report_id, channel_id = excluded.channel_id,
    threshold = excluded.threshold, min_entrants = excluded.min_entrants,
    started_at = CASE WHEN monitor.report_id = excluded.report_id THEN monitor.started_at ELSE excluded.started_at END,
    (revision, lease_until, next_check_at) = (
      SELECT CASE WHEN same THEN monitor.revision ELSE excluded.revision END,
             CASE WHEN same THEN monitor.lease_until ELSE NULL END,
             CASE WHEN same THEN monitor.next_check_at ELSE excluded.next_check_at END
      FROM (SELECT (monitor.report_id, monitor.channel_id, monitor.threshold, monitor.min_entrants)
                 = (excluded.report_id, excluded.channel_id, excluded.threshold, excluded.min_entrants) AS same) settings
    )
RETURNING started_at`, uuidToPgtype(environmentID), uuidToPgtype(reportID), uuidToPgtype(uuid.NewString()), uuidToPgtype(settings.ChannelID),
		settings.Threshold, settings.MinEntrants, now).Scan(&monitor.StartedAt)
	return monitor, mapErr(err)
}

func (s *PgStore) DeleteFunnelReleaseMonitor(ctx context.Context, environmentID string) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM funnel_release_monitors WHERE environment_id = $1::uuid", uuidToPgtype(environmentID))
	return err
}

func (s *PgStore) ClaimFunnelReleaseMonitors(ctx context.Context, now, leaseUntil time.Time, limit int) ([]FunnelReleaseMonitorClaim, error) {
	rows, err := s.pool.Query(ctx, `
WITH due AS (
    SELECT m.environment_id FROM funnel_release_monitors m
    JOIN saved_insights si ON si.id = m.report_id AND si.kind = 'funnel'
    WHERE m.next_check_at <= $1 AND (m.lease_until IS NULL OR m.lease_until <= $1)
    ORDER BY m.next_check_at, m.environment_id LIMIT $3 FOR UPDATE OF m SKIP LOCKED
), claimed AS (
    UPDATE funnel_release_monitors m SET lease_until = $2
    FROM due WHERE m.environment_id = due.environment_id RETURNING m.*
)
SELECT m.environment_id::text, m.channel_id::text, m.revision::text, m.threshold, m.min_entrants, m.started_at, m.lease_until,
       si.id::text, si.key, si.name, si.query, si.updated_at, si.alert_segment_property,
       e.account_id::text, e.project_id::text, e.slug, a.plan
FROM claimed m JOIN saved_insights si ON si.id = m.report_id
JOIN project_environments e ON e.id = m.environment_id
JOIN accounts a ON a.id = e.account_id`, now, leaseUntil, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var claims []FunnelReleaseMonitorClaim
	for rows.Next() {
		var claim FunnelReleaseMonitorClaim
		report := &claim.Report
		err := rows.Scan(&report.EnvironmentID, &claim.ChannelID, &claim.Revision, &claim.Threshold, &claim.MinEntrants, &claim.StartedAt, &claim.LeaseUntil,
			&report.ID, &report.Key, &report.Name, &report.Query, &report.UpdatedAt, &report.AlertSegmentProperty,
			&report.AccountID, &report.ProjectID, &report.EnvironmentSlug, &report.Plan)
		if err != nil {
			return nil, err
		}
		claim.ReportKey, report.Kind = report.Key, api.SavedInsightKindFunnel
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}

func (s *PgStore) NextFunnelReleaseMonitorActivation(ctx context.Context, claim FunnelReleaseMonitorClaim) (api.ProjectReleaseActivation, error) {
	var activation api.ProjectReleaseActivation
	err := s.pool.QueryRow(ctx, `
SELECT e.activation_id::text, e.release_id::text, coalesce(e.previous_release_id::text, ''),
       coalesce(e.rollback_source_release_id::text, ''), e.recorded_at
FROM project_release_activation_events e
WHERE e.environment_id = $1::uuid AND e.recorded_at >= $2
  AND NOT EXISTS (SELECT 1 FROM funnel_release_monitor_checks c
                  WHERE c.environment_id = e.environment_id AND c.activation_id = e.activation_id)
ORDER BY e.recorded_at, e.activation_id LIMIT 1`, uuidToPgtype(claim.Report.EnvironmentID), claim.StartedAt).
		Scan(&activation.ID, &activation.ReleaseID, &activation.PreviousReleaseID, &activation.RollbackSourceReleaseID, &activation.RecordedAt)
	return activation, mapErr(err)
}

func (s *PgStore) NextFunnelReleaseMonitorDeployment(ctx context.Context, claim FunnelReleaseMonitorClaim, since time.Time) (api.DeploymentTrafficChange, error) {
	report := claim.Report
	if since.Before(claim.StartedAt) {
		since = claim.StartedAt
	}
	var id string
	// The same definition of a deploy as ListDeploymentTrafficChanges.
	err := s.pool.QueryRow(ctx, `
SELECT c.id::text
FROM project_environments e
JOIN apps a ON a.project_id = e.project_id AND a.account_id = e.account_id
JOIN deployment_full_traffic_intervals c ON c.app_id = a.id AND c.scope = e.slug
JOIN LATERAL (
    SELECT b.deployment_id FROM deployment_full_traffic_intervals b
    WHERE b.app_id = c.app_id AND b.scope = c.scope AND b.started_at < c.started_at
    ORDER BY b.started_at DESC, b.id DESC LIMIT 1
) previous ON previous.deployment_id <> c.deployment_id
WHERE e.id = $1::uuid AND c.started_at >= e.created_at AND c.started_at >= $2
  AND NOT EXISTS (SELECT 1 FROM funnel_release_monitor_checks k
                  WHERE k.environment_id = e.id AND k.activation_id = c.id)
ORDER BY c.started_at, c.id LIMIT 1`, uuidToPgtype(report.EnvironmentID), since).Scan(&id)
	if err != nil {
		return api.DeploymentTrafficChange{}, mapErr(err)
	}
	changes, err := s.ListDeploymentTrafficChanges(ctx, report.AccountID, report.ProjectID, report.EnvironmentSlug,
		DeploymentTrafficChangeFilter{ID: id, Limit: 1})
	if err != nil {
		return api.DeploymentTrafficChange{}, err
	}
	if len(changes) == 0 {
		return api.DeploymentTrafficChange{}, ErrNotFound
	}
	return changes[0], nil
}

func (s *PgStore) DeferFunnelReleaseMonitor(ctx context.Context, claim FunnelReleaseMonitorClaim, next time.Time) error {
	_, err := s.pool.Exec(ctx, `
UPDATE funnel_release_monitors SET next_check_at = $4, lease_until = NULL
WHERE environment_id = $1::uuid AND revision = $2::uuid AND lease_until = $3`,
		uuidToPgtype(claim.Report.EnvironmentID), uuidToPgtype(claim.Revision), claim.LeaseUntil, next)
	return err
}

func (s *PgStore) CompleteFunnelReleaseMonitorCheck(ctx context.Context, claim FunnelReleaseMonitorClaim, check FunnelReleaseMonitorCheck) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	env := uuidToPgtype(claim.Report.EnvironmentID)
	var current bool
	err = tx.QueryRow(ctx, `
SELECT true FROM funnel_release_monitors m
JOIN saved_insights si ON si.id = m.report_id
WHERE m.environment_id = $1::uuid AND m.revision = $2::uuid AND m.lease_until = $3 AND m.lease_until > $4
  AND si.updated_at = $5 AND si.kind = 'funnel'
FOR UPDATE OF m FOR SHARE OF si`, env, uuidToPgtype(claim.Revision), claim.LeaseUntil, check.At, claim.Report.UpdatedAt).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	notify := check.Notify
	if o := check.Overlap; o != nil && notify {
		// The monitor row is locked, so no other check can alert meanwhile.
		if err := tx.QueryRow(ctx, `
SELECT NOT EXISTS (
    SELECT 1 FROM funnel_release_monitor_checks c
    JOIN funnel_release_comparison_reviews r ON r.id = c.review_id
    CROSS JOIN LATERAL (SELECT
        COALESCE(r.snapshot #>> '{deployment_comparison,change,started_at}',
                 r.snapshot #>> '{release_comparison,activation,recorded_at}')::timestamptz AS changed_at,
        COALESCE(r.snapshot #>> '{deployment_comparison,observation_until}',
                 r.snapshot #>> '{release_comparison,observation_until}')::timestamptz AS observed_until) a
    WHERE c.environment_id = $1::uuid AND c.monitor_revision = $2::uuid AND c.notify
      AND a.changed_at >= $3 AND a.changed_at < $5 AND a.observed_until > $4)`,
			env, uuidToPgtype(claim.Revision), o.From, o.ChangedAt, o.Until).Scan(&notify); err != nil {
			return false, err
		}
	}
	var reviewID string
	if review := check.Review; review != nil && (notify || check.Overlap == nil) {
		reviewID = review.ID
		snapshot, err := json.Marshal(review)
		if err != nil {
			return false, err
		}
		if review.Kind == api.AnalyticsReviewFunnelDeploymentComparison {
			err = sqlc.New().InsertFunnelDeploymentComparisonReview(ctx, tx, sqlc.InsertFunnelDeploymentComparisonReviewParams{
				ID: uuidToPgtype(review.ID), EnvironmentID: env, ChangeID: uuidToPgtype(review.ChangeID),
				ReportName: review.ReportName, CreatedAt: pgTimestamptzUTC(review.CreatedAt), Snapshot: snapshot,
			})
		} else {
			err = sqlc.New().InsertFunnelReleaseComparisonReview(ctx, tx, sqlc.InsertFunnelReleaseComparisonReviewParams{
				ID: uuidToPgtype(review.ID), EnvironmentID: env, ReleaseID: uuidToPgtype(review.ReleaseID),
				ReportName: review.ReportName, CreatedAt: pgTimestamptzUTC(review.CreatedAt), Snapshot: snapshot,
			})
		}
		if err != nil {
			return false, err
		}
	}
	_, err = tx.Exec(ctx, `
INSERT INTO funnel_release_monitor_checks
  (environment_id, activation_id, monitor_revision, checked_at, review_id, notify)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::uuid, $6)`,
		env, uuidToPgtype(check.ActivationID), uuidToPgtype(claim.Revision), check.At, uuidToPgtype(reviewID), notify)
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, "UPDATE funnel_release_monitors SET next_check_at = $2, lease_until = NULL WHERE environment_id = $1::uuid", env, check.At); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// ClaimFunnelReleaseMonitorNotification durably takes a single dispatch before
// calling a provider. A sender with an ambiguous outcome is never replayed.
func (s *PgStore) ClaimFunnelReleaseMonitorNotification(ctx context.Context, now time.Time) (FunnelReleaseMonitorNotification, error) {
	var notification FunnelReleaseMonitorNotification
	var snapshot []byte
	err := s.pool.QueryRow(ctx, `
WITH next AS (
    SELECT c.environment_id, c.activation_id, c.dispatch_attempts, e.account_id, e.project_id, e.slug,
           m.channel_id, m.threshold, r.snapshot
    FROM funnel_release_monitor_checks c
    JOIN funnel_release_monitors m ON m.environment_id = c.environment_id AND m.revision = c.monitor_revision
    JOIN project_environments e ON e.id = c.environment_id
    JOIN funnel_release_comparison_reviews r ON r.id = c.review_id
    WHERE c.notify AND c.dispatch_started_at IS NULL AND c.review_id IS NOT NULL
      AND (c.dispatch_retry_at IS NULL OR c.dispatch_retry_at <= $1)
    ORDER BY c.checked_at, c.environment_id, c.activation_id LIMIT 1 FOR UPDATE OF c, m SKIP LOCKED
)
UPDATE funnel_release_monitor_checks c SET dispatch_started_at = $1
FROM next WHERE c.environment_id = next.environment_id AND c.activation_id = next.activation_id
RETURNING next.environment_id::text, next.activation_id::text, next.dispatch_attempts,
          next.account_id::text, next.project_id::text, next.slug, next.channel_id::text, next.threshold, next.snapshot`, now).
		Scan(&notification.EnvironmentID, &notification.ActivationID, &notification.Attempts, &notification.AccountID, &notification.ProjectID, &notification.EnvironmentSlug, &notification.ChannelID, &notification.Threshold, &snapshot)
	if err != nil {
		return notification, mapErr(err)
	}
	err = json.Unmarshal(snapshot, &notification.Review)
	return notification, err
}

func (s *PgStore) RetryFunnelReleaseMonitorNotification(ctx context.Context, notice FunnelReleaseMonitorNotification, retryAt time.Time, attempted bool) error {
	attempts := 0
	if attempted {
		attempts = 1
	}
	_, err := s.pool.Exec(ctx, `
UPDATE funnel_release_monitor_checks
SET dispatch_started_at = NULL, dispatch_retry_at = $3, dispatch_attempts = dispatch_attempts + $4
WHERE environment_id = $1::uuid AND activation_id = $2::uuid AND dispatch_started_at IS NOT NULL`,
		uuidToPgtype(notice.EnvironmentID), uuidToPgtype(notice.ActivationID), retryAt.UTC(), attempts)
	return err
}

func (s *PgStore) DropFunnelReleaseMonitorNotification(ctx context.Context, notice FunnelReleaseMonitorNotification) error {
	_, err := s.pool.Exec(ctx, `
UPDATE funnel_release_monitor_checks SET notify = false
WHERE environment_id = $1::uuid AND activation_id = $2::uuid AND dispatch_started_at IS NOT NULL`,
		uuidToPgtype(notice.EnvironmentID), uuidToPgtype(notice.ActivationID))
	return err
}
