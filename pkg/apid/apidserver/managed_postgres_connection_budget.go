package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	postgresapi "github.com/onebox-faas/faas/pkg/apid/managedpostgres"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) managedPostgresConnectionBudget(w http.ResponseWriter, r *http.Request, acct state.Account) {
	postgresapi.ConnectionBudgetHandler{Service: s.managedPostgresBindings, Problem: managedPostgresProblem}.Database(w, r, acct)
}

func (s *server) appDataAPIPoolEvidence(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if s.managedPostgresBindings == nil {
		managedPostgresProblem(w, managedpostgres.ErrUnavailable)
		return
	}
	_, environment, problem := s.appEnvironmentSettings(w, r, acct, app, false)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	target := managedpostgres.DataAPIPoolTarget{AccountID: acct.ID, AppID: app.ID, Scope: api.DefaultEnvScope, BindingID: r.PathValue("binding")}
	if environment.ID != "" {
		target.ProjectID, target.EnvironmentID, target.Scope = environment.ProjectID, environment.ID, environment.Slug
	}
	evidence, err := s.managedPostgresBindings.DataAPIPoolEvidence(r.Context(), target)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, evidence)
}

func (s *server) appDataAPIConnectionBudget(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	postgresapi.ConnectionBudgetHandler{Service: s.managedPostgresBindings, Problem: managedPostgresProblem}.App(w, r, acct, app)
}

func (s *server) reportDataAPIRuntimeConnections(w http.ResponseWriter, r *http.Request) {
	var service postgresapi.RuntimeConnectionRecorder
	if s.managedPostgresBindings != nil {
		service = s.managedPostgresBindings
	}
	postgresapi.RuntimeConnectionHandler{Service: service, Verifier: s.workloadVerifier, Problem: managedPostgresProblem}.Report(w, r)
}
