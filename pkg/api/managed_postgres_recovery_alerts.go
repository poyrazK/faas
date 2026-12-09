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
}

type ManagedPostgresRecoveryAlert struct {
	AlertID       string                         `json:"alert_id"`
	Condition     string                         `json:"condition"`
	Code          string                         `json:"code"`
	NextAction    string                         `json:"next_action"`
	RunID         string                         `json:"run_id,omitempty"`
	ArchiveID     string                         `json:"archive_id,omitempty"`
	Action        *ManagedPostgresRecoveryAction `json:"action,omitempty"`
	LastSuccessAt *time.Time                     `json:"last_success_at,omitempty"`
	OpenedAt      time.Time                      `json:"opened_at"`
	ResolvedAt    *time.Time                     `json:"resolved_at,omitempty"`
	Resolution    string                         `json:"resolution,omitempty"`
	EmailStatus   string                         `json:"email_status"`
}

// BackupReadAction returns a read-only command for a portable backup alert.
func (a ManagedPostgresRecoveryAlert) BackupReadAction(database, organization string) *ManagedPostgresRecoveryAction {
	if a.ArchiveID == "" {
		return nil
	}
	return portableBackupReadAction(database, organization, a.RunID)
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
		org, ok := backupReadActionOrganization(a.Action, organization)
		if !ok || !sameBackupReadAction(a.BackupReadAction(database, org), a.Action) {
			return false
		}
	}
	return true
}

func (c *Client) GetManagedPostgresRecoveryAlerts(ctx context.Context, organization, databaseID string) (ManagedPostgresRecoveryAlerts, error) {
	return c.managedPostgresRecoveryAlerts(ctx, http.MethodGet, organization, databaseID, nil)
}

func (c *Client) SetManagedPostgresRecoveryAlerts(ctx context.Context, organization, databaseID string, req ManagedPostgresRecoveryAlertPolicy) (ManagedPostgresRecoveryAlerts, error) {
	return c.managedPostgresRecoveryAlerts(ctx, http.MethodPut, organization, databaseID, req)
}

func (c *Client) DisableManagedPostgresRecoveryAlerts(ctx context.Context, organization, databaseID string) (ManagedPostgresRecoveryAlerts, error) {
	return c.managedPostgresRecoveryAlerts(ctx, http.MethodDelete, organization, databaseID, nil)
}

func (c *Client) managedPostgresRecoveryAlerts(ctx context.Context, method, organization, databaseID string, req any) (ManagedPostgresRecoveryAlerts, error) {
	var view ManagedPostgresRecoveryAlerts
	err := c.do(ctx, method, managedPostgresRestoreDrillPath(organization, databaseID)+"/alerts", req, &view)
	if err == nil && !validRecoveryAlertActions(view.Alerts, databaseID, organization) {
		return ManagedPostgresRecoveryAlerts{}, ErrValidation("portable backup alert did not match the requested database")
	}
	return view, err
}
