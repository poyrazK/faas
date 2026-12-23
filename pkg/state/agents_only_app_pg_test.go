//go:build !no_pg

// adr: 20261223120000
package state_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// §9 — an app takes its kind from its first source and keeps it once it has
// a release; the agents' triggers and a rollback then work with no artifact.
func TestPgAgentsOnlyApp(t *testing.T) {
	f := newAgentTriggerFixture(t)
	ctx := t.Context()
	settle := func(agentsOnly bool, want state.AppType) {
		t.Helper()
		app, err := f.store.SettleAgentsOnlyApp(ctx, f.app.ID, agentsOnly)
		if err != nil || app.Type != want || app.AcceptsRequestInvocations() == agentsOnly {
			t.Fatalf("settle(%v) = %s %s %q, %v", agentsOnly, app.Type, app.WorkloadClass, app.Manifest.ExecutionMode, err)
		}
	}
	settle(true, state.AppTypeAgents)
	settle(false, state.AppTypeApp) // nothing was released yet
	settle(true, state.AppTypeAgents)

	release := func(prompt string) string {
		t.Helper()
		d, err := f.store.CreateDeployment(ctx, state.Deployment{AppID: f.app.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending,
			StageState: []byte(`{"current":"snapshot_prepare"}`), AgentVersions: f.pins(ctx, t, prompt)})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.store.UpdateDeploymentStatus(ctx, d.ID, state.DeploySnapshotting, ""); err != nil {
			t.Fatal(err)
		}
		if err := f.store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	serving := func(want string) {
		t.Helper()
		got, workflows, err := f.store.AppAgentTriggers(ctx, f.app.ID)
		if err != nil || got != want || len(workflows) < 3 {
			t.Fatalf("triggers come from %q (%s), %v; want %s", got, workflows, err, want)
		}
	}
	first := release("one")
	serving(first)
	second := release("two")
	serving(second)

	if _, err := f.store.SettleAgentsOnlyApp(ctx, f.app.ID, false); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("a released app changed its kind: %v", err)
	}
	unsnapshotted, err := f.store.OperatorLiveDeploymentsWithoutSnapshot(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range unsnapshotted {
		if d.AppID == f.app.ID {
			t.Fatal("an app with no VM is reported as not cold bootable")
		}
	}

	if _, err := f.store.PrepareDeploymentRollback(ctx, f.app.ID, first); err != nil {
		t.Fatal(err)
	}
	serving(second) // until the rollback is ready
	if err := f.store.MarkDeploymentLive(state.WithPreparedRollbackPromotion(ctx), first); err != nil {
		t.Fatal(err)
	}
	serving(first)
}

func TestPgAgentsOnlyRefusesAnotherExecutionMode(t *testing.T) {
	f := newAgentTriggerFixture(t)
	f.exec(t, `update apps set manifest = jsonb_build_object('execution_mode', $2::text) where id = $1`, f.app.ID, api.ExecutionModeWorker)
	if _, err := f.store.SettleAgentsOnlyApp(t.Context(), f.app.ID, true); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("a worker became agents only: %v", err)
	}
}
