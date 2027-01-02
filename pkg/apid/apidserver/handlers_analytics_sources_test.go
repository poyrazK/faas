package apidserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

const analyticsSourcesBase = "/v1/projects/flags-events/environments/production/insights"

func createIngestKey(t *testing.T, e apidserver.TestEnv, req api.CreateAnalyticsIngestKeyRequest) api.AnalyticsIngestKey {
	t.Helper()
	res := e.Do(t, http.MethodPost, analyticsSourcesBase+"/keys", req, nil)
	var key api.AnalyticsIngestKey
	if err := json.Unmarshal(res.Body.Bytes(), &key); res.Code != http.StatusCreated || err != nil || key.Key == "" {
		t.Fatalf("create key = %d %s", res.Code, res.Body.String())
	}
	return key
}

// ADR 20261205221000 §1–2: ingest keys are validated, returned once, and
// authenticate POST /v1/events with the kind's origin rule.
func TestAnalyticsIngestKeysAndEvents(t *testing.T) {
	e, _, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).SeedPlatformFlag(platformflags.ProductAnalytics, platformflags.Definition{})
	if res := e.Do(t, http.MethodGet, analyticsSourcesBase+"/keys", nil, nil); res.Code != http.StatusForbidden {
		t.Fatalf("keys with analytics off = %d %s; want 403", res.Code, res.Body.String())
	}
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)

	for _, tc := range []struct {
		name string
		req  api.CreateAnalyticsIngestKeyRequest
		want string
	}{
		{"kind", api.CreateAnalyticsIngestKeyRequest{Kind: "mobile", Name: "a"}, "kind"},
		{"browser without origins", api.CreateAnalyticsIngestKeyRequest{Kind: "browser", Name: "a"}, "origin"},
		{"server with origins", api.CreateAnalyticsIngestKeyRequest{Kind: "server", Name: "a", AllowedOrigins: []string{"https://shop.example"}}, "origin"},
		{"plain http origin", api.CreateAnalyticsIngestKeyRequest{Kind: "browser", Name: "a", AllowedOrigins: []string{"http://shop.example"}}, "https"},
	} {
		if res := e.Do(t, http.MethodPost, analyticsSourcesBase+"/keys", tc.req, nil); res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), tc.want) {
			t.Errorf("%s: %d %s; want 400 naming %q", tc.name, res.Code, res.Body.String(), tc.want)
		}
	}

	server := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Kind: "server", Name: "backend"})
	browser := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Kind: "browser", Name: "shop", AllowedOrigins: []string{"https://shop.example/"}})
	if !strings.HasPrefix(server.Key, api.AnalyticsServerKeyPrefix) || !strings.HasPrefix(browser.Key, api.AnalyticsBrowserKeyPrefix) ||
		len(browser.AllowedOrigins) != 1 || browser.AllowedOrigins[0] != "https://shop.example" {
		t.Fatalf("keys = %+v %+v", server, browser)
	}
	list := e.Do(t, http.MethodGet, analyticsSourcesBase+"/keys", nil, nil)
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), server.Key) || !strings.Contains(list.Body.String(), server.KeyPrefix) {
		t.Fatalf("list = %d %s; want prefixes, never keys", list.Code, list.Body.String())
	}

	now := time.Now().UTC()
	batch := api.IngestEventsRequest{Events: []api.IngestEvent{
		{FlagEvent: api.FlagEvent{Name: "order_completed", CustomerID: customer, At: now}},
		{FlagEvent: api.FlagEvent{Name: "order_completed", At: now}, CustomerRef: "events-customer"},
		{FlagEvent: api.FlagEvent{Name: "order_completed", At: now}, CustomerRef: "nobody"},
		{FlagEvent: api.FlagEvent{Name: "gregale.request", CustomerID: customer, At: now}},
	}}
	bearer := func(k string, extra ...string) map[string]string {
		h := map[string]string{"Authorization": "Bearer " + k}
		for i := 0; i+1 < len(extra); i += 2 {
			h[extra[i]] = extra[i+1]
		}
		return h
	}
	for _, tc := range []struct {
		name    string
		headers map[string]string
		code    int
	}{
		{"no key", nil, http.StatusUnauthorized},
		{"unknown key", bearer(api.AnalyticsServerKeyPrefix + "nope"), http.StatusUnauthorized},
		{"server key from a browser", bearer(server.Key, "Origin", "https://shop.example"), http.StatusForbidden},
		{"browser key without origin", bearer(browser.Key), http.StatusForbidden},
		{"browser key from another origin", bearer(browser.Key, "Origin", "https://evil.example"), http.StatusForbidden},
	} {
		if res := e.Do(t, http.MethodPost, "/v1/events", batch, tc.headers); res.Code != tc.code {
			t.Errorf("%s: %d %s; want %d", tc.name, res.Code, res.Body.String(), tc.code)
		}
	}

	res := e.Do(t, http.MethodPost, "/v1/events", batch, bearer(server.Key))
	var got api.FlagEventsResponse
	if err := json.Unmarshal(res.Body.Bytes(), &got); res.Code != http.StatusOK || err != nil ||
		got.Accepted != 2 || got.Dropped.UnknownCustomer != 1 || got.Dropped.Invalid != 1 {
		t.Fatalf("server ingest = %d %s; want 2 accepted, 1 unknown, 1 reserved", res.Code, res.Body.String())
	}
	if got.Month.Limit != api.PlanPro.FlagEventsPerMonth() || got.Month.Accepted != 2 {
		t.Fatalf("server ingest month = %+v; want the account's usage", got.Month)
	}
	res = e.Do(t, http.MethodPost, "/v1/events", batch, bearer(browser.Key, "Origin", "https://shop.example"))
	if res.Code != http.StatusOK || res.Header().Get("Access-Control-Allow-Origin") != "https://shop.example" {
		t.Fatalf("browser ingest = %d %s %v", res.Code, res.Body.String(), res.Header())
	}
	if strings.Contains(res.Body.String(), `"month"`) {
		t.Fatalf("browser ingest = %s; the account's monthly usage is not for a public key", res.Body.String())
	}

	// A device whose clock is two hours fast keeps its events.
	fast := now.Add(2 * time.Hour)
	res = e.Do(t, http.MethodPost, "/v1/events", api.IngestEventsRequest{SentAt: fast, Events: []api.IngestEvent{
		{FlagEvent: api.FlagEvent{Name: "order_completed", CustomerID: customer, At: fast}},
	}}, bearer(server.Key))
	if err := json.Unmarshal(res.Body.Bytes(), &got); res.Code != http.StatusOK || err != nil || got.Accepted != 1 {
		t.Fatalf("ingest from a fast clock = %d %s; want 1 accepted", res.Code, res.Body.String())
	}

	if res := e.Do(t, http.MethodDelete, analyticsSourcesBase+"/keys/"+server.ID, nil, nil); res.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d %s", res.Code, res.Body.String())
	}
	if res := e.Do(t, http.MethodPost, "/v1/events", batch, bearer(server.Key)); res.Code != http.StatusUnauthorized {
		t.Fatalf("revoked key = %d; want 401", res.Code)
	}
}

