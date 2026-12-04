package state

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRouteMonitorNotificationLinksOpeningAndRecoveryToSameIncident(t *testing.T) {
	at := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	incident := newRouteMonitorIncident(api.RouteMonitorReport{CheckedAt: at}, nil)
	const slug = "checkout-api"
	want := "/dashboard/apps/checkout-api?inspect=p95&inspectApp=checkout-api&inspectIncident=" + incident.ID + "&tab=Metrics"
	read := func(wantEvent AppWebhookEvent) api.RouteMonitorWebhookPayload {
		t.Helper()
		event, body, err := routeMonitorNotification(incident, slug)
		if err != nil || event != wantEvent {
			t.Fatalf("event=%s want %s, error=%v", event, wantEvent, err)
		}
		var payload api.RouteMonitorWebhookPayload
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.DashboardPath != want || payload.IncidentID != incident.ID {
			t.Fatalf("wrong incident destination: %+v", payload)
		}
		return payload
	}
	opened := read(AppWebhookEventRouteMonitorViolated)
	closeRouteMonitorIncident(&incident, "recovered", at.Add(time.Minute), &api.RouteMonitorReport{})
	recovered := read(AppWebhookEventRouteMonitorRecovered)
	if recovered.Status != "recovered" || !recovered.CheckedAt.After(opened.CheckedAt) {
		t.Fatalf("wrong recovery evidence: %+v", recovered)
	}
}
