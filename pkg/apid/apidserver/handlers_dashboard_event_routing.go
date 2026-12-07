package apidserver

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) setDashboardRoutingDetails(r *http.Request, acct state.Account, target dashboardEventLookup, acceptedAt time.Time, recipient state.EventReceiptRecipient, item *dashboard.EventDetailRecipient) {
	if item.FanoutHistoryURL == "" {
		return
	}
	target.routingHistory = true
	item.RoutingAttemptsURL = target.URL() + "#routing-attempts"
	if !dashboardRoutingRetryEligible(recipient) {
		return
	}
	if _, supported := s.store.(state.EventFanoutGenerationGuardedReplayStore); !supported {
		return
	}
	if _, writable := s.dashboardEventReplayApp(r, acct, recipient.AppID); writable {
		if deadline := recipient.Routing.DeliveryDeadlineAt; deadline != nil && !deadline.After(time.Now()) {
			item.RoutingRetryExpired = true
			return
		}
		target.acceptedAt = &acceptedAt
		item.RoutingRetryURL = dashboardEventRoutingRetryPath + "?" + target.values().Encode()
	}
}

func dashboardRoutingRetryEligible(entry state.EventReceiptRecipient) bool {
	return entry.RoutingReplayEligible && entry.Routing.Generation != nil &&
		(entry.Origin == "" || entry.Origin == "acceptance")
}

func (s *server) loadDashboardRoutingAttempts(r *http.Request, log *slog.Logger, query dashboardEventLookup, receipt state.EventReceipt, recipient state.EventReceiptRecipient, item *dashboard.EventDetailRecipient) {
	item.RoutingAttemptsSelected = true
	history, before, err := s.appEvents.ReadReceiptRoutingAttempts(r.Context(), receipt, recipient, query.routingBefore, dashboardEventPageSize)
	switch {
	case errors.Is(err, state.ErrInvalidArgument):
		item.RoutingAttemptsMessage = "Invalid routing history page."
	case errors.Is(err, state.ErrConflict), errors.Is(err, state.ErrNotFound):
		item.RoutingAttemptsMessage = "Routing history is unavailable for this acceptance."
	case err != nil:
		log.WarnContext(r.Context(), "dashboard event: read routing history", "acceptance_id", receipt.OutboxID, "subscription_id", recipient.SubscriptionID, "err", err)
		item.RoutingAttemptsMessage = "Routing history is temporarily unavailable."
	case len(history) == 0:
		item.RoutingAttemptsMessage = "No routing attempts are retained."
	default:
		for _, attempt := range history {
			item.RoutingAttempts = append(item.RoutingAttempts, dashboard.EventDetailRoutingAttempt(attempt))
		}
		if before != "" {
			query.routingBefore = before
			item.OlderRoutingAttemptsURL = query.URL() + "#routing-attempts"
		}
	}
}

func (s *server) dashboardRetryEventRouting(w http.ResponseWriter, r *http.Request) {
	acct, ok := s.dashboardEventActionAccount(w, r)
	if !ok {
		return
	}
	query, validation := parseDashboardEventLookup(r.URL.Query())
	query.routingHistory = true
	generation, err := strconv.ParseInt(r.PostFormValue("routing_generation"), 10, 64)
	if validation != "" || query.source == "" || query.subscription == "" || query.acceptanceID <= 0 ||
		query.acceptedAt == nil || err != nil || generation < 0 {
		api.WriteProblem(w, api.ErrValidation("An event acceptance, subscription, and routing generation are required."))
		return
	}
	recipient, err := s.dashboardEventReplayRecipient(r, acct, query)
	if errors.Is(err, state.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.redirectDashboardEventReplay(w, r, query, err)
		return
	}
	app, writable := s.dashboardEventReplayApp(r, acct, recipient.AppID)
	if !writable {
		http.NotFound(w, r)
		return
	}
	if !dashboardRoutingRetryEligible(recipient) || *recipient.Routing.Generation != generation {
		s.redirectDashboardEventReplay(w, r, query, state.ErrConflict)
		return
	}
	store, ok := s.store.(state.EventFanoutGenerationGuardedReplayStore)
	if !ok {
		http.NotFound(w, r)
		return
	}
	err = store.ReplayFailedPublishedEventRecipientWithReplayGuards(r.Context(), app.AccountID, app.ID,
		query.source, query.id, recipient.SubscriptionID, false, *query.acceptedAt, generation)
	s.redirectDashboardEventReplay(w, r, query, err)
}
