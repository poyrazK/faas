// Package postgresdiagnosis classifies recorded PostgreSQL and deployment metadata.
package postgresdiagnosis

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	OK            = "ok"
	Fail          = "fail"
	Pending       = "pending"
	NotApplicable = "na"
	Unknown       = "unknown"
)

type Report struct {
	Healthy                   bool                                    `json:"healthy"`
	Organization              string                                  `json:"organization,omitempty"`
	App                       string                                  `json:"app"`
	AppID                     string                                  `json:"app_id"`
	ProjectID                 string                                  `json:"project_id,omitempty"`
	EnvironmentID             string                                  `json:"environment_id,omitempty"`
	Scope                     string                                  `json:"scope"`
	RuntimeKey                string                                  `json:"runtime_key"`
	Database                  Database                                `json:"database"`
	Bindings                  []Binding                               `json:"bindings"`
	DeploymentID              string                                  `json:"deployment_id,omitempty"` // Latest attempt in this scope.
	DeploymentStatus          string                                  `json:"deployment_status,omitempty"`
	ServingDeploymentIDs      []string                                `json:"serving_deployment_ids"` // nil when the serving set is unavailable.
	ReleaseStatus             string                                  `json:"release_status,omitempty"`
	ConnectivityProbes        []Probe                                 `json:"connectivity_probes,omitempty"`
	RestoreReadiness          *api.ManagedPostgresRestoreReadiness    `json:"restore_readiness,omitempty"`
	LatestRestoreVerification *api.ManagedPostgresRestoreVerification `json:"latest_restore_verification,omitempty"`
	LatestRestoreDrill        *api.ManagedPostgresRestoreDrillRun     `json:"latest_restore_drill,omitempty"`
	LatestRestoreDrillAttempt *api.ManagedPostgresRestoreDrillRun     `json:"latest_restore_drill_attempt,omitempty"`
	Recovery                  *RecoveryGuidance                       `json:"recovery,omitempty"`
	Checks                    []Check                                 `json:"checks"`
}

// RecoveryGuidance is the recorded recovery verdict and its read-only next step.
type RecoveryGuidance struct {
	Status string                             `json:"status"`
	Code   string                             `json:"code"`
	Action *api.ManagedPostgresRecoveryAction `json:"action,omitempty"`
}

// ReadRecovery adds the same recovery guidance the dashboard and recovery
// tools surface. Recovery evidence is independent of runtime binding health.
func (r *Report) ReadRecovery(ctx context.Context, client *api.Client) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	brief, err := client.GetManagedPostgresRecoveryStatus(ctx, r.Organization, r.Database.ID, 0)
	if err != nil {
		r.Recovery = &RecoveryGuidance{Status: "unknown", Code: "restore_recovery_status_unavailable"}
		return
	}
	r.Recovery = &RecoveryGuidance{Status: brief.Database.Status, Code: brief.Database.Code, Action: brief.Action}
}

type Probe struct {
	DeploymentID    string   `json:"deployment_id"`
	Argv            []string `json:"argv"`
	MayWakeDatabase bool     `json:"may_wake_database"`
}

type Database struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	State         string `json:"state"`
	Hold          string `json:"hold,omitempty"`
	PlanExcess    string `json:"plan_excess,omitempty"`
	LastErrorCode string `json:"last_error_code,omitempty"`
	ComputeState  string `json:"compute_state,omitempty"`
	HealthStatus  string `json:"health_status,omitempty"`
	HealthFresh   *bool  `json:"health_fresh,omitempty"`
}

type Binding struct {
	ID                   string `json:"id"`
	EnvironmentKey       string `json:"environment_key"`
	Access               string `json:"access"`
	State                string `json:"state"`
	LastErrorCode        string `json:"last_error_code,omitempty"`
	CredentialGeneration int64  `json:"credential_generation,omitempty"`
	RotationPending      bool   `json:"rotation_pending"`
}

type Check struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Code       string `json:"code"`
	Detail     string `json:"detail"`
	NextAction string `json:"next_action,omitempty"`
}

func Scope(scope string) string {
	if scope == "" {
		return api.DefaultEnvScope
	}
	return scope
}

