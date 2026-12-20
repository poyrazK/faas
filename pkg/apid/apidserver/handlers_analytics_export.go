package apidserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsarchive"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Analytics export download (ADR 20261205221000 §5): an environment's raw
// events as NDJSON pages of api.AnalyticsExportPageRows, oldest first; the
// X-Gregale-Next-Cursor header names the next page.

// analyticsExportDefaultDays is the range a download covers without from.
const analyticsExportDefaultDays = 7

func (s *server) exportAnalyticsEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return
	}
	now := time.Now().UTC()
	q, cur, problem := analyticsExportQuery(r, sc.env.ID, api.Plan(acct.Plan).AnalyticsRetentionDays(), now)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	rows, next, err := s.analyticsExport(sc.sources).Page(r.Context(), q, cur, now)
	if errors.Is(err, analyticsarchive.ErrUnavailable) {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "analytics_archive_unavailable", "Analytics archive unavailable",
			fmt.Sprintf("this range includes archived days and the archive cannot be read right now; retry, or start from within the last %d days", api.AnalyticsHotDays)))
		return
	}
	if errors.Is(err, analyticsarchive.ErrCursorExpired) {
		api.WriteProblem(w, api.ErrValidation("this download's cursor has expired; start the download again"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("analytics export unavailable"))
		return
	}
	if next != "" {
		w.Header().Set(api.AnalyticsExportNextCursorHeader, next)
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	for _, row := range rows {
		if err := enc.Encode(analyticsExportEvent(row)); err != nil {
			return
		}
	}
}

// analyticsExportQuery reads from, until (RFC 3339, default the last 7
// days, never before the plan's retention), event and cursor.
func analyticsExportQuery(r *http.Request, environmentID string, retentionDays int, now time.Time) (state.AnalyticsExportQuery, analyticsarchive.Cursor, *api.Problem) {
	v := r.URL.Query()
	q := state.AnalyticsExportQuery{EnvironmentID: environmentID, Name: v.Get("event"), Until: now,
		From: now.AddDate(0, 0, -analyticsExportDefaultDays), Limit: api.AnalyticsExportPageRows}
	for _, p := range []struct {
		key string
		dst *time.Time
	}{{"from", &q.From}, {"until", &q.Until}} {
		if raw := v.Get(p.key); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return q, analyticsarchive.Cursor{}, api.ErrValidation(p.key + " must be an RFC 3339 time such as 2026-12-01T00:00:00Z")
			}
			*p.dst = t.UTC()
		}
	}
	if earliest := now.AddDate(0, 0, -retentionDays); q.From.Before(earliest) {
		q.From = earliest
	}
	if !q.Until.After(q.From) {
		return q, analyticsarchive.Cursor{}, api.ErrValidation("until must be after from, within the plan's analytics retention")
	}
	if q.Name != "" && !flags.ValidEventName(q.Name) {
		return q, analyticsarchive.Cursor{}, api.ErrValidation("event must be an event name")
	}
	cur, ok := analyticsarchive.ParseCursor(v.Get("cursor"))
	if !ok {
		return q, cur, api.ErrValidation("cursor must be the " + api.AnalyticsExportNextCursorHeader + " value of the previous page")
	}
	return q, cur, nil
}

func analyticsExportEvent(row state.AnalyticsExportRow) api.AnalyticsExportEvent {
	return api.AnalyticsExportEvent{ID: row.ID, Name: row.Name, At: row.At.UTC(), CustomerID: row.CustomerID, SubjectHash: row.SubjectHash,
		Value: row.Value, Properties: row.Properties, Flags: row.Flags, Source: row.Source}
}
