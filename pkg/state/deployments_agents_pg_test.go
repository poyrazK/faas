//go:build !no_pg

// adr: 20261223120000, 20261229103500
package state_test

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// A deployment records the agent and team versions it is created with; one whose
// manifest was not read carries the released pins; a retry keeps the failed
// row's, whatever was released since.
func TestDeploymentsAgentPins(t *testing.T) {
	store, owner := lifecycleCompletionPGStore(t)
	ctx := t.Context()
	acct, err := store.CreateAccount(ctx, "agent-pins@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "agent-pins", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5, IdleTimeoutS: 60})
	if err != nil {
		t.Fatal(err)
	}
	create := func(pins json.RawMessage) string {
		t.Helper()
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending,
			SourcePath: "/spool/x.tar.gz", AgentVersions: pins, AgentTeams: pins})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	check := func(what, id, want string) {
		t.Helper()
		var got string
		if err := owner.QueryRow(ctx, `select agents::text || coalesce(nullif(agent_teams, agents)::text, '') from deployments where id = $1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s: pins %s, want %s", what, got, want)
		}
	}
	first := create(json.RawMessage(`{"triage":1}`))
	check("declared", first, `{"triage": 1}`)
	if _, err := owner.Exec(ctx, `update deployments set status = 'live', traffic_percent = 100, rollout_state = 'complete' where id = $1`, first); err != nil {
		t.Fatal(err)
	}
	check("not read", create(nil), `{"triage": 1}`)
	check("declares none", create(json.RawMessage(`{}`)), `{}`)

	failed := create(json.RawMessage(`{"triage":2}`))
	if _, err := owner.Exec(ctx, `update deployments set status = 'failed' where id = $1`, failed); err != nil {
		t.Fatal(err)
	}
	retry, err := store.RetryDeploymentFromStage(ctx, failed, state.StageSourceDownload)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	check("retry", retry.ID, `{"triage": 2}`)
}