func (r *Report) SetDatabase(database api.ManagedPostgresDatabase) {
	r.Database = Database{ID: database.ID, Name: database.Name, State: database.State,
		Hold: database.Hold, PlanExcess: database.PlanExcess, LastErrorCode: database.LastErrorCode}
	if h := database.Health; h != nil && h.Enabled {
		r.Database.HealthStatus, r.Database.HealthFresh, r.Database.ComputeState = h.Status, &h.Fresh, h.ComputeState
	}
	readiness := database.RestoreEvidence()
	r.RestoreReadiness = &readiness
	verification := database.RestoreVerificationEvidence()
	r.LatestRestoreVerification = &verification
	r.LatestRestoreDrill = database.LatestRestoreDrill
	r.LatestRestoreDrillAttempt = database.LatestRestoreDrillAttempt
}

func (r *Report) SetChecks(database, binding, release Check) {
	r.Checks = []Check{database, binding, release}
	if database.Status == OK && binding.Status == OK {
		r.AddConnectivityProbes()
	}
	r.Healthy = true
	for _, check := range r.Checks {
		if check.Status != OK && check.Status != NotApplicable {
			r.Healthy = false
		}
	}
}

func (r *Report) CheckBinding() Check {
	const name = "runtime_binding"
	var runtimeBinding *Binding
	for _, binding := range r.Bindings {
		if binding.EnvironmentKey != r.RuntimeKey {
			continue
		}
		if runtimeBinding != nil {
			return Check{name, Unknown, "binding_ambiguous", "More than one binding matched this runtime key in the selected scope. Review the app's bindings.", "review_bindings"}
		}
		runtimeBinding = &binding
	}
	if runtimeBinding == nil {
		return Check{name, Fail, "runtime_binding_missing", "No binding matches the selected app, scope and runtime key. Check the key and scope or configure the binding.", "review_bindings"}
	}
	if runtimeBinding.Access == "migration" {
		return Check{name, Fail, "release_only_binding", "The selected key is delivered only to the release task. Configure a separate runtime key or pass the app's existing runtime key with --env.", "configure_runtime_binding"}
	}
	switch runtimeBinding.State {
	case "ready":
		if runtimeBinding.RotationPending {
			return Check{name, Pending, "binding_rotation_pending", "The binding is ready and credential rotation is still in progress. Check the binding before relying on the new generation.", "review_binding_rotation"}
		}
		return Check{name, OK, "binding_ready", "Gregale reports the binding credential delivered. Application connectivity is unverified.", ""}
	case "provisioning":
		return Check{name, Pending, "binding_pending", "Gregale is still delivering this binding. Check again when the binding is ready.", "wait_for_binding"}
	case "failed", "deleting", "retiring", "deleted":
		return Check{name, Fail, "binding_not_ready", "The binding cannot deliver a ready credential. Review its state and error code.", "review_bindings"}
	default:
		return Check{name, Unknown, "binding_state_unknown", "Gregale could not interpret the binding state. Review the app's bindings.", "review_bindings"}
	}
}

func CheckDatabase(d api.ManagedPostgresDatabase) Check {
	const name = "database"
	switch d.Hold {
	case api.ManagedPostgresHoldComputeCeiling:
		return Check{name, Fail, "compute_ceiling", "The database is held at the monthly compute ceiling. Review Postgres usage and the plan's compute allowance.", "review_usage"}
	case api.ManagedPostgresHoldEgress:
		return Check{name, Fail, "egress_cap", "The database reached its monthly egress limit. Review Postgres usage for this database.", "review_usage"}
	case api.ManagedPostgresHoldPreview:
		return Check{name, Fail, "preview_compute_cap", "Preview compute is paused to reserve the remaining allowance for production. Review Postgres usage.", "review_usage"}
	case api.ManagedPostgresHoldInactive:
		return Check{name, Fail, "account_inactive", "The database is held because its account is inactive. Check the account's billing status.", "review_billing"}
	}
	if d.PlanExcess != "" || d.Hold == api.ManagedPostgresHoldPlanExcess {
		return Check{name, Fail, "plan_excess", "The current plan no longer covers this database or its compute class. Review the plan and database class.", "review_plan"}
	}
	if d.Hold != "" {
		return Check{name, Fail, "database_held", "The database has a connection hold. Inspect the database and its usage.", "review_database"}
	}
	switch d.State {
	case "provisioning", "updating":
		return Check{name, Pending, "database_pending", "Wait for the database operation to finish, then run doctor again.", "wait_for_database"}
	case "deleting", "deleted":
		return Check{name, Fail, "database_deleted", "The database is being deleted or is gone. Check whether it is still recoverable.", "review_database"}
	case "failed":
		return Check{name, Fail, "database_failed", "Database provisioning or an update failed. Inspect the database state and error code.", "review_database"}
	case "ready":
		if h := d.Health; h != nil && h.Enabled && h.Fresh {
			if h.Status == "degraded" {
				return Check{name, Fail, "database_degraded", "Recent provider metadata reports degraded health. Inspect the database's condition before retrying.", "review_database"}
			}
			if h.ComputeState == "suspended" && d.ScaleToZero {
				return Check{name, OK, "database_idle", "The database is ready and its compute is asleep. A connection will wake it.", ""}
			}
		}
		return Check{name, OK, "database_ready", "The database is marked ready.", ""}
	default:
		return Check{name, Unknown, "database_state_unknown", "Gregale could not interpret the database state. Inspect the database metadata.", "review_database"}
	}
}

