package api

import (
	"context"
	"net/http"
	"net/url"
)

// DatabaseSwitch is a rollback that restores the app's managed PostgreSQL
// database with the code (ADR-20261023181931): the database is restored to
// RestorePoint as a new database, and the app moves to it and to the target
// release while it is fenced. A switch that keeps its release (amendment 3)
// moves the app to the copy without changing its code.
type DatabaseSwitch struct {
	ID    string `json:"id"`
	AppID string `json:"app_id"`
	Scope string `json:"scope"`
	// Phase is restoring, staging, verifying, fencing, settling, draining,
	// switching, resuming, checking_health, aborting, completed, health_failed,
	// failed or cancelled. Serving checks happen after the app resumes.
	Phase string `json:"phase"`
	// HealthStatus is checking, passed, failed or skipped. Older switches,
	// migrations and switches that keep the current release omit it.
	HealthStatus string                      `json:"health_status,omitempty"`
	Verification *DatabaseSwitchVerification `json:"verification,omitempty"`
	// FromDeploymentID served when the switch was requested; the switch
	// aborts if another release serves before it switches.
	FromDeploymentID   string `json:"from_deployment_id,omitempty"`
	FromRevision       int    `json:"from_revision,omitempty"`
	TargetDeploymentID string `json:"target_deployment_id"`
	TargetRevision     int    `json:"target_revision,omitempty"`
	// UndoneDeploymentIDs are the deployments whose release commands the
	// restore undoes; rolling back to them is refused afterwards.
	UndoneDeploymentIDs []string `json:"undone_deployment_ids"`
	// KeepsRelease is true for a restore that moves the app to the copy
	// without changing its code (`gregale postgres restore --switch`): the
	// target deployment is the one that served when it was requested, and
	// it undoes no release.
	KeepsRelease bool `json:"keeps_release,omitempty"`
	// SourceDatabaseID keeps every write; the app leaves it.
	SourceDatabaseID   string `json:"source_database_id"`
	SourceDatabaseName string `json:"source_database_name,omitempty"`
	// TargetDatabaseID is the restored copy, once its restore has started.
	TargetDatabaseID string `json:"target_database_id,omitempty"`
	TargetName       string `json:"target_name"`
	// RestorePoint is the moment the copy is restored to: writes after it
	// stay only in the source database.
	RestorePoint string `json:"restore_point,omitempty"`
	// Drain counts the fenced app's instances: retired with a native
	// receipt, parked (no process; snapshot invalidated), still pending, or
	// blocking the switch.
	Drain DatabaseSwitchDrain `json:"drain"`
	// FailureCode and FailureDetail explain a failed or cancelled switch,
	// and an abort in progress. LastErrorCode is the latest transient error
	// the switch is retrying.
	FailureCode       string `json:"failure_code,omitempty"`
	FailureDetail     string `json:"failure_detail,omitempty"`
	LastErrorCode     string `json:"last_error_code,omitempty"`
	RequestedBy       string `json:"requested_by,omitempty"`
	CancelRequestedAt string `json:"cancel_requested_at,omitempty"`
	FencedAt          string `json:"fenced_at,omitempty"`
	ReleaseSwitchedAt string `json:"release_switched_at,omitempty"`
	ActivatedAt       string `json:"activated_at,omitempty"`
	FinishedAt        string `json:"finished_at,omitempty"`
	PhaseStartedAt    string `json:"phase_started_at"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

// DatabaseSwitchDrain counts a fenced app's instances by outcome.
type DatabaseSwitchDrain struct {
	Retired int `json:"retired"`
	Parked  int `json:"parked"`
	Pending int `json:"pending"`
	Blocked int `json:"blocked"`
}

// DatabaseSwitchList is an app's switches, newest first.
type DatabaseSwitchList struct {
	Items []DatabaseSwitch `json:"items"`
}

// RollbackDatabaseRestorePreview describes the restore a rollback would use
// for the exact pair. Writes after RestorePoint remain in SourceDatabase.
type RollbackDatabaseRestorePreview struct {
	CurrentDeploymentID string                   `json:"current_deployment_id"`
	TargetDeploymentID  string                   `json:"target_deployment_id"`
	SourceDatabase      ReleaseDatabaseRef       `json:"source_database"`
	TargetName          string                   `json:"target_name"`
	RestorePoint        string                   `json:"restore_point"`
	UndoneReleases      []RollbackCrossedRelease `json:"undone_releases"`
	RestorePlanHash     string                   `json:"restore_plan_hash,omitempty"`
	// A matching permanent copy already owns its restore point and quota.
	// Otherwise the provider observation describes a new restore.
	ReusedDatabaseID string                           `json:"reused_database_id,omitempty"`
	RestoreReadiness *ManagedPostgresRestoreReadiness `json:"restore_readiness,omitempty"`
	DatabasesUsed    *int64                           `json:"databases_used,omitempty"`
	DatabaseLimit    int                              `json:"database_limit,omitempty"`
	// CapacityMode distinguishes a plan slot, a replacement at quota and reuse.
	CapacityMode          string `json:"capacity_mode,omitempty"`
	SourceGraceSeconds    int64  `json:"source_grace_seconds,omitempty"`
	LatestDrillStatus     string `json:"latest_drill_status,omitempty"`
	LastSuccessfulDrillAt string `json:"last_successful_drill_at,omitempty"`
}

// PreviewRollbackDatabaseRestore checks a database restore for a release pair.
func (c *Client) PreviewRollbackDatabaseRestore(ctx context.Context, slug, current, target string) (RollbackDatabaseRestorePreview, error) {
	query := url.Values{
		"expected_current_deployment_id": {current},
		"target_deployment_id":           {target},
	}
	var out RollbackDatabaseRestorePreview
	err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/database-switches/rollback-preview?"+query.Encode(), nil, &out)
	return out, err
}

// MigrationDatabaseSwitch reports a live binding switch to a verified subscriber.
type MigrationDatabaseSwitch struct {
	DatabaseSwitch
	MigrationOperationID string `json:"migration_operation_id,omitempty"`
}

// MigrationDatabaseSwitchList is the preview history for one app.
type MigrationDatabaseSwitchList struct {
	Items []MigrationDatabaseSwitch `json:"items"`
}

// ListDatabaseSwitches lists an app's database switches, newest first
// (ADR-20261023181931).
func (c *Client) ListDatabaseSwitches(ctx context.Context, slug string) ([]DatabaseSwitch, error) {
	var out DatabaseSwitchList
	if err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/database-switches", nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// GetDatabaseSwitch reads one database switch.
func (c *Client) GetDatabaseSwitch(ctx context.Context, slug, id string) (DatabaseSwitch, error) {
	var out DatabaseSwitch
	return out, c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/database-switches/"+url.PathEscape(id), nil, &out)
}

// CancelDatabaseSwitch asks a switch to unwind; it is refused once the
// switch started switching the release and the bindings.
func (c *Client) CancelDatabaseSwitch(ctx context.Context, slug, id string) (DatabaseSwitch, error) {
	var out DatabaseSwitch
	return out, c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/database-switches/"+url.PathEscape(id)+"/cancel", nil, &out)
}

// CreateDatabaseSwitchRequest restores one of the app's managed databases
// to a point in time and moves the app to the copy without changing its
// code (POST /v1/apps/{slug}/database-switches).
type CreateDatabaseSwitchRequest struct {
	// DatabaseID is the managed database the app's bindings point at.
	DatabaseID string `json:"database_id"`
	// Name is the restored copy's name; it becomes the app's database.
	Name string `json:"name"`
	// PointInTime is an RFC3339 time inside the database's restore range.
	// Writes after it stay only in the source database.
	PointInTime string `json:"point_in_time"`
	// Scope is the environment whose bindings move; empty is the default
	// scope.
	Scope string `json:"scope,omitempty"`
	// ExpectedPlanHash binds the request to a reviewed restore preview.
	ExpectedPlanHash string `json:"expected_plan_hash,omitempty"`
	// RehearsalRunID attaches a completed app recovery rehearsal to the review.
	RehearsalRunID string `json:"rehearsal_run_id,omitempty"`
	// ExpectedRehearsalTarget checks the identities shown in a saved switch plan.
	ExpectedRehearsalTarget *DatabaseRestoreSwitchTarget `json:"expected_rehearsal_target,omitempty"`
}

// DatabaseRestoreSwitchTarget pins the app and release identities from a saved
// rehearsal-backed switch preview, including the lifetime of a named environment.
type DatabaseRestoreSwitchTarget struct {
	AppID         string `json:"app_id"`
	DeploymentID  string `json:"deployment_id"`
	ProjectID     string `json:"project_id,omitempty"`
	EnvironmentID string `json:"environment_id,omitempty"`
}

func (t DatabaseRestoreSwitchTarget) Valid(scope string) bool {
	return ValidDeploymentResponseCheckID(t.AppID) && ValidDeploymentResponseCheckID(t.DeploymentID) &&
		ValidPostgresAppRehearsalEnvironment(scope, t.ProjectID, t.EnvironmentID)
}

// CreateDatabaseSwitch restores a database and moves the app to the copy,
// keeping the app's code. The switch runs in the background; follow it
// with GetDatabaseSwitch.
func (c *Client) CreateDatabaseSwitch(ctx context.Context, slug string, req CreateDatabaseSwitchRequest) (DatabaseSwitch, error) {
	var out DatabaseSwitch
	return out, c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/database-switches", req, &out)
}

// ActivateManagedPostgresMigrationRequest moves one app scope to its
// verified native subscriber. VerificationID is also the retryable switch ID.
type ActivateManagedPostgresMigrationRequest struct {
	SourceDatabaseID   string `json:"source_database_id"`
	TargetDatabaseID   string `json:"target_database_id"`
	OperationID        string `json:"operation_id"`
	VerificationID     string `json:"verification_id"`
	SourceWritesPaused bool   `json:"source_writes_paused"`
	Scope              string `json:"scope,omitempty"`
}

func (c *Client) ActivateManagedPostgresMigration(ctx context.Context, slug string, req ActivateManagedPostgresMigrationRequest) (MigrationDatabaseSwitch, error) {
	var out MigrationDatabaseSwitch
	return out, c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/database-switches/migration", req, &out)
}

// ListMigrationDatabaseSwitches returns preview migration activations, newest first.
func (c *Client) ListMigrationDatabaseSwitches(ctx context.Context, slug string) ([]MigrationDatabaseSwitch, error) {
	var out MigrationDatabaseSwitchList
	if err := c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/database-switches/migration", nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// GetMigrationDatabaseSwitch reads one preview migration activation.
func (c *Client) GetMigrationDatabaseSwitch(ctx context.Context, slug, id string) (MigrationDatabaseSwitch, error) {
	var out MigrationDatabaseSwitch
	return out, c.do(ctx, http.MethodGet, "/v1/apps/"+url.PathEscape(slug)+"/database-switches/migration/"+url.PathEscape(id), nil, &out)
}

// CancelMigrationDatabaseSwitch requests cancellation before the bindings switch.
func (c *Client) CancelMigrationDatabaseSwitch(ctx context.Context, slug, id string) (MigrationDatabaseSwitch, error) {
	var out MigrationDatabaseSwitch
	return out, c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(slug)+"/database-switches/migration/"+url.PathEscape(id)+"/cancel", nil, &out)
}

// DatabaseSwitchFinished reports whether a switch phase ends it.
func DatabaseSwitchFinished(phase string) bool {
	return phase == "completed" || phase == "health_failed" || phase == "failed" || phase == "cancelled"
}
