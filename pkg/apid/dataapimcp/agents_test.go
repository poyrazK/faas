package dataapimcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/dataapimcp"
)

const (
	botConnection   = "55555555-5555-5555-5555-555555555555"
	otherConnection = "66666666-6666-6666-6666-666666666666"
)

// asCaller makes every request come from connection; agent says whether it
// is an agent credential.
func asCaller(h *dataapimcp.Handler, connection string, agent bool) {
	h.Caller = func(*http.Request) ([]string, bool) {
		if connection == "" {
			return nil, agent
		}
		return []string{connection}, agent
	}
}

func putAgent(t *testing.T, h dataapimcp.Handler, name string, req api.DataAPIMCPAgentScopeRequest) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return call(t, func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("name", name)
		h.PutAgent(w, r, testAcct, testApp)
	}, http.MethodPut, req)
}

func TestAgentScopeHoldsAnAgentToItsTablesSubjectAndReads(t *testing.T) {
	h, requests := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) })
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey, Subject: "owner_default"})
	asCaller(&h, "", false)
	if w, out := putAgent(t, h, "support-bot", api.DataAPIMCPAgentScopeRequest{ConnectionID: botConnection, Tables: []string{"orders", "api.orders"},
		Functions: []string{"refund_order"}, Subject: "svc_support", ReadOnly: true}); w.Code != http.StatusOK || out["name"] != "support-bot" {
		t.Fatalf("put agent = %d %v", w.Code, out)
	}
	asCaller(&h, botConnection, true)

	// Its table: forwarded as its subject, naming the agent.
	w, out := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "orders"})
	if w.Code != http.StatusOK || len(*requests) != 1 {
		t.Fatalf("read of its table = %d %v", w.Code, out)
	}
	got := (*requests)[0].header
	if got.Get("X-Gregale-Subject") != "svc_support" || got.Get(api.DataAPIMCPAgentHeader) != "support-bot" {
		t.Fatalf("forwarded subject %q agent %q", got.Get("X-Gregale-Subject"), got.Get(api.DataAPIMCPAgentHeader))
	}
	// Another table, another function, index advice, a file link: refused
	// before the Data API sees them.
	for _, req := range []api.DataAPIMCPRequest{
		{Operation: api.DataAPIMCPSelect, Relation: "customers"},
		{Operation: api.DataAPIMCPSelect, Schema: "billing", Relation: "orders"},
		{Operation: api.DataAPIMCPReadRPC, Function: "export_everything"},
		{Operation: api.DataAPIMCPIndexes},
		{Operation: api.DataAPIMCPSignFile, Bucket: "files", File: "a.txt"},
	} {
		w, out := call(t, request(h, api.DataAPIMCPRoute(req.Operation)), http.MethodPost, req)
		if w.Code != http.StatusForbidden || out["code"] != api.CodeDataAPIMCPAgentScope {
			t.Fatalf("%+v outside the scope = %d %v", req, w.Code, out)
		}
	}
	// A read-only agent cannot write, even its own table.
	w, out = call(t, request(h, "write"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPInsert, Relation: "orders", Body: json.RawMessage(`{"id":1}`)})
	if w.Code != http.StatusForbidden || out["code"] != api.CodeDataAPIMCPReadOnly || !strings.Contains(out["title"].(string), "agent") {
		t.Fatalf("read-only agent write = %d %v", w.Code, out)
	}
	if len(*requests) != 1 {
		t.Fatalf("refused requests reached the Data API: %d", len(*requests))
	}
}

func TestUnlistedAgentsKeepTheDefaultUntilOnlyListed(t *testing.T) {
	h, requests := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`[]`)) })
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey, Subject: "owner_default"})
	asCaller(&h, otherConnection, true)
	if w, _ := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "orders"}); w.Code != http.StatusOK {
		t.Fatalf("unlisted agent in mode all = %d", w.Code)
	}
	if got := (*requests)[0].header; got.Get("X-Gregale-Subject") != "owner_default" || got.Get(api.DataAPIMCPAgentHeader) != "" {
		t.Fatalf("unlisted agent forwarded subject %q agent %q", got.Get("X-Gregale-Subject"), got.Get(api.DataAPIMCPAgentHeader))
	}
	asCaller(&h, "", false)
	w, out := call(t, func(w http.ResponseWriter, r *http.Request) { h.SetAgentsMode(w, r, testAcct, testApp) }, http.MethodPut, api.DataAPIMCPAgentsModeRequest{Mode: api.DataAPIMCPAgentsOnlyListed})
	if w.Code != http.StatusOK || out["mode"] != api.DataAPIMCPAgentsOnlyListed {
		t.Fatalf("mode = %d %v", w.Code, out)
	}
	asCaller(&h, otherConnection, true)
	w, out = call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "orders"})
	if w.Code != http.StatusForbidden || out["code"] != api.CodeDataAPIMCPAgentNotListed || !strings.Contains(out["hint"].(string), otherConnection) {
		t.Fatalf("unlisted agent in only-listed = %d %v", w.Code, out)
	}
	// The owner's own key is not an agent and keeps working.
	asCaller(&h, otherConnection, false)
	if w, _ := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSelect, Relation: "orders"}); w.Code != http.StatusOK {
		t.Fatalf("owner key in only-listed = %d", w.Code)
	}
}