// ADR 20261205221000 §4: request events are off until turned on.
func TestAnalyticsSettingsRequestEvents(t *testing.T) {
	e, _, _ := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	var s api.AnalyticsSettings
	res := e.Do(t, http.MethodGet, analyticsSourcesBase+"/settings", nil, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &s); res.Code != http.StatusOK || err != nil || s.RequestEvents {
		t.Fatalf("settings = %d %s; want request events off", res.Code, res.Body.String())
	}
	on := true
	res = e.Do(t, http.MethodPatch, analyticsSourcesBase+"/settings", api.UpdateAnalyticsSettingsRequest{RequestEvents: &on}, nil)
	if err := json.Unmarshal(res.Body.Bytes(), &s); res.Code != http.StatusOK || err != nil || !s.RequestEvents {
		t.Fatalf("update = %d %s", res.Code, res.Body.String())
	}
}

// ADR 20261205221000 §4: one event per request up to the per-row cap, the
// latency as the value, the decisions as flags.
func TestRequestEventsFromTelemetry(t *testing.T) {
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	got := apidserver.RequestEventsForTest([]state.AnalyticsTelemetryRow{
		{CustomerID: "c1", Route: "/checkout", Method: "POST", Status: 201, LatencyMS: 42, Count: 3, ReceivedAt: at,
			FlagEvidence: []byte(`[{"flag":"new-export","value":"on"},{"flag":"limit","value":5}]`)},
		{CustomerID: "c2", Route: "/", Method: "GET", Status: 200, LatencyMS: 1, Count: 1000, FlagEvidence: []byte(`not json`)},
		{CustomerID: "c3", Count: 0},
	})
	if len(got) != 3+api.AnalyticsRequestEventsPerRow {
		t.Fatalf("events = %d; want %d", len(got), 3+api.AnalyticsRequestEventsPerRow)
	}
	first := got[0]
	if first.Name != api.AnalyticsRequestEvent || first.Value != 42 || !first.At.Equal(at) || first.Properties["status"] != "201" ||
		first.Properties["route"] != "/checkout" || first.Flags["new-export"] != "on" || first.Flags["limit"] != "5" {
		t.Fatalf("first event = %+v", first)
	}
	if got[3].Flags != nil {
		t.Fatalf("unreadable evidence flags = %v; want none", got[3].Flags)
	}
}

