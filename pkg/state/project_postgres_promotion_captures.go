package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectPostgresPromotionCaptureJob struct {
	api.PostgresPromotionQueryCaptureMetadata
	AccountID, ProjectID, Project, Environment                       string
	BindingID, DatabaseAccountID, OrganizationID, ProviderResourceID string
}

type ProjectPostgresPromotionCaptureStore interface {
	PostgresPromotionCapturePolicy(context.Context, string, string) (api.PostgresPromotionQueryCapturePolicy, error)
	SetPostgresPromotionCapturePolicy(context.Context, ProjectEnvironment, string, string, *PostgresPromotionQueryAlertTarget) (api.PostgresPromotionQueryCapturePolicy, error)
	PostgresPromotionCapture(context.Context, string, string) (*api.PostgresPromotionQueryCapture, error)
	ClaimPostgresPromotionCapture(context.Context, string) (*ProjectPostgresPromotionCaptureJob, error)
	PostgresPromotionCaptureBindingCurrent(context.Context, ProjectPostgresPromotionCaptureJob) (bool, error)
	FinishPostgresPromotionCapture(context.Context, string, string, api.PostgresPromotionQueryImpact) error
	RelayPostgresPromotionQueryAlert(context.Context, time.Time) error
	PrunePostgresPromotionCaptures(context.Context) error
}

func (s *PgStore) PostgresPromotionCapturePolicy(ctx context.Context, environmentID, orgID string) (api.PostgresPromotionQueryCapturePolicy, error) {
	return readPostgresPromotionCapturePolicy(ctx, s.pool, environmentID, orgID)
}

