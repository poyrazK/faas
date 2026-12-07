package state

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ProjectBackupScheduleFirstRunNotificationDelivery struct {
	PlanID   pgtype.UUID
	Lease    pgtype.UUID
	Attempts int16
}

type ProjectBackupScheduleFirstRunNotice struct {
	Run              api.ProjectBackupScheduleFirstRun
	OrganizationSlug string
	OwnerEmail       string
}

type ProjectBackupScheduleFirstRunNotificationStore interface {
	ClaimProjectBackupScheduleFirstRunNotification(context.Context, time.Time) (ProjectBackupScheduleFirstRunNotificationDelivery, error)
	ReadProjectBackupScheduleFirstRunNotification(context.Context, ProjectBackupScheduleFirstRunNotificationDelivery) (ProjectBackupScheduleFirstRunNotice, error)
	SettleProjectBackupScheduleFirstRunNotification(context.Context, ProjectBackupScheduleFirstRunNotificationDelivery, api.BackupScheduleFirstRunNotificationStatus, time.Time) error
}

func (s *PgStore) ClaimProjectBackupScheduleFirstRunNotification(ctx context.Context, now time.Time) (ProjectBackupScheduleFirstRunNotificationDelivery, error) {
	lease := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	row, err := sqlc.New().ClaimProjectBackupScheduleFirstRunNotification(ctx, s.pool, sqlc.ClaimProjectBackupScheduleFirstRunNotificationParams{
		NowAt: pgtype.Timestamptz{Time: now, Valid: true}, Lease: lease,
	})
	return ProjectBackupScheduleFirstRunNotificationDelivery{PlanID: row.PlanID, Lease: lease, Attempts: row.Attempts}, mapErr(err)
}

func (s *PgStore) ReadProjectBackupScheduleFirstRunNotification(ctx context.Context, delivery ProjectBackupScheduleFirstRunNotificationDelivery) (ProjectBackupScheduleFirstRunNotice, error) {
	var notice ProjectBackupScheduleFirstRunNotice
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		recipient, err := sqlc.New().GetProjectBackupScheduleFirstRunNotificationRecipient(ctx, tx, sqlc.GetProjectBackupScheduleFirstRunNotificationRecipientParams{
			PlanID: delivery.PlanID, Lease: delivery.Lease,
		})
		if err != nil {
			return mapErr(err)
		}
		run, err := readProjectBackupScheduleFirstRun(ctx, tx, recipient.OwnerID, recipient.OrganizationID.String(), recipient.ProjectID.String(), delivery.PlanID.String())
		if err != nil {
			return err
		}
		if !run.Done() || recipient.Email == "" {
			return ErrNotFound
		}
		run.Project = recipient.ProjectSlug
		notice = ProjectBackupScheduleFirstRunNotice{Run: run, OwnerEmail: recipient.Email, OrganizationSlug: recipient.OrganizationSlug}
		return nil
	})
	return notice, err
}

func (s *PgStore) SettleProjectBackupScheduleFirstRunNotification(ctx context.Context, delivery ProjectBackupScheduleFirstRunNotificationDelivery,
	status api.BackupScheduleFirstRunNotificationStatus, now time.Time) error {
	return sqlc.New().SettleProjectBackupScheduleFirstRunNotification(ctx, s.pool, sqlc.SettleProjectBackupScheduleFirstRunNotificationParams{
		PlanID: delivery.PlanID, Lease: delivery.Lease, Status: string(status), NowAt: pgtype.Timestamptz{Time: now, Valid: true},
	})
}
