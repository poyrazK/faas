package consumersignup_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/consumersignup"
)

// adr: 20261209184217 — the public page names an incident whose newest
// event fired, with its scope and first firing; a resolved one is gone.
func TestOpenIncident(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	ev := func(id, event, scope string, at time.Time) api.MCPReadinessIncidentEvent {
		return api.MCPReadinessIncidentEvent{IncidentID: id, Event: event, ReadinessScope: scope, OccurredAt: at}
	}
	for _, tc := range []struct {
		name   string
		events []api.MCPReadinessIncidentEvent // newest first
		want   *api.MCPListingIncident
	}{
		{"none", nil, nil},
		{"resolved", []api.MCPReadinessIncidentEvent{
			ev("a", "alert.resolved", "prod", t0.Add(time.Hour)), ev("a", "alert.fired", "prod", t0),
		}, nil},
		{"open since its first firing", []api.MCPReadinessIncidentEvent{
			ev("b", "alert.fired", "prod", t0.Add(2*time.Hour)), ev("b", "alert.fired", "prod", t0.Add(time.Hour)),
			ev("a", "alert.resolved", "prod", t0.Add(30*time.Minute)), ev("a", "alert.fired", "prod", t0),
		}, &api.MCPListingIncident{Scope: "prod", StartedAt: t0.Add(time.Hour)}},
		{"latest open of two", []api.MCPReadinessIncidentEvent{
			ev("c", "alert.fired", "eu", t0.Add(3*time.Hour)), ev("b", "alert.fired", "prod", t0.Add(time.Hour)),
		}, &api.MCPListingIncident{Scope: "eu", StartedAt: t0.Add(3 * time.Hour)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := consumersignup.OpenIncident(tc.events)
			if (got == nil) != (tc.want == nil) || got != nil && (*got != *tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
