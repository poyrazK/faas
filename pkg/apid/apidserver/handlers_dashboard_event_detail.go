package apidserver

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appevents"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/httpsec"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	dashboardEventDetailPath       = "/dashboard/failed-events/event"
	dashboardEventDetailReplayPath = dashboardEventDetailPath + "/replay"
	dashboardEventRoutingRetryPath = dashboardEventDetailPath + "/retry-routing"
	dashboardEventPageSize         = 25
)

type dashboardEventLookup struct {
	source, id, after, subscription, attemptsAfter string
	routingBefore                                  string
	routingHistory                                 bool
	acceptanceID                                   int64
	acceptedAt                                     *time.Time
}

func (q dashboardEventLookup) URL() string {
	return dashboardEventDetailPath + "?" + q.values().Encode()
}

func (q dashboardEventLookup) values() url.Values {
	values := url.Values{"source": {q.source}, "id": {q.id}}
	for _, field := range [][2]string{{"after", q.after}, {"subscription_id", q.subscription}, {"attempts_after", q.attemptsAfter}} {
		if field[1] != "" {
			values.Set(field[0], field[1])
		}
	}
	if q.routingHistory {
		values.Set("history", "routing")
		if q.routingBefore != "" {
			values.Set("routing_before", q.routingBefore)
		}
	}
	if q.acceptanceID > 0 {
		values.Set("acceptance_id", strconv.FormatInt(q.acceptanceID, 10))
	}
	if q.acceptedAt != nil {
		values.Set("expected_accepted_at", q.acceptedAt.UTC().Format(time.RFC3339Nano))
	}
	return values
}

func parseDashboardEventLookup(values url.Values) (dashboardEventLookup, string) {
	q := dashboardEventLookup{
		source: strings.TrimSpace(values.Get("source")), id: strings.TrimSpace(values.Get("id")),
		after: values.Get("after"), subscription: strings.TrimSpace(values.Get("subscription_id")), attemptsAfter: values.Get("attempts_after"),
		routingHistory: values.Get("history") == "routing", routingBefore: values.Get("routing_before"),
	}
	for _, identity := range []string{q.source, q.id, q.subscription} {
		if len(identity) > events.EnvelopeStringMax {
			return q, "Event identifiers must be at most 256 bytes."
		}
	}
	if (q.source == "") != (q.id == "") {
		return q, "Enter both the event source and ID."
	}
	if raw := values.Get("acceptance_id"); raw != "" {
		var err error
		q.acceptanceID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || q.acceptanceID <= 0 {
			return q, "Invalid event acceptance ID."
		}
	}
	guard, err := api.ParseAppEventAcceptanceGuard(values.Get("expected_accepted_at"))
	if err != nil {
		return q, "Invalid event acceptance time."
	}
	q.acceptedAt = guard.ExpectedAcceptedAt
	return q, ""
}

func dashboardFailedEventReceiptURL(event state.DeadLetterEvent) string {
	var q dashboardEventLookup
	switch event.Source {
	case "invocation":
		if event.Origin != "event_subscription" {
			return ""
		}
		var headers struct {
			Source       string `json:"x-gregale-event-source"`
			ID           string `json:"x-gregale-event-id"`
			AcceptanceID string `json:"x-gregale-event-acceptance-id"`
		}
		if json.Unmarshal(event.Headers, &headers) != nil {
			return ""
		}
		q.source, q.id = headers.Source, headers.ID
		q.acceptanceID, _ = strconv.ParseInt(headers.AcceptanceID, 10, 64)
	case state.DeadLetterSourceEventRoute:
		var detail struct {
			Source     string     `json:"event_source"`
			ID         string     `json:"event_id"`
			AcceptedAt *time.Time `json:"accepted_at"`
		}
		if json.Unmarshal(event.ErrorDetail, &detail) != nil {
			return ""
		}
		q.source, q.id, q.acceptedAt = detail.Source, detail.ID, detail.AcceptedAt
	default:
		return ""
	}
	if q.source == "" || q.id == "" || len(q.source) > events.EnvelopeStringMax || len(q.id) > events.EnvelopeStringMax {
		return ""
	}
	return q.URL()
}

func (s *server) renderEventDetail(w http.ResponseWriter, r *http.Request, log *slog.Logger, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	query, validationMessage := parseDashboardEventLookup(r.URL.Query())
	data := dashboard.EventDetailData{Source: query.source, ID: query.id}
	status := http.StatusOK
	switch {
	case validationMessage != "":
		data.ErrorMessage, status = validationMessage, http.StatusBadRequest
	case query.source != "":
		status = s.loadDashboardEventDetail(r, log, acct, query, &data)
	}
	if status == http.StatusOK && data.Receipt != nil {
		data.ReplayMessage = dashboardEventReplayMessage(r.URL.Query().Get("replay"))
		if slices.ContainsFunc(data.Recipients, func(item dashboard.EventDetailRecipient) bool {
			return item.ReplayURL != "" || item.RoutingRetryURL != ""
		}) {
			data.ActionCSRF = s.issueDashboardFailedEventsCSRF(w, log, actorAccount(r, acct).ID)
		}
	}
	page := dashboard.Page{Title: "Event receipt", Body: "event_detail", Account: dashboardAccountView(acct, 0), Data: data}
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	if err := dashboard.Render(w, log, httpsec.NonceFromContext(r.Context()), page); err != nil {
		renderProblem(w, log, err)
	}
}

