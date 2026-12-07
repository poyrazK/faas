package apidserver

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) runManagedPostgresRecoveryAlerts(ctx context.Context) {
	if s.managedPostgres == nil {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var pruneAfter time.Time
	environmentAlerts, _ := s.store.(state.ProjectEnvironmentBackupAlertStore)
	firstRunNotifications, _ := s.store.(state.ProjectBackupScheduleFirstRunNotificationStore)
	firstRunWebhooks, _ := s.store.(state.ProjectBackupScheduleFirstRunWebhookStore)
	for ctx.Err() == nil {
		if err := s.managedPostgres.EvaluateRecoveryAlerts(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("managed postgres recovery alert evaluation failed")
		}
		if s.mailer != nil {
			if err := s.managedPostgres.DeliverRecoveryAlerts(ctx, s.sendManagedPostgresRecoveryAlert); err != nil && ctx.Err() == nil {
				s.log.Warn("managed postgres recovery alert delivery failed")
			}
		}
		now := time.Now().UTC()
		if environmentAlerts != nil && ctx.Err() == nil {
			s.sweepEnvironmentBackupAlerts(ctx, environmentAlerts, time.Now)
		}
		if firstRunNotifications != nil && ctx.Err() == nil {
			s.sweepBackupScheduleFirstRunNotifications(ctx, firstRunNotifications, time.Now)
		}
		if firstRunWebhooks != nil && ctx.Err() == nil {
			s.sweepBackupScheduleFirstRunWebhooks(ctx, firstRunWebhooks)
		}
		if now.After(pruneAfter) && ctx.Err() == nil {
			pruneAfter = now.Add(time.Hour)
			if environmentAlerts != nil {
				pruneCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				if err := environmentAlerts.PruneProjectEnvironmentBackupAlerts(pruneCtx, now); err != nil && ctx.Err() == nil {
					s.log.Warn("project environment backup alert cleanup failed")
				}
				cancel()
			}
			if err := s.managedPostgres.PruneRecoveryAlerts(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("managed postgres recovery alert cleanup failed")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) sendManagedPostgresRecoveryAlert(ctx context.Context, notice managedpostgres.RecoveryAlertNotice) error {
	command := "gregale"
	if notice.Organization != "" {
		command += " --org " + notice.Organization
	}
	command += " postgres "
	var title, action string
	switch notice.Condition {
	case "failed":
		title = "Restore drill failed"
		action = "restore-drill-status " + notice.DatabaseID + " " + notice.RunID
	case "backup_failed":
		title = "Portable backup verification failed"
	case "backup_overdue":
		title = "Portable backup verification overdue"
	case "backup_cleanup_stalled":
		title = "Portable backup cleanup stalled"
	case "blocked":
		title = "Restore drill schedule blocked"
		action = "restore-drill-schedule status " + notice.DatabaseID
	default:
		title = "Restore evidence needs a fresh check"
		action = "restore-drill-plan " + notice.DatabaseID
	}
	lastPass := "No passing drill is recorded for the current source."
	if notice.LastSuccessAt != nil {
		lastPass = "Last passing drill: " + notice.LastSuccessAt.UTC().Format(time.RFC3339)
	}
	if followUp := notice.BackupReadAction(notice.DatabaseID, notice.Organization); followUp != nil {
		command, action = strings.Join(followUp.CommandArgs, " "), ""
		lastPass = "No passing portable backup verification is recorded."
		if notice.LastSuccessAt != nil {
			lastPass = "Last passing portable backup verification: " + notice.LastSuccessAt.UTC().Format(time.RFC3339)
		}
		lastPass = "Archive: " + notice.ArchiveID + "\n" + lastPass
	}
	body := fmt.Sprintf("%s for PostgreSQL database %s.\n\nReason: %s\n%s\n\nReview in Gregale:\n%s%s",
		title, notice.DatabaseName, notice.Code, lastPass, command, action)
	return s.sendPostgresRecoveryEmail(ctx, notice.AlertID, notice.Email, title+" for "+notice.DatabaseName, body)
}

func (s *server) sendPostgresRecoveryEmail(ctx context.Context, alertID, email, subject, body string) error {
	address := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return s.mailer.Send(ctx, Message{To: []string{email}, Subject: subject,
		TextBody: body, MessageID: fmt.Sprintf("postgres-recovery:%s:%x", alertID, address[:16])})
}
