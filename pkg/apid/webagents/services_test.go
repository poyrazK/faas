package webagents_test

// adr: 20261223163000

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/webagents"
	"github.com/onebox-faas/faas/pkg/state"
)

// shopAPI has a read, a write, and one action that needs no key.
const shopAPI = `{"openapi":"3.1.0","info":{"title":"Shop"},"servers":[{"url":"https://api.shop.test/v1"}],"security":[{"key":[]}],
"components":{"securitySchemes":{"key":{"type":"http","scheme":"bearer"}}},"paths":{
"/orders":{"get":{"operationId":"list_orders","summary":"List orders","parameters":[{"name":"customer","in":"query","required":true,"schema":{"type":"string"}}]}},
"/orders/{id}/refund":{"post":{"operationId":"refund","parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string"}}]}},
"/legacy":{"get":{"operationId":"legacy","deprecated":true}}}}`

type serve = func(*webagents.Handler, http.ResponseWriter, *http.Request, state.Account, state.App)

func (b *bench) service(t *testing.T, call serve, name string, req any) *httptest.ResponseRecorder {
	t.Helper()
	b.api.apps["shop-agent"] = true
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	r := request(http.MethodPut, string(raw))
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	call(b.h, w, r, state.Account{ID: "acct"}, state.App{ID: "app", Slug: "shop-agent"})
	return w
}

func (b *bench) live(t *testing.T) ([]api.WebAgentService, string) {
	t.Helper()
	w := httptest.NewRecorder()
	b.h.Live(w, httptest.NewRequest(http.MethodGet, "/v1/runtime/web-agent", nil), state.App{ID: "app"})
	var out api.WebAgentLive
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("live: %d %s", w.Code, w.Body)
	}
	return out.Services, w.Header().Get("ETag")
}

func connectShop(actions ...api.WebAgentServiceChoice) api.ConnectWebAgentServiceRequest {
	return api.ConnectWebAgentServiceRequest{WebAgentServiceSource: api.WebAgentServiceSource{OpenAPI: shopAPI, Authorization: serviceKey}, Actions: actions}
}

var (
	listOrders = api.WebAgentServiceChoice{Name: "list_orders", Fill: map[string]string{"customer": "user.id"}}
	refund     = api.WebAgentServiceChoice{Name: "refund"}
	inspect    = (*webagents.Handler).InspectService
	connect    = (*webagents.Handler).ConnectService
	disconnect = (*webagents.Handler).DisconnectService
)

func TestInspectServiceStoresNothing(t *testing.T) {
	b := newBench(t)
	w := b.service(t, inspect, "", api.WebAgentServiceSource{OpenAPI: shopAPI})
	var offer api.WebAgentServiceOffer
	if err := json.Unmarshal(w.Body.Bytes(), &offer); err != nil || w.Code != http.StatusOK {
		t.Fatalf("inspect: %d %s", w.Code, w.Body)
	}
	if offer.Title != "Shop" || !offer.NeedsKey || len(offer.Actions) != 2 || !offer.Actions[0].ReadOnly || offer.Actions[1].ReadOnly || len(offer.Skipped) != 1 {
		t.Fatalf("offer = %+v", offer)
	}
	if len(b.api.calls) != 0 || b.store.agent != nil {
		t.Fatalf("looking changed something: %v %+v", b.api.calls, b.store.agent)
	}
}

// The agent gets the address of the gateway and never the key; the owner sees
// where the service really is.
func TestConnectServiceWithAKey(t *testing.T) {
	b := newBench(t)
	w := b.service(t, connect, "shop", connectShop(listOrders, refund))
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), serviceKey) || strings.Contains(w.Body.String(), "input_schema") {
		t.Fatalf("connect: %d %s", w.Code, w.Body)
	}
	var agent api.WebAgent
	if err := json.Unmarshal(w.Body.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	shown := agent.Services[0]
	if shown.URL != "https://api.shop.test/v1" || shown.IntegrationID != "int-1" {
		t.Fatalf("shown = %+v", shown)
	}
	made := b.api.integrations[0]
	if b.api.key != serviceKey || made.Origin != "https://api.shop.test" || !reflect.DeepEqual(made.AllowedMethods, []string{"GET", "POST"}) || !reflect.DeepEqual(made.AllowedPathPrefixes, []string{"/v1/orders"}) {
		t.Fatalf("the integration allows more than the actions need, or has no key: %+v", made)
	}
	live, tag := b.live(t)
	if live[0].URL != api.OutboundRelayURL+"/i/int-1/v1" || live[0].IntegrationID != "" {
		t.Fatalf("live = %+v", live[0])
	}
	list, money := live[0].Actions[0], live[0].Actions[1]
	if list.Tool != "shop_list_orders" || list.Ask || !list.SignedIn || strings.Contains(string(list.InputSchema), "customer") || !slices.Equal(list.Query, []string{"customer"}) {
		t.Errorf("a read for the visitor's own orders = %+v %s", list, list.InputSchema)
	}
	if !money.Ask || money.SignedIn || money.Method != "POST" {
		t.Errorf("a write asks first: %+v", money)
	}

	// The same service and actions keep the stored key.
	again := connectShop(refund, listOrders)
	again.Authorization = ""
	if w := b.service(t, connect, "shop", again); w.Code != http.StatusOK || len(b.api.integrations) != 1 || b.api.integrations[0].ID != "int-1" {
		t.Fatalf("connect again: %d %s", w.Code, w.Body)
	}
	if _, next := b.live(t); next == tag {
		t.Error("the running agent is not told of the change")
	}
	// Another address never gets it.
	again.Server = "https://elsewhere.test"
	if w := b.service(t, connect, "shop", again); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "needs a key") {
		t.Fatalf("another address: %d %s", w.Code, w.Body)
	}
	if b.api.integrations[0].ID != "int-1" || b.store.agent.Services[0].URL != "https://api.shop.test/v1" {
		t.Fatal("a refused change changed something")
	}
	// With its key it replaces the integration.
	again.Authorization = serviceKey
	if w := b.service(t, connect, "shop", again); w.Code != http.StatusOK || len(b.api.integrations) != 1 || b.api.integrations[0].Origin != "https://elsewhere.test" {
		t.Fatalf("another address with a key: %d %s %+v", w.Code, w.Body, b.api.integrations)
	}
}

