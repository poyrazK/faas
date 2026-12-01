package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// adr: 20261129210000 — a webhook selects Data API row changes with the
// data_api.change event and data_change rules, always together.
func TestAppWebhookDataChangeRules(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	apidserver.MustSeedApp(t, e, "shop-data")
	orders := &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{{Table: "api.orders", Ops: []string{"update"}, Changed: []string{"status"}}}}
	base := "/v1/apps/shop-data/webhooks"

	for _, tc := range []struct {
		name string
		req  api.CreateAppWebhookRequest
		want string
	}{
		{"rules without the event", api.CreateAppWebhookRequest{EventFilter: []string{"deployment.live"}, DataChange: orders}, "select both or neither"},
		{"rules with standard events", api.CreateAppWebhookRequest{DataChange: orders}, "select both or neither"},
		{"the event without rules", api.CreateAppWebhookRequest{EventFilter: []string{api.DataAPIChangeWebhookEvent}}, "select both or neither"},
		{"an invalid rule", api.CreateAppWebhookRequest{EventFilter: []string{api.DataAPIChangeWebhookEvent},
			DataChange: &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{{Table: "orders"}}}}, "SCHEMA.TABLE"},
	} {
		tc.req.TargetURL, tc.req.WebhookSecret = "https://example.com/refused", "shh-test"
		if r := e.Do(t, http.MethodPost, base, tc.req, nil); r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), tc.want) {
			t.Fatalf("%s: %d %s", tc.name, r.Code, r.Body)
		}
	}

	hook := mustCreateWebhook(t, e, "shop-data", api.CreateAppWebhookRequest{TargetURL: "https://example.com/orders", WebhookSecret: "shh-test",
		EventFilter: []string{api.DataAPIChangeWebhookEvent}, DataChange: orders})
	if hook.DataChange == nil || hook.DataChange.Rules[0].Table != "api.orders" {
		t.Fatalf("created %+v", hook)
	}

	patch := func(req api.UpdateAppWebhookRequest) (int, api.AppWebhookResponse, string) {
		r := e.Do(t, http.MethodPatch, base+"/"+hook.ID, req, nil)
		var out api.AppWebhookResponse
		_ = json.Unmarshal(r.Body.Bytes(), &out)
		return r.Code, out, r.Body.String()
	}
	both := &api.AppWebhookDataChange{Rules: append(orders.Rules, api.AppWebhookDataChangeRule{Table: "api.users", Ops: []string{"insert"}})}
	if code, out, body := patch(api.UpdateAppWebhookRequest{DataChange: both}); code != http.StatusOK || len(out.DataChange.Rules) != 2 {
		t.Fatalf("replace rules: %d %s", code, body)
	}
	withDeploys := []string{api.DataAPIChangeWebhookEvent, "deployment.live"}
	if code, out, body := patch(api.UpdateAppWebhookRequest{EventFilter: &withDeploys}); code != http.StatusOK || len(out.DataChange.Rules) != 2 {
		t.Fatalf("an event filter keeping data_api.change keeps the rules: %d %s", code, body)
	}
	deploysOnly := []string{"deployment.live"}
	if code, _, body := patch(api.UpdateAppWebhookRequest{EventFilter: &deploysOnly, DataChange: orders}); code != http.StatusBadRequest {
		t.Fatalf("rules with a filter dropping the event: %d %s", code, body)
	}
	if code, out, body := patch(api.UpdateAppWebhookRequest{EventFilter: &deploysOnly}); code != http.StatusOK || out.DataChange != nil {
		t.Fatalf("dropping the event clears the rules: %d %s", code, body)
	}
	if code, _, body := patch(api.UpdateAppWebhookRequest{DataChange: orders}); code != http.StatusBadRequest {
		t.Fatalf("rules on a webhook without the event: %d %s", code, body)
	}

	// An app's own outbox events cannot claim the platform event name.
	r := e.Do(t, http.MethodPost, "/v1/apps/shop-data/outbox", api.DeliverAppEventRequest{Destination: hook.ID, Type: api.DataAPIChangeWebhookEvent, Data: json.RawMessage(`{}`)}, nil)
	if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "platform event") {
		t.Fatalf("outbox delivery used data_api.change: %s", r.Body)
	}
}

// adr: 20261130140000 — data-change-test queues a signed sample change that
// matches the webhook's rule, marked "test": true.
func TestAppWebhookDataChangeTestDelivery(t *testing.T) {
	e := setupWebhookTest(t, api.PlanPro)
	apidserver.MustSeedApp(t, e, "shop-data")
	hook := mustCreateWebhook(t, e, "shop-data", api.CreateAppWebhookRequest{TargetURL: "https://example.com/orders", WebhookSecret: "shh-test",
		EventFilter: []string{api.DataAPIChangeWebhookEvent}, DataChange: &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{
			{Table: "api.orders", Ops: []string{"update"}, When: map[string]json.RawMessage{"status": json.RawMessage(`"paid"`)}}}}})
	plain := mustCreateWebhook(t, e, "shop-data", api.CreateAppWebhookRequest{TargetURL: "https://example.com/plain", WebhookSecret: "shh-test"})
	off := false
	disabled := mustCreateWebhook(t, e, "shop-data", api.CreateAppWebhookRequest{TargetURL: "https://example.com/off", WebhookSecret: "shh-test", Enabled: &off,
		EventFilter: []string{api.DataAPIChangeWebhookEvent}, DataChange: &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{{Table: "api.orders", Ops: []string{"update"}}}}})
	path := func(id string) string { return "/v1/apps/shop-data/webhooks/" + id + "/data-change-test" }

	r := e.Do(t, http.MethodPost, path(hook.ID), api.DataAPIChangeWebhookTestRequest{}, nil)
	var queued api.DeliverAppEventResponse
	if r.Code != http.StatusAccepted || json.Unmarshal(r.Body.Bytes(), &queued) != nil || queued.WebhookID != hook.ID ||
		queued.Event != api.DataAPIChangeWebhookEvent || queued.Status != "pending" {
		t.Fatalf("test delivery: %d %s", r.Code, r.Body)
	}
	for _, tc := range []struct {
		name string
		id   string
		req  api.DataAPIChangeWebhookTestRequest
		code int
	}{
		{"an op the rule skips", hook.ID, api.DataAPIChangeWebhookTestRequest{Op: "insert"}, http.StatusBadRequest},
		{"a table without a rule", hook.ID, api.DataAPIChangeWebhookTestRequest{Table: "api.users"}, http.StatusBadRequest},
		{"a webhook without rules", plain.ID, api.DataAPIChangeWebhookTestRequest{}, http.StatusBadRequest},
		{"an unknown webhook", "00000000-0000-4000-8000-000000000009", api.DataAPIChangeWebhookTestRequest{}, http.StatusNotFound},
		{"a malformed id", "not-a-uuid", api.DataAPIChangeWebhookTestRequest{}, http.StatusNotFound},
		{"a disabled webhook", disabled.ID, api.DataAPIChangeWebhookTestRequest{}, http.StatusBadRequest},
	} {
		if r := e.Do(t, http.MethodPost, path(tc.id), tc.req, nil); r.Code != tc.code {
			t.Fatalf("%s: %d %s", tc.name, r.Code, r.Body)
		}
	}
	// The body is optional (openapi.yaml): no body tests the first rule.
	if r := e.Do(t, http.MethodPost, path(hook.ID), nil, nil); r.Code != http.StatusAccepted {
		t.Fatalf("no body: %d %s", r.Code, r.Body)
	}
}
