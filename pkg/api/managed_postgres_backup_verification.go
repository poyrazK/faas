package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type ManagedPostgresBackupVerificationRequest struct {
	RequestID string `json:"request_id"`
}

// ManagedPostgresBackupVerification is a receipt for a single delivered
// portable archive. A passing receipt includes confirmed target cleanup.
type ManagedPostgresBackupVerification struct {
	RunID       string     `json:"run_id"`
	DatabaseID  string     `json:"database_id"`
	ArchiveID   string     `json:"archive_id"`
	State       string     `json:"state"`
	ErrorCode   string     `json:"error_code,omitempty"`
	CleanupCode string     `json:"cleanup_code,omitempty"`
	DeliveredAt time.Time  `json:"delivered_at"`
	CapturedAt  *time.Time `json:"captured_at,omitempty"`
	CheckedAt   *time.Time `json:"checked_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
}

func (r ManagedPostgresBackupVerification) Done() bool {
	return r.State == "passed" || r.State == "failed"
}

// VerifiedCaptureAge measures a completed receipt from its original archive capture.
func (r ManagedPostgresBackupVerification) VerifiedCaptureAge(at time.Time) (time.Duration, bool) {
	if r.State != "passed" || r.CapturedAt == nil || r.CapturedAt.IsZero() || r.CapturedAt.After(r.DeliveredAt) ||
		r.DeliveredAt.IsZero() || r.CheckedAt == nil || r.DeliveredAt.After(*r.CheckedAt) || r.FinishedAt == nil ||
		r.CheckedAt.After(*r.FinishedAt) || r.FinishedAt.After(at) {
		return 0, false
	}
	return at.Sub(*r.CapturedAt), true
}

type ManagedPostgresBackupVerificationStatus struct {
	DatabaseID          string                             `json:"database_id"`
	LatestArchiveID     string                             `json:"latest_archive_id,omitempty"`
	VerifyAfterDelivery bool                               `json:"verify_after_delivery,omitempty"`
	VerificationPending bool                               `json:"verification_pending,omitempty"`
	VerificationBlocker string                             `json:"verification_blocker,omitempty"`
	LastDeliveredAt     *time.Time                         `json:"last_delivered_at,omitempty"`
	DeliveryVerifiable  bool                               `json:"delivery_verifiable"`
	LatestRun           *ManagedPostgresBackupVerification `json:"latest_run,omitempty"`
	LastPassed          *ManagedPostgresBackupVerification `json:"last_passed,omitempty"`
	VerifiedLatest      bool                               `json:"verified_latest"`
}

func postgresBackupVerificationsPath(org, database string) string {
	base, _ := strings.CutSuffix(managedPostgresBackupSchedulePath(org, database), "/backup-schedule")
	return base + "/backup-verifications"
}

func (c *Client) StartManagedPostgresBackupVerification(ctx context.Context, org, database string, request ManagedPostgresBackupVerificationRequest) (ManagedPostgresBackupVerification, error) {
	var out ManagedPostgresBackupVerification
	err := c.do(ctx, http.MethodPost, postgresBackupVerificationsPath(org, database), request, &out)
	return out, err
}

func (c *Client) GetManagedPostgresBackupVerification(ctx context.Context, org, database, run string) (ManagedPostgresBackupVerification, error) {
	var out ManagedPostgresBackupVerification
	err := c.do(ctx, http.MethodGet, postgresBackupVerificationsPath(org, database)+"/"+url.PathEscape(run), nil, &out)
	return out, err
}

func (c *Client) GetManagedPostgresBackupVerificationStatus(ctx context.Context, org, database string) (ManagedPostgresBackupVerificationStatus, error) {
	var out ManagedPostgresBackupVerificationStatus
	err := c.do(ctx, http.MethodGet, postgresBackupVerificationsPath(org, database), nil, &out)
	return out, err
}