// ingestKeyLookupFault fails every ingest key read.
type ingestKeyLookupFault struct {
	MemStore *state.MemStore
}

func (f *ingestKeyLookupFault) AnalyticsIngestKeyByHash(context.Context, []byte) (state.AnalyticsIngestKey, error) {
	return state.AnalyticsIngestKey{}, errors.New("database unavailable")
}

// A failed key read is a retryable 503, never 401: a 401 counts toward the
// per-IP auth-failure limit on /v1/events, and the prod load run of
// 2026-12-16 showed a few of them locking every valid key out for a minute.
func TestAnalyticsIngestKeyLookupFailureIsRetryable(t *testing.T) {
	e, _, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	key := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Name: "backend", Kind: "server"})
	batch := api.IngestEventsRequest{Events: []api.IngestEvent{{FlagEvent: api.FlagEvent{Name: "order_completed", CustomerID: customer, At: time.Now().UTC()}}}}
	headers := map[string]string{"Authorization": "Bearer " + key.Key}

	base := *e.Store()
	*(*e.S()).Store() = statetest.NewMem(&ingestKeyLookupFault{MemStore: base})
	for i := range 15 {
		res := e.Do(t, http.MethodPost, "/v1/events", batch, headers)
		if res.Code != http.StatusServiceUnavailable || res.Header().Get("Retry-After") == "" {
			t.Fatalf("attempt %d with the key read failing = %d %s %v; want 503 with Retry-After", i+1, res.Code, res.Body.String(), res.Header())
		}
	}
	*(*e.S()).Store() = base
	if res := e.Do(t, http.MethodPost, "/v1/events", batch, headers); res.Code != http.StatusOK {
		t.Fatalf("after the store recovers = %d %s; want 200 (the failures must not count as auth failures)", res.Code, res.Body.String())
	}
}

