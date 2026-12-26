package sched_test

// adr: 20261128180407 amendment 5 — a desktop session's shape is captured
// after a cold boot only when the prewarm list names it.

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

func TestSandboxDesktopIsCapturedOnlyWhenListed(t *testing.T) {
	a := sandboxAdmission()
	a.Base = "desktop"
	listed := sched.SandboxPrewarmShape{Base: "desktop", RAMMB: a.RAMMB, VCPU: a.VCPU, Network: a.Network}
	if listed.Network == "" {
		listed.Network = api.SandboxNetworkNone
	}
	for name, tc := range map[string]struct {
		prewarm []sched.SandboxPrewarmShape
		want    int
	}{
		"unlisted": {nil, 0},
		"listed":   {[]sched.SandboxPrewarmShape{listed}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			store := state.NewMemStore()
			if _, err := store.UpsertComputeNode(t.Context(), state.ComputeNode{Name: "agents-1", TargetURL: "tcp://agents-1:50051",
				VPCPUs: 20, MemMB: 64000, MaxConcurrency: 200, AdmissionCeilingMB: 47600, VCPUBudget: 40, Active: true}); err != nil {
				t.Fatal(err)
			}
			ledger := sched.NewNodeLedger()
			engine, err := sched.NewEngine(context.Background(), store, ledger, nil, nil, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			router := &snapRouter{agentRouter: &agentRouter{ledger: ledger}}
			runner, err := sched.NewAgentRunner(engine, router, sched.AgentRunConfig{BaseKey: "base/agent-base.ext4", LayerKey: "layer/agent.ext4",
				SandboxLayerKey: "base/sandbox-layer-v1-amd64.ext4", Nodes: []string{"agents-1"}, SandboxSnapshots: true,
				SandboxBases:     map[string]string{"desktop": storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")},
				SandboxBaseNodes: []string{"agents-1"}, SandboxPrewarm: tc.prewarm})
			if err != nil {
				t.Fatal(err)
			}
			if err := runner.RunSandbox(t.Context(), a, nil, sched.SandboxHooks{}, make(chan sched.SandboxControl)); err != nil {
				t.Fatal(err)
			}
			// The session's reservation goes back only after its capture, if
			// it has one.
			deadline := time.Now().Add(5 * time.Second)
			for ledger.ResidentFor(router.lastSpec().Instance) && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
			}
			if got := len(router.captures()); got != tc.want {
				t.Fatalf("%d captures, want %d", got, tc.want)
			}
		})
	}
}
