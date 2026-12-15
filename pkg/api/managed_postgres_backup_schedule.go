package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

type SetManagedPostgresBackupScheduleRequest struct {
	DailyAtUTC          string `json:"daily_at_utc"`
	BucketApp           string `json:"bucket_app"`
	BucketID            string `json:"bucket_id"`
	VerifyAfterDelivery *bool  `json:"verify_after_delivery,omitempty"`
}

type ManagedPostgresBackupSchedule struct {
	DatabaseID          string     `json:"database_id"`
	BucketAppID         string     `json:"bucket_app_id"`
	BucketID            string     `json:"bucket_id"`
	DailyAtUTC          string     `json:"daily_at_utc"`
	NextRunAt           time.Time  `json:"next_run_at"`
	State               string     `json:"state"`
	ActiveRunID         string     `json:"active_run_id,omitempty"`
	LastSuccessAt       *time.Time `json:"last_success_at,omitempty"`
	LastArchive         string     `json:"last_archive_key,omitempty"`
	LastError           string     `json:"last_error_code,omitempty"`
	VerifyAfterDelivery bool       `json:"verify_after_delivery"`
}

func ParseManagedPostgresBackupDailyTime(clock string) (int16, error) {
	parsed, err := time.Parse("15:04", clock)
	if err != nil || parsed.Format("15:04") != clock {
		return 0, ErrValidation("daily_at_utc must be a UTC time in HH:MM format")
	}
	return int16(parsed.Hour()*60 + parsed.Minute()), nil
}

func NextManagedPostgresDailyBackup(now time.Time, minute int16) time.Time {
	at := now.UTC().Truncate(24 * time.Hour).Add(time.Duration(minute) * time.Minute)
	if !at.After(now) {
		at = at.Add(24 * time.Hour)
	}
	return at
}

func managedPostgresBackupSchedulePath(org, database string) string {
	prefix := "/v1/postgres"
	if org != "" {
		prefix = orgPostgresPath(org)
	}
	return prefix + "/databases/" + url.PathEscape(database) + "/backup-schedule"
}

func (c *Client) GetManagedPostgresBackupSchedule(ctx context.Context, org, database string) (ManagedPostgresBackupSchedule, error) {
	var out ManagedPostgresBackupSchedule
	err := c.do(ctx, http.MethodGet, managedPostgresBackupSchedulePath(org, database), nil, &out)
	return out, err
}

func (c *Client) SetManagedPostgresBackupSchedule(ctx context.Context, org, database string, request SetManagedPostgresBackupScheduleRequest) (ManagedPostgresBackupSchedule, error) {
	var out ManagedPostgresBackupSchedule
	err := c.do(ctx, http.MethodPut, managedPostgresBackupSchedulePath(org, database), request, &out)
	return out, err
}

func (c *Client) DeleteManagedPostgresBackupSchedule(ctx context.Context, org, database string) error {
	return c.do(ctx, http.MethodDelete, managedPostgresBackupSchedulePath(org, database), nil, nil)
}
