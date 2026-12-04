package apidserver

import (
	"context"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apphealth"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Read-only evidence projection. Ownership is resolved before any telemetry
// fetch. It never calls a scheduler, VM manager, or customer endpoint.
func (s *server) getAppHealth(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if app, assessment, ok := s.collectAppHealth(w, r, acct); ok {
		triage := assessment.CurrentTriage(time.Now())
		if triage.Code == api.AppHealthTriageRequestErrors {
			triage.Next = s.appHealthRequestEvidence(r, acct, app, assessment)
		}
		assessment.Triage = &triage
		writeJSON(w, http.StatusOK, assessment)
	}
}

// collectAppHealth assesses the request's app in its environment scope, or
// writes the problem and returns false. The app health and app status routes
// share it (ADR-20261030151810), so both read the same bounded evidence.
func (s *server) collectAppHealth(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, api.AppHealthResponse, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug")) //nolint:contextcheck // loadApp uses r.Context().
	if !ok {
		return state.App{}, api.AppHealthResponse{}, false
	}
	app, environment, problem := s.appEnvironmentSettings(w, r, acct, app, false)
	if problem != nil {
		api.WriteProblem(w, problem)
		return state.App{}, api.AppHealthResponse{}, false
	}
	scope := api.DefaultEnvScope
	if environment.ID != "" {
		scope = environment.Slug
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.AppHealthCollectionTimeout)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	assessment := apphealth.CollectScopeWith(ctx, s.store, s.promqlClient, app, scope, apphealth.Options{
		MetricsAllowed: acct.Plan.PerAppMetricsAllowed(),
		AssessWorkers:  s.platformFlagEnabled(platformflags.AppHealthWorkers, acct),
		AssessMemory:   s.platformFlagEnabled(platformflags.AppHealthMemory, acct),
		Plan:           acct.Plan,
	})
	if environment.ID != "" {
		current, err := s.store.ProjectEnvironmentBySlug(ctx, acct.ID, app.ProjectID, scope)
		if err != nil || current.ID != environment.ID {
			api.WriteProblem(w, api.NewProblem(409, api.CodeConflict, "Environment changed", "Inspect the environment again"))
			return state.App{}, api.AppHealthResponse{}, false
		}
		assessment.ProjectID, assessment.EnvironmentID = app.ProjectID, environment.ID
	}
	return app, assessment, true
}

func (s *server) appHealthRequestEvidence(r *http.Request, acct state.Account, app state.App, assessment api.AppHealthResponse) *api.AppHealthNextAction {
	// The health endpoint remains available to MFA-pending sessions. Only
	// callers who can open the debugger receive an exact request selector.
	pending, _ := middleware.MFAPendingFrom(r)
	const evidenceRoute = "GET /v1/apps/{slug}/debug/requests/{req_id}/evidence"
	if pending || !api.MustLimitsFor(acct.Plan).DebugTelemetryEnabled ||
		s.capGate != nil && (!s.capGate.Released(evidenceRoute) || !s.capGate.Allowed(evidenceRoute, flagSubject(r, acct))) {
		return nil
	}
	asOf, err := time.Parse(time.RFC3339Nano, assessment.MetricsAsOf)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	rows, err := s.rolloutEvidence().RecentExactFailures(ctx, app.ID, assessment.ServingDeploymentIDs,
		asOf.Add(-api.AppHealthMetricsWindow), asOf)
	if err != nil || len(rows) == 0 || rows[0].ID == "" || rows[0].DeploymentID == "" {
		return nil
	}
	return &api.AppHealthNextAction{
		Kind: api.AppHealthInspectRequest, RequestID: rows[0].ID, DeploymentID: rows[0].DeploymentID,
	}
}
