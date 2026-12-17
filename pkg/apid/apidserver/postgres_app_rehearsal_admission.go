package apidserver

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type hostedPostgresRehearsalInputs struct {
	runtimeApp state.App
	source     state.Deployment
	database   managedpostgres.Database
	binding    managedpostgres.Binding
}

// checkHostedPostgresRehearsal checks the hosted runner and reviewed workload
// and restore eligibility without reserving anything. Submission calls it
// again before reserving a private app.
func (s *server) checkHostedPostgresRehearsal(ctx context.Context, store state.ReleaseReviewStore, acct state.Account, parent state.App, target api.PostgresAppRehearsalTarget) (hostedPostgresRehearsalInputs, *api.Problem) {
	var out hostedPostgresRehearsalInputs
	if parent.OrgID != "" {
		org, err := s.store.OrgByPersonalAccount(ctx, acct.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return out, api.ErrCapacity("could not verify the app workspace")
		}
		if org.ID != parent.OrgID {
			return out, rehearsalConflict("rehearsal_workspace_unsupported", "Use an app in the personal workspace.")
		}
	}
	if os.Getenv("FAAS_POSTGRES_APP_REHEARSAL") != "1" {
		return out, api.NewProblem(http.StatusServiceUnavailable, "rehearsal_hosted_disabled",
			"Hosted rehearsals are disabled", "Ask your platform operator about enabling hosted app recovery rehearsals.")
	}
	if !s.apiSandboxWorkerEnabled() || s.gatewayControlURL(ctx) == "" {
		return out, api.NewProblem(http.StatusServiceUnavailable, "rehearsal_runner_unavailable",
			"Hosted rehearsal runner unavailable", "Gregale could not confirm that the private rehearsal runner is available.")
	}
	source, database, binding, problem := s.checkPostgresAppRehearsal(ctx, store, parent, target)
	if problem != nil {
		return out, problem
	}
	restore, err := s.managedPostgres.PlanRestoreDrill(ctx, acct.ID, database.ID, api.ManagedPostgresRestoreDrillPlanRequest{
		PointInTime: target.PointInTime, AppRehearsal: true,
	}, func(source managedpostgres.Database) bool { return restoreDrillWithinPlan(acct.Plan, source) })
	if err != nil {
		return out, api.ErrCapacity("could not confirm restore eligibility for the rehearsal")
	}
	switch restore.Status {
	case "blocked":
		return out, rehearsalConflict(restore.Code, restore.Detail)
	case "unknown":
		return out, api.NewProblem(http.StatusServiceUnavailable, restore.Code, "Rehearsal restore preflight unavailable", restore.Detail)
	}
	out = hostedPostgresRehearsalInputs{runtimeApp: parent, source: source, database: database, binding: binding}
	if target.EnvironmentID != "" {
		runtimeApp, err := state.ResolveAppForDeployment(ctx, s.store, parent, source)
		if err != nil {
			return out, api.ErrCapacity("could not resolve the reviewed environment's startup settings")
		}
		if !apiSandboxHTTPSourceApp(runtimeApp) || !runtimeApp.AcceptsRequestInvocations() {
			return out, rehearsalConflict("rehearsal_release_unsupported", "Use a serving HTTP workload.")
		}
		out.runtimeApp = runtimeApp
	}
	return out, nil
}

func (s *server) previewPostgresAppRehearsalAdmission(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	parent, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	q := r.URL.Query()
	point, err := time.Parse(time.RFC3339Nano, q.Get("point_in_time"))
	target := api.PostgresAppRehearsalTarget{
		AppID: q.Get("app_id"), Scope: q.Get("scope"), ProjectID: q.Get("project_id"), EnvironmentID: q.Get("environment_id"),
		DeploymentID: q.Get("deployment_id"), ConfigurationHash: q.Get("configuration_hash"),
		SourceDatabaseID: q.Get("source_database_id"), SourceBindingID: q.Get("source_binding_id"),
		EnvironmentKey: q.Get("environment_key"), PointInTime: point.UTC().Truncate(time.Microsecond),
	}
	if err != nil || !target.Valid() {
		api.WriteProblem(w, api.ErrValidation("supply the reviewed app, release, binding and restore point"))
		return
	}
	store, ok := s.store.(appRehearsalStore)
	if !ok {
		writePostgresRehearsalAdmission(w, nil, "", api.ErrCapacity("could not confirm hosted rehearsal admission"))
		return
	}
	ctx := r.Context()
	inputs, problem := s.checkHostedPostgresRehearsal(ctx, store, acct, parent, target)
	if problem != nil {
		writePostgresRehearsalAdmission(w, nil, "", problem)
		return
	}
	// Validate the same app shape used to construct the isolated run.
	if _, problem := s.buildAPISandboxApp(acct, inputs.runtimeApp, inputs.source.ID, ""); problem != nil {
		writePostgresRehearsalAdmission(w, nil, "", problem)
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	used, err := s.store.CountDeveloperApps(ctx, acct.ID)
	if err != nil {
		writePostgresRehearsalAdmission(w, nil, "", api.ErrCapacity("could not read available developer environment slots"))
		return
	}
	limit := limits.DeveloperApps
	if limit == 0 {
		limit = limits.DeployedApps
	}
	capacity := &api.PostgresAppRehearsalAppCapacity{Limit: limit, Used: used, Available: max(0, limit-used)}
	if capacity.Available == 0 {
		limits.DeveloperApps = limit
		writePostgresRehearsalAdmission(w, capacity, "", api.ErrPlanLimitDeveloperApps(limits, used))
		return
	}
	fingerprint, problem := s.postgresRecoveryRuntimeFingerprint(ctx, parent.AccountID, parent.ID, inputs.source.ID)
	writePostgresRehearsalAdmission(w, capacity, fingerprint, problem)
}

func writePostgresRehearsalAdmission(w http.ResponseWriter, capacity *api.PostgresAppRehearsalAppCapacity, fingerprint string, problem *api.Problem) {
	out := api.PostgresAppRehearsalAdmission{
		Status: api.PostgresRehearsalApprovalRequired, Code: "rehearsal_admission_ready",
		Detail:     "The hosted runner, reviewed workload and observed app capacity support submission.",
		NextAction: "review_and_submit_rehearsal", CheckedAt: time.Now().UTC(), AppCapacity: capacity, RuntimeConfigFingerprint: fingerprint,
	}
	if problem != nil {
		out.Status, out.Code, out.Detail = api.PostgresRehearsalAdmissionBlocked, problem.Code, problem.Detail
		out.NextAction = "review_rehearsal_requirements"
		switch {
		case problem.Code == "rehearsal_hosted_disabled":
			out.NextAction = "check_hosted_rehearsal_availability"
		case problem.Status >= http.StatusInternalServerError:
			out.Status, out.NextAction = api.PostgresRehearsalAdmissionUnknown, "retry_rehearsal_plan"
		case problem.Code == api.CodePlanLimitDeveloperApps:
			out.NextAction = "free_developer_environment_slot"
		case problem.Code == "rehearsal_workspace_unsupported":
			out.NextAction = "select_personal_workspace"
		case problem.Code == "rehearsal_release_unsupported":
			out.NextAction = "select_supported_release"
		case problem.Code == "rehearsal_backend_unsupported":
			out.NextAction = "select_supported_database"
		case problem.Code == "rehearsal_target_changed" || problem.Code == "rehearsal_release_changed" ||
			problem.Code == "rehearsal_environment_changed" || problem.Code == "rehearsal_configuration_changed":
			out.NextAction = "refresh_rehearsal_plan"
		}
	}
	writeJSON(w, http.StatusOK, out)
}
