package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestInsightAccountTools(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	from := now.AddDate(0, 0, -7)
	var dropOff api.InsightFunnelDropOffRequest
	var branch api.InsightEventPathAccountsRequest
	var accounts api.InsightEventAccountsRequest
	var activity string
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch strings.TrimPrefix(r.URL.Path, "/v1/projects/shop/environments/production/insights") {
		case "/funnel":
			send(api.InsightFunnel{From: from, Until: now, Steps: []api.InsightFunnelStep{{Event: "signup", Units: 100}, {Event: "paid", Units: 20}}})
		case "/funnel/drop-off":
			_ = json.NewDecoder(r.Body).Decode(&dropOff)
			send(api.InsightFunnelDropOffResult{From: from, Until: now, Total: 80, Paths: []api.InsightFunnelDropOffPath{{Event: "help", Accounts: 80}}})
		case "/paths":
			var req api.InsightEventPathsRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			req.From, req.Until = from, now
			send(api.InsightEventPaths{Query: req, Root: api.InsightEventPathBranch{Event: req.Event, Accounts: 9, Children: []api.InsightEventPathBranch{}}})
		case "/paths/accounts":
			_ = json.NewDecoder(r.Body).Decode(&branch)
			send(api.InsightEventPathAccountsPage{From: from, Until: now, Total: 9, Accounts: []api.InsightEventPathAccount{}})
		case "/events":
			send(api.InsightEventSeries{From: from, Until: now})
		case "/events/accounts":
			_ = json.NewDecoder(r.Body).Decode(&accounts)
			send(api.InsightEventAccountsPage{From: from, Until: now, Total: 4, Accounts: []api.InsightEventAccount{}})
		case "/accounts/" + analyticsConsumer + "/activity":
			activity = r.URL.RawQuery
			send(api.InsightAccountActivityPage{From: from, Until: now, Events: []api.InsightAccountActivityEvent{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer b.Close()
	cs, ctx := connectTestServer(t, b, 0, "2026-07-28")
	scope := map[string]any{"project": "shop", "environment": "production"}
	call := func(tool string, args map[string]any, bad bool) string {
		t.Helper()
		for k, v := range scope {
			args[k] = v
		}
		encoded, _ := json.Marshal(callTool(t, ctx, cs, tool, args, bad))
		return string(encoded)
	}
	steps := []map[string]any{{"event": "signup"}, {"event": "paid"}}

	out := call("gregale_get_insight_drop_off", map[string]any{"steps": steps, "accounts_for": ""}, false)
	if dropOff.Step != 1 || dropOff.AccountsFor == nil || *dropOff.AccountsFor != "" || !strings.Contains(out, `"step":1`) || !strings.Contains(out, `"help"`) || !strings.Contains(out, "guidance") {
		t.Errorf("drop off = %s; request %+v", out, dropOff)
	}
	call("gregale_get_insight_drop_off", map[string]any{"steps": steps, "after": analyticsConsumer}, true)

	out = call("gregale_get_insight_paths", map[string]any{"event": "signup", "then": []string{"import"}, "stopped": true}, false)
	if !branch.Query.From.Equal(from) || len(branch.Prefix) != 1 || !branch.Terminal || !strings.Contains(out, `"accounts"`) || !strings.Contains(out, `"paths"`) {
		t.Errorf("paths = %s; request %+v", out, branch)
	}
	call("gregale_get_insight_paths", map[string]any{"event": "signup", "after": analyticsConsumer}, true)

	out = call("gregale_list_insight_accounts", map[string]any{"event": "paid", "where": map[string]string{"plan": "pro"}}, false)
	if !accounts.From.Equal(from) || !accounts.Until.Equal(now) || accounts.Where["plan"] != "pro" || !strings.Contains(out, `"total":4`) {
		t.Errorf("accounts = %s; request %+v", out, accounts)
	}

	call("gregale_get_insight_account", map[string]any{"customer_id": analyticsConsumer, "until": "2027-01-01T12:00:00Z", "after": "older"}, false)
	if !strings.Contains(activity, "from=2026-12-25T12") || !strings.Contains(activity, "cursor=older") {
		t.Errorf("activity query = %s", activity)
	}
}
