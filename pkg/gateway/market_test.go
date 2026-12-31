// adr: 20261224104108

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

type fakeMarket struct {
	mu                    sync.Mutex
	price                 market.Price
	reserveErr, settleErr error
	reserved              []string
	settled               []marketstore.Result
	jobs                  map[string]string // invocation to call
	orgs                  []string
	mcp                   bool
	method                string   // of the route; POST when empty
	unused                bool     // no service is listed
	tools                 []string // reserved for
}

func (f *fakeMarket) Listing(_ context.Context, handle, name string) (marketstore.Listing, error) {
	if handle != "acme" || name != "summary" {
		return marketstore.Listing{}, marketstore.ErrNotFound
	}
	if f.mcp {
		content, err := json.Marshal(api.MarketServiceContent{Path: "/mcp", Tools: []string{"summarize", "translate"}})
		return marketstore.Listing{ID: "listing-1", AccountID: "acct-1", AppID: "app-1", App: "jane-api", Kind: "mcp", Content: content}, err
	}
	method := f.method
	if method == "" {
		method = http.MethodPost
	}
	content, err := json.Marshal(api.MarketServiceContent{Method: method, Path: "/v1/summarize"})
	return marketstore.Listing{ID: "listing-1", AccountID: "acct-1", AppID: "app-1", App: "jane-api", Kind: "route", Content: content}, err
}

func (f *fakeMarket) PersonalOrg(_ context.Context, accountID string) (string, error) {
	return "personal-" + accountID, nil
}

func (f *fakeMarket) Terms(_ context.Context, orgID, _ string, _ time.Time) (marketstore.Terms, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orgs = append(f.orgs, orgID)
	if orgID == "org-stranger" {
		return marketstore.Terms{}, marketstore.ErrNotFound
	}
	return marketstore.Terms{SubscriptionID: "sub-1", Price: f.price}, nil
}

func (f *fakeMarket) Reserve(_ context.Context, callID string, _ marketstore.Terms, tool string, _ time.Time, _ time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reserveErr == nil {
		f.reserved = append(f.reserved, callID)
		f.tools = append(f.tools, tool)
	}
	return f.reserveErr
}

func (f *fakeMarket) Settle(ctx context.Context, _ string, res marketstore.Result, _ time.Time) (marketstore.Receipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ctx.Err() != nil {
		return marketstore.Receipt{}, ctx.Err()
	}
	f.settled = append(f.settled, res)
	return marketstore.Receipt{}, f.settleErr
}

func (f *fakeMarket) AttachJob(_ context.Context, callID, invocationID string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.jobs == nil {
		f.jobs = map[string]string{}
	}
	if _, ok := f.jobs[invocationID]; !ok {
		f.jobs[invocationID] = callID
	}
	return nil
}

func (f *fakeMarket) JobCall(_ context.Context, invocationID string) (marketstore.ServedCall, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if owner, ok := f.jobs[invocationID]; ok {
		return marketstore.ServedCall{ID: owner}, nil
	}
	return marketstore.ServedCall{}, marketstore.ErrNotFound
}

func (f *fakeMarket) Call(_ context.Context, orgID, callID string, _ time.Time) (marketstore.Call, error) {
	if orgID != "org-1" {
		return marketstore.Call{}, marketstore.ErrNotFound
	}
	return marketstore.Call{ID: callID, Outcome: "succeeded", ChargedMillicents: 2000, Result: []byte(`{"summary":"ok"}`)}, nil
}

func (f *fakeMarket) PaidRoutes(context.Context) ([]marketstore.PaidRoute, error) {
	return []marketstore.PaidRoute{{AppID: "app-1", Method: http.MethodPost, Path: "/v1/summarize"}}, nil
}

func (f *fakeMarket) HostInUse(context.Context) (bool, error) { return !f.unused, nil }

func (f *fakeMarket) results() []marketstore.Result {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]marketstore.Result(nil), f.settled...)
}

// marketServer runs the gateway in front of an app that answers with serve.
func marketServer(t *testing.T, key RequireAuthnKey, serve http.HandlerFunc) (*httptest.Server, *fakeMarket, *fakeBackend) {
	t.Helper()
	h, b, _ := newTestHandler(t)
	app := httptest.NewServer(serve)
	t.Cleanup(app.Close)
	b.upstream = app.Listener.Addr().String()
	store := &fakeMarket{price: market.Price{Model: "call", Millicents: 2000}}
	h.WithMarket(store, ".apps.dom")
	h.WithRequireAuthn(limitedKeyAuthn{accountID: "acct-buyer", key: key}, nil)
	h.WithCapabilities(func(capability, _ string) bool { return capability == marketCapability })
	if err := h.refreshMarket(t.Context()); err != nil {
		t.Fatal(err)
	}
	gw := httptest.NewServer(h)
	t.Cleanup(gw.Close)
	return gw, store, b
}

