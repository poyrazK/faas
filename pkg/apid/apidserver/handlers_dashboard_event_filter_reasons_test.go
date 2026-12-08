package apidserver_test

import (
	"cmp"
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
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/state"
)

type dashboardFilterTestStore interface {
	dashboardRoutingTestStore
	state.EventSubscriptionSchemaVersionsStore
	state.EventSubscriptionReconcileStore
}

type dashboardFilterCase struct {
	slug, reason, label string
	filter              json.RawMessage
	versions            []string
	disable             bool
	attempts            int
}

func TestDashboardEventFilterReasons(t *testing.T) {
	env := newDashboardFailedEventsTestEnv(t)
	testDashboardEventFilterReasons(t, env.h, env.store, env.account, env.sessions)
}

func testDashboardEventFilterReasons(t *testing.T, h http.Handler, store state.Store, acct state.Account, sessions *session.Manager) {
	t.Helper()
	ctx := t.Context()
	eventStore := store.(dashboardFilterTestStore)
	cases := []dashboardFilterCase{
		{slug: "filter-content", filter: json.RawMessage(`{"data":{"country":"TR"}}`), attempts: 1,
			reason: api.EventRoutingFilterReasonContentMismatch, label: "The event did not match the subscription's content filter."},
		{slug: "filter-disabled", disable: true, attempts: 1,
			reason: api.EventRoutingFilterReasonSubscriptionDisabledOrRemoved, label: "The subscription was disabled or removed after this event was accepted."},
		{slug: "filter-schema", versions: []string{"v2"},
			reason: api.EventRoutingFilterReasonSchemaVersionMismatch, label: "The subscription did not accept this schema version."},
	}
	bySub := seedDashboardFilterSubscriptions(t, store, eventStore, acct.ID, cases)
	event, err := (events.Envelope{Source: "orders", ID: "filter-reasons", Type: "order.paid", SchemaVersion: "v1",
		Data: json.RawMessage(`{"country":"DE","private":"receipt-filter-secret"}`)}).Normalize(acct.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(ctx, "apid", "event.published", &acct.ID, payload); err != nil {
		t.Fatal(err)
	}
	work, err := eventStore.ClaimDuePublishedEvent(ctx, time.Now())
	if err != nil || len(work.RecipientSnapshot) != len(cases) {
		t.Fatalf("captured subscriptions: %+v %v", work, err)
	}
	for _, entry := range work.RecipientSnapshot {
		if bySub[entry.ID].disable {
			if err := eventStore.SetEventSubscriptionEnabled(ctx, entry.ID, entry.AccountID, entry.AppID, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := eventStore.InitializePublishedEventRecipients(ctx, work, time.Now()); err != nil {
		t.Fatal(err)
	}
	for range cases {
		claim, err := eventStore.ClaimDuePublishedEventRecipient(ctx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		want := bySub[claim.Recipient.ID]
		result, err := eventStore.AdmitPublishedEventRecipient(ctx, state.PublishedEventRoutingClaim{
			OutboxID: claim.OutboxID, SubscriptionID: claim.Recipient.ID, ClaimToken: claim.ClaimToken, Generation: claim.Generation,
		})
		if err != nil || result.InvocationCreated || result.Progress.State != state.PublishedEventRecipientFiltered ||
			cmp.Or(result.Progress.FilterReasonCode, result.Progress.FilterReason) != want.reason || result.Progress.Attempts != want.attempts {
			t.Fatalf("routing %s = %+v, %v", want.slug, result, err)
		}
		if _, err := store.InvocationByID(ctx, result.DeliveryID); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("handler for %s: want no invocation, got %v", want.slug, err)
		}
	}
	verifyDashboardFilterReasons(t, h, store, acct, sessions, event, work.ID, bySub)
}

func seedDashboardFilterSubscriptions(t *testing.T, store state.Store, eventStore dashboardFilterTestStore, accountID string, cases []dashboardFilterCase) map[string]dashboardFilterCase {
	t.Helper()
	ctx := t.Context()
	bySub := make(map[string]dashboardFilterCase, len(cases))
	for _, c := range cases {
		app, err := store.CreateApp(ctx, state.App{AccountID: accountID, Slug: c.slug, Type: state.AppTypeApp, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		sub, _, err := eventStore.UpsertEventSubscription(ctx, accountID, app.ID, "orders", "order.paid", c.filter)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.versions) != 0 {
			if _, err := eventStore.SetEventSubscriptionSchemaVersions(ctx, accountID, app.ID, sub.ID, c.versions); err != nil {
				t.Fatal(err)
			}
		}
		bySub[sub.ID] = c
	}
	return bySub
}

func verifyDashboardFilterReasons(t *testing.T, h http.Handler, store state.Store, acct state.Account, sessions *session.Manager, event events.Envelope, acceptanceID int64, bySub map[string]dashboardFilterCase) {
	t.Helper()
	sid := dashboardReceiptSession(t, store, sessions, acct.ID)
	key, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(t.Context(), acct.ID, hash, "routing-filters", api.ScopesAdminOnly); err != nil {
		t.Fatal(err)
	}
	values := url.Values{"source": {event.Source}, "id": {event.ID}}
	var receipt api.EventReceiptResponse
	readDashboardFilterJSON(t, h, key, "/v1/events/receipt?"+values.Encode(), &receipt)
	if len(receipt.Recipients) != len(bySub) {
		t.Fatalf("receipt recipients: %+v", receipt.Recipients)
	}
	values.Set("acceptance_id", strconv.FormatInt(acceptanceID, 10))
	values.Set("history", "routing")
	for _, recipient := range receipt.Recipients {
		want := bySub[recipient.SubscriptionID]
		legacy := ""
		if want.reason == api.EventRoutingFilterReasonSchemaVersionMismatch {
			legacy = want.reason
		}
		if recipient.Execution != nil || recipient.Routing.FilterReasonCode != want.reason || recipient.Routing.FilterReason != legacy ||
			recipient.Routing.Attempts != want.attempts {
			t.Fatalf("receipt routing for %s: %+v", want.slug, recipient)
		}
		var history api.EventFanoutAttemptHistoryResponse
		readDashboardFilterJSON(t, h, key, recipient.FanoutHistoryURL, &history)
		if len(history.History) != 1 || history.History[0].FilterReasonCode != want.reason || history.History[0].FilterReason != legacy ||
			history.History[0].AttemptNumber != want.attempts {
			t.Fatalf("routing history for %s: %+v", want.slug, history.History)
		}
		values.Set("subscription_id", recipient.SubscriptionID)
		page := getDashboardEventPage(h, sid, "/dashboard/failed-events/event?"+values.Encode())
		body := page.Body.String()
		if page.Code != http.StatusOK || !strings.Contains(body, `id="routing-attempts"`) ||
			strings.Count(body, html.EscapeString(want.label)) != 2 || strings.Contains(body, "receipt-filter-secret") {
			t.Fatalf("routing explanation for %s: %d %s", want.slug, page.Code, body)
		}
	}
}

func readDashboardFilterJSON(t *testing.T, h http.Handler, key, path string, target any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+key)
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), target) != nil {
		t.Fatalf("read %s: %d %s", path, res.Code, res.Body)
	}
}
