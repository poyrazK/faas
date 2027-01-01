package sched_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
)

// heldRouter keeps each session running until release closes.
type heldRouter struct {
	*snapRouter
	release chan struct{}
}

func (r *heldRouter) RunSandbox(ctx context.Context, node string, spec sched.SandboxSpec, hooks sched.SandboxHooks, control <-chan sched.SandboxControl) error {
	err := r.snapRouter.RunSandbox(ctx, node, spec, hooks, control)
	<-r.release
	return err
}

// The first cold session of a template is captured while it runs, so the next
// one restores before the first ends. A node without room to spare captures at
// the end instead, and either way one session captures once.
func TestSandboxShapeIsCapturedWhileItsFirstSessionRuns(t *testing.T) {
	for _, tc := range []struct {
		name      string
		bookedMB  int
		whileRuns bool
	}{
		{name: "room to spare", whileRuns: true},
		{name: "a fuller node waits for the end", bookedMB: 30000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, snaps, ledger, store := snapshotFixtureWithStore(t, true)
			router := &heldRouter{snapRouter: snaps, release: make(chan struct{})}
			engine, err := sched.NewEngine(t.Context(), store, ledger, nil, nil, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			runner, err := sched.NewAgentRunner(engine, router, sched.AgentRunConfig{BaseKey: "base/agent-base.ext4", LayerKey: "layer/agent.ext4",
				SandboxLayerKey: "base/sandbox-layer-v1-amd64.ext4", Nodes: []string{"agents-1"}, SandboxSnapshots: true})
			if err != nil {
				t.Fatal(err)
			}
			if tc.bookedMB > 0 {
				nodes, err := store.ActiveComputeNodes(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if err := ledger.Admit(sched.Request{Instance: "busy", Kind: sched.KindAgentRun, Plan: api.PlanScale, NodeID: nodes[0].ID,
					NodeCeilingMB: 47600, RAMMB: tc.bookedMB, VCPU: 1, CPUMillicores: 1000}); err != nil {
					t.Fatal(err)
				}
			}
			booted, done := make(chan struct{}), make(chan error, 1)
			a := sandboxAdmission()
			a.ImageKey, a.StartCmd = build1, "serve"
			go func() {
				done <- runner.RunSandbox(context.Background(), a, nil,
					sched.SandboxHooks{Booted: func(context.Context, sched.SandboxBooted) error { close(booted); return nil }}, make(chan sched.SandboxControl))
			}()
			<-booted
			if tc.whileRuns {
				waitForCapture(t, snaps, ledger)
				got := snaps.captures()[0].spec
				if !ledger.ResidentFor(sched.SandboxInstanceID(a.SandboxID)) || got.Instance == sched.SandboxInstanceID(a.SandboxID) ||
					got.SandboxID == a.SandboxID || got.StartCmd != "" || got.ImageKey != build1 || !snaps.resident[0] {
					t.Fatalf("capture %+v, resident %v; want a VM of its own beside the running session", got, snaps.resident)
				}
			} else if time.Sleep(50 * time.Millisecond); len(snaps.captures()) != 0 {
				t.Fatal("a node without room to spare captured beside the session")
			}
			close(router.release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			waitForCapture(t, snaps, ledger)
			a.SandboxID = "11111111-2222-3333-4444-000000000002"
			if err := runner.RunSandbox(t.Context(), a, nil, sched.SandboxHooks{}, make(chan sched.SandboxControl)); err != nil {
				t.Fatal(err)
			}
			if snaps.lastSpec().Snapshot == nil || len(snaps.captures()) != 1 {
				t.Fatalf("the next session's snapshot is %v after %d captures", snaps.lastSpec().Snapshot, len(snaps.captures()))
			}
		})
	}
}
