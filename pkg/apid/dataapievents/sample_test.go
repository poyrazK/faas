package dataapievents

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSamplePayloadMatchesTheRuleItSamples(t *testing.T) {
	hook := changeHook("h",
		api.AppWebhookDataChangeRule{Table: "api.orders", Ops: []string{"update"}, Changed: []string{"status"},
			When: map[string]json.RawMessage{"status": json.RawMessage(`"paid"`)}},
		api.AppWebhookDataChangeRule{Table: "api.users", Ops: []string{"delete"}})
	for _, tc := range []struct {
		name string
		req  api.DataAPIChangeWebhookTestRequest
		typ  string
	}{
		{"first rule, first op", api.DataAPIChangeWebhookTestRequest{}, "api.orders.updated"},
		{"a named rule", api.DataAPIChangeWebhookTestRequest{Table: "api.users"}, "api.users.deleted"},
	} {
		raw, err := SamplePayload(hook, tc.req, "00000000-0000-4000-8000-000000000001", now)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		var payload struct {
			api.DataAPIChangeWebhookPayload
			Data api.DataAPIChangeData `json:"data"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil || !payload.Test || payload.Type != tc.typ {
			t.Fatalf("%s: %s %v", tc.name, raw, err)
		}
		if !hook.DataChange.Matches(payload.Type, payload.Data) {
			t.Fatalf("%s: the sample does not match its own rule: %s", tc.name, raw)
		}
	}
	for _, tc := range []struct {
		req  api.DataAPIChangeWebhookTestRequest
		want string
	}{
		{api.DataAPIChangeWebhookTestRequest{Table: "api.other"}, "no rule for api.other"},
		{api.DataAPIChangeWebhookTestRequest{Op: "insert"}, "does not deliver insert"},
		{api.DataAPIChangeWebhookTestRequest{Op: "truncate"}, "insert, update or delete"},
	} {
		if _, err := SamplePayload(hook, tc.req, "id", now); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%+v: %v, want %q", tc.req, err, tc.want)
		}
	}
	if _, err := SamplePayload(state.AppWebhook{ID: "plain"}, api.DataAPIChangeWebhookTestRequest{}, "id", now); err == nil {
		t.Fatal("a webhook without rules got a sample")
	}
}

func TestHandlerMatchesRowValues(t *testing.T) {
	f := newFixture(t)
	hooks := &fakeWebhooks{hooks: []state.AppWebhook{changeHook("paid",
		api.AppWebhookDataChangeRule{Table: "api.orders", When: map[string]json.RawMessage{"status": json.RawMessage(`"paid"`)}})}}
	f.handler.Webhooks = hooks
	paid, open := event(1), event(2)
	paid.Data = json.RawMessage(`{"new":{"id":1,"status":"paid"}}`)
	open.Data = json.RawMessage(`{"new":{"id":2,"status":"open"}}`)
	decode(t, f.serve(f.token(t, "gregale:data-api:events"), batch(t, paid, open)))
	if len(hooks.deliveries) != 1 || hooks.deliveries[0].SourceEventID != paid.ID {
		t.Fatalf("deliveries %+v", hooks.deliveries)
	}
}
