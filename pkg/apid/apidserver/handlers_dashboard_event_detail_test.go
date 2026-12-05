package apidserver_test

import (
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

type dashboardEventDetailStore interface {
	state.EventSubscriptionStore
	state.PublishedEventWorkStore
	state.PublishedEventRecipientAdmissionStore
	state.InvocationAttemptRetentionStore
	state.DeadLetterInvocationReplayStore
}

func TestDashboardEventDetailFromFailedEvents(t *testing.T) {
	env := newDashboardFailedEventsTestEnv(t)
	testDashboardEventDetailFromFailedEvents(t, env.h, env.store, env.account, env.sessions)
}

func testDashboardEventDetailFromFailedEvents(t *testing.T, h http.Handler, store state.Store, account state.Account, sessions *session.Manager) {
	t.Helper()
	ctx := t.Context()
	eventsStore := store.(dashboardEventDetailStore)
	sid := dashboardReceiptSession(t, store, sessions, account.ID)
	for slug, filter := range map[string]json.RawMessage{
		"event-filtered": json.RawMessage(`{"data":{"country":"TR"}}`),
		"event-handler":  nil,
		"event-success":  nil,
	} {
		app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: slug, Type: state.AppTypeApp, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := eventsStore.UpsertEventSubscription(ctx, account.ID, app.ID, "*", "order.paid", filter); err != nil {
			t.Fatal(err)
		}
	}

	event := events.Envelope{Source: "https://orders.example/inbox?store=1&region=EU", ID: "order/+&42", Type: "order.paid", Data: json.RawMessage(`{"country":"DE","private":"receipt-payload-secret"}`)}
	envelope, err := event.Normalize(account.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(ctx, "apid", "event.published", &account.ID, payload); err != nil {
		t.Fatal(err)
	}
	work, err := eventsStore.ClaimDuePublishedEvent(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(work.RecipientSnapshot) != 3 {
		t.Fatalf("publish captured %d recipients, want 3", len(work.RecipientSnapshot))
	}
	var failed, succeeded state.Invocation
	var handler, successSubscription string
	const handlerError = "invoice delivery failed <script>alert(1)</script>"
	for _, recipient := range work.RecipientSnapshot {
		result, err := eventsStore.AdmitPublishedEventRecipient(ctx, state.PublishedEventRoutingClaim{
			OutboxID: work.ID, SubscriptionID: recipient.ID, ClaimToken: work.ClaimToken,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !result.InvocationCreated {
			continue
		}
		claim, err := store.ClaimInvocation(ctx, result.DeliveryID, "", 60)
		if err != nil {
			t.Fatal(err)
		}
		app, err := store.AppByID(ctx, claim.AppID)
		if err != nil {
			t.Fatal(err)
		}
		if app.Slug == "event-success" {
			if err := store.CompleteInvocation(ctx, result.DeliveryID, nil); err != nil {
				t.Fatal(err)
			}
			succeeded, successSubscription = claim, recipient.ID
			continue
		}
		if err := store.FailInvocation(ctx, result.DeliveryID, handlerError, time.Second, 1, state.WithInvocationClaim(claim)); err != nil {
			t.Fatal(err)
		}
		failed, handler = claim, recipient.ID
	}
	if handler == "" || successSubscription == "" {
		t.Fatal("both matching subscriptions must invoke a handler")
	}

	const detailPath = "/dashboard/failed-events/event"
	values := url.Values{"source": {event.Source}, "id": {event.ID}, "acceptance_id": {strconv.FormatInt(work.ID, 10)}}
	detailURL := detailPath + "?" + values.Encode()
	list := getDashboardEventPage(h, sid, "/dashboard/failed-events")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `href="`+html.EscapeString(detailURL)+`">View event receipt</a>`) {
		t.Fatalf("failed events did not link to the receipt: %d %s", list.Code, list.Body)
	}
	page := getDashboardEventPage(h, sid, detailURL)
	if page.Code != http.StatusOK || page.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("event detail: %d %s", page.Code, page.Body)
	}
	for _, want := range []string{"order.paid", "event-filtered", "<code>filtered</code>", html.EscapeString("The event did not match the subscription's content filter."), "No handler invocation recorded.", "event-handler", "<code>dead_letter</code>", html.EscapeString(handlerError), "event-success", "<code>completed</code>"} {
		if !strings.Contains(page.Body.String(), want) {
			t.Errorf("event detail is missing %q", want)
		}
	}
	if strings.Contains(page.Body.String(), "receipt-payload-secret") || strings.Contains(page.Body.String(), "<script>alert(1)</script>") {
		t.Fatal("event detail disclosed a raw payload or rendered an unescaped handler error")
	}

	values.Set("subscription_id", handler)
	attemptURL := detailPath + "?" + values.Encode()
	attemptPage := getDashboardEventPage(h, sid, attemptURL)
	if attemptPage.Code != http.StatusOK || !strings.Contains(attemptPage.Body.String(), `id="handler-attempts"`) ||
		strings.Count(attemptPage.Body.String(), html.EscapeString(handlerError)) != 2 {
		t.Fatalf("handler attempts: %d %s", attemptPage.Code, attemptPage.Body)
	}
	other, err := store.CreateAccount(ctx, "other-event-detail@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	otherSID := dashboardReceiptSession(t, store, sessions, other.ID)
	for _, missing := range []*httptest.ResponseRecorder{
		getDashboardEventPage(h, otherSID, detailURL),
		getDashboardEventPage(h, sid, strings.Replace(detailURL, "acceptance_id="+strconv.FormatInt(work.ID, 10), "acceptance_id="+strconv.FormatInt(work.ID+1, 10), 1)),
	} {
		if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), "No retained receipt is available for this event.") ||
			strings.Contains(missing.Body.String(), "event-handler") {
			t.Fatalf("unknown or mismatched receipt: %d %s", missing.Code, missing.Body)
		}
	}
	deadLetters, err := store.ListDeadLetterEvents(ctx, failed.AppID, 1, "")
	if err != nil || len(deadLetters) != 1 {
		t.Fatalf("dead letter for %s: %v, %v", failed.ID, deadLetters, err)
	}
	deadLetterID := deadLetters[0].ID
	replayURL := detailPath + "/replay?" + values.Encode()
	replayDashboardReceipt(t, h, sid, otherSID, other.ID, sessions, attemptPage, replayURL, deadLetterID, handler, successSubscription)
	if inv, err := store.InvocationByID(ctx, failed.ID); err != nil || inv.State != state.InvocationPending || inv.ReplayGeneration != 1 {
		t.Fatalf("repeated submission must queue exactly one replay: state=%s generation=%d err=%v", inv.State, inv.ReplayGeneration, err)
	}
	if inv, err := store.InvocationByID(ctx, succeeded.ID); err != nil || inv.State != state.InvocationCompleted || inv.ReplayGeneration != 0 {
		t.Fatalf("successful sibling changed: state=%s generation=%d err=%v", inv.State, inv.ReplayGeneration, err)
	}
	claim, err := store.ClaimInvocation(ctx, failed.ID, "", 60)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FailInvocation(ctx, claim.ID, "replay handler error", time.Second, 1, state.WithInvocationClaim(claim)); err != nil {
		t.Fatal(err)
	}
	oldTarget := state.DeadLetterInvocationReplayTarget{DeadLetterID: deadLetterID, InvocationID: failed.ID, ReplayGeneration: 0}
	if _, err := eventsStore.ReplayDeadLetterInvocation(ctx, account.ID, failed.AppID, oldTarget); !errors.Is(err, state.ErrConflict) && !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("stale generation replay error = %v", err)
	}
	if p := getDashboardEventPage(h, sid, attemptURL); p.Code != http.StatusOK || !strings.Contains(p.Body.String(), `name="replay_generation" value="1"`) ||
		!strings.Contains(p.Body.String(), "replay handler error") || !strings.Contains(p.Body.String(), `<code>filtered</code>`) {
		t.Fatalf("second failure and filtered sibling: %d %s", p.Code, p.Body)
	}
	if _, err := eventsStore.PruneInvocationAttemptHistory(ctx, time.Now().AddDate(0, 0, 40), 100); err != nil {
		t.Fatal(err)
	}
	if p := getDashboardEventPage(h, sid, attemptURL); p.Code != http.StatusOK || !strings.Contains(p.Body.String(), "No handler attempts are retained.") {
		t.Fatalf("pruned attempts: %d %s", p.Code, p.Body)
	}
}

func dashboardReceiptSession(t *testing.T, store state.Store, sessions *session.Manager, accountID string) *http.Cookie {
	t.Helper()
	token, err := apidserver.MintDashboardSession(t.Context(), store, sessions, accountID)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: apidserver.SessionCookie, Value: token}
}

