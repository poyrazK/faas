package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appevents"
	"github.com/onebox-faas/faas/pkg/state"
)

const deadLetterEventsMaxLimit = 200

func deadLetterEventResponse(ev state.DeadLetterEvent) api.DeadLetterEvent {
	return api.DeadLetterEvent{
		ID:            ev.ID,
		AppID:         ev.AppID,
		Source:        ev.Source,
		SourceID:      ev.SourceID,
		Origin:        ev.Origin,
		TriggerID:     ev.TriggerID,
		Payload:       ev.Payload,
		Headers:       ev.Headers,
		ErrorKind:     ev.ErrorKind,
		ErrorDetail:   ev.ErrorDetail,
		RetryCount:    ev.RetryCount,
		FirstFailedAt: ev.FirstFailedAt,
		LastFailedAt:  ev.LastFailedAt,
		ReplayedAt:    ev.ReplayedAt,
		CreatedAt:     ev.CreatedAt,
	}
}

func deadLetterEventResponseForApp(ev state.DeadLetterEvent, appSlug string) api.DeadLetterEvent {
	out := deadLetterEventResponse(ev)
	out.AppSlug = appSlug
	return out
}

// deadLetterMissing treats an id that cannot name a dead-letter event (PgStore
// rejects a non-UUID with ErrInvalidArgument) like an unknown one. MemStore
// already answered ErrNotFound for both. production-us hunt #4: `dlq inspect
// <app> not-an-id` returned 500 Internal Error.
func deadLetterMissing(err error) bool {
	return errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrInvalidArgument)
}

func deadLetterNotFound(id string) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeNotFound,
		"Dead-letter event not found", "no dead-letter event with id "+strconv.Quote(id)+" belongs to this app.")
}

// deadLetterCursor reads the before parameter and refuses one that is no
// dead-letter event id; Postgres refused it as a 500.
func deadLetterCursor(r *http.Request) (string, *api.Problem) {
	raw := r.URL.Query().Get("before")
	if raw == "" {
		return "", nil
	}
	if len(raw) > 36 || uuid.Validate(raw) != nil { // 36 leaves out the URN form
		return "", api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid before cursor",
			"before must be a next_before value returned by this list")
	}
	return raw, nil
}

// deadLetterCursorGone tells the end of the list from a cursor whose event is
// gone, purged or never there: both read as an empty page, and a client that
// pages took the second for the end.
func deadLetterCursorGone(ctx context.Context, before string, found int, lookup func(context.Context) error) *api.Problem {
	if before == "" || found > 0 || !deadLetterMissing(lookup(ctx)) {
		return nil
	}
	return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid before cursor",
		"the event before names no longer exists; start again from the first page")
}

func (s *server) listDeadLetterEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	limit, ok := parseAccountDeadLetterLimit(w, r, "list")
	if !ok {
		return
	}
	before, problem := deadLetterCursor(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	events, err := s.store.ListDeadLetterEvents(r.Context(), app.ID, limit, before)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("dead-letter events"))
		return
	}
	if problem := deadLetterCursorGone(r.Context(), before, len(events), func(ctx context.Context) error {
		_, err := s.store.DeadLetterEventByID(ctx, app.ID, before)
		return err
	}); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	out := api.DeadLetterEventsResponse{AppSlug: app.Slug, Events: make([]api.DeadLetterEvent, 0, len(events))}
	for _, ev := range events {
		out.Events = append(out.Events, deadLetterEventResponseForApp(ev, app.Slug))
	}
	if len(events) == limit && len(events) > 0 {
		out.NextBefore = events[len(events)-1].ID
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) getDeadLetterEvent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	ev, err := s.store.DeadLetterEventByID(r.Context(), app.ID, r.PathValue("id"))
	if err != nil {
		if deadLetterMissing(err) {
			api.WriteProblem(w, deadLetterNotFound(r.PathValue("id")))
			return
		}
		api.WriteProblem(w, api.ErrInternal("dead-letter event"))
		return
	}
	out := deadLetterEventResponseForApp(ev, app.Slug)
	s.addDeadLetterReplayHistory(r, ev, &out)
	writeJSON(w, http.StatusOK, out)
}

// addDeadLetterReplayHistory reports how often an invocation entry was
// replayed. prod 2026-11-19: a replay that failed again came back under the
// same id with no sign it had been replayed. Best effort: a failed lookup
// leaves the entry as it is.
func (s *server) addDeadLetterReplayHistory(r *http.Request, ev state.DeadLetterEvent, out *api.DeadLetterEvent) {
	if ev.Source != "invocation" || ev.SourceID == "" {
		return
	}
	inv, err := s.store.InvocationByID(r.Context(), ev.SourceID)
	if err != nil || inv.AppID != ev.AppID || inv.ReplayGeneration <= 0 {
		return
	}
	out.ReplayCount = inv.ReplayGeneration
	out.LastReplayedAt = inv.LastReplayedAt
}

