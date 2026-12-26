// adr: 20261224104108

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state"
)

// A call to an async route answers with the market's own status URL and
// stays open until its job ends. Repeating it costs nothing more.
func TestMarketCallToAnAsyncRoute(t *testing.T) {
	enqueuer := &recordingAsyncRouteEnqueuer{}
	store := &fakeMarket{}
	h, _, _ := newTestHandler(t)
	h.WithAppsSuffix(".apps.dom").WithMarket(store).WithAsyncRouteEnqueuer(enqueuer)
	app := App{ID: "app_1", AccountID: "acct_1", Plan: api.PlanHobby, RequestInvocationsEnabled: true}
	rule := &EdgeRuleAsyncResolved{ID: "rule", AccountID: "acct_1", AppID: "app_1"}
	send := func(id string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		in := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "https://market.apps.dom/acme/summary", strings.NewReader(`{"url":"https://example.com/doc"}`))
		in.Header.Set("Idempotency-Key", "report-1")
		call := &marketCall{h: h, id: id, app: "jane-api", path: "/v1/summarize", subscriptionID: "sub-1", client: t.Context(), w: w}
		if !h.applyEdgeRuleAsync(call, call.request(in, h.appsSuffix), app, rule) {
			t.Fatal("the async rule did not answer")
		}
		call.returned = true
		call.finish()
		return w
	}
	for _, id := range []string{"call-1", "call-2"} {
		w := send(id)
		var got api.MarketCallAccepted
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusAccepted {
			t.Fatalf("%s: %d %s, %v", id, w.Code, w.Body, err)
		}
		if want := (api.MarketCallAccepted{ID: "call-1", StatusURL: "https://market.apps.dom/calls/call-1"}); got != want {
			t.Fatalf("%s answered %+v, want %+v", id, got, want)
		}
	}
	if key := enqueuer.request.IdempotencyKey; key == "report-1" || len(key) != 64 {
		t.Errorf("the buyer's idempotency key reached the shared app: %q", key)
	}
	if enqueuer.request.Headers[api.MarketSubscriptionHeader] != "sub-1" {
		t.Errorf("job headers %v", enqueuer.request.Headers)
	}
	// Only the repeated call is settled, for nothing.
	if res := store.results(); len(res) != 1 || res[0].Outcome != market.Platform {
		t.Errorf("settled %+v", res)
	}
}

func TestMarketBuyersDoNotShareIdempotencyKeys(t *testing.T) {
	key := func(subscription string) string {
		in := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/acme/summary", nil)
		in.Header.Set("Idempotency-Key", "1")
		return (&marketCall{subscriptionID: subscription}).request(in, ".apps.dom").Header.Get("Idempotency-Key")
	}
	if key("sub-1") == key("sub-2") || key("sub-1") != key("sub-1") {
		t.Fatal("idempotency keys must differ between buyers and stay the same for one")
	}
}

func TestMarketStatus(t *testing.T) {
	const id = "7d0f1c52-6f0c-4f0e-8a53-0d4c9a1f3b11"
	for name, tc := range map[string]struct {
		org, method, path string
		status            int
	}{
		"own call":             {"org-1", http.MethodGet, "/calls/" + id, http.StatusOK},
		"another organization": {"org-2", http.MethodGet, "/calls/" + id, http.StatusNotFound},
		"not an ID":            {"org-1", http.MethodGet, "/calls/x", http.StatusNotFound},
		"not a read":           {"org-1", http.MethodPost, "/calls/" + id, http.StatusMethodNotAllowed},
	} {
		t.Run(name, func(t *testing.T) {
			gw, _, _ := marketServer(t, RequireAuthnKey{Scopes: marketCallKeyRow.Scopes, OrgID: tc.org}, func(http.ResponseWriter, *http.Request) {})
			resp, body, err := send(t, marketRequest(t, gw, tc.method, "market.apps.dom", tc.path))
			if err != nil || resp.StatusCode != tc.status {
				t.Fatalf("got %v %s, %v", resp, body, err)
			}
			if tc.status != http.StatusOK {
				return
			}
			var got api.MarketCall
			if err := json.Unmarshal([]byte(body), &got); err != nil || got.State != "succeeded" || got.ChargedMillicents != 2000 || string(got.Result) != `{"summary":"ok"}` {
				t.Fatalf("status %+v, %v", got, err)
			}
		})
	}
}

// Only the delivery of a marketplace job passes the headers and reports
// units.
func TestMarketJobDelivery(t *testing.T) {
	job := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
	job.Header.Set(api.MarketSubscriptionHeader, "sub-1")
	if MayBeMarketJob(job) {
		t.Error("a job without a call may be a marketplace one")
	}
	job.Header.Set(api.MarketCallHeader, "call-0")
	if _, ok := MarketJobMeters(job); ok || !MayBeMarketJob(job) || guestReceivesFaasHeader(job.Context(), api.MarketCallHeader) {
		t.Error("the headers alone make a job a marketplace call")
	}
	job = WithMarketJob(job, "call-1")
	if got := job.Header.Get(api.MarketCallHeader); got != "call-1" {
		t.Errorf("the app is told call %s", got)
	}
	guestExecutionEvidenceOf(job).addUsageHeader("pages=7")
	if meters, ok := MarketJobMeters(job); !ok || meters["pages"] != 7 {
		t.Errorf("meters %v, %v", meters, ok)
	}
	if !guestReceivesFaasHeader(job.Context(), api.MarketCallHeader) || !usageHeaderOwned(job.Context()) {
		t.Error("the job's headers do not reach the app")
	}
}

// A job is tied to its call before it can run, so one that ends at once still
// finds its call. Without the tie it is not stored.
func TestMarketJobIsAttachedBeforeItIsStored(t *testing.T) {
	store := &orderedInvocations{app: state.App{ID: "app-1", AccountID: "acct-1"}}
	req := AsyncRouteRequest{AppID: "app-1", AccountID: "acct-1", Payload: json.RawMessage(`{}`), IdempotencyKey: "market-call:1",
		BeforeStore: func(_ context.Context, id string) error {
			store.steps = append(store.steps, "attach "+id)
			return store.attachErr
		}}
	accepted, err := EnqueueAsyncRoute(t.Context(), store, req)
	if want := []string{"attach " + accepted.ID, "store " + accepted.ID}; err != nil || !slices.Equal(store.steps, want) {
		t.Fatalf("steps %v, want %v (%v)", store.steps, want, err)
	}
	store.steps, store.attachErr = nil, errors.New("database down")
	if _, err := EnqueueAsyncRoute(t.Context(), store, req); err == nil || len(store.steps) != 1 {
		t.Fatalf("stored a job nobody pays for: %v, %v", store.steps, err)
	}
	if marketJobKey(httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)) != "" {
		t.Fatal("an ordinary job got an idempotency key")
	}
}

type orderedInvocations struct {
	app       state.App
	steps     []string
	attachErr error
}

func (s *orderedInvocations) AppByID(context.Context, string) (state.App, error) { return s.app, nil }

func (s *orderedInvocations) EnqueueInvocation(_ context.Context, inv state.Invocation) (state.Invocation, error) {
	s.steps = append(s.steps, "store "+inv.ID)
	return inv, nil
}

func (s *orderedInvocations) InvocationByID(context.Context, string) (state.Invocation, error) {
	return state.Invocation{}, state.ErrNotFound
}