func ReadReleaseReview(ctx context.Context, client *api.Client, app, scope string) (api.AppReleaseReview, error) {
	if scope == api.DefaultEnvScope {
		return client.GetAppReleaseReview(ctx, app)
	}
	return client.GetAppReleaseReviewInEnvironment(ctx, app, scope)
}

func (r *Report) CheckRelease(ctx context.Context, client *api.Client, hasProject bool) Check {
	const name = "release_command"
	if r.Scope != api.DefaultEnvScope && (!hasProject || !api.ValidProjectEnvironmentSlug(r.Scope)) {
		return Check{name, NotApplicable, "release_scope_unavailable", "Release metadata is available for the default scope and named project environments.", ""}
	}
	review, err := ReadReleaseReview(ctx, client, r.App, r.Scope)
	unavailable := Check{name, Unknown, "release_metadata_unavailable", "Could not read release metadata for this app and scope. Check the environment and app read access.", "review_release"}
	if err != nil || review.AppID != r.AppID || Scope(review.Scope) != r.Scope ||
		(r.ProjectID != "" && review.ProjectID != r.ProjectID) || (r.EnvironmentID != "" && review.EnvironmentID != r.EnvironmentID) {
		return unavailable
	}
	r.ServingDeploymentIDs = review.ServingDeploymentIDs
	if review.LatestDeploymentID == "" {
		return Check{name, NotApplicable, "no_deployment", "There is no deployment in the selected scope.", ""}
	}
	r.DeploymentID = review.LatestDeploymentID
	deployment, err := client.GetDeployment(ctx, r.DeploymentID)
	if err != nil || deployment.ID != r.DeploymentID || deployment.AppID != r.AppID || Scope(deployment.Scope) != r.Scope {
		return unavailable
	}
	r.DeploymentStatus = deployment.Status
	if deployment.Release == nil {
		return Check{name, NotApplicable, "no_release_command_evidence", "There is no recorded release-command result for the latest deployment.", ""}
	}
	r.ReleaseStatus = deployment.Release.Status
	switch api.AppTaskStatus(r.ReleaseStatus) {
	case api.AppTaskStatusSucceeded:
		return Check{name, OK, "release_command_succeeded", "The latest deployment's release command succeeded.", ""}
	case api.AppTaskStatusFailed, api.AppTaskStatusTimedOut, api.AppTaskStatusCancelled:
		return Check{name, Fail, "release_command_unsuccessful", "The latest deployment's release command did not succeed. Review the release logs and check its database migration binding.", "review_release_logs"}
	case "pending", api.AppTaskStatusQueued, api.AppTaskStatusRestoring, api.AppTaskStatusRunning:
		return Check{name, Pending, "release_command_pending", "The latest deployment has no completed release command. Review the deployment to see what it is waiting for.", "review_release"}
	default:
		return unavailable
	}
}

func DoctorArgv(org, app, scope, database, key string) []string {
	argv := []string{"gregale"}
	if org != "" {
		argv = append(argv, "--org", org)
	}
	return append(argv, "postgres", "doctor", database, "--app", app, "--scope", scope, "--env", key)
}

func (r *Report) AddConnectivityProbes() {
	// The existing probe accepts public app slugs and exact deployment UUIDs.
	// The scoped release review supplies the serving IDs even when the latest attempt failed.
	if !api.ValidAppSlug(r.App) {
		return
	}
	for _, id := range r.ServingDeploymentIDs {
		deploymentID, err := uuid.Parse(id)
		if err != nil || deploymentID == uuid.Nil {
			continue
		}
		argv := []string{"gregale"}
		if r.Organization != "" {
			argv = append(argv, "--org", r.Organization)
		}
		argv = append(argv, "app", "binding", "verify", r.App, "--release", deploymentID.String(), "--postgres", r.RuntimeKey)
		r.ConnectivityProbes = append(r.ConnectivityProbes, Probe{DeploymentID: id, Argv: argv, MayWakeDatabase: true})
	}
}
