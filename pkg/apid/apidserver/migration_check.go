// adr: 20261227090000 — migration check.
package apidserver

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/migrationcheck"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (s *server) registerMigrationCheckRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/deployments/{id}/migration-check", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getMigrationCheck)))
}

// getMigrationCheck serves GET /v1/deployments/{id}/migration-check.
func (s *server) getMigrationCheck(w http.ResponseWriter, r *http.Request, acct state.Account) {
	d, _, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	record := state.MigrationCheckRecord{Status: api.MigrationCheckNotChecked}
	if store, ok := optional.As[state.MigrationCheckStore](s.store); ok {
		saved, err := store.DeploymentMigrationCheck(r.Context(), d.ID)
		switch {
		case err == nil:
			record = saved
		case !errors.Is(err, state.ErrNotFound):
			logCustomerFailure(s.log, "read migration check", err)
			api.WriteProblem(w, api.ErrInternal("Gregale could not read the migration check.").WithHint("Retry in a moment."))
			return
		}
	}
	record.DeploymentID = d.ID
	writeJSON(w, http.StatusOK, migrationcheck.Response(record))
}
