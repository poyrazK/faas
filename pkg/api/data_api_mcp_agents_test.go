// adr: 20261205134954 — per-agent scopes on the Data API's MCP data tools.
package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestDataAPIMCPAgentAllowsTreatsBothListsAsAllowlists(t *testing.T) {
	selectOrders := DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "orders"}
	callRefund := DataAPIMCPRequest{Operation: DataAPIMCPReadRPC, Function: "refund_order"}
	schema := DataAPIMCPRequest{Operation: DataAPIMCPSchema}
	for _, tc := range []struct {
		name              string
		tables, functions []string
		req               DataAPIMCPRequest
		want              bool
	}{
		{"no lists", nil, nil, callRefund, true},
		{"no lists, indexes", nil, nil, DataAPIMCPRequest{Operation: DataAPIMCPIndexes}, true},
		{"no lists, any embed", nil, nil, DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "orders", Query: "select=*,customers(*)"}, true},
		{"listed table", []string{"orders"}, nil, selectOrders, true},
		{"tables alone call no function", []string{"orders"}, nil, callRefund, false},
		{"functions alone read no table", nil, []string{"refund_order"}, selectOrders, false},
		{"listed function", nil, []string{"refund_order"}, callRefund, true},
		{"other schema", []string{"orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSelect, Schema: "billing", Relation: "orders"}, false},
		{"qualified entry, qualified request", []string{"billing.orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSelect, Schema: "billing", Relation: "orders"}, true},
		{"qualified entry is not the default schema", []string{"api.orders"}, nil, selectOrders, false},
		{"embedded listed", []string{"orders", "customers"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "orders", Query: "select=id,buyer:customers!orders_buyer_fkey(name)"}, true},
		{"embedded unlisted", []string{"orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "orders", Query: "select=*,customers(*)"}, false},
		{"nested embed unlisted", []string{"orders", "customers"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "orders", Query: "select=*,customers(*,payment_methods(*))"}, false},
		{"embed on a write", []string{"orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPInsert, Relation: "orders", Query: "select=*,customers(*)"}, false},
		{"embed through a listed function", []string{"orders"}, []string{"refund_order"}, DataAPIMCPRequest{Operation: DataAPIMCPReadRPC, Function: "refund_order", Query: "select=*,customers(*)"}, false},
		{"repeated select", []string{"orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "orders", Query: "select=id&select=customers(*)"}, false},
		{"unclassifiable select", []string{"orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "orders", Query: `select="weird"(*)`}, false},
		{"aggregate is not an embed", []string{"orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSelect, Relation: "orders", Query: "select=total.sum(),count()"}, true},
		{"file link needs storage_objects", []string{"orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "b", File: "f"}, false},
		{"file link with storage_objects", []string{DataAPIMCPStorageRelation}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "b", File: "f"}, true},
		{"indexes refused with a list", []string{"orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPIndexes}, false},
		{"schema filtered, not refused", []string{"orders"}, nil, schema, true},
	} {
		if got, lacks := DataAPIMCPAgentAllows(tc.tables, tc.functions, tc.req); got != tc.want || got != (lacks == "") {
			t.Errorf("%s: allows = %v (lacks %q), want %v", tc.name, got, lacks, tc.want)
		}
	}
}

func TestDataAPIMCPAgentScopeRequestKeepsFormsAndCountsDistinctEntries(t *testing.T) {
	names := []string{"api.orders", "orders", " orders "}
	for i := range DataAPIMCPAgentScopeEntries - 2 {
		names = append(names, fmt.Sprintf("t%d", i), fmt.Sprintf("t%d", i))
	}
	tables, _, err := DataAPIMCPAgentScopeRequest{ConnectionID: "55555555-5555-5555-5555-555555555555", Tables: names}.Normalize()
	if err != nil || len(tables) != DataAPIMCPAgentScopeEntries || !slices.Contains(tables, "orders") || !slices.Contains(tables, "api.orders") {
		t.Fatalf("tables = %d %v (%v)", len(tables), tables, err)
	}
	names = append(names, "one_too_many")
	if _, _, err := (DataAPIMCPAgentScopeRequest{ConnectionID: "55555555-5555-5555-5555-555555555555", Tables: names}).Normalize(); err == nil || !strings.Contains(err.Error(), "got 51") {
		t.Fatalf("51 distinct tables: %v", err)
	}
}

func TestDataAPIMCPAgentActivityKeepsOneAppsRequests(t *testing.T) {
	events := []AuditEventResponse{
		{At: "4", Kind: "data_api.mcp_refused", Data: json.RawMessage(`{"app":"shop","agent":"bot","operation":"select","relation":"api.customers","reason":"outside_scope"}`)},
		{At: "3", Kind: "data_api.mcp_agent_scope_set", Data: json.RawMessage(`{"app":"shop","agent":"bot"}`)},
		{At: "2", Kind: "data_api.mcp_sign_file", Data: json.RawMessage(`{"app":"shop","agent":"bot","operation":"sign_file","bucket":"uploads","file":"a.pdf","status":200}`)},
		{At: "1", Kind: "data_api.mcp_write", Data: json.RawMessage(`{"app":"other","agent":"bot","operation":"insert","relation":"orders","status":201}`)},
		{At: "0", Kind: "data_api.mcp_write", Data: json.RawMessage(`{"app":"shop","operation":"rpc","function":"refund_order","status":200}`)},
	}
	all := DataAPIMCPAgentActivity(events, "shop", "", 10)
	if len(all) != 3 || all[0].Reason != "outside_scope" || all[1].Target != "uploads/a.pdf" || all[2].Target != "refund_order" || all[2].Agent != "" {
		t.Fatalf("activity = %+v", all)
	}
	if bot := DataAPIMCPAgentActivity(events, "shop", "bot", 1); len(bot) != 1 || bot[0].At != "4" {
		t.Fatalf("bot activity, limit 1 = %+v", bot)
	}
	if none := DataAPIMCPAgentActivity(nil, "shop", "", 10); none == nil || len(none) != 0 {
		t.Fatalf("no events = %#v, want an empty list", none)
	}
}
