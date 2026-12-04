package state_test

import (
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestPgStore_AppWebhookDataChange round-trips a webhook's Data API change
// rules (ADR-20261129210000) and the CHECK that pairs them with the
// data_api.change event.
func TestPgStore_AppWebhookDataChange(t *testing.T) {
	s, ctx := pgStore(t)
	acct, app, _ := seedLiveDeploy(t, s, ctx, "dc")
	rules := &api.AppWebhookDataChange{Rules: []api.AppWebhookDataChangeRule{{Table: "api.orders", Ops: []string{"update"}, Changed: []string{"status"}}}}

	hook := pgSampleWebhook(acct, app)
	hook.EventFilter = []string{api.DataAPIChangeWebhookEvent}
	hook.DataChange = rules
	created, err := s.CreateAppWebhookIfUnderQuota(ctx, hook, api.MustLimitsFor(api.PlanPro))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !reflect.DeepEqual(created.DataChange, rules) {
		t.Fatalf("created rules %+v", created.DataChange)
	}
	listed, err := s.ListAppWebhooksForApp(ctx, app)
	if err != nil || len(listed) != 1 || !reflect.DeepEqual(listed[0].DataChange, rules) {
		t.Fatalf("listed %+v: %v", listed, err)
	}

	// Rules without the event, and the event without rules, are refused.
	orphan := pgSampleWebhook(acct, app)
	orphan.DataChange = rules
	if _, err := s.CreateAppWebhook(ctx, orphan); err == nil {
		t.Fatal("rules without data_api.change were stored")
	}
	bare := pgSampleWebhook(acct, app)
	bare.EventFilter = []string{api.DataAPIChangeWebhookEvent}
	if _, err := s.CreateAppWebhook(ctx, bare); err == nil {
		t.Fatal("data_api.change without rules was stored")
	}

	// Replacing the rules, then dropping the event with them.
	more := &api.AppWebhookDataChange{Rules: append(rules.Rules, api.AppWebhookDataChangeRule{Table: "api.users"})}
	updated, err := s.UpdateAppWebhook(ctx, created.ID, state.UpdateAppWebhookParams{DataChange: more})
	if err != nil || !reflect.DeepEqual(updated.DataChange, more) {
		t.Fatalf("update rules %+v: %v", updated.DataChange, err)
	}
	other := []string{"deployment.live"}
	cleared, err := s.UpdateAppWebhook(ctx, created.ID, state.UpdateAppWebhookParams{EventFilter: &other, ClearDataChange: true})
	if err != nil || cleared.DataChange != nil {
		t.Fatalf("clear rules %+v: %v", cleared.DataChange, err)
	}
}

// TestPgStore_AppWebhookDeliverySourceEvent proves a source event records
// one delivery per webhook, also when the outbox is full.
func TestPgStore_AppWebhookDeliverySourceEvent(t *testing.T) {
	s, ctx := pgStore(t)
	acct, app, _ := seedLiveDeploy(t, s, ctx, "dse")
	wh, err := s.CreateAppWebhook(ctx, pgSampleWebhook(acct, app))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	source := uuid.NewString()
	d := pgSampleDelivery(wh.ID, app, acct)
	d.SourceEventID = source
	first, err := s.RecordAppWebhookDelivery(ctx, d)
	if err != nil || first.ID == "" {
		t.Fatalf("first: %+v %v", first, err)
	}
	if _, err := s.RecordAppWebhookDelivery(ctx, d); !errors.Is(err, state.ErrAppWebhookDeliveryRecorded) || !errors.Is(err, state.ErrConflict) {
		t.Fatalf("second = %v, want ErrAppWebhookDeliveryRecorded", err)
	}
	d.AdmissionMaxPending = 1 // the first delivery fills it
	if _, err := s.RecordAppWebhookDelivery(ctx, d); !errors.Is(err, state.ErrAppWebhookDeliveryRecorded) {
		t.Fatalf("recorded retry under a full outbox = %v", err)
	}
	d.SourceEventID = uuid.NewString()
	var full *state.AppWebhookOutboxFullError
	if _, err := s.RecordAppWebhookDelivery(ctx, d); !errors.As(err, &full) {
		t.Fatalf("new source event under a full outbox = %v", err)
	}
	d.SourceEventID, d.AdmissionMaxPending = "", 0
	if _, err := s.RecordAppWebhookDelivery(ctx, d); err != nil {
		t.Fatalf("deliveries without a source event are not deduplicated: %v", err)
	}
}
