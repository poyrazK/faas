package dataapievents

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

type fakeWebhooks struct {
	hooks   []state.AppWebhook
	listErr error
	// listFailures fails that many list calls before answering.
	listFailures int
	listCalls    int
	recordErr    func(state.AppWebhookDelivery) error
	deliveries   []state.AppWebhookDelivery
}

func (f *fakeWebhooks) ListAppWebhooksForApp(context.Context, string) ([]state.AppWebhook, error) {
	f.listCalls++
	if f.listCalls <= f.listFailures {
		return nil, errors.New("transient")
	}
	return f.hooks, f.listErr
}

// One failed webhook list is retried, so a brief blip does not turn every
// published change into a retryable rejection.
func TestHandlerRetriesTheWebhookListOnce(t *testing.T) {
	f := newFixture(t)
	hooks := &fakeWebhooks{listFailures: 1, hooks: []state.AppWebhook{changeHook("all-orders", api.AppWebhookDataChangeRule{Table: "api.orders"})}}
	f.handler.Webhooks = hooks
	out := decode(t, f.serve(f.token(t, workloadidentity.DataAPIEventsAudience), batch(t, changeEvent(1, "api.orders.updated", `["status"]`))))
	if out.Results[0].Status != "accepted" || len(hooks.deliveries) != 1 || hooks.listCalls != 2 {
		t.Fatalf("results %+v deliveries %d calls %d", out.Results, len(hooks.deliveries), hooks.listCalls)
	}
}

func (f *fakeWebhooks) RecordAppWebhookDelivery(_ context.Context, in state.AppWebhookDelivery) (state.AppWebhookDelivery, error) {
	if f.recordErr != nil {
		if err := f.recordErr(in); err != nil {
			return state.AppWebhookDelivery{}, err
		}
	}
	f.deliveries = append(f.deliveries, in)
	return in, nil
}

func changeHook(id string, rules ...api.AppWebhookDataChangeRule) state.AppWebhook {
	return state.AppWebhook{ID: id, Enabled: true, EventFilter: []string{api.DataAPIChangeWebhookEvent},
		DataChange: &api.AppWebhookDataChange{Rules: rules}}
}

func changeEvent(n int, typ, changed string) api.DataAPIChangeEvent {
	e := event(n)
	e.Type = typ
	e.Data = json.RawMessage(`{"op":"x","changed":` + changed + `}`)
	return e
}

func TestHandlerEnqueuesMatchingWebhookDeliveries(t *testing.T) {
	f := newFixture(t)
	hooks := &fakeWebhooks{hooks: []state.AppWebhook{
		changeHook("status-only", api.AppWebhookDataChangeRule{Table: "api.orders", Ops: []string{"update"}, Changed: []string{"status"}}),
		changeHook("all-orders", api.AppWebhookDataChangeRule{Table: "api.orders"}),
		{ID: "standard", Enabled: true}, // an empty filter never receives row changes
		func() state.AppWebhook {
			h := changeHook("disabled", api.AppWebhookDataChangeRule{Table: "api.orders"})
			h.Enabled = false
			return h
		}(),
	}}
	f.handler.Webhooks = hooks
	w := f.serve(f.token(t, workloadidentity.DataAPIEventsAudience), batch(t,
		changeEvent(1, "api.orders.updated", `["status"]`),
		changeEvent(2, "api.orders.updated", `["note"]`),
		changeEvent(3, "api.orders.inserted", `[]`),
		changeEvent(4, "api.users.inserted", `[]`)))
	out := decode(t, w)
	for _, r := range out.Results {
		if r.Status != "accepted" {
			t.Fatalf("result %+v", r)
		}
	}
	type got struct{ hook, event string }
	var deliveries []got
	for _, d := range hooks.deliveries {
		if d.Event != state.AppWebhookEventDataAPIChange || d.AccountID != f.store.account.ID || d.AppID != f.store.app.ID {
			t.Fatalf("delivery %+v", d)
		}
		var payload api.DataAPIChangeWebhookPayload
		if err := json.Unmarshal(d.Payload, &payload); err != nil || payload.ID != d.SourceEventID {
			t.Fatalf("payload %s: %v", d.Payload, err)
		}
		deliveries = append(deliveries, got{d.WebhookID, payload.Type + "#" + d.SourceEventID[len(d.SourceEventID)-1:]})
	}
	want := []got{{"status-only", "api.orders.updated#1"}, {"all-orders", "api.orders.updated#1"},
		{"all-orders", "api.orders.updated#2"}, {"all-orders", "api.orders.inserted#3"}}
	if len(deliveries) != len(want) {
		t.Fatalf("deliveries %v, want %v", deliveries, want)
	}
	for i := range want {
		if deliveries[i] != want[i] {
			t.Fatalf("deliveries %v, want %v", deliveries, want)
		}
	}
}

func TestHandlerRetriesAnEventWhoseDeliveriesFailed(t *testing.T) {
	f := newFixture(t)
	hooks := &fakeWebhooks{hooks: []state.AppWebhook{changeHook("h", api.AppWebhookDataChangeRule{Table: "api.orders"})}}
	hooks.recordErr = func(d state.AppWebhookDelivery) error {
		switch d.SourceEventID[len(d.SourceEventID)-1:] {
		case "1":
			return state.ErrAppWebhookDeliveryRecorded // a retry: already recorded
		case "2":
			return &state.AppWebhookOutboxFullError{Limit: 10, Observed: 10}
		}
		return nil
	}
	f.handler.Webhooks = hooks
	out := decode(t, f.serve(f.token(t, workloadidentity.DataAPIEventsAudience), batch(t, event(1), event(2), event(3))))
	if out.Results[0].Status != "accepted" || out.Results[0].Retryable {
		t.Fatalf("an already recorded delivery is not a failure: %+v", out.Results[0])
	}
	if !out.Results[1].Retryable || out.Results[1].Problem == nil || out.Results[1].Problem.Code != api.CodeWebhookOutboxFull {
		t.Fatalf("a full outbox must be retried: %+v", out.Results[1])
	}
	if out.Results[2].Status == "accepted" || !out.Results[2].Retryable || len(f.publisher.events) != 2 {
		t.Fatalf("events after a retryable one are not attempted: %+v, published %d", out.Results[2], len(f.publisher.events))
	}
}

func TestHandlerRetriesWhenWebhooksCannotBeListed(t *testing.T) {
	f := newFixture(t)
	f.handler.Webhooks = &fakeWebhooks{listErr: errors.New("db down")}
	out := decode(t, f.serve(f.token(t, workloadidentity.DataAPIEventsAudience), batch(t, event(1))))
	if !out.Results[0].Retryable {
		t.Fatalf("result %+v", out.Results[0])
	}
}

func TestHandlerPublishesWithoutChangeWebhooks(t *testing.T) {
	f := newFixture(t)
	hooks := &fakeWebhooks{hooks: []state.AppWebhook{{ID: "standard", Enabled: true}}}
	f.handler.Webhooks = hooks
	out := decode(t, f.serve(f.token(t, workloadidentity.DataAPIEventsAudience), batch(t, event(1))))
	if out.Results[0].Status != "accepted" || len(hooks.deliveries) != 0 {
		t.Fatalf("result %+v deliveries %d", out.Results[0], len(hooks.deliveries))
	}
}
