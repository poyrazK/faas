package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// duringReleaseStart answers 409 for a value write that named no scope and
// landed in default just as the project's first production release took over
// (ADR-20261223170000): no deployment reads it there. The release start holds
// value writes off while it checks and commits, so a write is either in the
// release or finds it active here.
func (s *server) duringReleaseStart(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if r.URL.Query().Get(scopeQueryParam) != "" || !s.runtimeBool(runtimeConfigProjectReleaseStart, false) {
			next(w, r, acct)
			return
		}
		app, err := s.store.AppBySlug(r.Context(), r.PathValue("slug"))
		if err != nil || app.AccountID != acct.ID || app.ProjectID == "" {
			next(w, r, acct)
			return
		}
		if released, err := state.AppInProductionRelease(r.Context(), s.store, app); err != nil || released {
			next(w, r, acct)
			return
		}
		answer := &undoRecorder{header: w.Header().Clone()}
		next(answer, r, acct)
		if answer.status < http.StatusBadRequest {
			released, err := state.AppInProductionRelease(r.Context(), s.store, app)
			if err != nil {
				api.WriteProblem(w, api.ErrCapacity("the change was saved, but its environment could not be confirmed; save it again"))
				return
			}
			if released {
				api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Production release started",
					"the project's first production release started while this change was saved, so production does not have it; make the change again"))
				return
			}
		}
		for key, values := range answer.header {
			w.Header()[key] = values
		}
		if answer.status != 0 {
			w.WriteHeader(answer.status)
		}
		_, _ = w.Write(answer.body.Bytes())
	}
}
