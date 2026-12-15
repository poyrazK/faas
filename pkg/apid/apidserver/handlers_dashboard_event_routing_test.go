package apidserver_test

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

type dashboardRoutingTestStore interface {
	state.EventSubscriptionStore
	state.PublishedEventWorkStore
	state.PublishedEventRecipientWorkStore
	state.PublishedEventRecipientAdmissionStore
	state.EventReceiptStore
}

func TestDashboardEventRoutingRetry(t *testing.T) {
	env := newDashboardFailedEventsTestEnv(t)
	testDashboardEventRoutingRetry(t, env.h, env.store, env.account, env.sessions)
}

func testDashboardEventRoutingRetry(t *testing.T, h http.Handler, store state.Store, account state.Account, sessions *session.Manager) {
	t.Helper()
	sid := dashboardReceiptSession(t, store, sessions, account.ID)
	eventsStore := store.(dashboardRoutingTestStore)
	event, failed, succeeded := seedDashboardRoutingFailure(t, store, eventsStore, account.ID)
	const detailPath = "/dashboard/failed-events/event"
	values := url.Values{"source": {event.Source}, "id": {event.ID}}
	lookupPage := getDashboardEventPage(h, sid, detailPath+"?"+values.Encode())
	values.Set("acceptance_id", strconv.FormatInt(failed.OutboxID, 10))
	values.Set("history", "routing")
	values.Set("subscription_id", failed.Recipient.ID)
	detailURL := detailPath + "?" + values.Encode()
	if lookupPage.Code != http.StatusOK || !strings.Contains(lookupPage.Body.String(), `href="`+html.EscapeString(detailURL)+`#routing-attempts">View routing attempts</a>`) {
		t.Fatalf("receipt did not link to the selected routing attempts: %d %s", lookupPage.Code, lookupPage.Body)
	}
	page := getDashboardEventPage(h, sid, detailURL)
	checkDashboardRoutingHistory(t, h, sid, page)
	values.Set("expected_accepted_at", failed.AcceptedAt.UTC().Format(time.RFC3339Nano))
	retryURL := detailPath + "/retry-routing?" + values.Encode()
	generation := strconv.FormatInt(failed.Generation, 10)
	csrf := apidserver.FindDashboardCookie(page.Result().Cookies(), apidserver.DashboardFailedEventsCSRFCookie)
	if csrf == nil || strings.Count(page.Body.String(), "<summary>Retry routing</summary>") != 1 ||
		!strings.Contains(page.Body.String(), `action="`+html.EscapeString(retryURL)+`"`) ||
		!strings.Contains(page.Body.String(), `name="routing_generation" value="`+generation+`"`) ||
		strings.Contains(page.Body.String(), "Recover this recipient") {
		t.Fatalf("expected one routing retry form for the failed recipient: %s", page.Body)
	}
	form := url.Values{middleware.FormFieldName: {csrf.Value}, "routing_generation": {generation}}
	if p := dashboardPOSTForm(t, h, sid, retryURL, form); p.Code != http.StatusBadRequest {
		t.Fatalf("routing retry without CSRF = %d", p.Code)
	}
	queued := submitDashboardRoutingRetry(t, h, sid, csrf, retryURL, form)
	queuedPage := getDashboardEventPage(h, sid, queued)
	if queuedPage.Code != http.StatusOK || !strings.Contains(queuedPage.Body.String(), "Routing retry queued.") ||
		strings.Count(queuedPage.Body.String(), "<td>Routing retry</td>") != 1 || strings.Contains(queuedPage.Body.String(), "<summary>Retry routing</summary>") {
		t.Fatalf("receipt after routing retry: %d %s", queuedPage.Code, queuedPage.Body)
	}
	assertDashboardRoutingReceipt(t, eventsStore, account.ID, event, failed, succeeded, state.PublishedEventRecipientPending)
	retry, err := eventsStore.ClaimDuePublishedEventRecipient(t.Context(), time.Now())
	if err != nil || retry.Recipient.ID != failed.Recipient.ID || retry.Generation != failed.Generation+1 {
		t.Fatalf("claimed retry = %+v, %v", retry, err)
	}
	finishDashboardRoutingAttempt(t, eventsStore, retry, state.PublishedEventRecipientFailed, "second routing failure")
	if p := dashboardPOSTForm(t, h, sid, retryURL, form, csrf); p.Code != http.StatusSeeOther || !strings.Contains(p.Header().Get("Location"), "replay=changed") {
		t.Fatalf("stale routing form: %d %s", p.Code, p.Header().Get("Location"))
	}
	assertDashboardRoutingReceipt(t, eventsStore, account.ID, event, failed, succeeded, state.PublishedEventRecipientFailed)
	if p := getDashboardEventPage(h, sid, detailURL); p.Code != http.StatusOK ||
		!strings.Contains(p.Body.String(), `name="routing_generation" value="`+strconv.FormatInt(retry.Generation, 10)+`"`) ||
		!strings.Contains(p.Body.String(), "second routing failure") {
		t.Fatalf("receipt after the retry failed: %d %s", p.Code, p.Body)
	}
}

