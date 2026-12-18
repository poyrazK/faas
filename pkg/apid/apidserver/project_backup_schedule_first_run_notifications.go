package apidserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

const backupScheduleFirstRunEmailAttempts = 6

func (s *server) backupScheduleFirstRunEmailAvailable() bool {
	_, noop := s.mailer.(noopMailer)
	return s.mailer != nil && !noop
}

func (s *server) sweepBackupScheduleFirstRunNotifications(ctx context.Context, store state.ProjectBackupScheduleFirstRunNotificationStore, clock func() time.Time) {
	if !s.backupScheduleFirstRunEmailAvailable() {
		return
	}
	for range 16 {
		claimCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		delivery, err := store.ClaimProjectBackupScheduleFirstRunNotification(claimCtx, clock().UTC())
		cancel()
		if errors.Is(err, state.ErrNotFound) || ctx.Err() != nil {
			return
		}
		if err != nil {
			s.log.Warn("first-run backup email claim failed")
			return
		}
		status := s.deliverBackupScheduleFirstRunNotification(ctx, store, delivery)
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err = store.SettleProjectBackupScheduleFirstRunNotification(settleCtx, delivery, status, clock().UTC())
		cancel()
		if err != nil {
			s.log.Warn("first-run backup email settlement failed")
			return
		}
		if status == api.BackupScheduleNotificationFailed {
			s.log.Warn("first-run backup email delivery exhausted retries", "plan_id", delivery.PlanID.String())
		}
	}
}

func (s *server) deliverBackupScheduleFirstRunNotification(ctx context.Context, store state.ProjectBackupScheduleFirstRunNotificationStore,
	delivery state.ProjectBackupScheduleFirstRunNotificationDelivery) api.BackupScheduleFirstRunNotificationStatus {
	if delivery.Attempts > backupScheduleFirstRunEmailAttempts {
		return api.BackupScheduleNotificationFailed
	}
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	notice, err := store.ReadProjectBackupScheduleFirstRunNotification(sendCtx, delivery)
	if errors.Is(err, state.ErrNotFound) {
		return api.BackupScheduleNotificationSkipped
	}
	if err == nil {
		email, canRecheck := s.backupScheduleFirstRunRecipient(notice)
		if email == "" {
			return api.BackupScheduleNotificationSkipped
		}
		err = s.sendBackupScheduleFirstRunEmail(sendCtx, notice, email, canRecheck)
	}
	if err == nil {
		return api.BackupScheduleNotificationSent
	}
	if delivery.Attempts >= backupScheduleFirstRunEmailAttempts {
		return api.BackupScheduleNotificationFailed
	}
	return api.BackupScheduleNotificationQueued
}

func (s *server) backupScheduleFirstRunRecipient(notice state.ProjectBackupScheduleFirstRunNotice) (email string, canRecheck bool) {
	var subject platformflags.Subject
	if notice.OrganizationSlug != "" {
		subject.OrgID = notice.OrganizationID
	}
	for _, candidate := range notice.Subjects {
		if candidate.OwnerEmail == "" {
			continue
		}
		if email == "" {
			email = candidate.OwnerEmail
		}
		subject.AccountID, subject.Plan = candidate.AccountID, candidate.Plan
		if s.nativePostgresOperationsEnabled(subject) {
			return candidate.OwnerEmail, true
		}
	}
	return email, false
}

func (s *server) sendBackupScheduleFirstRunEmail(ctx context.Context, notice state.ProjectBackupScheduleFirstRunNotice, email string, canRecheck bool) error {
	run := notice.Run
	var body strings.Builder
	_, _ = fmt.Fprintf(&body, "First scheduled PostgreSQL backup for %s/%s\n\nHeadroom gate: %s\nFirst-run status: %s\nRequired headroom: %d seconds\n",
		run.Project, run.Database, run.GateOutcome(), run.Status, run.MinimumHeadroomSeconds)
	if run.ErrorCode != "" {
		_, _ = fmt.Fprintf(&body, "Reason: %s\n", run.ErrorCode)
	}
	for _, environment := range run.Environments {
		if environment.EnvironmentID == run.LimitingEnvironmentID && run.MinimumActualHeadroomSeconds != nil {
			_, _ = fmt.Fprintf(&body, "Limiting environment: %s\nMeasured headroom: %.3f seconds\n", environment.Environment, *run.MinimumActualHeadroomSeconds)
			break
		}
	}
	if canRecheck {
		command := []string{"gregale"}
		if notice.OrganizationSlug != "" {
			command = append(command, "--org", notice.OrganizationSlug)
		}
		command = append(command, "postgres", "backup-schedule", run.DatabaseID, "--project", run.Project, "--check-plan", run.PlanID, "--json")
		_, _ = fmt.Fprintf(&body, "\nCheck the reviewed plan in Gregale\n%s\n", strings.Join(command, " "))
	}
	subject := fmt.Sprintf("PostgreSQL first backup %s for %s/%s", run.GateOutcome(), run.Project, run.Database)
	return s.sendPostgresRecoveryEmail(ctx, run.PlanID, email, subject, body.String())
}
