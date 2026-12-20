package sched_test

// adr: 20261122132055 amendment "adoption across a vmmd restart", step 3 —
// with SandboxEphemeralDetach an ephemeral session without a task boots
// detachable and reattaches to its running VM as a persistent one does.
// Without it, or with a task, it does neither.

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func ephemeralDetachFixture(t *testing.T, on bool) (*sched.AgentRunner, *sandboxRouter, string) {
	t.Helper()
	ctx := context.Background()
	store := state.NewMemStore()
	var node string
	for _, name := range []string{"compute-1", "agents-1"} {
		n, err := store.UpsertComputeNode(ctx, state.ComputeNode{Name: name, TargetURL: "tcp://" + name + ":50051",
			VPCPUs: 20, MemMB: 64000, MaxConcurrency: 200, AdmissionCeilingMB: 47600, VCPUBudget: 40, Active: true})
		if err != nil {
			t.Fatal(err)
		}
		node = n.ID
	}
	ledger := sched.NewNodeLedger()
	engine, err := sched.NewEngine(ctx, store, ledger, nil, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	router := &sandboxRouter{agentRouter: &agentRouter{ledger: ledger}}
	runner, err := sched.NewAgentRunner(engine, router, sched.AgentRunConfig{BaseKey: "base/agent-base.ext4",
		LayerKey: "layer/agent.ext4", SandboxLayerKey: "base/sandbox-layer-v1-amd64.ext4", Nodes: []string{"agents-1"},
		SandboxEphemeralDetach: on})
	if err != nil {
		t.Fatal(err)
	}
	return runner, router, node
}

// bootOnce runs a until it boots, then ends it.
func bootOnce(t *testing.T, runner *sched.AgentRunner, a sched.SandboxAdmission) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	booted := func(context.Context, sched.SandboxBooted) error { cancel(); return nil }
	return runner.RunSandbox(ctx, a, nil, sched.SandboxHooks{Booted: booted}, nil)
}

func TestEphemeralSandboxBootsDetachableWithTheSwitch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		on, task   bool
		detachable bool
	}{
		{"switch off", false, false, false},
		{"switch on", true, false, true},
		{"switch on with a task", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, router, _ := ephemeralDetachFixture(t, tc.on)
			a := sandboxAdmission()
			if tc.task {
				a.Task = &sched.SandboxTask{Kind: "fetch", URL: "https://example.com", MaxChars: 1000}
			}
			_ = bootOnce(t, runner, a)
			if router.spec.Persistent != tc.detachable {
				t.Fatalf("boot detachable = %v, want %v", router.spec.Persistent, tc.detachable)
			}
		})
	}
}

func TestEphemeralSandboxReattachNeedsTheSwitch(t *testing.T) {
	runner, router, node := ephemeralDetachFixture(t, true)
	a := sandboxAdmission()
	a.Reattach = &sched.SandboxReattach{NodeID: node, Instance: sched.SandboxInstanceID(a.SandboxID)}
	_ = bootOnce(t, runner, a)
	if router.nodeID != node || !router.spec.Reattach || !router.spec.Persistent {
		t.Fatalf("ephemeral reattach routed to %q with %+v", router.nodeID, router.spec)
	}

	off, _, offNode := ephemeralDetachFixture(t, false)
	a.Reattach.NodeID = offNode
	var invalid *sched.AgentRunInvalidError
	if err := off.RunSandbox(context.Background(), a, nil, sched.SandboxHooks{}, nil); !errors.As(err, &invalid) {
		t.Fatalf("ephemeral reattach without the switch = %v, want invalid", err)
	}
}