func seedDashboardRoutingFailure(t *testing.T, store state.Store, eventsStore dashboardRoutingTestStore, accountID string) (events.Envelope, *state.PublishedEventRecipientWork, string) {
	t.Helper()
	ctx := t.Context()
	var successSubscription string
	for _, slug := range []string{"routing-success", "routing-failure"} {
		app, err := store.CreateApp(ctx, state.App{AccountID: accountID, Slug: slug, Type: state.AppTypeApp, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		sub, _, err := eventsStore.UpsertEventSubscription(ctx, accountID, app.ID, "orders", "order.paid", nil)
		if err != nil {
			t.Fatal(err)
		}
		if slug == "routing-success" {
			successSubscription = sub.ID
		}
	}
	event, err := (events.Envelope{Source: "orders", ID: "routing-retry/&42", Type: "order.paid", Data: json.RawMessage(`{}`)}).Normalize(accountID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(ctx, "apid", "event.published", &accountID, payload); err != nil {
		t.Fatal(err)
	}
	work, err := eventsStore.ClaimDuePublishedEvent(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := eventsStore.InitializePublishedEventRecipients(ctx, work, time.Now()); err != nil {
		t.Fatal(err)
	}
	var failed *state.PublishedEventRecipientWork
	var succeeded string
	for range 2 {
		claim, err := eventsStore.ClaimDuePublishedEventRecipient(ctx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if claim.Recipient.ID != successSubscription {
			failed = claim
			continue
		}
		result, err := eventsStore.AdmitPublishedEventRecipient(ctx, state.PublishedEventRoutingClaim{
			OutboxID: claim.OutboxID, SubscriptionID: claim.Recipient.ID, ClaimToken: claim.ClaimToken, Generation: claim.Generation,
		})
		if err != nil || !result.InvocationCreated {
			t.Fatalf("route successful sibling: %+v %v", result, err)
		}
		succeeded = result.DeliveryID
		if _, err := store.ClaimInvocation(ctx, succeeded, "", 60); err != nil {
			t.Fatal(err)
		}
		if err := store.CompleteInvocation(ctx, succeeded, nil); err != nil {
			t.Fatal(err)
		}
	}
	if failed == nil || succeeded == "" {
		t.Fatal("expected both routing claims")
	}
	for attempt := 1; attempt <= 25; attempt++ {
		message := "waiting for router"
		if attempt == 1 {
			message = "earliest routing observation"
		}
		finishDashboardRoutingAttempt(t, eventsStore, failed, state.PublishedEventRecipientPending, message)
		failed, err = eventsStore.ClaimDuePublishedEventRecipient(ctx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
	}
	finishDashboardRoutingAttempt(t, eventsStore, failed, state.PublishedEventRecipientFailed, "router unavailable <script>")
	return event, failed, succeeded
}

func finishDashboardRoutingAttempt(t *testing.T, store dashboardRoutingTestStore, claim *state.PublishedEventRecipientWork, status, message string) {
	t.Helper()
	now := time.Now().UTC()
	progress := state.PublishedEventRecipientProgress{State: status, Attempts: claim.TotalAttempts, UpdatedAt: now,
		FailureCode: state.EventFanoutFailureCodeInvocationEnqueueFailed, LastError: message, Retryable: true}
	if err := store.FinishPublishedEventRecipient(t.Context(), claim, progress, now); err != nil {
		t.Fatal(err)
	}
}

func checkDashboardRoutingHistory(t *testing.T, h http.Handler, sid *http.Cookie, page *httptest.ResponseRecorder) {
	t.Helper()
	body := page.Body.String()
	older := regexp.MustCompile(`href="([^"]+)">Older routing attempts</a>`).FindStringSubmatch(body)
	if page.Code != http.StatusOK || !strings.Contains(body, `id="routing-attempts"`) ||
		!strings.Contains(body, "router unavailable &lt;script&gt;") || strings.Contains(body, "router unavailable <script>") ||
		strings.Contains(body, "earliest routing observation") || len(older) != 2 {
		t.Fatalf("first routing history page: %d %s", page.Code, page.Body)
	}
	if p := getDashboardEventPage(h, sid, html.UnescapeString(older[1])); p.Code != http.StatusOK ||
		!strings.Contains(p.Body.String(), "earliest routing observation") || strings.Contains(p.Body.String(), "Older routing attempts") {
		t.Fatalf("older routing history page: %d %s", p.Code, p.Body)
	}
}

func submitDashboardRoutingRetry(t *testing.T, h http.Handler, sid, csrf *http.Cookie, path string, form url.Values) string {
	t.Helper()
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { responses <- dashboardPOSTForm(t, h, sid, path, form, csrf) }()
	}
	var queued string
	changed := 0
	for range 2 {
		p := <-responses
		location := p.Header().Get("Location")
		if p.Code != http.StatusSeeOther || !strings.HasSuffix(location, "#routing-attempts") {
			t.Fatalf("routing retry redirect: %d %s", p.Code, location)
		}
		switch {
		case strings.Contains(location, "replay=routing_queued"):
			queued = location
		case strings.Contains(location, "replay=changed"):
			changed++
		}
	}
	if queued == "" || changed != 1 {
		t.Fatalf("concurrent routing retries: queued=%q changed=%d", queued, changed)
	}
	return queued
}

func assertDashboardRoutingReceipt(t *testing.T, store dashboardRoutingTestStore, accountID string, event events.Envelope, failed *state.PublishedEventRecipientWork, succeeded, wantState string) {
	t.Helper()
	receipt, err := store.EventReceipt(t.Context(), accountID, event.Source, event.ID, state.EventReceiptCursor{}, 10)
	if err != nil || len(receipt.Recipients) != 2 {
		t.Fatalf("routing receipt = %+v, %v", receipt, err)
	}
	for _, entry := range receipt.Recipients {
		if entry.SubscriptionID == failed.Recipient.ID {
			if entry.Routing.State != wantState || entry.Routing.Generation == nil || *entry.Routing.Generation != failed.Generation+1 ||
				entry.Routing.ReplayCount != 1 || entry.Execution != nil {
				t.Fatalf("failed recipient routing = %+v, want one retry and %s", entry, wantState)
			}
		} else if entry.Routing.State != state.PublishedEventRecipientEnqueued || entry.Routing.ReplayCount != 0 || entry.Execution == nil ||
			entry.Execution.InvocationID != succeeded || entry.Execution.State != string(state.InvocationCompleted) {
			t.Fatalf("successful sibling changed: %+v", entry)
		}
	}
}