func TestConnectServiceWithAnIntegrationOfTheOwner(t *testing.T) {
	b := newBench(t)
	mine := api.OutboundIntegrationOffer{ID: "mine", Name: "shop-api", Origin: "https://api.shop.test", AllowedMethods: []string{"GET"}, AllowedPathPrefixes: []string{"/v1"}, Enabled: true, CredentialConfigured: true}
	b.api.integrations = []api.OutboundIntegrationOffer{mine}
	req := connectShop(listOrders)
	req.Authorization, req.IntegrationID = "", "mine"
	if w := b.service(t, connect, "shop", req); w.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", w.Code, w.Body)
	}
	if !slices.Contains(b.api.calls, "PUT /v1/apps/shop-agent/outbound-bindings/mine") {
		t.Fatalf("calls = %v", b.api.calls)
	}
	req.Actions = append(req.Actions, refund)
	if w := b.service(t, connect, "shop", req); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "does not allow every chosen action") {
		t.Fatalf("a write with a read-only integration: %d %s", w.Code, w.Body)
	}
	if w := b.service(t, disconnect, "shop", nil); w.Code != http.StatusNoContent || len(b.api.integrations) != 1 {
		t.Fatalf("the owner's integration stays: %d %s %+v", w.Code, w.Body, b.api.integrations)
	}
}

func TestDisconnectServiceDeletesItsKey(t *testing.T) {
	b := newBench(t)
	if w := b.service(t, connect, "shop", connectShop(refund)); w.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", w.Code, w.Body)
	}
	gone := "DELETE /v1/outbound/integrations/int-1"
	b.api.refuse[gone] = api.ErrInternal("")
	if w := b.service(t, disconnect, "shop", nil); w.Code != http.StatusInternalServerError {
		t.Fatalf("a key that stays is an error: %d %s", w.Code, w.Body)
	}
	if live, _ := b.live(t); len(live) != 0 {
		t.Fatalf("the agent still has %+v", live)
	}
	delete(b.api.refuse, gone)
	if w := b.service(t, disconnect, "shop", nil); w.Code != http.StatusNoContent || len(b.api.integrations) != 0 {
		t.Fatalf("a second call finishes: %d %s %+v", w.Code, w.Body, b.api.integrations)
	}
	if w := b.service(t, disconnect, "shop", nil); w.Code != http.StatusNotFound {
		t.Fatalf("nothing left: %d %s", w.Code, w.Body)
	}
}

func TestConnectServiceRefuses(t *testing.T) {
	b := newBench(t)
	change := func(edit func(*api.ConnectWebAgentServiceRequest)) api.ConnectWebAgentServiceRequest {
		req := connectShop(refund)
		edit(&req)
		return req
	}
	type request = api.ConnectWebAgentServiceRequest
	for name, tc := range map[string]struct {
		service string
		req     request
		want    string
	}{
		"a bad name":             {"My Shop", connectShop(refund), "lowercase"},
		"no action":              {"shop", connectShop(), "actions must name"},
		"an unknown action":      {"shop", connectShop(api.WebAgentServiceChoice{Name: "nope"}), "no action"},
		"a skipped action":       {"shop", connectShop(api.WebAgentServiceChoice{Name: "legacy"}), "deprecated"},
		"an action twice":        {"shop", connectShop(refund, refund), "twice"},
		"an unknown input":       {"shop", connectShop(api.WebAgentServiceChoice{Name: "refund", Fill: map[string]string{"customer": "user.id"}}), "takes no customer"},
		"a value of its own":     {"shop", connectShop(api.WebAgentServiceChoice{Name: "refund", Fill: map[string]string{"id": "42"}}), "user.id or user.claims"},
		"ask and do not ask":     {"shop", connectShop(api.WebAgentServiceChoice{Name: "refund", ReadOnly: true, Ask: true}), "exclude"},
		"two sources":            {"shop", change(func(r *request) { r.MCP = "https://a.test" }), "exactly one"},
		"no key":                 {"shop", change(func(r *request) { r.Authorization = "" }), "needs a key"},
		"a key with newlines":    {"shop", change(func(r *request) { r.Authorization = "a\nb" }), "not a key"},
		"an unknown integration": {"shop", change(func(r *request) { r.Authorization, r.IntegrationID = "", "other" }), "not found on this account"},
	} {
		if w := b.service(t, connect, tc.service, tc.req); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s: %d %s; want %q", name, w.Code, w.Body, tc.want)
		}
	}
	if len(b.api.integrations) != 0 {
		t.Fatalf("a refused service left %+v", b.api.integrations)
	}
	for i := range api.WebAgentServicesMax {
		b.store.agent.Services = append(b.store.agent.Services, api.WebAgentService{Name: fmt.Sprintf("s%d", i)})
	}
	if w := b.service(t, connect, "shop", connectShop(refund)); w.Code != http.StatusConflict || len(b.api.integrations) != 0 {
		t.Fatalf("one too many: %d %s", w.Code, w.Body)
	}
}
