package apidserver

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

// realtimeGroupStore has one consumer group and records what is bound to it.
type realtimeGroupStore struct {
	*state.MemStore // teststorecheck:allow implements the optional consumer group stores, which MemStore lacks
	state.RealtimeConsumerGroupStore
	group string
	bound map[string]api.RealtimeTriggerConfig
}

func (g *realtimeGroupStore) ListRealtimeConsumerGroups(context.Context, string, string) ([]state.RealtimeConsumerGroup, error) {
	return []state.RealtimeConsumerGroup{{Name: g.group, LeaseSeconds: 120}}, nil
}

func (g *realtimeGroupStore) BindRealtimeConsumerGroupTrigger(_ context.Context, _, triggerID string, cfg api.RealtimeTriggerConfig) error {
	g.bound[triggerID] = cfg
	return nil
}

// adr: 20261019102657 — a source deployment binds a realtime trigger that
// names no app to the declared endpoint, and refuses one it cannot bind. It
// used to skip the first and store the second without a consumer group.
func TestSourceRefBindsRealtimeTriggerWithoutApp(t *testing.T) {
	for _, tc := range []struct{ name, endpoint, group, wantErr string }{
		{"declared endpoint", "handoffs", "slices", ""},
		{"endpoint not created yet", "", "slices", "gregale deploy"},
		{"missing group", "handoffs", "other", "consumer group not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			srv, mem, acct, _, app := newProjectLifecycleFixture(t)
			store := &realtimeGroupStore{MemStore: mem, group: tc.group, bound: map[string]api.RealtimeTriggerConfig{}}
			srv.store = store
			srv.WithRealtimeHistoryPreviewEnabled(true).WithRealtimePreview(RealtimePreviewEveryone())
			endpointID := uuid.NewString()
			if tc.endpoint != "" {
				if _, err := mem.CreateManagedRealtimeEndpointIfUnderQuota(ctx, state.ManagedRealtimeEndpoint{ID: endpointID, AccountID: acct.ID,
					AppID: app.ID, Slug: tc.endpoint, Enabled: true}, 10, 10); err != nil {
					t.Fatal(err)
				}
			}
			m := &gregalemanifest.Manifest{Triggers: []gregalemanifest.Trigger{{Kind: gregalemanifest.TriggerKindRealtime, Slug: "agent-inbox",
				Config: map[string]any{"endpoint": "handoffs", "channel": "agent-inbox", "group": "slices"}}}}
			_, problem := srv.applySourceRefManifest(ctx, acct, app, m, state.DefaultEnvScope, true)
			triggers, err := mem.ListTriggersForApp(ctx, app.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantErr != "" {
				if problem == nil || !strings.Contains(problem.Detail, tc.wantErr) || len(triggers) != 0 {
					t.Fatalf("problem = %+v with %d triggers, want %q and none", problem, len(triggers), tc.wantErr)
				}
				return
			}
			if problem != nil || len(triggers) != 1 || !triggers[0].Enabled {
				t.Fatalf("triggers = %+v, %+v", triggers, problem)
			}
			if got := store.bound[uuidFromPgtype(triggers[0].ID).String()]; got.EndpointID != endpointID || got.Group != "slices" {
				t.Fatalf("bound = %+v, want endpoint %s", store.bound, endpointID)
			}
			// A second deployment keeps the trigger.
			if _, problem := srv.applySourceRefManifest(ctx, acct, app, m, state.DefaultEnvScope, true); problem != nil || len(store.bound) != 1 {
				t.Fatalf("redeploy = %+v, bound %d", problem, len(store.bound))
			}
		})
	}
}

// adr: 20261019102657 — a project apply takes no triggers from a manifest, so
// it refuses a realtime trigger that names no app. A Git deploy loads the same
// manifest and attaches the trigger.
func TestProjectSourceManifestRefusesRealtimeTriggerWithoutApp(t *testing.T) {
	archive := agentSourceArchive(t, map[string]string{"gregale.yaml": `realtime:
  endpoints:
    - slug: handoffs
      auth: none
      consumer_groups:
        - {channel: agent-inbox, name: slices}
triggers:
  - kind: realtime
    slug: agent-inbox
    config: {endpoint: handoffs, channel: agent-inbox, group: slices}
`}, false)
	app := state.App{Slug: "shop", Type: state.AppTypeApp}
	if _, problem := loadProjectSourceManifest(archive, app, api.PlanPro, manifestAgents{}); problem == nil || !strings.Contains(problem.Detail, "names no app") {
		t.Fatalf("project apply = %+v, want a refusal naming the trigger", problem)
	}
	if m, problem := loadSourceRefManifest(archive, app, api.PlanPro, manifestAgents{}); problem != nil || len(m.Triggers) != 1 || !m.Triggers[0].Targets("shop") {
		t.Fatalf("git deploy = %+v, %+v; want the trigger", m, problem)
	}
}