func (s *server) loadDashboardEventDetail(r *http.Request, log *slog.Logger, acct state.Account, query dashboardEventLookup, data *dashboard.EventDetailData) int {
	cursor, err := appevents.DecodeEventReceiptCursor(query.after, acct.ID, query.source, query.id)
	if err != nil {
		data.ErrorMessage = "Invalid event receipt page. Search again to start at the first page."
		return http.StatusBadRequest
	}
	receipt, err := s.appEvents.ReadEventReceipt(r.Context(), acct, query.source, query.id, cursor, dashboardEventPageSize)
	switch {
	case errors.Is(err, state.ErrNotFound), err == nil && !query.matches(receipt):
		data.ErrorMessage = "No retained receipt is available for this event."
		return http.StatusNotFound
	case errors.Is(err, state.ErrConflict):
		data.ErrorMessage = "This receipt page has expired. Search again to start at the first page."
		return http.StatusBadRequest
	case err != nil:
		log.Warn("dashboard event: read receipt", "account_id", acct.ID, "err", err)
		data.ErrorMessage = "Event receipts are temporarily unavailable."
		return http.StatusServiceUnavailable
	}

	query.acceptanceID = receipt.OutboxID
	response := appevents.EventReceiptResponse(acct.ID, receipt)
	data.Receipt = &response
	selected := false
	for i, entry := range response.Recipients {
		item := dashboard.EventDetailRecipient{EventReceiptRecipientResponse: entry}
		target := query
		target.subscription, target.attemptsAfter, target.routingBefore, target.routingHistory = entry.SubscriptionID, "", "", false
		recipient := receipt.Recipients[i]
		s.setDashboardEventReplay(r, acct, target, recipient, &item)
		s.setDashboardRoutingDetails(r, acct, target, receipt.AcceptedAt, recipient, &item)
		if !selected && query.routingHistory && entry.SubscriptionID == query.subscription && item.RoutingAttemptsURL != "" {
			selected = true
			s.loadDashboardRoutingAttempts(r, log, query, receipt, recipient, &item)
		}
		if entry.AttemptHistoryURL != "" && entry.WorkflowRunID == "" && (entry.Execution != nil || entry.ExecutionUnavailable == "record_unavailable") {
			item.AttemptsURL = target.URL() + "#handler-attempts"
			if !selected && !query.routingHistory && entry.SubscriptionID == query.subscription {
				selected = true
				s.loadDashboardEventAttempts(r, log, acct, query, &item)
			}
		}
		data.Recipients = append(data.Recipients, item)
	}
	if response.NextAfter != "" {
		query.after, query.subscription, query.attemptsAfter = response.NextAfter, "", ""
		query.routingHistory, query.routingBefore = false, ""
		data.NextPageURL = query.URL()
	}
	return http.StatusOK
}

func (q dashboardEventLookup) matches(receipt state.EventReceipt) bool {
	return (q.acceptanceID == 0 || receipt.OutboxID == q.acceptanceID) &&
		(q.acceptedAt == nil || receipt.AcceptedAt.Equal(*q.acceptedAt))
}

func (s *server) loadDashboardEventAttempts(r *http.Request, log *slog.Logger, acct state.Account, query dashboardEventLookup, item *dashboard.EventDetailRecipient) {
	item.AttemptsSelected = true
	cursor, err := appevents.DecodeEventReceiptAttemptCursor(query.attemptsAfter, acct.ID, query.source, query.id, query.subscription)
	if err != nil {
		item.AttemptsMessage = "Invalid attempt history page."
		return
	}
	history, err := s.appEvents.ReadEventReceiptAttempts(r.Context(), acct, query.source, query.id, query.subscription, cursor, dashboardEventPageSize)
	switch {
	case errors.Is(err, state.ErrNotFound), errors.Is(err, state.ErrConflict), err == nil && history.OutboxID != query.acceptanceID:
		item.AttemptsMessage = "Handler attempt history is unavailable."
		return
	case err != nil:
		log.Warn("dashboard event: read handler attempts", "account_id", acct.ID, "err", err)
		item.AttemptsMessage = "Handler attempt history is temporarily unavailable."
		return
	}
	page := appevents.EventReceiptAttemptResponse(acct.ID, history)
	item.Attempts = page.Attempts
	if len(page.Attempts) == 0 {
		item.AttemptsMessage = "No handler attempts are retained."
	}
	if page.NextAfter != "" {
		query.attemptsAfter = page.NextAfter
		item.OlderAttemptsURL = query.URL() + "#handler-attempts"
	}
}
