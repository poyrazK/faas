package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// ADR-20261220100138 §1: POST /v1/events accepts a batch of identities
// alone; a browser key cannot move an anonymous identifier to another user,
// a server key can; the batch bound is enforced.
func TestAnalyticsIngestIdentities(t *testing.T) {
	e, _, _ := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	server := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Kind: "server", Name: "backend"})
	browser := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Kind: "browser", Name: "shop", AllowedOrigins: []string{"https://shop.example"}})
	serverAuth := map[string]string{"Authorization": "Bearer " + server.Key}
	browserAuth := map[string]string{"Authorization": "Bearer " + browser.Key, "Origin": "https://shop.example"}
	send := func(headers map[string]string, ids ...api.AnalyticsIdentify) api.AnalyticsIdentitiesResult {
		t.Helper()
		res := e.Do(t, http.MethodPost, "/v1/events", api.IngestEventsRequest{Events: []api.IngestEvent{}, Identities: ids}, headers)
		var got api.FlagEventsResponse
		if err := json.Unmarshal(res.Body.Bytes(), &got); res.Code != http.StatusOK || err != nil || got.Identities == nil {
			t.Fatalf("identities = %d %s", res.Code, res.Body.String())
		}
		return *got.Identities
	}
	id := func(anon, user string) api.AnalyticsIdentify {
		return api.AnalyticsIdentify{AnonymousID: anon, Subject: user}
	}

	if got := send(browserAuth, id("anon-1", "user-1"), id("bad id", "user-1")); got.Linked != 1 || got.Invalid != 1 {
		t.Fatalf("browser identify = %+v; want 1 linked, 1 invalid", got)
	}
	if got := send(browserAuth, id("anon-1", "user-2")); got.Conflict != 1 {
		t.Fatalf("browser re-point = %+v; want conflict", got)
	}
	if got := send(serverAuth, id("anon-1", "user-2")); got.Linked != 1 {
		t.Fatalf("server re-point = %+v; want linked", got)
	}

	if res := e.Do(t, http.MethodPost, "/v1/events", api.IngestEventsRequest{Events: []api.IngestEvent{}}, serverAuth); res.Code != http.StatusBadRequest {
		t.Fatalf("empty batch = %d; want 400", res.Code)
	}
	many := make([]api.AnalyticsIdentify, api.AnalyticsIdentitiesPerBatch+1)
	for i := range many {
		many[i] = id("anon-x", "user-x")
	}
	if res := e.Do(t, http.MethodPost, "/v1/events", api.IngestEventsRequest{Events: []api.IngestEvent{}, Identities: many}, serverAuth); res.Code != http.StatusBadRequest {
		t.Fatalf("oversized identity batch = %d; want 400", res.Code)
	}
}

// ADR-20261220100138 §4: POST /v1/events writes profiles from identify
// properties and from profiles; a browser key only changes profiles that
// exist; the batch bound is enforced.
func TestAnalyticsIngestProfiles(t *testing.T) {
	e, _, _ := flagEventsRuntime(t, api.PlanPro)
	(*e.S()).EnablePlatformFlagForAll(platformflags.ProductAnalytics)
	server := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Kind: "server", Name: "backend"})
	browser := createIngestKey(t, e, api.CreateAnalyticsIngestKeyRequest{Kind: "browser", Name: "shop", AllowedOrigins: []string{"https://shop.example"}})
	serverAuth := map[string]string{"Authorization": "Bearer " + server.Key}
	auth := map[string]string{"Authorization": "Bearer " + browser.Key, "Origin": "https://shop.example"}
	send := func(auth map[string]string, req api.IngestEventsRequest) api.FlagEventsResponse {
		t.Helper()
		req.Events = []api.IngestEvent{}
		res := e.Do(t, http.MethodPost, "/v1/events", req, auth)
		var got api.FlagEventsResponse
		if err := json.Unmarshal(res.Body.Bytes(), &got); res.Code != http.StatusOK || err != nil || got.Profiles == nil {
			t.Fatalf("profiles = %d %s", res.Code, res.Body.String())
		}
		return got
	}
	// The backend links the visitor and sets the user's plan from the
	// identify.
	got := send(serverAuth, api.IngestEventsRequest{
		Identities: []api.AnalyticsIdentify{{AnonymousID: "anon-1", Subject: "user-1", Properties: map[string]string{"plan": "free"}}}})
	if got.Identities == nil || got.Identities.Linked != 1 || got.Profiles.Updated != 1 {
		t.Fatalf("server batch = identities %+v profiles %+v; want 1 linked, 1 updated", got.Identities, got.Profiles)
	}
	// The page changes the profile through the anonymous identifier but
	// creates none, from an identify or a set.
	got = send(auth, api.IngestEventsRequest{
		Identities: []api.AnalyticsIdentify{{AnonymousID: "anon-3", Subject: "user-3", Properties: map[string]string{"plan": "free"}}},
		Profiles: []api.AnalyticsProfileSet{
			{Subject: "anon-1", Properties: map[string]string{"company": "acme"}},
			{Subject: "anon-2", Properties: map[string]string{"plan": "pro"}},
			{Subject: "user-1", Properties: map[string]string{"Bad": "x"}},
		}})
	if got.Identities == nil || got.Identities.Linked != 1 || got.Profiles.Updated != 1 || got.Profiles.UnknownSubject != 2 || got.Profiles.Invalid != 1 {
		t.Fatalf("browser batch = identities %+v profiles %+v; want 1 linked, 1 updated, 2 unknown subject, 1 invalid", got.Identities, got.Profiles)
	}
	many := make([]api.AnalyticsProfileSet, api.AnalyticsProfilesPerBatch+1)
	for i := range many {
		many[i] = api.AnalyticsProfileSet{Subject: "user-1", Properties: map[string]string{"plan": "pro"}}
	}
	if res := e.Do(t, http.MethodPost, "/v1/events", api.IngestEventsRequest{Events: []api.IngestEvent{}, Profiles: many}, auth); res.Code != http.StatusBadRequest {
		t.Fatalf("oversized profile batch = %d; want 400", res.Code)
	}
}
