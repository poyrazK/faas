package api

import (
	"context"
	"net/http"
	"strings"
	"time"
)

const (
	ManagedPostgresRestoreDrillScheduleMinSeconds = 3600
	ManagedPostgresRestoreDrillScheduleMaxSeconds = 30 * 24 * 3600
)

// SetManagedPostgresRestoreDrillScheduleRequest enables or updates a database's
// recurring restore check. An identical request preserves the next run.
type SetManagedPostgresRestoreDrillScheduleRequest struct {
	EverySeconds int    `json:"every_seconds"`
	ExpectTable  string `json:"expect_table,omitempty"`
}

// ManagedPostgresRestoreDrillSchedule reports configuration, the most recent
// scheduled attempt, and the latest passing check for the current source.
type ManagedPostgresRestoreDrillSchedule struct {
	SourceDatabaseID string                          `json:"source_database_id"`
	Enabled          bool                            `json:"enabled"`
	Status           string                          `json:"status"`
	Code             string                          `json:"code"`
	NextAction       string                          `json:"next_action"`
	Billing          string                          `json:"billing"`
	EverySeconds     int                             `json:"every_seconds,omitempty"`
	ExpectTable      string                          `json:"expect_table,omitempty"`
	NextDueAt        *time.Time                      `json:"next_due_at,omitempty"`
	RetryAt          *time.Time                      `json:"retry_at,omitempty"`
	LastRunID        string                          `json:"last_run_id,omitempty"`
	LastSuccess      *ManagedPostgresRestoreDrillRun `json:"last_success,omitempty"`
}

func (c *Client) GetManagedPostgresRestoreDrillSchedule(ctx context.Context, organization, databaseID string) (ManagedPostgresRestoreDrillSchedule, error) {
	return c.managedPostgresRestoreDrillSchedule(ctx, http.MethodGet, organization, databaseID, nil)
}

func (c *Client) SetManagedPostgresRestoreDrillSchedule(ctx context.Context, organization, databaseID string, req SetManagedPostgresRestoreDrillScheduleRequest) (ManagedPostgresRestoreDrillSchedule, error) {
	return c.managedPostgresRestoreDrillSchedule(ctx, http.MethodPut, organization, databaseID, req)
}

func (c *Client) DisableManagedPostgresRestoreDrillSchedule(ctx context.Context, organization, databaseID string) (ManagedPostgresRestoreDrillSchedule, error) {
	return c.managedPostgresRestoreDrillSchedule(ctx, http.MethodDelete, organization, databaseID, nil)
}

func (c *Client) managedPostgresRestoreDrillSchedule(ctx context.Context, method, organization, databaseID string, req any) (ManagedPostgresRestoreDrillSchedule, error) {
	var out ManagedPostgresRestoreDrillSchedule
	if err := c.do(ctx, method, managedPostgresRestoreDrillPath(organization, databaseID)+"/schedule", req, &out); err != nil {
		return out, err
	}
	validStatus := out.Status == "disabled" && !out.Enabled ||
		out.Enabled && (out.Status == "scheduled" || out.Status == "blocked")
	if !strings.EqualFold(out.SourceDatabaseID, databaseID) || !validStatus ||
		out.Code == "" || out.Billing != "standard_branch_usage" || out.NextAction == "" ||
		out.Enabled && (out.NextDueAt == nil || out.EverySeconds < ManagedPostgresRestoreDrillScheduleMinSeconds || out.EverySeconds > ManagedPostgresRestoreDrillScheduleMaxSeconds) ||
		(out.Status == "blocked") != (out.RetryAt != nil) ||
		out.LastSuccess != nil && (!strings.EqualFold(out.LastSuccess.SourceDatabaseID, databaseID) || out.LastSuccess.CheckedAt == nil) {
		return ManagedPostgresRestoreDrillSchedule{}, ErrValidation("invalid restore drill schedule response")
	}
	return out, nil
}
