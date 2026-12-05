// adr: 20261205134954 — per-agent scopes on the Data API's MCP data tools.
package api

import (
	"encoding/json"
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
		{"listed table", []string{"api.orders"}, nil, selectOrders, true},
		{"tables alone call no function", []string{"api.orders"}, nil, callRefund, false},
		{"functions alone read no table", nil, []string{"api.refund_order"}, selectOrders, false},
		{"listed function", nil, []string{"api.refund_order"}, callRefund, true},
		{"other schema", []string{"api.orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSelect, Schema: "billing", Relation: "orders"}, false},
		{"file link needs storage_objects", []string{"api.orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "b", File: "f"}, false},
		{"file link with storage_objects", []string{DataAPIMCPStorageRelation}, nil, DataAPIMCPRequest{Operation: DataAPIMCPSignFile, Bucket: "b", File: "f"}, true},
		{"indexes refused with a list", []string{"api.orders"}, nil, DataAPIMCPRequest{Operation: DataAPIMCPIndexes}, false},
		{"schema filtered, not refused", []string{"api.orders"}, nil, schema, true},
	} {
		if got := DataAPIMCPAgentAllows(tc.tables, tc.functions, tc.req); got != tc.want {
			t.Errorf("%s: allows = %v, want %v", tc.name, got, tc.want)
		}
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