// Before the first listing the market host answers like any unknown name, with
// and without a key.
func TestMarketHostIsDarkWithoutListings(t *testing.T) {
	h, _, _ := newTestHandler(t)
	h.WithMarket(&fakeMarket{unused: true}, ".apps.dom")
	h.WithRequireAuthn(limitedKeyAuthn{accountID: "acct-buyer", key: marketCallKeyRow}, nil)
	h.WithCapabilities(func(string, string) bool { return true })
	if err := h.refreshMarket(t.Context()); err != nil {
		t.Fatal(err)
	}
	gw := httptest.NewServer(h)
	t.Cleanup(gw.Close)
	for _, path := range []string{"/acme/summary", "/calls/7d0f1c52-6f0c-4f0e-8a53-0d4c9a1f3b11"} {
		for _, key := range []bool{true, false} {
			var got [2]marketAnswer
			var bodies [2]string
			for i, host := range []string{"market.apps.dom", "unknown.apps.dom"} {
				r := marketRequest(t, gw, http.MethodPost, host, path)
				if !key {
					r.Header.Del("Authorization")
				}
				var err error
				if got[i], bodies[i], err = send(t, r); err != nil {
					t.Fatal(err)
				}
			}
			if got[0].StatusCode != got[1].StatusCode || got[0].Header.Get("WWW-Authenticate") != "" || strings.Contains(bodies[0], "marketplace") {
				t.Fatalf("%s, key %v: market host %d %s, unknown host %d", path, key, got[0].StatusCode, bodies[0], got[1].StatusCode)
			}
		}
	}
}

