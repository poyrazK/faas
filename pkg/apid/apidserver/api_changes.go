// adr: 20270101120000 — API change check.
package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apichange"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (s *server) registerAPIChangeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/deployments/{id}/api-changes", s.authLimited(s.requireScope(api.ScopesReadSurface...)(s.getAPIChanges)))
}

// getAPIChanges serves GET /v1/deployments/{id}/api-changes.
func (s *server) getAPIChanges(w http.ResponseWriter, r *http.Request, acct state.Account) {
	d, _, ok := s.loadCanaryDeployment(w, r, acct)
	if !ok {
		return
	}
	record := state.APIChangeRecord{Status: api.APIChangesNotChecked}
	store, ok := optional.As[state.APIChangeStore](s.store)
	if ok {
		saved, err := store.DeploymentAPIChanges(r.Context(), d.ID)
		switch {
		case err == nil:
			record = saved
		case !errors.Is(err, state.ErrNotFound):
			logCustomerFailure(s.log, "read API changes", err)
			api.WriteProblem(w, api.ErrInternal("Gregale could not read the API changes.").WithHint("Retry in a moment."))
			return
		}
	}
	record.DeploymentID = d.ID
	out := apichange.Response(record)
	if len(out.Changes) > 0 && record.BaselineDeploymentID != "" {
		s.addAPIChangeCallers(r.Context(), store, acct, record, &out)
	}
	writeJSON(w, http.StatusOK, out)
}

// addAPIChangeCallers counts who called what changed in the environment of the
// release it was compared with. The changes are shown without them too.
func (s *server) addAPIChangeCallers(ctx context.Context, store state.APIChangeStore, acct state.Account, record state.APIChangeRecord, out *api.APIChanges) {
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		out.CallersStatus = api.APICallersPlan
		return
	}
	out.CallersStatus = api.APICallersUnavailable
	baseline, err := s.store.DeploymentByID(ctx, record.BaselineDeploymentID)
	if err != nil {
		return
	}
	scope := baseline.Scope
	if scope == "" {
		scope = api.DefaultEnvScope
	}
	since := time.Now().UTC().AddDate(0, 0, -min(api.APIChangeCallerDays, limits.DebugTelemetryRetentionDays))
	calls, err := store.ListAPIRouteCalls(ctx, baseline.AppID, scope, since)
	if err != nil {
		s.log.Warn("read callers of changed API routes", "deployment_id", record.DeploymentID, "err", err)
		return
	}
	out.CallersStatus, out.CallersSince = api.APICallersKnown, &since
	apichange.AddCallers(out, record, calls)
}
