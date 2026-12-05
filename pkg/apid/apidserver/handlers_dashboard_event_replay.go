package apidserver

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appevents"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) setDashboardEventReplay(r *http.Request, acct state.Account, query dashboardEventLookup, entry state.EventReceiptRecipient, item *dashboard.EventDetailRecipient) {
	target, ok := dashboardEventDeadLetterTarget(entry)
	if !ok {
		return
	}
	if _, supported := s.store.(state.DeadLetterInvocationReplayStore); !supported {
		return
	}
	if _, writable := s.dashboardEventReplayApp(r, acct, entry.AppID); !writable {
		return
	}
	item.ReplayURL = dashboardEventDetailReplayPath + "?" + query.values().Encode()
	item.DeadLetterID, item.ReplayGeneration = target.DeadLetterID, target.ReplayGeneration
}

func dashboardEventDeadLetterTarget(entry state.EventReceiptRecipient) (state.DeadLetterInvocationReplayTarget, bool) {
	execution := entry.Execution
	if entry.Recovery != nil {
		execution = entry.Recovery.LatestReplay
	}
	if entry.HandlerReplayMode != "dead_letter_replay" || entry.HandlerReplayDeadLetterID == "" ||
		execution == nil || execution.State != string(state.InvocationDeadLetter) {
		return state.DeadLetterInvocationReplayTarget{}, false
	}
	return state.DeadLetterInvocationReplayTarget{
		DeadLetterID: entry.HandlerReplayDeadLetterID, InvocationID: execution.InvocationID, ReplayGeneration: execution.ReplayGeneration,
	}, true
}

func (s *server) dashboardEventReplayApp(r *http.Request, acct state.Account, appID string) (state.App, bool) {
	if appID == "" {
		return state.App{}, false
	}
	app, err := s.store.AppByID(r.Context(), appID)
	if err != nil || app.Status == state.AppDeleted || !dashboardAppOwner(r, &acct, app) {
		return state.App{}, false
	}
	writable, err := s.deadLetterWritable(r.Context(), actorAccount(r, acct), app)
	return app, err == nil && writable
}

func (s *server) dashboardEventActionAccount(w http.ResponseWriter, r *http.Request) (state.Account, bool) {
	w.Header().Set("Cache-Control", "no-store")
	acct, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return state.Account{}, false
	}
	actor := actorAccount(r, acct)
	if err := middleware.VerifyAuthenticatedNamed(s.sessions, r, dashboardFailedEventsAction, actor.ID, dashboardFailedEventsCSRFCookie); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid CSRF token", "please reload the page and try again"))
		return state.Account{}, false
	}
	return acct, true
}

func (s *server) dashboardReplayEventRecipient(w http.ResponseWriter, r *http.Request) {
	acct, ok := s.dashboardEventActionAccount(w, r)
	if !ok {
		return
	}
	query, validation := parseDashboardEventLookup(r.URL.Query())
	query.routingHistory = false
	generation, err := strconv.ParseInt(r.PostFormValue("replay_generation"), 10, 64)
	deadLetterID := r.PostFormValue("dead_letter_id")
	if validation != "" || query.source == "" || query.subscription == "" || query.acceptanceID <= 0 || err != nil || generation < 0 || deadLetterID == "" {
		api.WriteProblem(w, api.ErrValidation("A receipt acceptance, subscription, and dead-letter replay target are required."))
		return
	}
	entry, err := s.dashboardEventReplayRecipient(r, acct, query)
	if errors.Is(err, state.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.redirectDashboardEventReplay(w, r, query, err)
		return
	}
	app, writable := s.dashboardEventReplayApp(r, acct, entry.AppID)
	if !writable {
		http.NotFound(w, r)
		return
	}
	s.replayDashboardEventDeadLetter(w, r, actorAccount(r, acct).ID, query, app, entry, deadLetterID, generation)
}

func (s *server) dashboardEventReplayRecipient(r *http.Request, acct state.Account, query dashboardEventLookup) (state.EventReceiptRecipient, error) {
	cursor, err := appevents.DecodeEventReceiptCursor(query.after, acct.ID, query.source, query.id)
	if err != nil {
		return state.EventReceiptRecipient{}, state.ErrNotFound
	}
	receipt, err := s.appEvents.ReadEventReceipt(r.Context(), acct, query.source, query.id, cursor, dashboardEventPageSize)
	if err != nil {
		return state.EventReceiptRecipient{}, err
	}
	if !query.matches(receipt) {
		return state.EventReceiptRecipient{}, state.ErrNotFound
	}
	for _, entry := range receipt.Recipients {
		if entry.SubscriptionID == query.subscription {
			return entry, nil
		}
	}
	return state.EventReceiptRecipient{}, state.ErrNotFound
}

func (s *server) replayDashboardEventDeadLetter(w http.ResponseWriter, r *http.Request, actorID string, query dashboardEventLookup, app state.App, entry state.EventReceiptRecipient, deadLetterID string, generation int64) {
	target, ok := dashboardEventDeadLetterTarget(entry)
	if !ok || target.DeadLetterID != deadLetterID || target.ReplayGeneration != generation {
		s.redirectDashboardEventReplay(w, r, query, state.ErrConflict)
		return
	}
	store, ok := s.store.(state.DeadLetterInvocationReplayStore)
	if !ok {
		s.redirectDashboardEventReplay(w, r, query, state.ErrNotFound)
		return
	}
	event, err := store.ReplayDeadLetterInvocation(r.Context(), app.AccountID, app.ID, target)
	s.observeDashboardDeadLetterAction(app.Slug, "replay", err)
	if err == nil {
		s.auditDashboardDeadLetterReplay(r, actorID, event)
	}
	s.redirectDashboardEventReplay(w, r, query, err)
}

func (s *server) redirectDashboardEventReplay(w http.ResponseWriter, r *http.Request, query dashboardEventLookup, err error) {
	status := "queued"
	anchor := "#handler-attempts"
	if query.routingHistory {
		status = "routing_queued"
		anchor = "#routing-attempts"
	}
	switch {
	case err == nil:
	case errors.Is(err, state.ErrNotFound), errors.Is(err, state.ErrConflict),
		errors.Is(err, state.ErrEventReplayAcceptanceChanged), errors.Is(err, state.ErrEventReplayGenerationChanged):
		status = "changed"
	case errors.Is(err, state.ErrKeyedReplayExpired), errors.Is(err, state.ErrEventDeliveryExpired):
		status = "expired"
	case state.IsQueueCapError(err), errors.Is(err, state.ErrEventDeliveryCapacity):
		status = "capacity"
	default:
		status = "error"
		s.log.WarnContext(r.Context(), "dashboard event: recover recipient", "acceptance_id", query.acceptanceID, "subscription_id", query.subscription, "routing", query.routingHistory, "err", err)
	}
	query.attemptsAfter, query.routingBefore = "", ""
	values := query.values()
	values.Set("replay", status)
	http.Redirect(w, r, dashboardEventDetailPath+"?"+values.Encode()+anchor, http.StatusSeeOther)
}

func dashboardEventReplayMessage(status string) string {
	switch status {
	case "queued":
		return "Replay queued."
	case "routing_queued":
		return "Routing retry queued."
	case "changed":
		return "This delivery changed. Review the current receipt before trying again."
	case "expired":
		return "The delivery deadline has passed."
	case "capacity":
		return "Queue capacity is temporarily unavailable."
	case "error":
		return "Replay could not be queued. Try again."
	default:
		return ""
	}
}