func marketRequest(t *testing.T, gw *httptest.Server, method, host, path string) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), method, gw.URL+path, strings.NewReader(`{"text":"hi"}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Host = host
	r.Header.Set("Authorization", "Bearer "+validKeyFormat("000000000000000000000000000000000000000000000001"))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Forwarded-For", "203.0.113.9")
	return r
}

// marketAnswer is a response whose body send has read and closed.
type marketAnswer struct {
	StatusCode int
	Header     http.Header
}

func send(t *testing.T, r *http.Request) (marketAnswer, string, error) {
	t.Helper()
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return marketAnswer{}, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return marketAnswer{StatusCode: resp.StatusCode, Header: resp.Header}, string(body), err
}

var marketCallKeyRow = RequireAuthnKey{ID: "k", Scopes: []string{api.ScopeMarketCall}, OrgID: "org-1"}

func TestMarketCallServesThePublishersRoute(t *testing.T) {
	var got *http.Request
	gw, store, b := marketServer(t, marketCallKeyRow, func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		w.Header().Set("Set-Cookie", "session=1")
		w.Header().Set("Cache-Control", "public, max-age=600")
		_, _ = w.Write([]byte("short"))
	})
	// The app's own caller check does not apply to a paid call.
	b.app.RequireAuthn = true
	r := marketRequest(t, gw, http.MethodPost, "market.apps.dom", "/acme/summary?lang=en")
	r.Header.Set("Cookie", "buyer=1")
	r.Header.Set("User-Agent", "buyer-agent")
	r.Header.Set(api.MarketSubscriptionHeader, "forged")
	resp, body, err := send(t, r)
	if err != nil || resp.StatusCode != http.StatusOK || body != "short" {
		t.Fatalf("response %v %q, %v", resp, body, err)
	}
	if got.URL.Path != "/v1/summarize" || got.URL.RawQuery != "lang=en" {
		t.Errorf("app got %s", got.URL)
	}
	if got.Header.Get(api.MarketSubscriptionHeader) != "sub-1" || got.Header.Get(api.MarketCallHeader) != store.reserved[0] {
		t.Errorf("market headers = %v", got.Header)
	}
	for name, values := range got.Header {
		for _, value := range values {
			if strings.Contains(value, "203.0.113.9") || strings.Contains(value, "fp_live") || strings.Contains(value, "buyer") {
				t.Errorf("the buyer's %s reached the app: %q", name, value)
			}
		}
	}
	if resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get(api.MarketCallHeader) != store.reserved[0] {
		t.Errorf("response headers = %v", resp.Header)
	}
	if res := store.results(); len(res) != 1 || res[0].Outcome != market.Succeeded {
		t.Errorf("settled %+v", res)
	}
}

func TestMarketCallOutcomes(t *testing.T) {
	for name, tc := range map[string]struct {
		serve http.HandlerFunc
		want  marketstore.Result
	}{
		"app error": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }, marketstore.Result{Outcome: market.Failed}},
		"redirect":  {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusFound) }, marketstore.Result{Outcome: market.Failed}},
		"no body":   {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }, marketstore.Result{Outcome: market.Succeeded}},
		"units": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Gregale-Usage", "pages=7, words=900")
			_, _ = w.Write([]byte("ok"))
		}, marketstore.Result{Outcome: market.Succeeded, Units: 7, Metered: true}},
		"chunked": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("a"))
			_ = http.NewResponseController(w).Flush()
			_, _ = w.Write([]byte("b"))
		}, marketstore.Result{Outcome: market.Succeeded}},
	} {
		t.Run(name, func(t *testing.T) {
			gw, store, _ := marketServer(t, marketCallKeyRow, tc.serve)
			store.price = market.Price{Model: "unit", Millicents: 100, Unit: "pages", MaxUnitsPerCall: 50}
			client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			resp, err := client.Do(marketRequest(t, gw, http.MethodPost, "market.apps.dom", "/acme/summary"))
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if res := store.results(); len(res) != 1 || res[0] != tc.want {
				t.Fatalf("settled %+v, want %+v (status %d)", res, tc.want, resp.StatusCode)
			}
		})
	}
}

// A buyer that reads part of a streamed answer and hangs up still pays.
func TestMarketCallDisconnect(t *testing.T) {
	gw, store, _ := marketServer(t, marketCallKeyRow, func(w http.ResponseWriter, r *http.Request) {
		// More than the buffers on the way, so the buyer gets a part.
		_, _ = w.Write(make([]byte, 256<<10))
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	resp, err := http.DefaultClient.Do(marketRequest(t, gw, http.MethodPost, "market.apps.dom", "/acme/summary").WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.ReadFull(resp.Body, make([]byte, 1024)); err != nil {
		t.Fatal(err)
	}
	cancel()
	for deadline := time.Now().Add(5 * time.Second); len(store.results()) == 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if res := store.results(); len(res) != 1 || res[0].Outcome != market.Disconnected {
		t.Fatalf("settled %+v", res)
	}
}

// A good answer whose charge cannot be stored never arrives in full.
func TestMarketCallIsWithheldWithoutASettlement(t *testing.T) {
	for name, serve := range map[string]http.HandlerFunc{
		"declared length": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("paid answer")) },
		"chunked": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("paid "))
			_ = http.NewResponseController(w).Flush()
			_, _ = w.Write([]byte("answer"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			gw, store, _ := marketServer(t, marketCallKeyRow, serve)
			store.settleErr = errors.New("database down")
			if resp, body, err := send(t, marketRequest(t, gw, http.MethodPost, "market.apps.dom", "/acme/summary")); err == nil {
				t.Fatalf("got a complete response: %d %q", resp.StatusCode, body)
			}
		})
	}
}

func TestMarketCallRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		key          RequireAuthnKey
		method, path string
		noAuth       bool
		reserveErr   error
		status       int
		code         string
	}{
		"no key":           {key: marketCallKeyRow, noAuth: true, status: http.StatusUnauthorized, code: api.CodeUnauthorized},
		"wrong scope":      {key: RequireAuthnKey{Scopes: []string{api.ScopeAppsRead}}, status: http.StatusForbidden, code: api.CodeForbidden},
		"unknown service":  {key: marketCallKeyRow, path: "/acme/other", status: http.StatusNotFound, code: api.CodeMarketServiceNotFound},
		"deeper path":      {key: marketCallKeyRow, path: "/acme/summary/x", status: http.StatusNotFound, code: api.CodeMarketServiceNotFound},
		"not enabled":      {key: RequireAuthnKey{Scopes: marketCallKeyRow.Scopes, OrgID: "org-stranger"}, status: http.StatusNotFound, code: api.CodeMarketServiceNotFound},
		"wrong method":     {key: marketCallKeyRow, method: http.MethodGet, status: http.StatusMethodNotAllowed, code: api.CodeMethodNotAllowed},
		"limit reached":    {key: marketCallKeyRow, reserveErr: &marketstore.LimitError{Limit: 5000, Used: 4000, Needed: 2000}, status: http.StatusPaymentRequired, code: api.CodeMarketLimitReached},
		"no balance":       {key: marketCallKeyRow, reserveErr: marketstore.ErrBalance, status: http.StatusPaymentRequired, code: api.CodeMarketBalanceTooLow},
		"store is offline": {key: marketCallKeyRow, reserveErr: errors.New("offline"), status: http.StatusServiceUnavailable, code: api.CodeCapacity},
	} {
		t.Run(name, func(t *testing.T) {
			gw, store, _ := marketServer(t, tc.key, func(http.ResponseWriter, *http.Request) { t.Error("the app was called") })
			store.reserveErr = tc.reserveErr
			method, path := tc.method, tc.path
			if method == "" {
				method = http.MethodPost
			}
			if path == "" {
				path = "/acme/summary"
			}
			r := marketRequest(t, gw, method, "market.apps.dom", path)
			if tc.noAuth {
				r.Header.Del("Authorization")
			}
			resp, body, err := send(t, r)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.status || !strings.Contains(body, `"`+tc.code+`"`) {
				t.Fatalf("got %d %s, want %d %s", resp.StatusCode, body, tc.status, tc.code)
			}
			if len(store.results()) != 0 {
				t.Fatalf("a refused call was settled: %+v", store.results())
			}
		})
	}
}

func TestMarketPersonalKeyUsesThePersonalOrganization(t *testing.T) {
	gw, store, _ := marketServer(t, RequireAuthnKey{Scopes: marketCallKeyRow.Scopes}, func(http.ResponseWriter, *http.Request) {})
	if _, _, err := send(t, marketRequest(t, gw, http.MethodPost, "market.apps.dom", "/acme/summary")); err != nil {
		t.Fatal(err)
	}
	if len(store.orgs) != 1 || store.orgs[0] != "personal-acct-buyer" {
		t.Fatalf("organizations %v", store.orgs)
	}
}

// The app's own host refuses the sold route and serves its others, and a
// caller cannot forge the marketplace's headers.
func TestPaidRouteRefusesDirectCalls(t *testing.T) {
	var forged string
	gw, _, _ := marketServer(t, marketCallKeyRow, func(w http.ResponseWriter, r *http.Request) {
		forged = r.Header.Get(api.MarketSubscriptionHeader) + r.Header.Get(api.MarketCallHeader)
		_, _ = w.Write([]byte("free"))
	})
	for path, want := range map[string]int{
		"/v1/summarize": http.StatusForbidden, "/V1/Summarize/": http.StatusForbidden, "//v1/./summarize": http.StatusForbidden,
		"/v1/free": http.StatusOK,
	} {
		r := marketRequest(t, gw, http.MethodPost, "jane-api.apps.dom", path)
		r.Header.Set(api.MarketSubscriptionHeader, "forged")
		r.Header.Set(api.MarketCallHeader, "forged")
		resp, body, err := send(t, r)
		if err != nil || resp.StatusCode != want {
			t.Errorf("%s: got %v %s, want %d", path, resp, body, want)
		}
	}
	if forged != "" {
		t.Errorf("forged headers reached the app: %q", forged)
	}
}

// A route split or a route rule serves the sold route from another app of the
// publisher. The market host still reaches it, and direct callers do not.
func TestPaidRouteServedByAnotherApp(t *testing.T) {
	h, b, _ := newTestHandler(t)
	store := &fakeMarket{price: market.Price{Model: "call", Millicents: 2000}}
	h.WithMarket(store, ".apps.dom")
	h.WithRequireAuthn(limitedKeyAuthn{accountID: "acct-buyer", key: marketCallKeyRow}, nil)
	h.WithCapabilities(func(capability, _ string) bool { return capability == marketCapability })
	if err := h.refreshMarket(t.Context()); err != nil {
		t.Fatal(err)
	}
	target := App{ID: "app-target", AccountID: b.app.AccountID, Slug: "target", Plan: api.PlanPro, RouteOfAppID: b.app.ID, RequireAuthn: true}
	target.PublicAuth.Mode = publicAuthModeOpen
	h.WithEdgeRules(routeRuleMatcher{route: &EdgeRuleResolved{ID: "rule-route", AccountID: b.app.AccountID, TargetAppSlug: "target"}},
		func(context.Context, string) (App, bool) { return target, true }, &captureAuditor{})
	gw := httptest.NewServer(h)
	t.Cleanup(gw.Close)
	if resp, body, err := send(t, marketRequest(t, gw, http.MethodPost, "jane-api.apps.dom", "/v1/summarize")); err != nil ||
		resp.StatusCode != http.StatusForbidden || !strings.Contains(body, api.CodeMarketOnlyRoute) {
		t.Fatalf("a direct call: %d %s, %v", resp.StatusCode, body, err)
	}
	if resp, body, err := send(t, marketRequest(t, gw, http.MethodPost, "market.apps.dom", "/acme/summary")); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("a paid call: %d %s, %v", resp.StatusCode, body, err)
	}
	if res := store.results(); len(res) != 1 || res[0].Outcome != market.Succeeded {
		t.Fatalf("settled %+v", res)
	}
}

// A buyer pays for the app's answer. It gets no stored one, and its own is not
// stored for others.
func TestMarketCallsSkipTheResponseCache(t *testing.T) {
	served := 0
	gw, store, _ := marketServer(t, marketCallKeyRow, func(w http.ResponseWriter, _ *http.Request) {
		served++
		w.Header().Set("Cache-Control", "public, max-age=600")
		_, _ = w.Write([]byte("fresh"))
	})
	store.method = http.MethodGet
	h, ok := gw.Config.Handler.(*Handler)
	if !ok {
		t.Fatal("not the gateway's handler")
	}
	cache := NewResponseCache()
	h.WithResponseCache(cache)
	seedCacheRule(t, h, "jane-api.apps.dom", EdgeRuleCacheResolved{ID: "rule-cache", AccountID: "acct-1", PathGlob: "/v1/summarize", MaxAgeSeconds: 600})
	for range 2 {
		if resp, body, err := send(t, marketRequest(t, gw, http.MethodGet, "market.apps.dom", "/acme/summary")); err != nil || body != "fresh" {
			t.Fatalf("got %d %q, %v", resp.StatusCode, body, err)
		}
	}
	if served != 2 || cache.Len() != 0 {
		t.Fatalf("the app served %d of 2 paid calls; %d answers stored", served, cache.Len())
	}
	// An answer that is not the app's is free, whichever part of the gateway
	// wrote it.
	w := httptest.NewRecorder()
	call := &marketCall{h: h, id: "call-1", client: t.Context(), w: w, firstByte: &firstByteRecorder{}}
	call.Header().Set("Content-Length", "2")
	_, _ = call.Write([]byte("ok"))
	if res := store.results(); len(res) != 3 || res[2].Outcome != market.Platform {
		t.Fatalf("settled %+v", res)
	}
}

// A paid call is no browser tab: old tab protection must neither move it to
// another release nor send it to the publisher's app twice.
func TestMarketCallsSkipOldTabProtection(t *testing.T) {
	served, listed := 0, 0
	gw, store, b := marketServer(t, marketCallKeyRow, func(w http.ResponseWriter, _ *http.Request) {
		served++
		_, _ = w.Write([]byte("ok"))
	})
	store.method = http.MethodGet
	b.app.OldTabProtection, b.app.RevisionPinTTLSeconds = true, 3600
	h, ok := gw.Config.Handler.(*Handler)
	if !ok {
		t.Fatal("not the gateway's handler")
	}
	h.WithOldTabReleases(func(context.Context, string, string) ([]string, error) {
		listed++
		return nil, nil
	})
	path := "/acme/summary?" + nextDeploymentQuery + "=7d0f1c52-6f0c-4f0e-8a53-0d4c9a1f3b11"
	r := marketRequest(t, gw, http.MethodGet, "market.apps.dom", path)
	r.Header.Set("Sec-Fetch-Dest", "script")
	if resp, body, err := send(t, r); err != nil || resp.StatusCode != http.StatusOK || body != "ok" {
		t.Fatalf("got %d %q, %v", resp.StatusCode, body, err)
	}
	if served != 1 || listed != 0 {
		t.Fatalf("the app served %d of 1 paid call; its releases were read %d times", served, listed)
	}
}

// The forwarders pass the marketplace's headers to the guest only on a
// request the market host stamped.
func TestForwardersPassOnlyStampedMarketHeaders(t *testing.T) {
	direct := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil)
	paid := stampMarketCall(direct.WithContext(context.WithValue(t.Context(), marketCallKey{}, &marketCall{id: "call-1", subscriptionID: "sub-1"})))
	for _, name := range []string{api.MarketSubscriptionHeader, api.MarketCallHeader} {
		if guestReceivesFaasHeader(direct.Context(), name) {
			t.Errorf("%s crossed on a direct request", name)
		}
		if !guestReceivesFaasHeader(paid.Context(), name) {
			t.Errorf("%s was dropped from a marketplace call", name)
		}
	}
}
