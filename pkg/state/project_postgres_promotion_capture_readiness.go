package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type PostgresPromotionCaptureEvidence struct {
	Policy               api.PostgresPromotionQueryCapturePolicy
	BindingReady         bool
	DatabaseReady        bool
	SupportedDatabase    bool
	QueryInsightsEnabled bool
	Samples              api.PostgresPromotionCaptureSamples
	WebhookReady         bool
	Delivery             *api.PostgresPromotionCaptureDeliveryEvidence
}

type PostgresPromotionCaptureReadinessReader interface {
	PostgresPromotionCaptureEvidence(context.Context, ProjectEnvironment, string, time.Time) (PostgresPromotionCaptureEvidence, error)
}

func (s *PgStore) PostgresPromotionCaptureEvidence(ctx context.Context, env ProjectEnvironment, orgID string, now time.Time) (PostgresPromotionCaptureEvidence, error) {
	out := PostgresPromotionCaptureEvidence{Policy: api.PostgresPromotionQueryCapturePolicy{EnvironmentID: env.ID}}
	out.Samples.From, out.Samples.Until = now.Add(-api.PostgresPromotionQueryWindow), now
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New()
		environment, project, org := mustPgUUID(env.ID), mustPgUUID(env.ProjectID), mustPgUUID(orgID)
		row, err := q.ReadPostgresPromotionCaptureReadiness(ctx, tx, sqlc.ReadPostgresPromotionCaptureReadinessParams{
			EnvironmentID: environment, ProjectID: project, AccountID: mustPgUUID(env.AccountID), OrgID: org,
			WindowStart: pgTime(out.Samples.From), CheckedAt: pgTime(now),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out.Policy.BindingID, out.Policy.DatabaseID, out.Policy.AppID = row.BindingID.String(), row.DatabaseID.String(), row.AppID.String()
		out.Policy.EnabledAt = timestamptzToTimePtr(row.EnabledAt)
		out.BindingReady, out.DatabaseReady, out.SupportedDatabase = row.BindingReady, row.DatabaseReady, row.SupportedDatabase
		out.QueryInsightsEnabled = row.QueryInsightsEnabled
		out.Samples.LastSampleAt, out.Samples.ObservedThrough = timestamptzToTimePtr(row.SampledAt), timestamptzToTimePtr(row.SamplesObservedThrough)
		out.Samples.ObservedSeconds, out.Samples.ObservedBoots = row.ObservedSeconds, row.ObservedBoots
		if !row.WebhookID.Valid {
			return nil
		}
		out.Policy.RegressionAlert = &api.PostgresPromotionQueryAlertPolicy{
			WebhookID: row.WebhookID.String(), MinLatencyIncreasePercent: int(row.MinPercent), MinAddedExecutionMSPerMinute: int(row.MinAddedMs),
		}
		if row.AppID.Valid && row.ReceiverAppID == row.AppID {
			receiver, err := q.GetProjectBackupScheduleFirstRunWebhookReceiver(ctx, tx, sqlc.GetProjectBackupScheduleFirstRunWebhookReceiverParams{
				AppID: row.AppID, WebhookID: row.WebhookID, ProjectID: project, OrganizationID: org,
				ReceiverSha256: row.ReceiverSha256, EventType: api.PostgresPromotionQueryRegressionWebhookEvent,
			})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			limits, supported := api.LimitsFor(api.Plan(receiver.AccountPlan))
			out.WebhookReady = err == nil && supported && limits.WebhookPerApp > 0
		}
		out.Delivery, err = promotionQueryAlertDeliveryEvidence(ctx, tx, sqlc.LatestPostgresPromotionQueryAlertConfirmationParams{
			Revision: row.Revision, WebhookID: row.WebhookID, AppID: row.ReceiverAppID, EventType: api.PostgresPromotionQueryRegressionWebhookEvent,
			EnvironmentID: environment, OrgID: org, CheckedAt: pgTime(now),
		})
		return err
	})
	return out, mapErr(err)
}

func promotionQueryAlertDeliveryEvidence(ctx context.Context, db sqlc.DBTX, params sqlc.LatestPostgresPromotionQueryAlertConfirmationParams) (*api.PostgresPromotionCaptureDeliveryEvidence, error) {
	row, err := sqlc.New().LatestPostgresPromotionQueryAlertConfirmation(ctx, db, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return &api.PostgresPromotionCaptureDeliveryEvidence{Status: "no_retained_confirmation"}, nil
	}
	if err != nil {
		return nil, err
	}
	return &api.PostgresPromotionCaptureDeliveryEvidence{
		Status: "confirmed", DeliveryID: row.DeliveryID.String(), PromotionID: row.PromotionID.String(),
		DeliveredAt: timestamptzToTimePtr(row.DeliveredAt),
	}, nil
}

var _ PostgresPromotionCaptureReadinessReader = (*PgStore)(nil)
