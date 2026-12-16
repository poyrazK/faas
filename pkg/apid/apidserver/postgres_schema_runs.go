// adr: 20261201151132 — on-demand schema runs and migration tunnels with one migration credential.
package apidserver

import (
	"encoding/hex"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// schemaRunBinding is the migration binding a schema run uses.
type schemaRunBinding struct {
	DatabaseName, Scope, EnvironmentKey string
}

// admitSchemaRun checks a request for the SQL or tunnel built-in before it
// becomes a schema task: the account has the feature (postgres_schema_runs
// for a script, postgres_migration_tunnels for a tunnel), the caller holds
// postgres:manage (the task receives a credential that can change the
// schema), the app has a ready migration binding with that environment key
// in the deployment's scope, and no release command of that scope has an
// unknown outcome (the task would wait behind it until a person checks it).
func (s *server) admitSchemaRun(r *http.Request, acct state.Account, app state.App, deployment state.Deployment, command []string) (schemaRunBinding, *api.Problem) {
	envKey, ok := api.AppTaskSchemaCommandEnvKey(command)
	flag := platformflags.PostgresSchemaRuns
	if api.IsAppTaskPgTunnelCommand(command) {
		flag = platformflags.PostgresMigrationTunnels
	}
	if !ok || !s.platformFlagEnabled(flag, acct) {
		return schemaRunBinding{}, api.ErrValidation("invalid app task request")
	}
	if p, ok := principalFrom(r); !ok || !principalHasScope(p, api.ScopesManagedPostgresManageSurface) {
		return schemaRunBinding{}, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
			"running a script with a migration credential requires the postgres:manage scope")
	}
	scope := deployment.Scope
	if scope == "" {
		scope = state.DefaultEnvScope
	}
	binding, problem := s.schemaRunMigrationBinding(r, acct, app, scope, envKey)
	if problem != nil {
		return schemaRunBinding{}, problem
	}
	if store, ok := s.store.(state.ReleaseOutcomeStore); ok {
		task, err := store.UncertainReleaseTask(r.Context(), acct.ID, app.ID, scope, "")
		if err == nil {
			return schemaRunBinding{}, api.NewProblem(http.StatusConflict, api.CodeReleaseOutcomeUncertain, "Release outcome unknown",
				"release command "+task.ID+" of deployment "+task.DeploymentID+" started but ended without an exit code, so its effect on the database is unknown; "+
					"check the database and record it (POST /v1/deployments/"+task.DeploymentID+"/release-outcome) before running a schema change")
		}
		if !errors.Is(err, state.ErrNotFound) {
			return schemaRunBinding{}, api.ErrInternal("could not check earlier release commands")
		}
	}
	return binding, nil
}

func (s *server) schemaRunMigrationBinding(r *http.Request, acct state.Account, app state.App, scope, envKey string) (schemaRunBinding, *api.Problem) {
	if s.managedPostgresBindings == nil {
		return schemaRunBinding{}, api.NewProblem(http.StatusServiceUnavailable, api.CodeNotImplemented, "Managed PostgreSQL unavailable",
			"managed PostgreSQL bindings cannot be read on this control plane")
	}
	rows, err := s.managedPostgresBindings.ListForApp(r.Context(), acct.ID, app.ID, scope)
	if err != nil {
		return schemaRunBinding{}, api.ErrInternal("could not list the app's PostgreSQL bindings")
	}
	if binding, ok := readySchemaRunBinding(rows, scope, envKey); ok {
		return binding, nil
	}
	return schemaRunBinding{}, api.NewProblem(http.StatusConflict, api.CodeConflict, "Migration binding unavailable",
		"app "+app.Slug+" has no ready migration binding with environment key "+envKey+" in scope "+scope+
			"; attach one with `gregale postgres attach <database> "+app.Slug+" --access migration`")
}

// auditSchemaRun records an admitted schema run or migration tunnel. A
// script's text is never stored, only its digest and size; a tunnel's
// traffic is not recorded.
func (s *server) auditSchemaRun(r *http.Request, acct state.Account, app state.App, task state.AppTask, binding schemaRunBinding) {
	if api.IsAppTaskPgTunnelCommand(task.Command) {
		s.audit.Emit(r.Context(), api.PostgresMigrationTunnelAuditAction, &acct.ID, map[string]any{
			"app_id": app.ID, "task_id": task.ID, "deployment": task.DeploymentID, "database": binding.DatabaseName,
			"scope": binding.Scope, "environment_key": binding.EnvironmentKey, "timeout_seconds": task.TimeoutSeconds,
		})
		return
	}
	args, _ := api.ParseAppTaskSQLCommand(task.Command)
	s.audit.Emit(r.Context(), api.PostgresSchemaRunAuditAction, &acct.ID, map[string]any{
		"app_id": app.ID, "task_id": task.ID, "deployment": task.DeploymentID, "database": binding.DatabaseName,
		"scope": binding.Scope, "environment_key": binding.EnvironmentKey,
		"script_sha256": hex.EncodeToString(args.SHA256[:]), "script_bytes": args.Bytes,
	})
}

// readySchemaRunBinding finds the ready migration binding with envKey in
// scope.
func readySchemaRunBinding(rows []managedpostgres.AppBindingInventory, scope, envKey string) (schemaRunBinding, bool) {
	for _, row := range rows {
		if row.EnvironmentKey == envKey && row.Scope == scope && row.Access == string(managedpostgres.CredentialMigration) &&
			row.State == string(managedpostgres.BindingStateReady) {
			return schemaRunBinding{DatabaseName: row.DatabaseName, Scope: row.Scope, EnvironmentKey: row.EnvironmentKey}, true
		}
	}
	return schemaRunBinding{}, false
}
