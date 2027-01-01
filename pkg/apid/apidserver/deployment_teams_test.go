package apidserver

// adr: 20261229103500
import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// teamDeploys records which app's teams are deployed, and whose buckets.
type teamDeploys struct {
	*agentstore.Store
	got   agentstore.TeamDeploy
	teams map[string]api.AgentTeamDefinition
}

func (s *teamDeploys) ResolveTeams(_ context.Context, in agentstore.TeamDeploy, teams map[string]api.AgentTeamDefinition, _ time.Time) (map[string]int, error) {
	s.got, s.teams = in, teams
	return map[string]int{"sorters": 1}, nil
}

// A preview's teams are its own, but the buckets they name are its production
// app's, also when the file declares no agent.
func TestPreviewTeamsUseTheProductionAppsBuckets(t *testing.T) {
	ctx, store := context.Background(), state.NewMemStore()
	shop, err := store.CreateApp(ctx, state.App{AccountID: "acct", Slug: "shop", RAMMB: 256, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	preview := state.App{ID: "preview", AccountID: "acct", Slug: "shop-pr-7", PreviewOfSlug: "shop"}
	m, err := gregalemanifest.ParseBytes([]byte(`teams:
  - name: sorters
    budget_usd: 1
    triggers: [{github: pull_request, repository: acme/app, actions: [opened]}]
    deliver: [{type: github_comment}, {type: bucket, bucket: reports}]
    members: [{ agent: triage, shared: true }]
    tasks: [{ key: sort, agent: triage, brief: teams/sort.md }]
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ResolveAgents(func(string, int) ([]byte, error) { return []byte("Sort"), nil }); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		app             state.App
		scope           string
		buckets         agentstore.DeployTarget
		triggers, sends int
	}{
		"preview":    {preview, "pr-7", agentstore.DeployTarget{AppID: shop.ID, Scope: api.DefaultEnvScope, Preview: true}, 0, 1},
		"production": {shop, "", agentstore.DeployTarget{AppID: shop.ID, Scope: api.DefaultEnvScope}, 1, 2},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &teamDeploys{}
			s := &server{store: store, agentAPI: &agents.Handler{Store: fake}}
			pins, prob := s.deploymentAgents(ctx, state.Account{ID: "acct", Plan: api.PlanPro}, tc.app, tc.scope, m)
			if prob != nil || string(pins.teams) != `{"sorters":1}` {
				t.Fatalf("pins %s, problem %+v", pins.teams, prob)
			}
			if fake.got.AppID != tc.app.ID || fake.got.Buckets != tc.buckets {
				t.Errorf("teams of %s with the buckets of %+v, want %s and %+v", fake.got.AppID, fake.got.Buckets, tc.app.ID, tc.buckets)
			}
			if def := fake.teams["sorters"]; len(def.Triggers) != tc.triggers || len(def.Deliver) != tc.sends {
				t.Errorf("%d triggers and %d deliveries: %+v", len(def.Triggers), len(def.Deliver), def)
			}
		})
	}
}