func readPostgresPromotionCapturePolicy(ctx context.Context, db sqlc.DBTX, environmentID, orgID string) (api.PostgresPromotionQueryCapturePolicy, error) {
	out := api.PostgresPromotionQueryCapturePolicy{EnvironmentID: environmentID}
	row, err := sqlc.New().ReadPostgresPromotionCapturePolicy(ctx, db, sqlc.ReadPostgresPromotionCapturePolicyParams{
		EnvironmentID: mustPgUUID(environmentID), OrgID: mustPgUUID(orgID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, mapErr(err)
	}
	out.BindingID, out.DatabaseID, out.AppID = row.BindingID, row.DatabaseID, row.AppID
	out.EnabledAt = &row.EnabledAt.Time
	if row.WebhookID != "" {
		out.RegressionAlert = &api.PostgresPromotionQueryAlertPolicy{
			WebhookID: row.WebhookID, MinLatencyIncreasePercent: int(row.MinPercent), MinAddedExecutionMSPerMinute: int(row.MinAddedMs),
		}
	}
	return out, nil
}

func (s *PgStore) SetPostgresPromotionCapturePolicy(ctx context.Context, environment ProjectEnvironment, orgID, bindingID string, alert *PostgresPromotionQueryAlertTarget) (api.PostgresPromotionQueryCapturePolicy, error) {
	out := api.PostgresPromotionQueryCapturePolicy{EnvironmentID: environment.ID}
	q := sqlc.New()
	env, org := mustPgUUID(environment.ID), mustPgUUID(orgID)
	if bindingID == "" {
		err := q.DeletePostgresPromotionCapturePolicy(ctx, s.pool, sqlc.DeletePostgresPromotionCapturePolicyParams{EnvironmentID: env, OrgID: org})
		return out, mapErr(err)
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		appID, err := q.SavePostgresPromotionCapturePolicy(ctx, tx, sqlc.SavePostgresPromotionCapturePolicyParams{
			EnvironmentID: env, ProjectID: mustPgUUID(environment.ProjectID), AccountID: mustPgUUID(environment.AccountID),
			OrgID: org, BindingID: mustPgUUID(bindingID),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if err = setPostgresPromotionQueryAlertPolicy(ctx, tx, environment, orgID, bindingID, appID.String(), alert); err != nil {
			return err
		}
		out, err = readPostgresPromotionCapturePolicy(ctx, tx, environment.ID, orgID)
		return err
	})
	return out, mapErr(err)
}

func (s *PgStore) PostgresPromotionCapture(ctx context.Context, promotionID, orgID string) (*api.PostgresPromotionQueryCapture, error) {
	row, err := sqlc.New().ReadPostgresPromotionCapture(ctx, s.pool, sqlc.ReadPostgresPromotionCaptureParams{
		PromotionID: mustPgUUID(promotionID), OrgID: mustPgUUID(orgID),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	capture := api.PostgresPromotionQueryCapture{PostgresPromotionQueryCaptureMetadata: api.PostgresPromotionQueryCaptureMetadata{
		PromotionID: row.PromotionID, EnvironmentID: row.EnvironmentID, DatabaseID: row.DatabaseID, AppID: row.AppID,
		PreviousReleaseID: row.PreviousReleaseID, TargetReleaseID: row.TargetReleaseID, ReadyAt: row.ReadyAt.Time,
		ExpiresAt: row.ExpiresAt.Time, Status: "pending",
	}}
	capture.RegressionNotification = postgresPromotionQueryNotification(
		row.PromotionID, row.AlertStatus, row.NotificationCode, row.DeliveryID, row.DeliveryStatus, row.DeliveryAttempt)
	if row.CapturedAt.Valid {
		capture.CapturedAt = &row.CapturedAt.Time
	}
	if row.Result != nil {
		if err := json.Unmarshal(row.Result, &capture.Result); err != nil {
			return nil, err
		}
		capture.Status = "insufficient_evidence"
		if capture.Result.Status == "compared" {
			capture.Status = "captured"
		}
	}
	return &capture, nil
}

func (s *PgStore) ClaimPostgresPromotionCapture(ctx context.Context, lease string) (*ProjectPostgresPromotionCaptureJob, error) {
	var job ProjectPostgresPromotionCaptureJob
	err := s.pool.QueryRow(WithBackgroundWork(ctx), `
		WITH picked AS (
			SELECT promotion_id FROM project_postgres_promotion_captures
			WHERE captured_at IS NULL AND next_attempt_at <= clock_timestamp() AND expires_at > clock_timestamp()
			ORDER BY next_attempt_at, promotion_id
			FOR UPDATE SKIP LOCKED LIMIT 1
		)
		UPDATE project_postgres_promotion_captures c
		SET next_attempt_at = clock_timestamp() + interval '2 minutes', lease_token = $1
		FROM picked JOIN project_environment_promotions p ON p.id = picked.promotion_id
		WHERE c.promotion_id = picked.promotion_id
		RETURNING c.promotion_id::text, c.environment_id::text, c.database_id::text, c.app_id::text,
		          c.previous_release_id::text, c.target_release_id::text, c.ready_at, c.expires_at,
		          p.account_id::text, p.project_id::text, p.project_slug, p.to_environment,
		          c.binding_id::text, c.database_account_id::text, c.org_id::text, c.provider_resource_id
	`, lease).Scan(&job.PromotionID, &job.EnvironmentID, &job.DatabaseID, &job.AppID,
		&job.PreviousReleaseID, &job.TargetReleaseID, &job.ReadyAt, &job.ExpiresAt,
		&job.AccountID, &job.ProjectID, &job.Project, &job.Environment, &job.BindingID,
		&job.DatabaseAccountID, &job.OrganizationID, &job.ProviderResourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &job, mapErr(err)
}

func (s *PgStore) PostgresPromotionCaptureBindingCurrent(ctx context.Context, job ProjectPostgresPromotionCaptureJob) (bool, error) {
	var current bool
	err := s.pool.QueryRow(WithBackgroundWork(ctx), `
		SELECT EXISTS (
			SELECT 1 FROM managed_postgres_bindings b
			JOIN managed_postgres_databases d ON d.id = b.database_id AND d.account_id = b.database_account_id
			JOIN apps a ON a.id = b.app_id
			JOIN project_environments e ON e.project_id = a.project_id AND e.slug = b.scope
			WHERE b.id = $1 AND b.app_id = $2 AND d.id = $3 AND d.org_id = $4 AND d.account_id = $5
			  AND d.provider_resource_id = $6 AND e.id = $7
			  AND a.deleted_at IS NULL AND b.deleted_at IS NULL AND d.deleted_at IS NULL
		)
	`, job.BindingID, job.AppID, job.DatabaseID, job.OrganizationID, job.DatabaseAccountID,
		job.ProviderResourceID, job.EnvironmentID).Scan(&current)
	return current, mapErr(err)
}

func (s *PgStore) FinishPostgresPromotionCapture(ctx context.Context, promotionID, lease string, result api.PostgresPromotionQueryImpact) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	ctx = WithBackgroundWork(ctx)
	q := sqlc.New()
	promotion := mustPgUUID(promotionID)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		policy, err := q.SavePostgresPromotionCapture(ctx, tx, sqlc.SavePostgresPromotionCaptureParams{
			PromotionID: promotion, LeaseToken: mustPgUUID(lease), Result: raw,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := savePostgresPromotionTimeline(ctx, tx, promotion, policy); err != nil {
			return err
		}
		if !policy.Revision.Valid {
			return nil
		}
		status, code := postgresPromotionQueryAlertDecision(result, int(policy.MinPercent), int(policy.MinAddedMs))
		return q.RecordPostgresPromotionQueryAlert(ctx, tx, sqlc.RecordPostgresPromotionQueryAlertParams{
			PromotionID: promotion, PolicyRevision: policy.Revision, Status: status, Code: code,
		})
	})
	return mapErr(err)
}

func (s *PgStore) PrunePostgresPromotionCaptures(ctx context.Context) error {
	_, err := s.pool.Exec(WithBackgroundWork(ctx), `
		DELETE FROM project_postgres_promotion_captures WHERE promotion_id IN (
			SELECT promotion_id FROM project_postgres_promotion_captures WHERE expires_at <= clock_timestamp()
			ORDER BY expires_at LIMIT 500 FOR UPDATE SKIP LOCKED
		)
	`)
	return mapErr(err)
}

var _ ProjectPostgresPromotionCaptureStore = (*PgStore)(nil)