// ADR-20261220100138 §3: a browser key's event may leave out the customer
// when it carries a subject and analytics_anonymous_visitors is on; server
// keys always name one.
func TestAnalyticsIngestAnonymousVisitors(t *testing.T) {
	e, _, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	server := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Name: "backend", Kind: "server"})
	browser := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Name: "web", Kind: "browser", AllowedOrigins: []string{"https://shop.example"}})
	now := time.Now().UTC()
	batch := api.IngestEventsRequest{Events: []api.IngestEvent{
		{FlagEvent: api.FlagEvent{Name: "landing", Subject: "anon-1", At: now}},
		{FlagEvent: api.FlagEvent{Name: "landing", At: now}},
		{FlagEvent: api.FlagEvent{Name: "landing", Subject: "anon-1", At: now}, CustomerRef: "nobody"},
	}}
	send := func(name string, headers map[string]string, accepted, unknown, invalid int) {
		t.Helper()
		res := e.Do(t, http.MethodPost, "/v1/events", batch, headers)
		var got api.FlagEventsResponse
		if err := json.Unmarshal(res.Body.Bytes(), &got); res.Code != http.StatusOK || err != nil ||
			got.Accepted != accepted || got.Dropped.UnknownCustomer != unknown || got.Dropped.Invalid != invalid {
			t.Fatalf("%s = %d %s; want %d accepted, %d unknown, %d invalid", name, res.Code, res.Body.String(), accepted, unknown, invalid)
		}
	}
	web := map[string]string{"Authorization": "Bearer " + browser.Key, "Origin": "https://shop.example"}
	send("flag off", web, 0, 1, 2)
	(*e.S()).EnablePlatformFlagForAll(platformflags.AnalyticsAnonymousVisitors)
	send("name no other event registered", web, 0, 1, 1)
	backend := map[string]string{"Authorization": "Bearer " + server.Key}
	register := api.IngestEventsRequest{Events: []api.IngestEvent{{FlagEvent: api.FlagEvent{Name: "landing", CustomerID: customer, At: now}}}}
	if res := e.Do(t, http.MethodPost, "/v1/events", register, backend); res.Code != http.StatusOK {
		t.Fatalf("register the name = %d %s", res.Code, res.Body.String())
	}
	send("browser key", web, 1, 1, 1)
	send("server key", backend, 0, 1, 2)
}

// adr: 20261205221000 — a browser event of a visitor that says it is
// automated is dropped as bot and changes nothing; a server key's events
// count whatever client sends them.
func TestAnalyticsIngestDropsDeclaredBots(t *testing.T) {
	e, _, customer := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	server := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Name: "backend", Kind: "server"})
	browser := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Name: "web", Kind: "browser", AllowedOrigins: []string{"https://shop.example"}})
	const person = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0 Safari/537.36"
	const crawler = "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; Googlebot/2.1; +http://www.google.com/bot.html) Chrome/129.0 Safari/537.36"
	batch := api.IngestEventsRequest{
		Events:     []api.IngestEvent{{FlagEvent: api.FlagEvent{Name: "landing", CustomerID: customer, Subject: "user-1", At: time.Now().UTC()}}},
		Identities: []api.AnalyticsIdentify{{AnonymousID: "anon-1", Subject: "user-1"}},
	}
	web := map[string]string{"Authorization": "Bearer " + browser.Key, "Origin": "https://shop.example"}
	backend := map[string]string{"Authorization": "Bearer " + server.Key}
	for _, tc := range []struct {
		name, agent   string
		headers       map[string]string
		accepted, bot int
	}{
		{"crawler in a page", crawler, web, 0, 1},
		{"person in a page", person, web, 1, 0},
		{"no user agent", "", web, 1, 0},
		{"server key", crawler, backend, 1, 0},
	} {
		headers := maps.Clone(tc.headers)
		headers["User-Agent"] = tc.agent
		res := e.Do(t, http.MethodPost, "/v1/events", batch, headers)
		var got api.FlagEventsResponse
		if err := json.Unmarshal(res.Body.Bytes(), &got); res.Code != http.StatusOK || err != nil ||
			got.Accepted != tc.accepted || got.Dropped.Bot != tc.bot || (got.Identities == nil) != (tc.bot > 0) {
			t.Errorf("%s = %d %s; want %d accepted, %d bot", tc.name, res.Code, res.Body.String(), tc.accepted, tc.bot)
		}
	}
}
