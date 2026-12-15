package dataapimcp_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261205134954 — embedded relations need the scope too, and bare
// names match only requests that name no schema.
func TestAgentScopeChecksEmbeddedRelationsAndSchemaForms(t *testing.T) {
	h, requests := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) })
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey})
	asCaller(&h, "", false)
	putAgent(t, h, "support-bot", api.DataAPIMCPAgentScopeRequest{ConnectionID: botConnection, Tables: []string{"orders", "line_items", "app.orders"}})
	asCaller(&h, botConnection, true)
	for _, tc := range []struct {
		req  api.DataAPIMCPRequest
		want int
	}{
		{api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "orders", Query: "select=id,line_items(*)"}, http.StatusOK},
		{api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "orders", Query: "select=*,customers(*)"}, http.StatusForbidden},
		{api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "orders", Query: "select=*,buyer:customers!fk(*)"}, http.StatusForbidden},
		{api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "orders", Query: "select=*,...payment_methods(card)"}, http.StatusForbidden},
		{api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "orders", Query: `select=*,"customers"(*)`}, http.StatusForbidden},
		{api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "orders", Query: "select=id,total.sum()"}, http.StatusOK},
		{api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Schema: "app", Relation: "orders"}, http.StatusOK},
		// app.orders is listed, line_items only bare: embedded under schema
		// app it is app.line_items, which is not.
		{api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Schema: "app", Relation: "orders", Query: "select=*,line_items(*)"}, http.StatusForbidden},
		{api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Schema: "api", Relation: "orders"}, http.StatusForbidden},
		{api.DataAPIMCPRequest{Operation: api.DataAPIMCPInsert, Relation: "orders", Query: "select=*,customers(*)", Body: json.RawMessage(`{"id":1}`)}, http.StatusForbidden},
	} {
		w, out := call(t, request(h, api.DataAPIMCPRoute(tc.req.Operation)), http.MethodPost, tc.req)
		if w.Code != tc.want {
			t.Fatalf("%+v = %d %v, want %d", tc.req, w.Code, out, tc.want)
		}
	}
	if len(*requests) != 3 {
		t.Fatalf("Data API saw %d requests, want the 3 allowed", len(*requests))
	}
}

func TestAgentSchemaDropsOtherTablesParameters(t *testing.T) {
	doc := `{"swagger":"2.0","paths":{"/orders":{}},"parameters":{"select":{},"rowFilter.orders.id":{},"rowFilter.users.password_hash":{},"body.users":{},"body.orders":{}},` +
		`"components":{"parameters":{"rowFilter.payments.card_last4":{}},"requestBodies":{"body.payments":{}}}}`
	h, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(doc)) })
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey})
	asCaller(&h, "", false)
	putAgent(t, h, "support-bot", api.DataAPIMCPAgentScopeRequest{ConnectionID: botConnection, Tables: []string{"orders"}})
	asCaller(&h, botConnection, true)
	_, out := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSchema})
	body, _ := json.Marshal(out["body"])
	for _, gone := range []string{"password_hash", "body.users", "card_last4", "body.payments"} {
		if strings.Contains(string(body), gone) {
			t.Fatalf("scoped schema keeps %s: %s", gone, body)
		}
	}
	for _, kept := range []string{"rowFilter.orders.id", "body.orders", `"select"`} {
		if !strings.Contains(string(body), kept) {
			t.Fatalf("scoped schema lost %s: %s", kept, body)
		}
	}
}

// A rotated agent key keeps its predecessor's scope, which moves to it; an
// agent credential sees only its own scope in the listing.
func TestRotatedAgentKeepsItsScopeAndSeesOnlyItsOwn(t *testing.T) {
	h, requests := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) })
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey})
	asCaller(&h, "", false)
	putAgent(t, h, "support-bot", api.DataAPIMCPAgentScopeRequest{ConnectionID: botConnection, Tables: []string{"orders"}, ReadOnly: true})
	putAgent(t, h, "finance-bot", api.DataAPIMCPAgentScopeRequest{ConnectionID: otherConnection})
	const rotated = "77777777-7777-7777-7777-777777777777"
	h.Caller = func(*http.Request) ([]string, bool) { return []string{rotated, botConnection}, true }
	if w, out := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "customers"}); w.Code != http.StatusForbidden {
		t.Fatalf("rotated key escaped its scope = %d %v", w.Code, out)
	}
	if w, _ := call(t, request(h, "write"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPInsert, Relation: "orders", Body: json.RawMessage(`{"id":1}`)}); w.Code != http.StatusForbidden {
		t.Fatalf("rotated key lost read-only = %d", w.Code)
	}
	if len(*requests) != 0 {
		t.Fatalf("refused requests reached the Data API: %d", len(*requests))
	}
	_, out := call(t, func(w http.ResponseWriter, r *http.Request) { h.Agents(w, r, testAcct, testApp) }, http.MethodGet, nil)
	agents, _ := out["agents"].([]any)
	if len(agents) != 1 || agents[0].(map[string]any)["name"] != "support-bot" || agents[0].(map[string]any)["connection_id"] != rotated {
		t.Fatalf("an agent's listing = %v, want only its own scope, moved to the rotated key", out)
	}
}

func TestTooManyScopesReportsTheCount(t *testing.T) {
	h, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {})
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey})
	asCaller(&h, "", false)
	for i := range api.DataAPIMCPAgentScopesMax {
		connection := fmt.Sprintf("00000000-0000-0000-0000-%012d", i)
		if w, out := putAgent(t, h, fmt.Sprintf("bot-%d", i), api.DataAPIMCPAgentScopeRequest{ConnectionID: connection}); w.Code != http.StatusOK {
			t.Fatalf("scope %d = %d %v", i, w.Code, out)
		}
	}
	w, out := putAgent(t, h, "one-more", api.DataAPIMCPAgentScopeRequest{ConnectionID: botConnection})
	if w.Code != http.StatusConflict || out["code"] != api.CodeDataAPIMCPAgentScopesFull || out["observed"] != float64(api.DataAPIMCPAgentScopesMax) {
		t.Fatalf("scope over the limit = %d %v", w.Code, out)
	}
}