func (s *server) replayDeadLetterEvent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	ev, err := s.store.ReplayDeadLetterEvent(r.Context(), acct.ID, app.ID, r.PathValue("id"))
	if err != nil {
		if deadLetterMissing(err) {
			s.ops.ObserveDLQReplay(app.Slug, "not_found")
			api.WriteProblem(w, deadLetterNotFound(r.PathValue("id")))
			return
		}
		s.ops.ObserveDLQReplay(app.Slug, deadLetterReplayFailure(err))
		api.WriteProblem(w, appevents.EventDeliveryReplayProblem(err, "dead-letter replay"))
		return
	}
	s.ops.ObserveDLQReplay(app.Slug, "success")
	s.audit.Emit(r.Context(), "app.dlq.event_replayed", &acct.ID, map[string]any{
		"app_id": app.ID, "event_id": ev.ID, "source": ev.Source, "source_id": ev.SourceID,
	})
	writeJSON(w, http.StatusAccepted, deadLetterEventResponseForApp(ev, app.Slug))
}

func (s *server) replayAllDeadLetterEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	limit := deadLetterEventsMaxLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > deadLetterEventsMaxLimit {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeBadRequest,
				"Invalid dead-letter replay limit", "limit must be between 1 and 200"))
			return
		}
		limit = n
	}
	replayed, err := s.store.ReplayDeadLetterEvents(r.Context(), acct.ID, app.ID, limit)
	if err != nil {
		s.ops.ObserveDLQReplay(app.Slug, "error")
		api.WriteProblem(w, appevents.EventDeliveryReplayProblem(err, "dead-letter replay"))
		return
	}
	for i := 0; i < replayed; i++ {
		s.ops.ObserveDLQReplay(app.Slug, "success")
	}
	if replayed > 0 {
		s.audit.Emit(r.Context(), "app.dlq.event_replayed", &acct.ID, map[string]any{
			"app_id": app.ID, "count": replayed, "operation": "batch",
		})
	}
	writeJSON(w, http.StatusAccepted, api.DeadLetterReplayAllResponse{AppSlug: app.Slug, Replayed: replayed})
}

func (s *server) deleteDeadLetterEvent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	if err := s.store.DeleteDeadLetterEvent(r.Context(), acct.ID, app.ID, r.PathValue("id")); err != nil {
		if deadLetterMissing(err) {
			s.ops.ObserveDLQPurge(app.Slug, "not_found")
			api.WriteProblem(w, deadLetterNotFound(r.PathValue("id")))
			return
		}
		s.ops.ObserveDLQPurge(app.Slug, "error")
		api.WriteProblem(w, api.ErrInternal("dead-letter purge"))
		return
	}
	s.ops.ObserveDLQPurge(app.Slug, "success")
	s.audit.Emit(r.Context(), "app.dlq.purged", &acct.ID, map[string]any{
		"app_id": app.ID, "event_id": r.PathValue("id"), "count": 1,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) purgeDeadLetterEvents(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	limit := deadLetterEventsMaxLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > deadLetterEventsMaxLimit {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeBadRequest,
				"Invalid dead-letter purge limit", "limit must be between 1 and 200"))
			return
		}
		limit = n
	}
	purged, err := s.store.DeleteDeadLetterEvents(r.Context(), acct.ID, app.ID, limit)
	if err != nil {
		s.ops.ObserveDLQPurge(app.Slug, "error")
		api.WriteProblem(w, api.ErrInternal("dead-letter purge"))
		return
	}
	for i := 0; i < purged; i++ {
		s.ops.ObserveDLQPurge(app.Slug, "success")
	}
	if purged > 0 {
		s.audit.Emit(r.Context(), "app.dlq.purged", &acct.ID, map[string]any{
			"app_id": app.ID, "count": purged, "operation": "batch",
		})
	}
	writeJSON(w, http.StatusOK, api.DeadLetterPurgeResponse{AppSlug: app.Slug, Purged: purged})
}

// deadLetterReplayFailure labels a failed replay for faas_dlq_replayed_total:
// refusing an entry that cannot be replayed is the caller's 409, not an error.
func deadLetterReplayFailure(err error) string {
	if errors.Is(err, state.ErrDeadLetterNotReplayable) || errors.Is(err, state.ErrKeyedReplayExpired) {
		return "other"
	}
	return "error"
}
