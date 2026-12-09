package apidserver

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/dbqueryerrors"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getManagedPostgresErrorHistory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid PostgreSQL error history query parameters"))
		return
	}
	seconds, limit := 3600, dbqueryerrors.DefaultResultLimit
	if query.Has("since_seconds") {
		seconds, err = strconv.Atoi(query.Get("since_seconds"))
		if err != nil || seconds < 1 || seconds > int(dbqueryerrors.Retention/time.Second) {
			api.WriteProblem(w, api.ErrValidation("since_seconds must be from 1 to 86400"))
			return
		}
	}
	if query.Has("limit") {
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || limit > dbqueryerrors.MaxResultLimit {
			api.WriteProblem(w, api.ErrValidation("limit must be from 1 to 100"))
			return
		}
	}
	var report api.ManagedPostgresErrorHistory
	if query.Has("from") || query.Has("until") || query.Has("binding") {
		window, problem := postgresErrorHistoryWindow(r.PathValue("id"), query)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		report, err = s.managedPostgres.ErrorHistoryBetween(r.Context(), acct.ID, window, query.Get("sqlstate"), limit)
	} else {
		report, err = s.managedPostgres.ErrorHistory(r.Context(), acct.ID, r.PathValue("id"), time.Duration(seconds)*time.Second, query.Get("sqlstate"), limit)
	}
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}

func postgresErrorHistoryWindow(database string, query url.Values) (api.ManagedPostgresErrorHistoryWindow, *api.Problem) {
	window := api.ManagedPostgresErrorHistoryWindow{DatabaseID: database, Binding: query.Get("binding")}
	if query.Has("since_seconds") || len(query["from"]) != 1 || len(query["until"]) != 1 || len(query["binding"]) > 1 {
		return window, api.ErrValidation("provide one from and until timestamp for an exact window without since_seconds")
	}
	from, fromErr := time.Parse(time.RFC3339Nano, query.Get("from"))
	until, untilErr := time.Parse(time.RFC3339Nano, query.Get("until"))
	if fromErr != nil || untilErr != nil || !from.Before(until) || until.Sub(from) > dbqueryerrors.Retention {
		return window, api.ErrValidation("provide a positive window up to 24 hours using RFC 3339 timestamps")
	}
	if query.Has("binding") && window.Binding != api.PostgresUnattributedBinding && !dbqueryerrors.ValidID(window.Binding) {
		return window, api.ErrValidation("binding must be a binding UUID or unattributed")
	}
	window.From, window.Until = from.UTC(), until.UTC()
	return window, nil
}

func (s *server) setManagedPostgresErrorHistory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	var request struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSONSized(r, &request, 1<<10); err != nil || request.Enabled == nil {
		api.WriteProblem(w, api.ErrValidation("enabled is required"))
		return
	}
	report, err := s.managedPostgres.SetErrorHistory(r.Context(), acct.ID, r.PathValue("id"), *request.Enabled)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	s.audit.Emit(r.Context(), "managed_postgres.error_history.configured", &acct.ID, postgresaccess.AuditData(r.Context(), map[string]any{
		"database_id": report.DatabaseID, "enabled": report.Enabled,
	}))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}
