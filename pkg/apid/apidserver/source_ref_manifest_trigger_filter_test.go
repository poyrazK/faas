package apidserver

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261231100000 — a Git deployment dropped a trigger's filter, and
// answered a slug another kind already uses as "Briefly at capacity".
func TestSourceRefStoresTriggerFilter(t *testing.T) {
	ctx := t.Context()
	srv, mem, acct, _, app := newProjectLifecycleFixture(t)
	acct.Plan = api.PlanPro
	kafka := gregalemanifest.Trigger{Kind: gregalemanifest.TriggerKindKafka, App: app.Slug, Slug: "orders",
		Config: map[string]any{"brokers": []any{"b:9092"}, "topic": "orders", "group": "g"},
		FilterCriteria: &gregalemanifest.FilterCriteria{Payload: []gregalemanifest.FilterClause{
			{Op: gregalemanifest.FilterOpEq, Path: "$.type", Value: gregalemanifest.FilterValue(`"order.created"`)}}}}
	if _, problem := srv.applySourceRefManifest(ctx, acct, app, &gregalemanifest.Manifest{Triggers: []gregalemanifest.Trigger{kafka}}, state.DefaultEnvScope, true); problem != nil {
		t.Fatalf("apply = %+v", problem)
	}
	triggers, err := mem.ListTriggersForApp(ctx, app.ID)
	if err != nil || len(triggers) != 1 {
		t.Fatalf("triggers = %+v, %v", triggers, err)
	}
	if !triggers[0].Enabled || !strings.Contains(string(triggers[0].FilterCriteria), "order.created") {
		t.Fatalf("trigger = %+v, want it enabled with its filter", triggers[0])
	}

	nats := gregalemanifest.Trigger{Kind: gregalemanifest.TriggerKindNATS, App: app.Slug, Slug: "orders",
		Config: map[string]any{"url": "nats://broker.example.com:4222", "stream": "ORDERS", "durable": "orders"}}
	_, problem := srv.applySourceRefManifest(ctx, acct, app, &gregalemanifest.Manifest{Triggers: []gregalemanifest.Trigger{nats}}, state.DefaultEnvScope, true)
	if problem == nil || problem.Status != http.StatusConflict {
		t.Fatalf("slug of another kind = %+v, want a 409", problem)
	}
}