func getDashboardEventPage(h http.Handler, sid *http.Cookie, path string) *httptest.ResponseRecorder {
	path, _, _ = strings.Cut(path, "#")
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(sid)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func replayDashboardReceipt(t *testing.T, h http.Handler, sid, otherSID *http.Cookie, otherAccount string, sessions *session.Manager, page *httptest.ResponseRecorder, replayURL, deadLetterID, handler, successSubscription string) {
	t.Helper()
	csrf := apidserver.FindDashboardCookie(page.Result().Cookies(), apidserver.DashboardFailedEventsCSRFCookie)
	if csrf == nil || strings.Count(page.Body.String(), "Recover this recipient") != 1 ||
		!strings.Contains(page.Body.String(), `action="`+html.EscapeString(replayURL)+`"`) ||
		!strings.Contains(page.Body.String(), `name="dead_letter_id" value="`+deadLetterID+`"`) {
		t.Fatalf("missing recipient-bound replay form: %s", page.Body)
	}
	form := url.Values{middleware.FormFieldName: {csrf.Value}, "dead_letter_id": {deadLetterID}, "replay_generation": {"0"}}
	if p := dashboardPOSTForm(t, h, sid, replayURL, form); p.Code != http.StatusBadRequest {
		t.Fatalf("missing CSRF cookie: %d", p.Code)
	}
	otherToken, err := middleware.IssueForAuthenticatedNamed(sessions, apidserver.DashboardFailedEventsAction, otherAccount, csrf.Name)
	if err != nil {
		t.Fatal(err)
	}
	form.Set(middleware.FormFieldName, otherToken)
	if p := dashboardPOSTForm(t, h, otherSID, replayURL, form, &http.Cookie{Name: csrf.Name, Value: otherToken}); p.Code != http.StatusNotFound {
		t.Fatalf("cross-account replay: %d", p.Code)
	}
	form.Set(middleware.FormFieldName, csrf.Value)
	wrongRecipient := strings.Replace(replayURL, "subscription_id="+handler, "subscription_id="+successSubscription, 1)
	if p := dashboardPOSTForm(t, h, sid, wrongRecipient, form, csrf); p.Code != http.StatusSeeOther || !strings.Contains(p.Header().Get("Location"), "replay=changed") {
		t.Fatalf("wrong recipient replay: %d %s", p.Code, p.Header().Get("Location"))
	}
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { responses <- dashboardPOSTForm(t, h, sid, replayURL, form, csrf) }()
	}
	var queued string
	changed := 0
	for range 2 {
		response := <-responses
		location := response.Header().Get("Location")
		if response.Code != http.StatusSeeOther || !strings.HasSuffix(location, "#handler-attempts") {
			t.Fatalf("replay redirect: %d %s", response.Code, location)
		}
		if strings.Contains(location, "replay=queued") {
			queued = location
		}
		if strings.Contains(location, "replay=changed") {
			changed++
		}
	}
	if queued == "" || changed != 1 {
		t.Fatalf("concurrent submissions: queued=%q changed=%d", queued, changed)
	}
	if p := getDashboardEventPage(h, sid, queued); p.Code != http.StatusOK || !strings.Contains(p.Body.String(), "Replay queued.") ||
		!strings.Contains(p.Body.String(), `<code>pending</code> · 0 attempts · replay 1`) || !strings.Contains(p.Body.String(), `id="handler-attempts"`) ||
		strings.Contains(p.Body.String(), "Recover this recipient") {
		t.Fatalf("receipt after replay: %d %s", p.Code, p.Body)
	}
}