func TestAgentsCannotChangeScopesAndBadScopesAreRefused(t *testing.T) {
	h, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) {})
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey})
	asCaller(&h, botConnection, true)
	if w, out := putAgent(t, h, "support-bot", api.DataAPIMCPAgentScopeRequest{ConnectionID: botConnection}); w.Code != http.StatusForbidden || out["code"] != api.CodeDataAPIMCPAgentCredential {
		t.Fatalf("agent changing its scope = %d %v", w.Code, out)
	}
	asCaller(&h, "", false)
	for name, req := range map[string]api.DataAPIMCPAgentScopeRequest{
		"Bad_Name":    {ConnectionID: botConnection},
		"no-conn":     {ConnectionID: "key-1"},
		"bad-table":   {ConnectionID: botConnection, Tables: []string{"orders; drop"}},
		"bad-subject": {ConnectionID: botConnection, Subject: "a\nb"},
	} {
		if w, out := putAgent(t, h, name, req); w.Code != http.StatusBadRequest && w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s = %d %v", name, w.Code, out)
		}
	}
	if w, _ := putAgent(t, h, "support-bot", api.DataAPIMCPAgentScopeRequest{ConnectionID: botConnection}); w.Code != http.StatusOK {
		t.Fatalf("first scope = %d", w.Code)
	}
	if w, out := putAgent(t, h, "support-bot", api.DataAPIMCPAgentScopeRequest{ConnectionID: otherConnection}); w.Code != http.StatusConflict || out["code"] != api.CodeDataAPIMCPAgentNameTaken {
		t.Fatalf("taken name = %d %v", w.Code, out)
	}
	h.LiveConnections = func(context.Context, string) (map[string]bool, error) {
		return map[string]bool{otherConnection: true}, nil
	}
	w, out := call(t, func(w http.ResponseWriter, r *http.Request) { h.Agents(w, r, testAcct, testApp) }, http.MethodGet, nil)
	agents, _ := out["agents"].([]any)
	if w.Code != http.StatusOK || out["mode"] != api.DataAPIMCPAgentsAll || len(agents) != 1 || agents[0].(map[string]any)["connection_live"] != false {
		t.Fatalf("agents = %d %v", w.Code, out)
	}
}

func TestAgentSchemaShowsOnlyItsScope(t *testing.T) {
	doc := `{"swagger":"2.0","paths":{"/":{},"/orders":{},"/customers":{},"/rpc/refund_order":{},"/rpc/export_everything":{}},"definitions":{"orders":{},"customers":{}}}`
	h, _ := fixture(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(doc)) })
	enable(t, h, api.DataAPIMCPSettingsRequest{Key: testKey})
	asCaller(&h, "", false)
	putAgent(t, h, "support-bot", api.DataAPIMCPAgentScopeRequest{ConnectionID: botConnection, Tables: []string{"orders"}, Functions: []string{"refund_order"}})
	asCaller(&h, botConnection, true)
	w, out := call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSchema})
	body, _ := json.Marshal(out["body"])
	if w.Code != http.StatusOK || !strings.Contains(string(body), `"/orders"`) || !strings.Contains(string(body), "refund_order") ||
		strings.Contains(string(body), "customers") || strings.Contains(string(body), "export_everything") {
		t.Fatalf("scoped schema = %d %s", w.Code, body)
	}
	// The owner sees everything.
	asCaller(&h, "", false)
	_, out = call(t, request(h, "read"), http.MethodPost, api.DataAPIMCPRequest{Operation: api.DataAPIMCPSchema})
	if body, _ := json.Marshal(out["body"]); !strings.Contains(string(body), "customers") {
		t.Fatalf("owner schema = %s", body)
	}
}
