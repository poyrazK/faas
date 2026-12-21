package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ManagedPostgresBackupCheck is the server's verdict on the current delivery.
// LastPassed may describe an earlier archive.
type ManagedPostgresBackupCheck struct {
	DatabaseID        string                             `json:"database_id"`
	Passed            bool                               `json:"passed"`
	Status            string                             `json:"status"`
	Code              string                             `json:"code"`
	Detail            string                             `json:"detail"`
	EvaluatedAt       time.Time                          `json:"evaluated_at"`
	MaxAgeSeconds     float64                            `json:"max_age_seconds"`
	LatestArchiveID   string                             `json:"latest_archive_id,omitempty"`
	LastDeliveredAt   *time.Time                         `json:"last_delivered_at,omitempty"`
	CapturedAt        *time.Time                         `json:"captured_at,omitempty"`
	CheckedAt         *time.Time                         `json:"checked_at,omitempty"`
	ArchiveAgeSeconds *float64                           `json:"archive_age_seconds,omitempty"`
	LatestRun         *ManagedPostgresBackupVerification `json:"latest_run,omitempty"`
	LastPassed        *ManagedPostgresBackupVerification `json:"last_passed,omitempty"`
	Action            *ManagedPostgresRecoveryAction     `json:"action,omitempty"`
}

// ReadOnlyAction threads the check's database and current run into a status read.
func (c ManagedPostgresBackupCheck) ReadOnlyAction(organization string) *ManagedPostgresRecoveryAction {
	if c.Passed {
		return nil
	}
	var runID string
	switch c.Status {
	case "pending", "cleanup_pending", "failed":
		if c.matchesDelivery(c.LatestRun) && (c.Status != "pending" || !c.LatestRun.Done()) {
			runID = c.LatestRun.RunID
		}
	}
	return portableBackupReadAction(c.DatabaseID, organization, runID)
}

func (c ManagedPostgresBackupCheck) matchesDelivery(receipt *ManagedPostgresBackupVerification) bool {
	return receipt != nil && c.LastDeliveredAt != nil && c.LatestArchiveID != "" &&
		strings.EqualFold(receipt.DatabaseID, c.DatabaseID) && receipt.ArchiveID == c.LatestArchiveID &&
		c.LastDeliveredAt.Equal(receipt.DeliveredAt)
}

func (c ManagedPostgresBackupCheck) validFor(databaseID, organization string, maxAge time.Duration) bool {
	if !strings.EqualFold(c.DatabaseID, databaseID) || c.EvaluatedAt.IsZero() || c.MaxAgeSeconds != maxAge.Seconds() ||
		c.Code == "" || c.Detail == "" || c.Passed != (c.Status == "passed") {
		return false
	}
	for _, receipt := range []*ManagedPostgresBackupVerification{c.LatestRun, c.LastPassed} {
		if receipt == nil {
			continue
		}
		runID, err := uuid.Parse(receipt.RunID)
		if err != nil || runID == uuid.Nil || !strings.EqualFold(receipt.DatabaseID, databaseID) {
			return false
		}
	}
	if c.LastPassed != nil && c.LastPassed.State != "passed" {
		return false
	}
	switch c.Status {
	case "passed", "stale":
		if c.matchesDelivery(c.LatestRun) && c.LatestRun.State != "passed" {
			return false
		}
		run := c.LastPassed
		if !c.matchesDelivery(run) || c.CapturedAt == nil || c.CheckedAt == nil || c.ArchiveAgeSeconds == nil {
			return false
		}
		age, valid := run.VerifiedCaptureAge(c.EvaluatedAt)
		if !valid || !c.CapturedAt.Equal(*run.CapturedAt) || !c.CheckedAt.Equal(*run.CheckedAt) {
			return false
		}
		if *c.ArchiveAgeSeconds != age.Seconds() || c.Passed != (age <= maxAge) {
			return false
		}
	case "missing", "unverified", "pending", "cleanup_pending", "failed", "unavailable":
	default:
		return false
	}
	org, ok := backupReadActionOrganization(c.Action, organization)
	return ok && sameBackupReadAction(c.ReadOnlyAction(org), c.Action)
}

func (c *Client) GetManagedPostgresBackupCheck(ctx context.Context, organization, databaseID string, maxAge time.Duration) (ManagedPostgresBackupCheck, error) {
	if maxAge <= 0 {
		return ManagedPostgresBackupCheck{}, ErrValidation("max_age must be a positive duration")
	}
	query := url.Values{"max_age": {maxAge.String()}}
	path := postgresBackupVerificationsPath(organization, databaseID) + "/check?" + query.Encode()
	var out ManagedPostgresBackupCheck
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return out, err
	}
	if !out.validFor(databaseID, organization, maxAge) {
		return ManagedPostgresBackupCheck{}, ErrValidation("backup check response did not match the requested database or inputs")
	}
	return out, nil
}
