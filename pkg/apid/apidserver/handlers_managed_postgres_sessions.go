package apidserver

import (
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dbquerycontrol"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) listManagedPostgresSessions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	if query := r.URL.Query(); query.Has("pid") || query.Has("backend_start") {
		s.lookupManagedPostgresSession(w, r, acct)
		return
	}
	report, err := s.managedPostgres.ListSessions(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}

func (s *server) lookupManagedPostgresSession(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !postgresAccountWideAccess(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Account-wide PostgreSQL access required", "targeted session inspection covers database-wide activity"))
		return
	}
	query := r.URL.Query()
	pid, err := strconv.ParseInt(query.Get("pid"), 10, 32)
	if err != nil || pid <= 0 || len(query["pid"]) != 1 {
		api.WriteProblem(w, api.ErrValidation("pid must be a positive PostgreSQL process ID"))
		return
	}
	var backendStart *time.Time
	if query.Has("backend_start") {
		at, err := time.Parse(time.RFC3339Nano, query.Get("backend_start"))
		if err != nil || at.IsZero() || len(query["backend_start"]) != 1 {
			api.WriteProblem(w, api.ErrValidation("backend_start must be an RFC3339 timestamp"))
			return
		}
		backendStart = &at
	}
	report, err := s.managedPostgres.LookupSession(r.Context(), acct.ID, r.PathValue("id"), int32(pid), backendStart)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}

func (s *server) cancelManagedPostgresQuery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	var req api.CancelManagedPostgresQueryRequest
	if err := decodeJSONSized(r, &req, 4<<10); err != nil || !dbquerycontrol.ValidID(req.TargetID) {
		api.WriteProblem(w, api.ErrValidation("target_id must be a nonzero UUID from the sessions view"))
		return
	}
	report, err := s.managedPostgres.CancelQuery(r.Context(), acct.ID, r.PathValue("id"), req.TargetID)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}
