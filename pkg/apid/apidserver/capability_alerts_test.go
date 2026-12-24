// adr: 20261023115741 — a feature behind a narrower capability than the route
// it rides on is refused per account, so an operator switch turned on to test
// one account does not open it to every account.
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAlertMetricsFollowTheirCapability(t *testing.T) {
	tests := []struct {
		capability string
		rule       api.CreateAlertRuleRequest
	}{
		{"log-search", api.CreateAlertRuleRequest{Name: "log-errors", Metric: api.AlertRuleMetricLogSearchMatches, LogQuery: "level=error", Comparison: "gt", Threshold: 1, WindowSpec: "15m", WebhookURL: "https://hooks.example.com/a", WebhookSecret: "shh"}},
		{"custom-metric-history", api.CreateAlertRuleRequest{Name: "orders-pending", Metric: api.AlertRuleMetricCustomMetric, CustomMetricName: "orders_pending", Comparison: "gt", Threshold: 1, WindowSpec: "15m", WebhookURL: "https://hooks.example.com/a", WebhookSecret: "shh"}},
	}
	for _, tc := range tests {
		t.Run(tc.capability, func(t *testing.T) {
			e := apidserver.Setup(t, api.PlanPro)
			srv := *e.S()
			if err := srv.InstallCapabilityGate(); err != nil {
				t.Fatal(err)
			}
			if r := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "alerts-api", RAMMB: 256}, nil); r.Code != http.StatusCreated {
				t.Fatalf("create app: %d %s", r.Code, r.Body)
			}
			if r := e.Do(t, http.MethodPost, "/v1/apps/alerts-api/alerts", tc.rule, nil); !capabilityRefused(r) {
				t.Fatalf("%s alert with its capability off = %d %s, want capability_not_released", tc.rule.Metric, r.Code, r.Body)
			}
			srv.SeedPlatformFlag(capabilityFlag(t, tc.capability), platformflags.Definition{Enabled: true, Default: true})
			if r := e.Do(t, http.MethodPost, "/v1/apps/alerts-api/alerts", tc.rule, nil); capabilityRefused(r) {
				t.Fatalf("%s alert with its capability on was refused by the gate: %s", tc.rule.Metric, r.Body)
			}
		})
	}
}

// A rollback rule used to be accepted, and to act, for an account that could
// not read what it did: alert-rollbacks only hid the receipts.
func TestAlertRollbackActionFollowsItsCapability(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	srv := *e.S()
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	(*e.Store()).SeedAlertPresetForTest(state.AlertPreset{Name: "availability", DisplayName: "Availability", Category: "reliability",
		Metric: "error_rate_pct", Comparison: "gt", Threshold: 5, WindowSpec: "5m", DefaultCooldownMinutes: 30, MinimumPlan: "free", EnabledInCatalog: true})
	if r := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "rollback-api", RAMMB: 256}, nil); r.Code != http.StatusCreated {
		t.Fatalf("create app: %d %s", r.Code, r.Body)
	}
	rollback := "rollback"
	rule := api.CreateAlertRuleRequest{Name: "errors", Metric: "error_rate_pct", Comparison: "gt", Threshold: 5, WindowSpec: "5m", WebhookURL: "https://hooks.example.com/a", WebhookSecret: "shh"}
	r := e.Do(t, http.MethodPost, "/v1/apps/rollback-api/alerts", rule, nil)
	var plain api.AlertRuleResponse
	if r.Code != http.StatusCreated || json.Unmarshal(r.Body.Bytes(), &plain) != nil {
		t.Fatalf("webhook rule: %d %s", r.Code, r.Body)
	}
	rule.Name, rule.Action = "errors-rollback", &rollback
	calls := []struct {
		name, method, path string
		body               any
	}{
		{"create", http.MethodPost, "/v1/apps/rollback-api/alerts", rule},
		{"update", http.MethodPatch, "/v1/apps/rollback-api/alerts/" + plain.ID, api.UpdateAlertRuleRequest{Action: &rollback}},
		{"preset", http.MethodPost, "/v1/apps/rollback-api/alert-presets/availability/enable", api.EnableAlertPresetRequest{Action: &rollback, WebhookURL: "https://hooks.example.com/a", WebhookSecret: "shh"}},
	}
	for _, c := range calls {
		if r := e.Do(t, c.method, c.path, c.body, nil); !capabilityRefused(r) {
			t.Errorf("%s with alert-rollbacks off = %d %s, want capability_not_released", c.name, r.Code, r.Body)
		}
	}
	srv.SeedPlatformFlag(capabilityFlag(t, "alert-rollbacks"), platformflags.Definition{Enabled: true, Default: true})
	for _, c := range calls {
		if r := e.Do(t, c.method, c.path, c.body, nil); r.Code >= 300 && capabilityRefused(r) {
			t.Errorf("%s with alert-rollbacks on = %d %s", c.name, r.Code, r.Body)
		}
	}
}

func TestCustomMetricHistoryRoutesFollowTheirCapability(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	srv := *e.S()
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	if r := e.Do(t, http.MethodPost, "/v1/apps", api.CreateAppRequest{Slug: "metrics-api", RAMMB: 256}, nil); r.Code != http.StatusCreated {
		t.Fatalf("create app: %d %s", r.Code, r.Body)
	}
	if r := e.Do(t, http.MethodGet, "/v1/apps/metrics-api/custom-metrics", nil, nil); missingRoute(r) {
		t.Fatalf("custom metrics (beta) must stay served: %d %s", r.Code, r.Body)
	}
	for _, req := range []struct{ method, path string }{
		{http.MethodGet, "/v1/apps/metrics-api/custom-metrics/orders_pending/series"},
		{http.MethodPost, "/v1/apps/metrics-api/otlp/v1/metrics"},
	} {
		if r := e.Do(t, req.method, req.path, nil, nil); !missingRoute(r) {
			t.Errorf("%s %s with history off = %d %s, want the missing-route answer", req.method, req.path, r.Code, r.Body)
		}
	}
	srv.SeedPlatformFlag(capabilityFlag(t, "custom-metric-history"), platformflags.Definition{Enabled: true, Default: true})
	if r := e.Do(t, http.MethodGet, "/v1/apps/metrics-api/custom-metrics/orders_pending/series", nil, nil); missingRoute(r) {
		t.Fatalf("history series with its capability on = %d %s", r.Code, r.Body)
	}
}

func TestRealtimeTriggersInTheManifestFollowRealtime(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	srv := *e.S()
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	manifest := &gregalemanifest.Manifest{Triggers: []gregalemanifest.Trigger{{Kind: gregalemanifest.TriggerKindRealtime}}}
	// Core realtime is beta (ADR-20261123074615): released by default, and
	// a realtime trigger is refused once realtime is switched off.
	if prob := srv.CheckManifestSettings(*e.Acct(), manifest); prob != nil {
		t.Fatalf("a realtime trigger with realtime at its beta default = %+v", prob)
	}
	srv.SeedPlatformFlag(capabilityFlag(t, "realtime"), platformflags.Definition{Enabled: true, Default: false})
	if prob := srv.CheckManifestSettings(*e.Acct(), manifest); prob == nil || prob.Code != api.CodeCapabilityNotReleased {
		t.Fatalf("a realtime trigger with realtime off = %+v, want capability_not_released", prob)
	}
	srv.SeedPlatformFlag(capabilityFlag(t, "realtime"), platformflags.Definition{Enabled: true, Default: true})
	if prob := srv.CheckManifestSettings(*e.Acct(), manifest); prob != nil {
		t.Fatalf("a realtime trigger with realtime on = %+v", prob)
	}
}
