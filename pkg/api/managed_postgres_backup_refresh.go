package api

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/url"
	"time"
)

const (
	CodePostgresBackupRefreshPlanChanged = "postgres_backup_refresh_plan_changed"
	CodePostgresBackupRefreshBusy        = "postgres_backup_refresh_busy"
)

func ValidBackupRefreshDigest(digest string) bool {
	b, err := hex.DecodeString(digest)
	return err == nil && len(b) == 32 && hex.EncodeToString(b) == digest
}

type ManagedPostgresBackupRefreshPlan struct {
	DatabaseID               string    `json:"database_id"`
	BucketAppID              string    `json:"bucket_app_id"`
	BucketID                 string    `json:"bucket_id"`
	DailyAtUTC               string    `json:"daily_at_utc"`
	NextRunAt                time.Time `json:"next_run_at"`
	PlanDigest               string    `json:"plan_digest"`
	PromotionReadinessNotice string    `json:"promotion_readiness_notice,omitempty"`
}

type StartManagedPostgresBackupRefreshRequest struct {
	PlanDigest string `json:"plan_digest"`
}

type ManagedPostgresBackupRefresh struct {
	OperationID  string                             `json:"operation_id"`
	DatabaseID   string                             `json:"database_id"`
	PlanDigest   string                             `json:"plan_digest,omitempty"`
	State        string                             `json:"state"`
	CreatedAt    time.Time                          `json:"created_at"`
	DeliveredAt  *time.Time                         `json:"delivered_at,omitempty"`
	FinishedAt   *time.Time                         `json:"finished_at,omitempty"`
	ArchiveID    string                             `json:"archive_id,omitempty"`
	ErrorCode    string                             `json:"error_code,omitempty"`
	Verification *ManagedPostgresBackupVerification `json:"verification,omitempty"`
}

func (r ManagedPostgresBackupRefresh) Done() bool {
	return r.State == "passed" || r.State == "failed"
}

func postgresBackupRefreshPath(org, database string) string {
	prefix := "/v1/postgres"
	if org != "" {
		prefix = orgPostgresPath(org)
	}
	return prefix + "/databases/" + url.PathEscape(database) + "/backup-refreshes"
}

func (c *Client) PlanManagedPostgresBackupRefresh(ctx context.Context, org, database string) (ManagedPostgresBackupRefreshPlan, error) {
	var out ManagedPostgresBackupRefreshPlan
	err := c.do(ctx, http.MethodGet, postgresBackupRefreshPath(org, database)+"/plan", nil, &out)
	if err == nil && (out.DatabaseID != database || out.PlanDigest == "" || out.BucketAppID == "" || out.BucketID == "") {
		return ManagedPostgresBackupRefreshPlan{}, ErrValidation("backup refresh plan did not match the requested database")
	}
	return out, err
}

func (c *Client) StartManagedPostgresBackupRefresh(ctx context.Context, org, database, operation string, req StartManagedPostgresBackupRefreshRequest) (ManagedPostgresBackupRefresh, error) {
	return c.managedPostgresBackupRefresh(ctx, http.MethodPost, org, database, operation, req)
}

func (c *Client) GetManagedPostgresBackupRefresh(ctx context.Context, org, database, operation string) (ManagedPostgresBackupRefresh, error) {
	return c.managedPostgresBackupRefresh(ctx, http.MethodGet, org, database, operation, nil)
}

func (c *Client) managedPostgresBackupRefresh(ctx context.Context, method, org, database, operation string, req any) (ManagedPostgresBackupRefresh, error) {
	var out ManagedPostgresBackupRefresh
	err := c.do(ctx, method, postgresBackupRefreshPath(org, database)+"/"+url.PathEscape(operation), req, &out)
	if err == nil && (out.DatabaseID != database || out.OperationID != operation ||
		out.Verification != nil && (out.Verification.DatabaseID != database || out.Verification.ArchiveID != out.ArchiveID)) {
		return ManagedPostgresBackupRefresh{}, ErrValidation("backup refresh did not match the requested operation")
	}
	return out, err
}
