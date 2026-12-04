package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 1192 — edge-rule activity alerts accept a rule of the same app,
// hourly windows and webhook only; the rule id round-trips and the metric
// family cannot change on update.
func TestEdgeRuleActivityAlerts(t *testing.T) {
	e := apidserver.SetupAlerts(t, api.PlanPro)
	slug := apidserver.MustSeedEdgeRuleApp(t, e, "edge-alerts")
	other := apidserver.MustSeedEdgeRuleApp(t, e, "edge-alerts-other")
	createEdgeRule := func(app string) api.EdgeRuleResponse {
		t.Helper()
		rec := e.Do(t, "POST", "/v1/apps/"+app+"/edge-rules", apidserver.EdgeRuleRouteReq(app), nil)
		var out api.EdgeRuleResponse
		if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("create edge rule: %d %s", rec.Code, rec.Body.String())
		}
		return out
	}
	createAlert := func(req api.CreateAlertRuleRequest) api.AlertRuleResponse {
		t.Helper()
		rec := e.Do(t, "POST", "/v1/apps/"+slug+"/alerts", req, nil)
		var out api.AlertRuleResponse
		if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("create alert: %d %s", rec.Code, rec.Body.String())
		}
		return out
	}
	rule := createEdgeRule(slug)
	foreign := createEdgeRule(other)

	req := apidserver.AlertRuleReq()
	req.Name, req.Metric, req.WindowSpec, req.Threshold, req.EdgeRuleID = "block spike", "edge_rule_hits", "1h", 1000, rule.ID
	created := createAlert(req)
	if created.EdgeRuleID != rule.ID || created.Metric != "edge_rule_hits" {
		t.Fatalf("created = %+v, want edge_rule_id %s", created, rule.ID)
	}

	appWide := apidserver.AlertRuleReq()
	appWide.Name, appWide.Metric, appWide.WindowSpec = "log-mode would act", "edge_rule_log_hits", "24h"
	if got := createAlert(appWide); got.EdgeRuleID != "" {
		t.Fatalf("app-wide alert carries edge_rule_id %q", got.EdgeRuleID)
	}

	rollback := "rollback"
	for name, tc := range map[string]struct {
		mutate func(*api.CreateAlertRuleRequest)
		status int
	}{
		"sub-hour window":    {func(r *api.CreateAlertRuleRequest) { r.WindowSpec = "15m" }, http.StatusBadRequest},
		"beyond retention":   {func(r *api.CreateAlertRuleRequest) { r.WindowSpec = "15d" }, http.StatusBadRequest},
		"rollback action":    {func(r *api.CreateAlertRuleRequest) { r.Action = &rollback }, http.StatusBadRequest},
		"malformed rule id":  {func(r *api.CreateAlertRuleRequest) { r.EdgeRuleID = "not-a-uuid" }, http.StatusBadRequest},
		"other app's rule":   {func(r *api.CreateAlertRuleRequest) { r.EdgeRuleID = foreign.ID }, http.StatusNotFound},
		"rule id on latency": {func(r *api.CreateAlertRuleRequest) { r.Metric, r.WindowSpec = "latency_p99_ms", "5m" }, http.StatusBadRequest},
		"unknown rule id":    {func(r *api.CreateAlertRuleRequest) { r.EdgeRuleID = "33333333-3333-4333-8333-333333333333" }, http.StatusNotFound},
	} {
		bad := req
		bad.Name = "bad " + name
		tc.mutate(&bad)
		if rec := e.Do(t, "POST", "/v1/apps/"+slug+"/alerts", bad, nil); rec.Code != tc.status {
			t.Errorf("%s: status %d, want %d: %s", name, rec.Code, tc.status, rec.Body.String())
		}
	}

	logHits := "edge_rule_log_hits"
	if rec := e.Do(t, "PATCH", "/v1/apps/"+slug+"/alerts/"+created.ID, api.UpdateAlertRuleRequest{Metric: &logHits}, nil); rec.Code != http.StatusOK {
		t.Fatalf("switch within family: %d %s", rec.Code, rec.Body.String())
	}
	latency := "latency_p99_ms"
	rec := e.Do(t, "PATCH", "/v1/apps/"+slug+"/alerts/"+created.ID, api.UpdateAlertRuleRequest{Metric: &latency}, nil)
	apidserver.AssertProblem(t, rec, 400, api.CodeAlertRuleInvalid)
	short := "5m"
	rec = e.Do(t, "PATCH", "/v1/apps/"+slug+"/alerts/"+created.ID, api.UpdateAlertRuleRequest{WindowSpec: &short}, nil)
	apidserver.AssertProblem(t, rec, 400, api.CodeAlertRuleInvalid)
}

