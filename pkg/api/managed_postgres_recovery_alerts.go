package api

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"
)

const (
	ManagedPostgresRecoveryAlertMinAgeSeconds     = 5 * 60
	ManagedPostgresRecoveryAlertMaxAgeSeconds     = 30 * 24 * 60 * 60
	ManagedPostgresRecoveryAlertMinBlockedSeconds = 60
	ManagedPostgresRecoveryAlertMaxBlockedSeconds = 24 * 60 * 60
)

type ManagedPostgresRecoveryAlertPolicy struct {
	MaxAgeSeconds       int `json:"max_age_seconds"`
	BlockedAfterSeconds int `json:"blocked_after_seconds"`
	// Omitted preserves the policy, zero disables portable backup alerts.
	BackupGraceSeconds *int `json:"backup_grace_seconds,omitempty"`
	// Omitted preserves the evidence mode. False selects general drill evidence.
	RequireScheduledChecks *bool `json:"require_scheduled_checks,omitempty"`
}

type ManagedPostgresRecoveryAlert struct {
	AlertID          string                         `json:"alert_id"`
	Condition        string                         `json:"condition"`
	Code             string                         `json:"code"`
	NextAction       string                         `json:"next_action"`
	RunID            string                         `json:"run_id,omitempty"`
	ArchiveID        string                         `json:"archive_id,omitempty"`
	ScheduledChecks  bool                           `json:"scheduled_checks,omitempty"`
	ScheduleRevision string                         `json:"schedule_revision,omitempty"`
	FailedCheckNames []string                       `json:"failed_check_names,omitempty"`
	Action           *ManagedPostgresRecoveryAction `json:"action,omitempty"`
	ScheduledAction  *ManagedPostgresRecoveryAction `json:"scheduled_action,omitempty"`
	LastSuccessAt    *time.Time                     `json:"last_success_at,omitempty"`
	OpenedAt         time.Time                      `json:"opened_at"`
	ResolvedAt       *time.Time                     `json:"resolved_at,omitempty"`
	Resolution       string                         `json:"resolution,omitempty"`
	EmailStatus      string                         `json:"email_status"`
}

// BackupReadAction returns a read-only command for a portable backup alert.
func (a ManagedPostgresRecoveryAlert) BackupReadAction(database, organization string) *ManagedPostgresRecoveryAction {
	if a.ArchiveID == "" {
		return nil
	}
	return portableBackupReadAction(database, organization, a.RunID)
}

// FollowUpAction returns the command an operator can use to inspect or update the evidence.
func (a ManagedPostgresRecoveryAlert) FollowUpAction(database, organization string) *ManagedPostgresRecoveryAction {
	if !a.ScheduledChecks {
		return a.BackupReadAction(database, organization)
	}
	args := []string{"gregale"}
	if organization != "" {
		args = append(args, "--org", organization)
	}
	args = append(args, "postgres", "drill")
	action := &ManagedPostgresRecoveryAction{DatabaseID: database}
	switch {
	case a.Condition == "failed" && a.RunID != "":
		action.Code, action.RunID = "inspect_restore_drill_run", a.RunID
		args = append(args, "status", database, a.RunID)
	case a.Condition == "stale" && a.ScheduleRevision != "":
		action.Code = "run_restore_drill_schedule"
		args = append(args, "schedule", "run-now", database, "--schedule-revision", a.ScheduleRevision, "--wait")
	default:
		action.Code = "inspect_restore_drill_schedule"
		args = append(args, "schedule", "status", database)
	}
	action.CommandArgs = append(args, "--json")
	return action
}

type ManagedPostgresRecoveryAlerts struct {
	DatabaseID string                              `json:"database_id"`
	Policy     *ManagedPostgresRecoveryAlertPolicy `json:"policy,omitempty"`
	Alerts     []ManagedPostgresRecoveryAlert      `json:"alerts"`
}

func validRecoveryAlertActions(alerts []ManagedPostgresRecoveryAlert, database, organization string) bool {
	for _, a := range alerts {
		if a.ArchiveID != "" {
			archive, archiveErr := uuid.Parse(a.ArchiveID)
			run, runErr := uuid.Parse(a.RunID)
			if archiveErr != nil || archive == uuid.Nil || a.RunID != "" && (runErr != nil || run == uuid.Nil) {
				return false
			}
		}
		if a.ScheduledChecks {
			if a.ArchiveID != "" || len(a.FailedCheckNames) > ManagedPostgresRestoreDrillMaxChecks ||
				len(a.FailedCheckNames) != 0 && (a.Condition != "failed" || a.ScheduleRevision == "") {
				return false
			}
			for _, value := range []string{a.ScheduleRevision, a.RunID} {
				if value != "" {
					id, err := uuid.Parse(value)
					if err != nil || id == uuid.Nil || id.String() != value {
						return false
					}
				}
			}
			for _, name := range a.FailedCheckNames {
				if !postgresRestoreDrillCheckName.MatchString(name) {
					return false
				}
			}
		} else if a.ScheduleRevision != "" || len(a.FailedCheckNames) != 0 {
			return false
		}
		org, ok := backupReadActionOrganization(a.Action, organization)
		if !ok || !sameBackupReadAction(a.BackupReadAction(database, org), a.Action) {
			return false
		}
		if a.ScheduledChecks {
			org, ok := backupReadActionOrganization(a.ScheduledAction, organization)
			if !ok || !sameBackupReadAction(a.FollowUpAction(database, org), a.ScheduledAction) {
				return false
			}
		} else if a.ScheduledAction != nil {
			return false
		}
	}
	return true
}

func (c *Client) GetManagedPostgresRecoveryAlerts(ctx context.Context, organization, databaseID string) (ManagedPostgresRecoveryAlerts, error) {
	return c.managedPostgresRecoveryAlerts(ctx, http.MethodGet, organization, databaseID, nil)
}

func (c *Client) SetManagedPostgresRecoveryAlerts(ctx context.Context, organization, databaseID string, req ManagedPostgresRecoveryAlertPolicy) (ManagedPostgresRecoveryAlerts, error) {
	out, err := c.managedPostgresRecoveryAlerts(ctx, http.MethodPut, organization, databaseID, req)
	if err != nil || req.RequireScheduledChecks == nil {
		return out, err
	}
	if out.Policy == nil || (*req.RequireScheduledChecks != (out.Policy.RequireScheduledChecks != nil && *out.Policy.RequireScheduledChecks)) {
		return ManagedPostgresRecoveryAlerts{}, ErrValidation("the alert policy did not confirm the requested evidence mode")
	}
	return out, nil
}

func (c *Client) DisableManagedPostgresRecoveryAlerts(ctx context.Context, organization, databaseID string) (ManagedPostgresRecoveryAlerts, error) {
	return c.managedPostgresRecoveryAlerts(ctx, http.MethodDelete, organization, databaseID, nil)
}

func (c *Client) managedPostgresRecoveryAlerts(ctx context.Context, method, organization, databaseID string, req any) (ManagedPostgresRecoveryAlerts, error) {
	var view ManagedPostgresRecoveryAlerts
	err := c.do(ctx, method, managedPostgresRestoreDrillPath(organization, databaseID)+"/alerts", req, &view)
	if err == nil && !validRecoveryAlertActions(view.Alerts, databaseID, organization) {
		return ManagedPostgresRecoveryAlerts{}, ErrValidation("recovery alert follow-up did not match the requested database")
	}
	return view, err
}