func TestCacheRefreshWakeAlertCreation(t *testing.T) {
	e := apidserver.SetupAlerts(t, api.PlanPro)
	const slug = "cache-wakes"
	app := apidserver.MustSeedApp(t, e, slug)
	other := apidserver.MustSeedApp(t, e, "cache-wakes-other")
	store := *e.Store()
	createCacheRule := func(appID string) state.EdgeRule {
		t.Helper()
		edge, err := store.CreateEdgeRule(t.Context(), state.CreateEdgeRuleParams{
			AccountID: e.Acct().ID, AppID: appID, MatchHost: "@app", MatchPath: "/api/pricing",
			Kind: state.EdgeRuleKindCache, Enabled: true,
			Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindCache, Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return edge
	}
	rule, foreign := createCacheRule(app), createCacheRule(other)
	var routingRule api.EdgeRuleResponse
	rec := e.Do(t, http.MethodPost, "/v1/apps/"+slug+"/edge-rules", apidserver.EdgeRuleRouteReq(slug), nil)
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &routingRule) != nil {
		t.Fatalf("create route rule: %d %s", rec.Code, rec.Body)
	}
	channel, err := store.CreateNotificationChannel(t.Context(), state.NotificationChannel{
		AccountID: e.Acct().ID, Name: "Ops", Kind: "email", Email: "ops@example.test",
	}, api.MaxNotificationChannelsPerAccount)
	if err != nil {
		t.Fatal(err)
	}
	req := api.CreateAlertRuleRequest{
		Name: "Pricing cache wakes", Metric: api.AlertMetricCacheRefreshWakes, EdgeRuleID: rule.ID,
		Comparison: "gte", Threshold: 3, WindowSpec: "1h", ChannelIDs: []string{channel.ID},
	}
	got := apidserver.MustCreateAlertRule(t, e, slug, req)
	if got.Metric != req.Metric || got.EdgeRuleID != rule.ID || got.Threshold != 3 ||
		got.WindowSpec != "1h" || len(got.ChannelIDs) != 1 || got.ChannelIDs[0] != channel.ID {
		t.Fatalf("created wake alert = %+v", got)
	}
	for _, tt := range []struct {
		name, ruleID, window, comparison string
		threshold                        float64
		status                           int
	}{
		{"missing selector", "", "1h", "gte", 3, http.StatusBadRequest},
		{"wrong rule kind", routingRule.ID, "1h", "gte", 3, http.StatusBadRequest},
		{"other app", foreign.ID, "1h", "gte", 3, http.StatusNotFound},
		{"unsupported window", rule.ID, "15m", "gte", 3, http.StatusBadRequest},
		{"fractional threshold", rule.ID, "1h", "gte", 1.5, http.StatusBadRequest},
		{"lower-bound comparison", rule.ID, "1h", "lt", 3, http.StatusBadRequest},
	} {
		t.Run(tt.name, func(t *testing.T) {
			invalid := req
			invalid.Name, invalid.EdgeRuleID, invalid.WindowSpec = tt.name, tt.ruleID, tt.window
			invalid.Threshold, invalid.Comparison = tt.threshold, tt.comparison
			rec := e.Do(t, http.MethodPost, "/v1/apps/"+slug+"/alerts", invalid, nil)
			if rec.Code != tt.status {
				t.Fatalf("create = %d, want %d: %s", rec.Code, tt.status, rec.Body)
			}
		})
	}
	threshold := 5.0
	rec = e.Do(t, http.MethodPatch, "/v1/apps/"+slug+"/alerts/"+got.ID, api.UpdateAlertRuleRequest{Threshold: &threshold}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update threshold: %d %s", rec.Code, rec.Body)
	}
}
